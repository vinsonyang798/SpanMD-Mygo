# SpanMD 技术栈重构调研与 Spike 实证报告（纯 Go `CGO_ENABLED=0` + MyGo 1.0 Native UI）

- **调研日期**：2026-12-09（2026-12-10 补充第 7 节 Plan B 与第 8 节 ADR，**2026-12-10 晚完成全篇第 0–10 节统一口径与实测证据完整核对**；注：随后原 Rust + GPUI 代码与文档已于 2026-12-10 归档至 [`archive/rust-gpui/`](../../archive/rust-gpui/README.md)）
- **调研目标**：评估以 **Clean-Room Port（纯 Go `CGO_ENABLED=0` 净室全栈重写）** 路线，将当前基于 Rust + GPUI (`gpui-kit`) 的 SpanMD（已完成 M1–M3，约 16,946 行 Rust）完整迁移至 **Go + MyGo 1.0 Native UI（零 WebView）** 的工程可行性、性能边界、视觉保真度与关键风险。
- **调研背景与硬约束**：
  1. **重构动机**：以 **MyGo 1.0 Native UI（零 WebView）** 替代手写大量 GPUI 基础设施，原生承接 Zed 架构编辑器（`Rope` + 行尾无损）、增量 Markdown 解析、Vulkan/Metal 硬件绘制与 GTK 4 自动化无障碍树，避开 WebView 常驻内存与冷启膨胀。
  2. **跨平台与零 CGo 约束**：全仓库构建严格满足 **`CGO_ENABLED=0`**，单机即可交叉编译 **`linux/amd64`**（Omarchy/Hyprland 原生 Wayland `xwayland: false`）、**`windows/amd64`**（兼容 WSL2 UNC/9P）与 **`darwin/arm64`** 三端产物。
  3. **阶段门禁（Spike Guardrail）**：本轮所有实测代码均隔离在独立 `$SCRATCH`（见第 10 节），**零修改现有 Rust 仓库（`Cargo.toml` / `crates/` / `AGENTS.md` / `docs/spec/SPEC.md`），不提前搭建 Phase G1 Go 骨架**，核心设计须严守 `SPEC.md` `I1`–`I5` 不变量。
- **验证环境**：Omarchy (Arch Linux + Hyprland)，`go 1.27.4` (`linux/amd64`)，`gtk4 4.24.2`，CPU `Intel(R) Core(TM) i5-9300H @ 2.40GHz`。
- **测试版本锁定**：
  - `github.com/egoist/mygo@v1.0.0-beta.10`
  - `github.com/polestorm/gomathgo@v0.0.0-20261202113617-650a163ea8d8`（`formula` + `mathsvg` + `fonts/stixtwo` —— **v1 正式主引擎**）
  - `github.com/zkrebbekx/go-mermaid@v0.1.6`
  - `github.com/odvcencio/gotreesitter@v0.59.0`（Spike 2 对比基准；因 `+9.42 MiB` 默认增量未纳入最终二进制）
  - `github.com/grafana/sobek@v0.0.0-20261125131616-0e687e3d4abf` + `mathjax@3.2.2` 模块化 ES5 SVG（第 7 节 Plan B 验证通过但**不纳入 v1 产物**）
  - `github.com/tetratelabs/wazero@v1.12.0` / `v1.9.0` + `github.com/fastschema/qjs@v0.0.6`（第 7 节对比证伪）

---

## 0. 核心决策结论（Executive Verdict）

**现行唯一最终裁决（2026-12-10 定稿）：有条件 Go（Conditional Go）——正式采用「纯 Go `CGO_ENABLED=0` + MyGo 1.0 Native UI (`v1.0.0-beta.10`)」路线；公式管线 v1 选定「`gomathgo` 主引擎 + 确定性预检与 4 级原生降级体系」（见第 8 节），暂不引入 `sobek + MathJax`。第 7 节实证通过的 `sobek + MathJax` 已被正式裁决取代，仅保留为 `RenderEngine` 接口背后的 Plan B 技术储备，不进入任何现阶段构建产物；完整进入门槛与未验证项见第 9 节。**

| 调研模块 (Spike) | 核心实测结果 | 现行状态 |
| :--- | :--- | :---: |
| **Spike 1（离线数学/Mermaid 与体积探针）** | `gomathgo` 合法公式 **9/11 通过**、`go-mermaid` **8/8 通过**（均 `ui.ParseSVG unsup=[]`）；`gotreesitter` 仅因 `+9.42 MiB` 默认膨胀弃用 | **PASS（边界明确）** |
| **Spike 2（缓冲区保真、Live Preview 与解析）** | `LF/CRLF/混合` 0 字节误改；`ui/markdown/parser` 200KB 冷开 **3.515 ms**、增量 **0.515 ms**（冷开快 `gotreesitter` **14.3×**） | **PASS** |
| **Spike 3（Hyprland 原生 Wayland/Vulkan E2E）** | `xwayland: false`、Vulkan DMA-BUF、无 GC 稳态帧 **1.1–4.8 ms**、`VmRSS 227,920 kB`、`54` 个自动化节点、中文输入闭环；暴露 3+1 个框架坑 | **PASS（含坑位规避清单）** |
| **Spike 4（`WatchFiles` 与三端零 CGo 交叉编译）** | 原位/原子写与 `Ignore` 全过；WSL2 9P 需补自建轮询；三端基线 **16.34 / 17.12 / 15.33 MiB** | **PASS（WSL2 待自建）** |
| **Spike 5（兜底备选全量评估 · Plan B）** | `wazero+qjs.wasm` 因 `64 KiB` 栈崩溃证伪；`sobek+MathJax3` 全量跑通但代价 `+10.89 MiB / +55~57 MiB RSS / 290 ms` | **Plan B（已归档备选）** |
| **Spike 6（v1 定稿：公式 4 级原生降级）** | 预检 **12.7–108.3 ns (`0 allocs`)**、槽位 `<text>` / 原生平铺双基线 **0.00 px**、零死锁；三端 **16.44 / 17.22 / 15.41 MiB**、`VmRSS ~12.4 MiB` | **v1 现行采纳方案** |

### 为什么不是“无条件 Go”或“No-Go”？
1. **为什么可行（收益显著）**：
   - **UI 壳与自研基建大幅减负**：MyGo 1.0 自带 Zed 架构 `ui/editor`（持久化 Rope + 逐行 `lineEnds` 保留 + `EditRemote` + `SetReplacements`/`SetBlocks`/`SetLineStyles`）、细粒度信号引擎（稳态帧 `1.1–6.0 ms`）、`ui/markdown` 视图、`mygo.Clipboard` 与基于 GTK 4 无障碍树的 `plugins/automation`。现有 `spanmd-app` + `spanmd-automation` 中大量手写基础设施可由框架原生承担。
   - **守护所有 SpanMD 核心红线（`I1`–`I5`）**：Linux 实测 `xwayland: false`、Vulkan DMA-BUF 零拷贝呈现；`editor.Buffer` 原生无损往返 `LF`/`CRLF`/混合行尾；`CGO_ENABLED=0` 单机 0.9s–1.7s 直接编译出 Linux / Windows / macOS 三端二进制（`15.41–17.22 MiB`，较基线几乎零膨胀）。
   - **内置 Markdown 解析器极快**：`ui/markdown/parser` 50KB/200KB 冷解析 `0.97 ms` / `3.51 ms`，中段编辑 `0.123 ms` / `0.515 ms`（仅 5 次分配），冷开性能为 `gotreesitter` (`12.33 ms` / `50.37 ms`) 的 **12–14 倍**且无二进制体积膨胀。
2. **必须正视的现实折中与红线**：
   - **公式中文与扩展语法采用“4 级原生降级”（不付 `sobek` 代价）**：`gomathgo/mathsvg` 绑定 `STIXTwoMath-Regular.otf` 原生缺中文字形与 `\tag`；尽管第 7 节 `sobek + MathJax` 跑通了 100% 兜底，但实测带来 **`+10.89 MiB` 二进制（`27.23 MiB`）、首次激活 `+55.3~57.4 MiB RSS` 与 `288~292 ms` 冷启动**，现阶段性价比不接受。经第 8 节隔离实测（`spike6_math_degrade`），通过 **确定性预检（5–108 ns、`0 allocs`）+ MathML 颜色哨兵槽位 `<text>` 注入 + `\tag` 原生右对齐 + `\textcolor{#hex}` 重写 + Tier 2/3 分级胶囊**，以 **`+0.09 MiB` 二进制增量（`linux/amd64` 16.44 MiB）、0 ms JS 冷启动、0 JS RSS** 即优雅覆盖 `\text{速度}`、`\tag{1}`、`aligned`+积分+中文、矩阵、`v_{\text{平均}}` 与 `\textcolor{#ff6b6b}`，仅将 `\ce`/`\pu`/`tikzpicture` 与极端嵌套异常留给可读源码胶囊（详见第 8.5 节体验损失清单）。
   - **开源库早期成熟度风险**：`mygo v1.0.0-beta.10` 发布于 2026-12-09、`gomathgo` 创建于 2026-11-29（0 star）、`go-mermaid` 为 pre-1.0（13 stars）。**绝不可将业务层写死在第三方库 API 上**，必须封装极薄 `RenderEngine` 接口并配黄金视觉回归集；同时务必避开已定位的 **`mygo` `Painter.Icon` 对含 `<text>` SVG 的自锁死锁坑**（含槽位 `<text>` 的降级公式与 Mermaid 一律走 `ui.Image` / `p.Image` + `WithExplicitColor`）。
   - **保留期建议**：现有 Rust + GPUI 仓库 M1–M3 已有 42/42 全量闭环测试，应作为新架构的行为基准（Golden Oracle）；切勿在新架构尚未达标前删除 Rust 实现。

---

## 1. Spike 1：纯 Go 离线数学与 Mermaid 渲染及 MyGo SVG 兼容性

### 1.1 LaTeX 数学公式实测矩阵（`gomathgo/mathsvg` + `stixtwo` + `ui.ParseSVG`）

> 实测总览：11 条合法 LaTeX 公式中 **`gomathgo` 直出 9/11 通过**（`unsup=[]`），仅中文 `\text{速度}`（缺 `U+901F` 字形）与 `\tag{1}`（未知命令）失败；第 12 条畸形语法 `\frac{1{2}` 按预期报错退出。

| 用例 | LaTeX 输入 | 模式 | 编译耗时 | SVG 字节 | 尺寸 (`em`, H/D) | `ui.ParseSVG` 尺寸 (`px` @16) | 非透明像素 | 结论 |
| :--- | :--- | :--- | ---: | ---: | :--- | :--- | ---: | :--- |
| `inline_emc2` | `E = mc^2` | Inline | 128.9 µs | 1,926 | W=3.570, H=0.830, D=0.012 | `(57.13, 13.47)` | 273 | **PASS** |
| `inline_greek` | `\alpha_i + \beta^2` | Inline | 107.9 µs | 2,083 | W=3.004, H=0.957, D=0.216 | `(48.07, 18.77)` | 231 | **PASS** |
| `inline_frac` | `\frac{a+b}{c+d}` | Inline | 132.9 µs | 2,249 | W=1.817, H=1.107, D=0.617 | `(29.08, 27.59)` | 248 | **PASS** |
| `display_sum` | `\sum_{i=1}^n i = \frac{n(n+1)}{2}` | Display | 204.3 µs | 4,212 | W=7.059, H=1.582, D=1.081 | `(112.95, 42.61)` | 792 | **PASS** |
| `display_int` | `\int_0^\infty e^{-x^2}\,dx = \frac{\sqrt{\pi}}{2}` | Display | 241.9 µs | 4,850 | W=8.043, H=1.707, D=1.084 | `(128.68, 44.66)` | 721 | **PASS** |
| `display_matrix` | `\begin{pmatrix} a & b \\ c & d \end{pmatrix}` | Display | 113.9 µs | 2,213 | W=3.657, H=1.448, D=0.932 | `(58.51, 38.08)` | 385 | **PASS** |
| `display_sqrt_frac` | `\sqrt{\frac{x+1}{y-1}}` | Display | 111.4 µs | 2,106 | W=3.523, H=1.595, D=1.374 | `(56.37, 47.50)` | 553 | **PASS** |
| `display_mathbb` | `\mathbb{R}^n` | Display | 48.8 µs | 1,066 | W=1.227, H=0.789, D=0.000 | `(19.63, 12.62)` | 110 | **PASS** |
| `stress_aligned` | `\begin{aligned} a &= b + c \\ d &= e \end{aligned}` | Display | 152.3 µs | 2,567 | W=4.733, H=1.462, D=0.946 | `(75.73, 38.53)` | 389 | **PASS** |
| `stress_cjk_text` | `\text{速度 } v = \frac{s}{t}` | Display | 216.3 µs | — | — | — | — | **FAIL** (`missing-glyph: U+901F`) |
| `stress_tag` | `x^2 + y^2 = 1 \tag{1}` | Display | 21.4 µs | — | — | — | — | **FAIL** (`unknown-command: \tag`) |
| `malformed_braces` | `\frac{1{2}` | Display | 6.9 µs | — | — | — | — | **预期报错** (`unbalanced-braces`) |

**关键工程发现**：
1. MyGo 的 `ui.ParseSVG` 原生正确解析 `gomathgo` 输出的 `em` 单位宽高（与 `Width*16` / `(Height+Depth)*16` 像素改写完全一致），全部 `unsup=[]`，无须手动正则改写尺寸属性。
2. **暗色主题 `currentColor` 与 `Painter.Icon` `<text>` 死锁修正说明**：`gomathgo` 产物使用 `fill="currentColor"`，若不着前景色直接进自定义 `p.Image`，在暗色主题下会退化为黑色而隐身。Spike 1 初期曾用 `p.Icon`/`ui.Icon` 上色——**但后续第 7.3 节源码与实测证实 `Painter.Icon` 对任何含 `<text>` 的 SVG（包括 Tier 1 槽位中文 SVG 与 Mermaid）会因重入 `text.System.mu` 永久死锁**；因此统一规范为：**仅纯路径 SVG 可用 `Icon`，全链路通用安全接法一律是经过 `WithExplicitColor(svg, fgHex)` 显式着前景色后走 `ui.Image` / `p.Image`**。

### 1.2 Mermaid 图表实测矩阵（`go-mermaid` Dark 主题 + `ui.ParseSVG`：8/8 合法图表全部通过）

| 用例 | 耗时 | SVG 字节 | 含 `foreignObject` / `filter` | `ui.ParseSVG` 尺寸 | `unsup` | 非透明像素 | 结论 |
| :--- | ---: | ---: | :--- | :--- | :--- | ---: | :--- |
| `flowchart_ascii` | 127.9 µs | 1,856 | `false` / `false` | `(368.7, 166.0)` | `[]` | 61,254 | **PASS** |
| `flowchart_cjk` | 81.0 µs | 1,787 | `false` / `false` | `(392.0, 166.0)` | `[]` | 65,072 | **PASS** |
| `sequence_cjk` | 28.2 µs | 1,557 | `false` / `false` | `(306.0, 166.0)` | `[]` | 50,796 | **PASS** |
| `class_diagram` | 32.8 µs | 940 | `false` / `false` | `(166.8, 210.0)` | `[]` | 35,070 | **PASS** |
| `state_diagram_v2` | 42.4 µs | 1,295 | `false` / `false` | `(131.5, 395.0)` | `[]` | 52,140 | **PASS** |
| `er_diagram` | 47.8 µs | 2,154 | `false` / `false` | `(132.9, 294.0)` | `[]` | 39,102 | **PASS** |
| `gantt` | 19.5 µs | 641 | `false` / `false` | `(762.0, 111.6)` | `[]` | 85,344 | **PASS** |
| `pie` | 24.8 µs | 1,192 | `false` / `false` | `(484.0, 303.6)` | `[]` | 147,136 | **PASS** |
| `malformed` | 4.0 µs | — | — | — | — | — | **预期报错** (`unrecognized diagram type`) |

### 1.3 编译+SVG 解析基准与单模块体积探针（`CGO_ENABLED=0 -trimpath -ldflags="-s -w"`）

- **端到端渲染基准（编译 + `ui.ParseSVG`）**：
  - `BenchmarkMathInlineCompileAndParse`：**`269.9 µs/op`**（`149,874 B/op`，`1,378 allocs`）
  - `BenchmarkMathDisplayCompileAndParse`：**`450.4 µs/op`**（`233,337 B/op`，`2,191 allocs`）
  - `BenchmarkMermaidFlowchartCJKAndParse`：**`185.6 µs/op`**（`96,606 B/op`，`1,259 allocs`）
- **最小可执行体积探针（Linux amd64 stripped）**：

| 探针组合 | 二进制大小 | 相对基线增量 | 编译耗时 |
| :--- | ---: | ---: | ---: |
| `base`（MyGo 最小原生窗口） | 11.22 MiB (`11,759,879 B`) | — | 9,305 ms（冷） |
| `+ math`（`gomathgo/mathsvg` + `stixtwo`） | 12.48 MiB (`13,091,079 B`) | **+1.26 MiB** | 824 ms |
| `+ mermaid`（`zkrebbekx/go-mermaid`） | 12.09 MiB (`12,673,287 B`) | **+0.87 MiB** | 829 ms |
| `+ wazero`（纯 Go Wasm 运行时，不含 `.wasm` 资产） | 11.66 MiB (`12,230,919 B`) | **+0.44 MiB** | 2,798 ms |
| `+ treesitter`（`gotreesitter/grammars/markdown` 默认） | 20.64 MiB (`21,643,527 B`) | **+9.42 MiB** | 12,158 ms |
| `+ treesitter`（`-tags grammar_subset,grammar_subset_markdown`） | 17.52 MiB (`18,374,919 B`) | **+6.30 MiB** | — |

> 说明与选型裁决：虽然 `markdown.bin`（38 KB）与 `markdown_inline.bin`（44 KB）很小，但 `gotreesitter` 将公共运行时与多语言支持表放在同一包结构下，带来 **+9.42 MiB** 默认体积增量（即使启用 `-tags grammar_subset,grammar_subset_markdown` 仍占 **+6.30 MiB**），叠加第 2.2 节实测冷开性能慢于 MyGo 内置解析器 **12–14 倍**，因此**决定弃用 `gotreesitter`**，全量采用 MyGo 内置 `ui/markdown/parser` 与 `ui/syntax`。

---

## 2. Spike 2：单缓冲区 Live Preview、行尾无损保真与解析器基准

### 2.1 不变量 `I2`（`LF`/`CRLF`/混合行尾 + `EditRemote`）与无头 `ui.NewTester` 验证
- **`TestBufferLineEndingsAndEditRemote`（4/4 PASS，0.00s）**：
  - `lf_roundtrip`、`crlf_roundtrip`、`mixed_endings_preserved`：中间行编辑后 `WriteTo` 输出对未触碰行做到 **0 字节意外改动**，混合 `\r\n` 与 `\n` 逐行精确保留。
  - `edit_remote_preserves_undo`：用户本地 `Edit` 后注入外部磁盘 `EditRemote`，再调用 `buf.Undo()` 仅回滚本地编辑，外部插入内容完整保留且不污染撤销栈（`CanUndo() == false`）。
- **`TestParserDrivenLivePreviewTester`（PASS，0.07s）**：
  - 基于 `ui/markdown/parser` 字节跨度（非正则）投影 `SetLineStyles`、`SetReplacements` 与 `SetBlocks`：
  - 光标移入标题/加粗行（含键盘 `KeyUp`/`KeyDown` 实机导航）自动展开原始 `# `/`**/ *`/` `` ` ``，移出自动折叠；
  - 静态替换区间（`ab**cd**ef`）按 `KeyRight` 原子跨越（`1 -> 4 -> 5`），不产生字节漂移；
  - 任务复选框可交互点击写回 `[x]`；`tt.Untracked()` 零响应式泄漏。
  - **实测框架细节**：在 `mygo v1.0.0-beta.10` 中，程序化调用 `st.Select(...)` 仅修改内部选区，不会触发 `ed.update()`/`notifyChanges()`，必须紧跟 `st.Refresh()` 才会唤醒监听 `st.Selections()` 的 `ui.Effect`（真实键盘/鼠标输入会自动唤醒）。

### 2.2 大文档解析与词法高亮性能对比（50 KB / 200 KB 中英混排含表格与代码块）

| 基准项 | 50 KB 耗时 | 50 KB 吞吐 / 分配 | 200 KB 耗时 | 200 KB 吞吐 / 分配 |
| :--- | ---: | :--- | ---: | :--- |
| `MyGoParserCold`（全量+行内） | **0.970 ms** | 52.88 MB/s · 1.34 MB · 1,041 allocs | **3.515 ms** | 58.35 MB/s · 5.21 MB · 4,080 allocs |
| `MyGoParserMidEdit`（中段增量 `Edit`） | **0.123 ms** | 372.8 KB · **5 allocs** | **0.515 ms** | 1.46 MB · **5 allocs** |
| `MyGoSyntaxTokenizer`（逐行词法） | **0.461 ms** | 111.27 MB/s · 1.35 KB · 169 allocs | **1.829 ms** | 112.12 MB/s · 5.40 KB · 675 allocs |
| `Gotreesitter` (`markdown` 冷解析) | 12.327 ms | 4.16 MB/s · 1.54 MB · 50 allocs | 50.373 ms | 4.07 MB/s · 5.33 MB · 107 allocs |
| `Gotreesitter` (`markdown` 中段增量) | 0.133 ms | 21.2 KB · 25 allocs | 0.543 ms | 54.3 KB · 25 allocs |

> **解析器选型结论**：MyGo 内置 `ui/markdown/parser` 在中段增量编辑时与 `gotreesitter` 速度相当（`0.123 ms` vs `0.133 ms`），而冷开大文档比 `gotreesitter` 快 **12–14 倍**（避免 200KB 打开卡顿 50ms），且零额外体积；对于 Markdown 围栏内多语言高亮，MyGo 自带 `ui/syntax`（35+ 语言，200KB 仅 `1.83 ms`）已足够，无需为 Markdown 主体引入 `gotreesitter`（+6.30～9.42 MiB）。

---

## 3. Spike 3：Omarchy + Hyprland 实机 Wayland / Vulkan / 自动化 / 视觉验收

### 3.1 窗口属性、Vulkan DMA-BUF、帧耗时与内存实测
- **隔离运行环境**：`HYPRUSE_BACKGROUND=1 HYPRUSE_CONFINE=launched` 在后台工作区 `99` 启动，未抢占用户鼠标与当前工作区焦点，退出自动清理窗口与 Socket。
- **Hyprland 客户端检查 (`hyprctl clients -j`)**：
  - `xwayland`: **`false`**（100% 满足不变量 `I1`）
  - `class` / `initialClass`: `"spanmd-spike"`（MyGo `internal/linux/app.go` 默认取 `filepath.Base(exe)` 设为 GLib `prgname`；正式二进制命名为 `spanmd` 或启动前设 `g_set_prgname` 即为 `"spanmd"`）
  - `size`: `[1896, 1026]`
- **常驻内存 (`/proc/<pid>/status`)**：`spike3_results.txt` 完整自动化脚本实测 `VmRSS` / `VmHWM` = **`227,920 kB`（约 `222.58 MiB`）**，`Threads: 30`（早先独立手工探针记录为 `227,840 kB / 29 threads`；均含 GTK 4 + Mesa Vulkan 驱动池 + 1896×1026 双栏双模型文本/图标/SVG 渲染资源，属完整 Vulkan + GTK4 + STIX 字体负载水平）。
- **GPU 呈现路径与帧耗时 (`MYGO_FRAME_STATS=all`，见 `spike3_results.txt:62-70`)**：
  - 日志明确输出：`drawn on the GPU: ... DMA-BUFs AR24 modifier 0x300000000606014` —— 确认走 **Vulkan + DMA-BUF 零拷贝呈现**，未回退 CPU raster。
  - 首帧冷启动（布局 + 160 次 text layout + 2 次 GC）：`145.3 ms`（`layout 114.2 ms, paint 24.1 ms, present 6.9 ms`）。
  - 后续无 GC 交互/重绘帧：**`1.1 ms – 4.8 ms`**（早期连续打字试跑峰值 `6.0 ms`；其中第 5 帧伴随 1 次 GC 耗时 `11.3 ms`，含 `paint 7.5 ms, other 3.3 ms`），无操作时彻底休眠。

### 3.2 `plugins/automation` 自省、快捷键、中文提交与真实截图视觉审计
- **`MYGO_AUTOMATION` 语义树**：首次查询即返回 **54 个无障碍节点**，涵盖自定义 `Key`（`editor.mode_badge`、`mode.toggle`、`clipboard.paste`、`editor.canvas`、`markdown.preview`、`statusbar.root`、`clipboard.status`）以及 `markdown.View` 自动导出的 `heading`、`table`/`row`/`cell`、`listItem`、`group`（代码块）边界与标签。
- **模式切换与中文输入闭环**：
  - `hypruse keyboard key "ctrl+shift+e"` 成功将界面从 `Split` 切至 `Read`（`Mode: Read`）；
  - `automation` `act(press)` 点击 `mode.toggle` 成功切至 `LivePreview`（`Mode: LivePreview`）；
  - `automation` `input(text: "测试中文输入")` 成功提交并反映在状态栏 `Ln 30, Col 19 | LF | LivePreview | Lines 31` 与编辑器渲染画面中。
- **实机截图视觉审查结论（`capture` 与 `hypruse screenshot` 双端校验）**：
  1. **正面表现（`markdown.View` 与 `LivePreview` 主体）**：
     - 暗色主题下中英文混排（`Noto Sans CJK SC` + `JetBrains Mono`）字重对比清晰，行内代码块底色圆角准确；
     - **行内公式 `$E = mc^2$` 与 `$\alpha_i + \beta^2$`** 在纯路径 SVG 下通过 `p.Icon` 绘制实现了极佳基线对齐与高分锐度（注：第 7.3 节后续证明含 `<text>` SVG 若走 `Icon` 会自锁死锁，故全链路正式规范统一改走 `ui.Image`/`p.Image` + `WithExplicitColor`）；
     - **块级公式 `$$\sum_{i=1}^n i = \frac{n(n+1)}{2}$$`** 在居中深色卡片内矢量锐利；
     - **CJK Mermaid 流程图**（`中文输入 -> 增量解析 -> Vulkan 绘制 / 错误降级`）箭头、菱形决策框与全部中文节点文字完整居中显示，无截断和溢出；
     - 代码块语法高亮与右上角 `Copy` 按钮开箱可用。
  2. **实测暴露的 3 个实机坑（必须结合第 2.1 节 `st.Select` + `st.Refresh()` 坑位一并规避）**：
     - **坑 1（`editor.Block` 弹性布局测量）**：当 `defaultTableBlock` 内的 `ui.Text` 使用 `s.Width(0)` + `s.Grow(1)` 放进 `editor.Block`（其内部按 `MeasureWithin(p.rect.W, 1e30)` 测高）时，即使外层加了 `s.Width(s.Fill)`，表格块仍被测出 `bh = 760 px` 的异常高度（而在 `markdown.View` 原生表格中仅 `102.8 px`），导致编辑窗格出现约 600 px 的底部空白。原因：`Block` 内单元格不应使用 `s.Width(0)` 强迫最小宽度归零，而应采用固定列宽或自定义等分表布局。
     - **坑 2（`ui.Dynamic` 切换视图导致焦点丢失）**：`Ctrl+Shift+E` 从 `Split` 切到 `Read` 时，`ui.Dynamic` 销毁了持有焦点的 `editor.View`，若 `Read` 视图没有可聚焦包装元素，窗口级 `Column.OnKey` 会收不到下一次 `Ctrl+Shift+E`（应将全局快捷键挂载到系统菜单或确保各模式根容器默认夺回焦点）。
     - **坑 3（Hyprland 隐藏工作区 `idle` 挂起与 `hypruse screenshot` 滞后）**：在不可见的工作区 `99` 上，MyGo 在首轮 5 帧之后会因合成器未再返还展示回调导致 `idle` 超时（`h.deferred` 未清零，`present 0.0`），此时 `plugins/automation` 的 `tree` / `capture`（内部同步触发 `Settle()`）能读到最新状态，但 `hypruse screenshot` 会截到合成器缓存的上一可见帧。这说明 L3 自动化验收脚本应优先用 `plugins/automation` 做状态与界面截图断言，或按 `hypruse` 规范在必要时短暂唤醒帧回调。
- **剪贴板安全性检查**：检测到系统剪贴板当前持有 `text/plain;charset=utf-8` + `pid/3569` 进程属主标记，为避免破坏用户剪贴板数据，未强行 `wl-copy` 覆盖测试 PNG（`mygo.Clipboard.Formats()` 与 `transfer.PNG` 接口编译验证无误）。

---

## 4. Spike 4：单机交叉编译（`CGO_ENABLED=0`）与 `WatchFiles` 验证

### 4.1 从 Omarchy 单机交叉构建三端产物（`-trimpath -ldflags="-s -w"`）

| 目标平台 | 编译命令环境变量 | 产物大小 | 编译耗时 | 链接检查 |
| :--- | :--- | ---: | ---: | :--- |
| `linux/amd64` | `CGO_ENABLED=0 GOOS=linux GOARCH=amd64` | **16.34 MiB** (`17,137,927 B`) | 2,758 ms | `ldd` 仅依赖 `libc.so.6` / `libpthread` / `libdl` / `linux-vdso` |
| `windows/amd64` | `CGO_ENABLED=0 GOOS=windows GOARCH=amd64` | **17.12 MiB** (`17,952,768 B`) | 19,562 ms | 零 MinGW / 零 MSVC 工具链直接编出 `.exe` |
| `darwin/arm64` | `CGO_ENABLED=0 GOOS=darwin GOARCH=arm64` | **15.33 MiB** (`16,070,130 B`) | 19,977 ms | 零 Xcode / osxcross 直接编出 Mach-O |

> **分发运行时提示**：`ldd` 之所以不显示 GTK4/Vulkan，是因为 MyGo 在运行期通过 `purego` 动态 `dlopen` 系统的 `libgtk-4.so.1`（要求 **GTK 4.14+**）与 `libvulkan.so.1`（无可用 Vulkan 时自动退回多核 CPU 栅格渲染）。面向老旧 Linux 发行版分发时需明确标注 GTK 4.14+ 系统前置条件。

### 4.2 `mygo.WatchFiles` 文件监听实测 (`spike4_fs`, `0.07s` PASS)
- 原地覆写（in-place write）稳定触发 `op=write path="note.md"`；
- Vim/Git 风格原子保存（临时文件写入 + `os.Rename` 覆盖）稳定触发 `op=write path="note.md"`，不会因 inode 替换丢监听；
- `Ignore` 回调成功剪枝 `.git` 与 `node_modules`，其内部文件修改零事件泄露；
- **WSL2 缺口确认**：经查 MyGo `internal/windows/watch.go`，其 Windows 监听仍基于 `ReadDirectoryChangesW`；跨 WSL2 `\\wsl.localhost\<Distro>\` 9P 桥接修改文件时依然会丢失事件，必须在 Go 侧保留 `WorkspaceFs` 抽象层并在检测到 UNC/WSL 路径时切至 `500–1000 ms` `Stat` 轮询兜底。

---

## 5. 依赖成熟度与系统性风险矩阵

| 风险项 | 严重度 | 实证依据 | 缓解策略 |
| :--- | :---: | :--- | :--- |
| **公式含中文 `\text{...}` 与 `\tag` 失败** | **中（已缓解）** | `STIXTwoMath-Regular.otf` 缺 U+901F 字形；`formula` 不支持 `\tag` | **v1 正式采用 4 级原生降级体系（第 8 节）**：槽位 `<text>` 注入 + `\tag` 原生右对齐 + `\ce` 源码胶囊（仅 `+0.09 MiB`）；保留 `RenderEngine` 接口以便日后按阈值切回 `sobek` Plan B（第 7 节） |
| **MyGo `Painter.Icon` 对 `<text>` SVG 自锁死锁** | **高** | `ui/image.go:826` 调用 `sys.Mask` 持有 `sys.mu`，回调绘制 `<text>` 时重入 `sys.Shape` 死锁 | 严格限定纯路径 `gomathgo` 可用 `Icon`，含 `<text>` 的 MathJax / Mermaid SVG 一律走 `ui.Image` / `p.Image` + `WithExplicitColor`（已实测无死锁） |
| **`gomathgo` / `go-mermaid` 低 star 早期态** | **高** | `gomathgo` 0 star；`go-mermaid` 13 stars / pre-1.0 | 严禁 UI 直接耦合第三方库类型；所有调用收敛到 `internal/render`，输出纯字节/缓存结构体并配黄金 SVG 回归测试 |
| **`mygo v1.0.0-beta.10` Beta 行为细节** | **中** | `st.Select` 需配 `st.Refresh()`；`editor.Block` 内 `Width(0)` 测量异常；`ui.Dynamic` 切视图丢焦点 | 在项目早期封装 `EditorController` 统一处理选区刷新、全局 Menu 快捷键与自定义定宽表组件；锁死 Go 版本并及时跟进 1.0 正式版 |
| **Go GC 停顿影响高帧率滚动** | **中** | 首帧触发 2 次 GC 耗时 ~145ms；若缓存大量带指针 AST/SVG 对象将加重扫描 | LRU 缓存仅存无指针的字节或句柄（`*ui.SVG` 数量设上限，原始 SVG/PNG `[]byte` 配合固定容量 LRU） |
| **Windows WSL2 9P 与根路径问题** | **中** | MyGo Windows 后端直接用 `ReadDirectoryChangesW`，未处理 `\\wsl.localhost\` | 完整复刻 Rust 版 `spanmd-fs` 契约至 Go `internal/fs`（UNC 清洗、WSL 发行版探测、9P 轮询与 `/` 根相对资源映射） |

---

## 6. 建议的纯 Go 目标架构与分阶段迁移路线

### 6.1 推荐目录与包边界（对齐 `SPEC.md` `I1`–`I5`）

```text
spanmd-go/
├── go.mod                        # CGO_ENABLED=0 强制约束
├── cmd/
│   └── spanmd/                   # 主 GUI 入口（二进制命名为 spanmd 以保 app_id=spanmd）
└── internal/
    ├── fs/                       # WorkspaceFs 接口：LocalFs (mygo.WatchFiles) + WinUncWslFs (9P 轮询 + UNC/WSL 解析)
    ├── doc/                      # 基于 editor.Buffer 的文档包装 + ui/markdown/parser 增量投影 + 大纲/搜索索引
    ├── render/                   # RenderEngine 接口 + 内容哈希 LRU 缓存
    │   ├── precheck.go           # 零分配确定性 4 级路由预检（TierDirect..TierErrorCard）
    │   ├── math_degrade.go       # v1 默认主路径：gomathgo + 槽位 <text>/\tag/宏剥离降级
    │   ├── mermaid_gomermaid.go  # 默认纯 Go Mermaid 渲染器
    │   └── math_sobek_planb.go   # (Plan B 备选，v1 不引入构建) sobek + MathJax 3.2.2 备用实现
    └── ui/                       # MyGo 1.0 原生窗口壳、Split/Read/LivePreview 控制器、菜单快捷键、状态栏、剪贴板粘贴落盘
```

### 6.2 分阶段净室重写里程碑（以现有 Rust M1–M3 验收用例为黄金基线）
1. **Phase G1（骨架与渲染契约）**：建立 Go 模块与 CI `CGO_ENABLED=0` 交叉构建门禁；落地 `internal/fs`（平移现有 `spanmd-fs/tests/integration.rs` 全部测试用例）与 `internal/render`（落地第 7.6 / 第 8 节定义的 `RenderEngine` 契约 + 4 级降级与 8 类 Mermaid 图的回归集，不引入任何 JS VM）。
2. **Phase G2（双模编辑器与 Live Preview 引擎）**：基于 `editor.Buffer` + `ui/markdown/parser` 完成 Read / Source / Split / LivePreview 四模及双向滚动同步；修复表格 Block 宽度测量规则与 `Select+Refresh` 包装；接入 `mygo.Clipboard` `./assets/` 图片落盘。
3. **Phase G3（Hyprland E2E 与 WSL2 适配）**：用 `ui.NewTester` + `plugins/automation` + `hypruse` 重建 M1–M3 自动化验收脚本（验证 `app_id=spanmd`、`xwayland: false`、`fcitx5` 候选框位置）；实现并实机验证 Windows 11 + WSL2 `WinUncWslFs`。
4. **Phase G4（稳定性加固与 Plan B 评估阈值监控）**：基于第 8 节降级体系完成大文档 LRU 缓存与双端真机长文本压测；持续观测真实语料中的降级占比，仅当触发第 8.6 节量化阈值时再评估启用第 7 节 `sobek + MathJax` 或成熟轻量 WASI 引擎。

---

## 7. 【备选 Plan B 实测归档】`sobek + MathJax` 兜底公式端到端验证（2026-12-10 补充）

> **状态声明（2026-12-10 ADR 修订）**：本节验证了“`gomathgo` 遇中文 / `\tag` / `\ce` 时由纯 Go `sobek` 内嵌 `mathjax@3.2.2` 兜底”的**纯技术可行性**；但因实测代价（`+10.89 MiB` 二进制、`+55–57 MiB` 首次激活 RSS、`~290 ms` 冷启动）现阶段不可接受，**v1 正式裁决已由第 8 节替换为“原生分级降级方案”，本节方案仅保留为 `RenderEngine` 接口背后的 Plan B 技术储备，不打入当前编译产物**。

本节围绕“`gomathgo` 遇中文 `\text{...}` / `\tag{...}` / AMS 扩展宏报错后的离线纯 Go (`CGO_ENABLED=0`) 兜底渲染链路”完成隔离 Spike（`spike5_math_fallback`，零改动任何现有 Rust 与仓库源码），全部数据均来自本机真实构建、基准与图像渲染测试。

### 7.1 产物选型：从 `wazero + Wasm` 实测证伪到 `sobek + MathJax 3.2.2`

首先逐一核查了一手源码与 Release 产物，并对 `wazero` 承载方案做了真实运行验证：

| 候选产物 | 许可与版本 | 产物来源与体积 | JS/字体外部依赖 | 离线可嵌入性 | 实测 / 源码审计结果与裁决 |
| :--- | :--- | :--- | :--- | :---: | :--- |
| **`fastschema/qjs` + `mathjax@3.2.2`（`wazero`）** | MIT + Apache-2.0 (`qjs@v0.0.6`) | 内嵌 `qjs.wasm` 0.99 MiB (`1,038,767 B`) | 零外部字体 / 内嵌 JS | 是 | **实测卡死（淘汰）**：1) 与 `wazero v1.12.0` 跨 Store `TypeIDs` 不兼容，启动报 `signature mismatch: i32i64i32i32_i64 != i32i64i32i32_i64`（降级 `wazero v1.9.0` 后可实例化）；2) 二进制解析证实 `qjs.wasm` 数据段止于 `0x17a62`、`__stack_pointer=0x28620`，**C 栈仅 64 KiB**；实测 `\text{速度}` 与 `\tag{1}` 可出图，但 `\begin{aligned}` 报 `invalid array length` / `wasm error: out of bounds memory access` panic，`\color` 触发 `out of memory in regexp execution`；调小 `MaxStackSize`（32–256 KiB）连 bundle `Eval` 也溢出 |
| **`quickjs-ng/quickjs` WASI Reactor（`wazero`）** | MIT (`v0.18.0`) | 官方 `qjs-wasi-reactor.wasm` 1.49 MiB (`1,560,132 B`) | 零外部字体 / 内嵌 JS | 是 | **高维护成本备选（延后）**：具备 34 页初始内存与 `JS_GetPropertyStr` 等 297 个 C-ABI 导出，但仅做 ES5 公式转换需在 Go 中手写 Wasm32 `JSValue` NaN-boxing FFI，叠加 `wazero` 与 bundle 约 2.5+ MiB，工程复杂度高于纯 Go VM |
| **`erweixin/RaTeX`** | MIT + SIL OFL 1.1 (`v0.1.16`) | 无 WASI `.wasm` 发布件；`ratex-wasm` 为浏览器 `wasm-bindgen` + DisplayList JSON | `ratex-unicode-font` 调 OS 字体（`fontdb`/`system-fonts`） | 否（无现成 SVG WASI） | **不符合要求**：非现成 `wazero` 离线 SVG 产物，且 `\text{中文}` 依赖宿主 OS 字体目录，WASI 沙箱内需额外内嵌十余 MiB CJK 字体 |
| **`typst-svg` + `mitex`** | Apache-2.0 (`v0.15.1` / `v0.2.4`) | 无现成纯 Go/WASI 产物 | 需自编译 Rust WASI 并打包数学+CJK 字体 | 需自建重构建链 | **排除**：需维护 Rust WASI 工具链且必须随包分发多 MB 数学/CJK 字体，违背纯 Go 轻量构建初衷 |
| **`katex`** | MIT (`v0.19.1`) | npm 4.0 MiB unpacked | HTML+CSS + `.woff2` `@font-face` | 否 | **不适用**：输出 HTML 节点树而非矢量 SVG |
| **`mathjax` v4 `tex-svg.js`** | Apache-2.0 (`v4.1.3`) | `1.76 MiB` raw | 动态异步 `loadFont()` 加载拆分字体 | 较差 | **不如 v3**：移除了同步单文件自包含 SVG 输出路径，改为异步按需加载字体块 |
| **给 `gomathgo` 补 CJK 字形回退** | BSD-like | `mathsvg` + `stixtwo` | `ParseFont` 强要求 CFF + OpenType `MATH` 表 | 是 | **不足以覆盖需求**：即使支持 CJK `<text>` 回退，其 `formula` 解析器依 ADR-0010 仍拒绝 `\tag{1}`、`\textcolor`、`\ce` 等必需语法 |
| **本轮实测落地产物：`grafana/sobek` + `mathjax@3.2.2` 模块化 ES5** | **MIT + Apache-2.0** | `mathjax3-tex-svg-lite.js.gz`: **1.80 MiB raw (`1,890,955 B`) / 0.59 MiB gzip-9 (`618,066 B`)** | **零外部 JS 运行时；数学字形全部内嵌 SVG `<path>`，中文 `<text>` 由 MyGo 调用 OS 字体栈绘制** | **100% 离线 `//go:embed`（`CGO_ENABLED=0`）** | **实测全量通过**：从 npm `mathjax@3.2.2` 官方 `es5/` 抽取 6 个纯净模块（`startup.js` + `core.js` + `adaptors/liteDOM.js` + `input/tex-full.js` + `output/svg.js` + `output/svg/fonts/tex.js`），避开 `tex-svg-full.js` 中依赖 Node `xmldom-sre` 的 `speech-rule-engine` 与 `ui/menu`，实现零 DOM/window shim 同步出图 |

### 7.2 必过语料库逐条实测结果

在开启严格路由对比（先走 `gomathgo` 验证真实报错再进入 `mathjax-sobek-purego` 兜底，含 `normalizeMathJaxSVG` 尺寸与 `\tag` 展平规范化）下，全部测试一次性通过：

| 用例 ID | LaTeX 输入 | 模式 | 实际路由 / 触发原因 | 渲染耗时 | Raw / Norm SVG | `ui.ParseSVG` (`unsup`) | 提取几何 (`WidthEm / HeightEm / DepthEm`) | 暗色验证 |
| :--- | :--- | :---: | :--- | ---: | :---: | :---: | :--- | :--- |
| `inline_emc2` | `E = mc^2` | Inline | **`gomathgo`**（主引擎直接命中） | **137.3 µs** | 1,926 B | `[]` | `3.570 / 0.830 / 0.012` | 行内亮像素=32，基线 0.00px 对齐 |
| `display_sum` | `\sum_{n=1}^{\infty} \frac{1}{n^2} = \frac{\pi^2}{6}` | Display | **`gomathgo`** | **229.3 µs** | 4,004 B | `[]` | `5.615 / 1.549 / 1.081` | PASS |
| `inline_cjk` | `\text{速度 } v = \frac{s}{t}` | Inline | `mathsvg:missing-glyph` → **`sobek+MJ3`** | **307.0 ms**（含冷启动） | 2,756 B → **2,758 B** | `[]` | `4.840 / 0.750 / 0.353` | 暗色亮像素=38（行内图=27） |
| `display_cjk` | `\text{速度 } v = \frac{s}{t}` | Display | `mathsvg:missing-glyph` → **`sobek+MJ3`** | **11.71 ms** | 2,725 B → **2,725 B** | `[]` | `4.978 / 1.118 / 0.697` | 暗色亮像素=63（全画幅=69） |
| `display_tag1` | `x^2 + y^2 = 1 \tag{1}` | Display | `formula:unknown-command(\tag)` → **`sobek+MJ3`** | **12.66 ms** | 5,453 B → **5,021 B** | `[]` | `32.000 / 0.817 / 0.317` | 暗色亮像素=73，重复渲染零重号报错 |
| `display_aligned_cjk_int` | `\begin{aligned} \text{动能 } E_k &= \frac{1}{2} m v^2 \\ \int_0^{\infty} e^{-x^2}\,dx &= \frac{\sqrt{\pi}}{2} \end{aligned}` | Display | `mathsvg:missing-glyph` → **`sobek+MJ3`** | **38.98 ms** | 13,469 B → **13,470 B** | `[]` | `9.115 / 2.630 / 2.130` | 暗色亮像素=235（全画幅=267） |
| `display_matrix_cjk` | `\text{旋转矩阵 } R(\theta) = \begin{pmatrix} \cos\theta & -\sin\theta \\ \sin\theta & \cos\theta \end{pmatrix}` | Display | `mathsvg:missing-glyph` → **`sobek+MJ3`** | **26.14 ms** | 12,911 B → **12,910 B** | `[]` | `14.844 / 1.450 / 0.950` | 暗色亮像素=356 |
| `display_align_tags` | `\begin{align} \text{位移 } s &= vt \tag{1} \\ \text{速度 } v &= \frac{s}{t} \tag{2} \end{align}` | Display | `formula:unknown-command(\tag)` → **`sobek+MJ3`** | **23.37 ms** | 8,246 B → **7,772 B** | `[]` | `32.000 / 1.808 / 1.308` | 暗色亮像素=178 |
| `display_color_cjk` | `\textcolor{#ff6b6b}{\text{重点}}:\; x^2 + y^2 = 1` | Display | `formula:invalid-argument(\textcolor)` → **`sobek+MJ3`** | **12.40 ms** | 4,538 B → **4,539 B** | `[]` | `8.103 / 0.884 / 0.205` | `lightPx=46, redPx=19`（全画幅 53 / 21） |
| `display_mhchem` | `\ce{CO2 + H2O <=> H2CO3}` | Display | `formula:unknown-command(\ce)` → **`sobek+MJ3`** | **81.69 ms** | 10,185 B → **10,188 B** | `[]` | `10.246 / 0.883 / 0.166` | 暗色亮像素=185 |
| `broken_braces` | `\frac{1}{` | Display | 语法错误直接拒绝（不唤醒 JS VM） | < 10 µs | — | — | — | 返回结构化 `*RenderError` 并展示红色降级胶囊 |

> 说明：`fontCache: "local"`（生成 `<defs>` + `<use>` 复用字形，3,099 B）同样实测 `ui.ParseSVG unsup=[]`；默认选用 `fontCache: "none"`（内联 `<path>`，单公式略小，如 2,725 B）以免跨 SVG 潜在 ID 冲突。

### 7.3 MyGo 渲染管线适配与视觉实测发现

1. **原始 MathJax SVG 与 MyGo `internal/svg` 的两项必改兼容规范化（约 130 行纯 Go XML 处理）**：
   - **修正 `\tag{...}` 嵌套 `<svg>` 裁切问题**：MathJax 对带 `\tag{1}` 的 `mlabeledtr` 会输出根 `<svg width="100%">`（无 `viewBox`）与嵌套 `<svg data-table="true" viewBox="Cx minY 1 H">` + `<svg data-labels="true" viewBox="Lw minY 1 H">`（依赖 HTML CSS `overflow: visible`）。但 MyGo `internal/svg/compile.go` 对所有 `<svg>` 强制建 `viewport` 裁剪到 `rect(0, 0, w, h)` 且 `100%` 退回默认 `w=300`，直接裁剪正文与右标签。`flattenTaggedSVG` 将两个子 `<svg>` 的 `<g>` 内容依几何中心（`eqW = 2*Cx`）和标签宽（`lblW`）无损提升至单一有限 `viewBox="0 <minY> <totalW> <totalH>"`，实现居中公式与右对齐 `(1)` 同基线精确显示。
   - **对齐 `ex` 与 `em` 缩放倍率**：MathJax 默认以 `1ex ≈ 0.442em` 输出根 `width/height`（如 `11.261ex`），而 MyGo `internal/svg/style.go:764` 固定 `1ex = 8px`（即 `0.5em`），直接解析会使 MathJax 公式比 `gomathgo` 放大约 `13%`。按 `viewBox`（`1000 units = 1em`）直接回写根属性 `width="<W>em"` 与 `height="<H+D>em"` 后，两者缩放比达到 **1:1 一致**。
   - **规避 `<text>` 结构检查**：外层 `<g transform="scale(1,-1)">` 与中文 `<text transform="scale(1,-1)" font-size="884px" font-family="serif">` 双重翻转自然抵消，在 MyGo 中文字**正立清晰**，非镜像、非豆腐块。
2. **暗色主题渲染四模式实测与 `mygo` 框架死锁 Bug 暴露**：
   在无头暗色画布（`ui.NewTesterWith(..., ui.TesterOptions{Dark: true})`，背景 `#0D1117`，文字 `#E6EDF3`）对混合色公式 `\textcolor{#ff6b6b}{\text{重点}}:\; x^2 + y^2 = 1` 与纯路径公式做四组像素实测（中性亮像素 `R,G,B>170`；珊瑚红像素 `R>180, G<135, B<135`）：

| 渲染模式 | 实测中性亮像素 | 实测红像素 | 是否可用 / 结论 |
| :--- | ---: | ---: | :--- |
| `ui.Image(curDoc)` + `style.TextColor(#E6EDF3)` | **64** | **54** | **推荐（块级声明式）**：框架通过 `imageCurrent` 自动解析 `currentColor`，且完整保留 `\textcolor` 多色 |
| 自定义 `Draw` 调 `p.Image(curDoc, r, Contain)` | **0** | 46 | **不可用**：`currentColor` 退化为纯黑，暗色背景下公式主体完全隐身 |
| 自定义 `Draw` 调 `p.Icon(gmDoc, r, darkFg)`（仅纯路径 `gomathgo`） | **90** | 0（单色化） | **仅限无 `<text>` 纯路径 SVG**：遇到含 `<text>` 的 MathJax CJK SVG **会永久死锁**！原因：`ui/image.go:826` `Painter.Icon` 在持有 `text.System.mu` 的 `sys.Mask` 回调内执行 `doc.Draw` → `svgFonts.Measure` → `text.System.Shape` 试图重入 `sys.mu` |
| 自定义 `Draw` 调 `p.Image(WithExplicitColor(svg, "#E6EDF3"))` | **64** | **54** | **强烈推荐（`InlineObject.Draw` 与通用块级）**：零死锁、不惧暗色 `currentColor` 退黑、完整保留 `\textcolor` 多色（主题切换按 `(texHash, display, fgHex)` 键值失效即可） |

3. **基线与尺寸对齐验证（实测截图审查）**：
   - 从 `viewBox="0 minY vbW vbH"` 直接计算 `WidthEm = vbW / 1000`、`HeightEm = (-minY) / 1000`、`DepthEm = (vbH + minY) / 1000`，映射到 `markdown.InlineObject{Width: W*size, Height: H*size, Depth: D*size}`。
   - 同行中英文混排 `行内混排测试：运动学中 $\text{速度 } v = \frac{s}{t}$，同时满足质能关系 $E = mc^2$` 实测两式 Rect 分别为 `{X:181, Y:67.8, W:67.76, H:15.44}` 与 `{X:377.76, Y:66.68, W:49.98, H:11.78}`，换算基线 `baseY` 均为 **`78.30 px`（差值 `0.00 px`）**。
   - **视觉核查验证截图**：经 `ui.NewTesterWith` 生成全幅暗色图与局部缩放图（已肉眼逐一核对确认中文“速度 / 动能 / 重点”正立锐利、`\tag{1}` 居中+右标签对齐、`aligned` 与积分根号干净、`\textcolor{#ff6b6b}` 仅“重点”高亮、错误胶囊降级可读）：
     - `spike5-dark-math-render.png` / `spike5-dark-math-zoom.png`（存于隔离实验目录）

### 7.4 性能基准、二进制体积增量与内存实测

- **独立冷进程启动分解（`cmd/mathfb-bench` 两次独立执行均值/实测）**：
  - `Gunzip`（解压 0.59 MiB → 1.80 MiB）：**`12.2 – 16.5 ms`**
  - `sobek.Compile`（解析/编译 JS 字节码）：**`222.1 – 232.1 ms`**
  - `sobek.New` + `MathJax` 配置：`65 – 66 µs`
  - `RunProgram`（运行模块初始化）：**`39.3 – 41.1 ms`**
  - `defaultReady` + 绑定 `__renderSpanMDTex`：`8.5 ms`
  - **首次端到端总冷启动耗时**：**`288.2 – 292.1 ms`**（加上首次 CJK 公式出图 `7.1 – 8.2 ms`，共 **< 300 ms**；由于采用 `sync.Once` 懒初始化，打开纯英文公式文档时冷启动代价为 **0 ms**）。
- **单公式渲染吞吐与延迟（`go test -bench=. -benchmem -benchtime=2s`，i5-9300H）**：

| Benchmark 基准项 | 单次耗时 (`ns/op`) | 每次分配内存 | 分配次数 |
| :--- | ---: | ---: | ---: |
| `BenchmarkGoMathGo_Simple` (`E = mc^2`) | **74.88 µs** | 57,840 B | 569 allocs |
| `BenchmarkGoMathGo_FailFastCJK`（主引擎快速拒绝中文） | **7.24 µs** | 5,424 B | 56 allocs |
| `BenchmarkMathJax_InlineSimple` (`E = mc^2`) | **6.16 ms** | 2,681,972 B | 33,818 allocs |
| `BenchmarkMathJax_CJK` (`\text{速度 } v = \frac{s}{t}`) | **7.77 ms** | 3,418,805 B | 43,279 allocs |
| `BenchmarkMathJax_Tag1` (`x^2 + y^2 = 1 \tag{1}`) | **14.05 ms** | 6,029,828 B | 75,864 allocs |
| `BenchmarkMathJax_ComplexAlignedCJK`（`aligned`+积分+中文） | **37.52 ms** | 16,510,380 B | 204,148 allocs |
| `BenchmarkMathJax_MatrixCJK`（矩阵+中文标注） | **38.28 ms** | 13,118,282 B | 161,105 allocs |
| `BenchmarkMyGoParseSVG_MathJaxCJK`（`ui.ParseSVG` 解析） | **118.46 µs** | 63,480 B | 710 allocs |
| `BenchmarkHybrid_CacheHit`（SHA-256 缓存命中） | **291.7 ns** | 144 B | 1 alloc |

- **二进制体积增量（对比 `cmd/spanmd-spike` `linux/amd64` 16.34 MiB 基线）**：
  - `probe_base`（仅 MyGo 最小窗口）：`11.22 MiB` (`11,759,879 B`)
  - `probe_sobek`（`+ sobek`，不含 MathJax）：`21.75 MiB` (`22,806,791 B`，`sobek` 及 `regexp2` / Unicode 码表占用 `+10.54 MiB`)
  - 完整 Demo `cmd/spanmd-spike-mathfb`（`linux/amd64` `-trimpath -ldflags="-s -w"`）：**`27.23 MiB` (`28,557,575 B`)** —— 相比上一轮 `16.34 MiB` (`17,137,927 B`) 总增量 **`+10.89 MiB` (`+11,419,648 B`, +66.6%)**，其中内嵌 `mathjax3-tex-svg-lite.js.gz` 仅占 **`0.59 MiB`**，主要增量为纯 Go `sobek` 引擎与 Unicode/正则表（`~10.30 MiB`）。
- **内存占用量级（`/proc/self/status` `VmRSS` + `runtime.MemStats`）**：
  - **未触发兜底（仅 `gomathgo`）**：独立进程 `VmRSS = 13.17–13.19 MiB`（`go test` 进程内 `21.06 MiB`），MathJax 占用 **0 B**。
  - **首次触发 `sobek + MathJax` 初始化并 GC 后**：独立进程 `VmRSS = 68.51–70.48 MiB`（相对初始化前增量 **`+55.34 ~ +57.29 MiB`**；`go test` 进程内实测 **`+57.36 MiB`**，`HeapAlloc = 24.99–25.10 MiB`、`HeapInuse = 39.76–40.18 MiB`）。
  - **连续渲染 100 个不同复杂未缓存公式并 GC 后**：`VmRSS = 100.89 MiB`（相对初始化后仅增加 `+22.47 MiB`，`HeapAlloc = 35.21 MiB`），未见无界内存泄漏。

### 7.5 三端 `CGO_ENABLED=0` 交叉编译实测（含完整兜底链）

在同一台 Omarchy Linux 主机上无外部交叉工具链、单次执行 `-trimpath -ldflags="-s -w"`：

| 目标平台 | 编译命令环境变量 | 产物大小 | 较上一轮基线增量 | 编译耗时 | 状态 |
| :--- | :--- | ---: | ---: | ---: | :---: |
| `linux/amd64` | `CGO_ENABLED=0 GOOS=linux GOARCH=amd64` | **27.23 MiB** (`28,557,575 B`) | +10.89 MiB (原 16.34 MiB) | 0.97 s | **PASS** |
| `windows/amd64` | `CGO_ENABLED=0 GOOS=windows GOARCH=amd64` | **28.29 MiB** (`29,668,352 B`) | +11.17 MiB (原 17.12 MiB) | 6.42 s | **PASS** |
| `darwin/arm64` | `CGO_ENABLED=0 GOOS=darwin GOARCH=arm64` | **25.97 MiB** (`27,236,450 B`) | +10.65 MiB (原 15.33 MiB) | 6.92 s | **PASS** |

### 7.6 兜底触发策略与 `RenderEngine` 接口草案（仅供设计参考，零代码落库）

1. **三段式路由策略**：
   - **Fast Precheck（可选直达兜底）**：若含非 ASCII 码位（如 CJK `r > 127`）或已知 `gomathgo/formula` 确实不支持的命令（`\tag`, `\label`, `\eqref`, `#hex`/`[rgb]`/未知色名 `\textcolor`, `\ce{`, `\pu{` —— 注：Spike 6 核查一手源码确认 `\boxed`、`\cancel`、`\bm` 及命名色 `\textcolor{red}` 已受 `gomathgo` 原生支持），在 Plan B 模式下可跳过 `gomathgo` 直接入兜底队列。
   - **Primary Path（`gomathgo` 快速通路，~75 µs）**：纯 ASCII / 标准科学公式优先由 `gomathgo` 编译；成功则零等待、零唤醒 JS VM。
   - **错误分类决断（严防语法错误误触发冷启动）**：
     - 遇到结构性输入错误（`formula.ErrUnbalancedBraces`、`ErrUnbalancedDelimiters`、`ErrUnbalancedEnvironment`、`ErrInputTooLong`、`ErrNestingTooDeep`）→ **直接返回错误**，不唤醒 57 MiB JS 引擎，避免用户在打字未闭合 `$...$` 瞬间误触冷启动；
     - 遇到能力边界错误（`mathsvg.ErrMissingGlyph`、`ErrUnsupportedElement`、`ErrUnsupportedAttribute` 或 `formula.ErrUnknownCommand`、`ErrUnknownEnvironment`、`ErrUnsupportedCharacter`、`ErrInvalidArgument`）→ 懒加载并路由至 `MathJax (sobek)` 渲染。
   - **双引擎均失败时的 UI 降级**：返回结构化 `*RenderError`（携带 `Engine`、`Stage`、`Code`、`Detail`、`LaTeX`），块级公式渲染带边框暗红提示卡片并保留原 LaTeX 文本以便用户排查（实测见 `spike5-dark-math-render.png` 第四节 `\frac{1}{` 卡片）；行内公式返回 `ok=false` 由 `ui/markdown` 自动退化回原文 TeX 显示，不崩溃、不丢内容。
   - **并发与缓存纪律**：`sobek.Runtime` 非并发安全，需外加 `sync.Mutex` 或 `WorkerPool(N=1..2)` 异步在后台 goroutine 预编译（主线程先给占位尺寸/加载状态，避免复杂公式 38 ms 阻塞单帧 8.3 ms 预算）；结果按 `(sha256(tex), display, fgHex)` 存入固定容量 LRU，避免重复编译。

2. **`RenderEngine` 接口草案（Go 接口契约，不建仓库骨架）**：

```go
package render

import (
	"context"
	"time"
)

type EngineKind string

const (
	EngineGoMathGo EngineKind = "gomathgo"
	EngineMathJax  EngineKind = "mathjax-sobek-purego"
)

type ErrorStage string

const (
	StagePrimary  ErrorStage = "primary"
	StageFallback ErrorStage = "fallback"
)

type MathRequest struct {
	LaTeX         string
	Display       bool
	FontSizePx    float32
	ForegroundHex string // e.g. "#E6EDF3"; empty preserves currentColor
	ContainerEm   float64
}

type MathMetrics struct {
	WidthEm  float64
	HeightEm float64 // Ascent above baseline
	DepthEm  float64 // Descent below baseline
}

type MathArtifact struct {
	Engine         EngineKind
	Tier           string   // "TierDirect" | "TierDegradeRender" | "TierSourcePill" | "TierErrorCard"（对齐第 8 节 v1 降级）
	Method         string   // e.g. "gomathgo-direct", "gomathgo+cjk-slot-text", "degrade-source-pill", "mathjax-sobek-purego"
	FallbackReason string
	SVG            []byte   // Normalized finite viewBox, width/height in em, safe for ui.ParseSVG
	HasTextElement bool     // True if SVG contains <text>; UI MUST route via ui.Image / p.Image(WithExplicitColor), never Icon
	RowTags        []string // Right-aligned native text tags extracted from \tag{...}
	DegradeNotes   []string // Informative notes when unsupported color/wrapper macros were stripped
	Metrics        MathMetrics
	Duration       time.Duration
	CacheHit       bool
}

type RenderError struct {
	Engine EngineKind
	Stage  ErrorStage
	Code   string
	Detail string
	LaTeX  string
	Cause  error
}

func (e *RenderError) Error() string { return e.Detail }
func (e *RenderError) Unwrap() error { return e.Cause }

// MathEngine abstracts any synchronous or lazy-initialized offline LaTeX -> SVG renderer.
type MathEngine interface {
	Kind() EngineKind
	Render(ctx context.Context, req MathRequest) (*MathArtifact, error)
	Close() error
}

// RenderEngine unifies Math, Diagram (Mermaid) and LRU caching behind the view boundary.
type RenderEngine interface {
	RenderMath(ctx context.Context, req MathRequest) (*MathArtifact, error)
	RenderMermaid(ctx context.Context, src string, dark bool) (svg []byte, w, h float32, err error)
	Close() error
}
```

### 7.7 Plan B 孤立验证总结（技术可行，v1 暂不启用——已由第 8 节裁决取代）

- **Plan B 孤立技术评估**：在仅考虑全语法兼容性而不计体积/内存代价时，**`gomathgo` + `grafana/sobek` 内嵌 `mathjax@3.2.2` 模块化 ES5** 在隔离实测中 100% 跑通了 `\text{速度}`、`\tag{1}`、`aligned`+积分+中文、矩阵、`\textcolor` 暗色多色与 `\ce` 化学式（`unsup=[]`、`0.00 px` 基线误差），且三端 `CGO_ENABLED=0` 交叉编译一次通过，证明 **纯 Go 兜底退路存在且可随时启用**。
- **为什么 v1 最终不采用（接第 8 节 ADR）**：实测该路径带来 **`+10.89 MiB` 二进制膨胀（`27.23 MiB`）**、**首次唤醒 `+55.34~57.36 MiB RSS`** 与 **`288.2–292.1 ms` 冷启动**。因此决策定稿为：**v1 采取第 8 节的分级降级方案以守住 `16.44 MiB` 零膨胀轻量化基线**，将本节 `sobek` 实现严格隔离在 `RenderEngine` 接口之外作为日后 Plan B（切换触发阈值见第 8.6 节）。
- **本节复用的关键框架排坑资产**（均已继承至第 8 节降级方案）：
  1. **`mygo` `Painter.Icon` 对 `<text>` SVG 自锁死锁**：严格限定任何含 `<text>` 的 SVG（无论槽位注入、MathJax 还是 Mermaid）均须走 `ui.Image` / `p.Image` + `WithExplicitColor`。
  2. **`InlineObject.Draw` 暗色 `currentColor` 退黑问题**：必须经 `WithExplicitColor` 注入明确前景色后再交付 `ui.ParseSVG`。
  3. **异步 Worker + `SHA-256` LRU 缓存边界与 `RenderEngine` 隔离模式**。


---

## 8. 架构决策记录（ADR-2026-12-10）：选定公式分级降级方案，暂不引入 `sobek + MathJax`

### 8.1 决策摘要与代价对照（v1 分级降级 vs 第 7 节 `sobek` Plan B）

基于第 7 节端到端实测数据，尽管 `grafana/sobek + mathjax@3.2.2` 具备完整 TeX 宏兼容性，但 `+10.89 MiB` 二进制增量、`+55.34 ~ +57.36 MiB` 首次激活 RSS 与 `~290 ms` 冷启动在 SpanMD 现阶段定位下不可接受。**架构裁决正式定稿**：v1 采用 **「`gomathgo` 主路径 + 确定性预检 + 4 级原生降级」**（隔离实现见 `$SCRATCH/spike6_math_degrade`，零 JS VM、零 Wasm），将 `sobek + MathJax` 隔离留存为 `RenderEngine` 接口背后的 Plan B。

| 维度 | 纯 `gomathgo` 基线（Spike 4） | **v1 正式方案：分级降级（Spike 6，实测）** | 备选 Plan B：`sobek + MathJax`（Spike 5） |
| :--- | ---: | ---: | ---: |
| `linux/amd64` 体积 (`CGO_ENABLED=0`) | `16.34 MiB` (`17,137,927 B`) | **`16.44 MiB` (`17,236,231 B`)（仅 +0.09 MiB）** | `27.23 MiB` (`+10.89 MiB`) |
| 链接依赖 (`go list -deps`) | 仅 `gomathgo` + MyGo | **零 JS VM / 零 Wasm（实测确认）** | 含 `sobek` + `regexp2` + `mathjax.js.gz` |
| 冷启动耗时 | `~1.2–1.3 ms`（解析 `stixtwo`） | **`1.23–1.33 ms`（0 ms 额外冷启动）** | `288.2–292.1 ms` |
| 独立进程 `VmRSS`（渲染语料后） | 未启 VM (`mathfb-bench`) `13.17–13.19 MiB`；纯窗口基线不适用 | `degrade-bench` 启动 `8.57 MiB` → `stixtwo` `11.09–11.16 MiB` → 语料后 **`12.42–12.47 MiB`** (`HeapAlloc 0.71 MiB`) | `68.51–70.48 MiB`（`+55.34~57.29 MiB`，含测试进程实测 `+57.36 MiB`） |
| `\text{速度 } v = \frac{s}{t}` 单次渲染 | 失败 (`U+901F`) | **`71.81 µs`**（比 `sobek` 快 **108x**） | `7.77 ms` |
| `aligned` + 积分 + `\text{动能}` | 失败 (`U+52A8`) | **`564.14 µs`**（比 `sobek` 快 **66x**） | `37.52 ms` |
| `\ce{CO2 + H2O <=> H2CO3}` | 失败 | **`366.2 ns`**（可读源码胶囊，不唤醒 VM） | `81.69 ms` |

### 8.2 确定性预检与四级降级规则（实测零分配，无损英数快路径）

预检函数 `Precheck(latex string)` 采用单遍线性字节/rune 扫描，**零正则、纯 ASCII 快路径零堆分配**；同时核实 `gomathgo/formula` 一手源码后修正此前认知误区：**`gomathgo` 已原生支持 `\boxed`、`\cancel`、`\cancelto`、`\bm`、`\boldsymbol`、`\begin{aligned}`、`\begin{align}`、`\begin{pmatrix}` 及 xcolor 命名色（`\textcolor{red}{...}`）**，因此含这些命令的纯英数公式全部留在直渲染快路径：

| 级别 (`Tier`) | 确定性触发条件 (`Precheck`) | 处理策略与视觉形态 | `Precheck` 实测耗时 / 分配 |
| :--- | :--- | :--- | ---: |
| **`TierDirect`（直渲染）** | 全 ASCII 字节且无 `\tag` / 不支持色 / 扩展包 / 装饰宏 | 直走 `gomathgo/mathsvg.FromLaTeX`，零重写开销 | `E=mc^2`: **`12.70 ns/op, 0 allocs`**；`\sum`: **`67.73 ns/op, 0 allocs`**；`aligned+\boxed`: **`108.3 ns/op, 0 allocs`** |
| **`TierDegradeRender`（预处理与槽位拼接）** | ① 非 ASCII/CJK 码位（`\text{速度}` 或裸中文）；② `\tag` / `\tag*` / `\label` / `\nonumber` / `\notag` / `\eqref`；③ `#hex` / `[rgb]` / 未知色名 `\textcolor`；④ `\colorbox` / `\fcolorbox` / `\href` / `\url` / `\class` / `\substack` | ① **CJK 槽位 `<text>` 注入（主方案）** 或 平铺原生 `Painter` 拼接；② `\tag` 剥离并无状态输出 `RowTags` 由原生 `ui.Text` 右对齐绘制；③ `#ff6b6b` 等借助内置命名色哨兵传入 `FromMathML` 精确保真，其余未知颜色/装饰宏（`\colorbox`、`\textcolor{notacolor}`、`\href`）剥离外框保留内容并附简洁降级说明 | CJK: **`34.74 ns/op, 0 allocs`**；`\tag`: **`29.28 ns/op, 0 allocs`** |
| **`TierSourcePill`（源码胶囊）** | 领域 DSL（`\ce{`、`\pu{`、`\begin{tikzpicture}`、`CD`、`xymatrix` 等）或 Tier 1 执行遇到能力边界错（`ErrUnknownCommand` / `ErrUnknownEnvironment` / `ErrMissingGlyph`） | **绝不裁剪内容或盲目报红字错误**：块级展示中性深灰蓝边框源码胶囊 `[扩展语法 · 原文保留展示]`，行内退化回原 TeX 文本，零 JS VM 唤醒 | `\ce`: **`5.279 ns/op, 0 allocs`**（端到端 `366.2 ns`） |
| **`TierErrorCard`（语法错误卡片）** | 空输入或结构性语法错误（`ErrUnbalancedBraces`、`ErrUnbalancedDelimiters`、`ErrUnbalancedEnvironment`、`ErrMissingArgument`、`ErrDoubleSubscript` 等） | 块级展示暗红边框诊断卡（错误码 + 行列定位 + 原码），行内自动退回原文本；用户输入未闭合 `$...$` 时不抖动 | `\frac{1}{`: **`2.17 µs`**（快速失败） |

### 8.3 必过用例逐条实测、基线拼接对比与暗色视觉核验

#### A. 两种 CJK 拼接路径的实测对比（结论：以 MathML 槽位 `<text>` 注入为主，平铺拼接作对比基线）
- **方案 1（实测首选：MathML 颜色哨兵槽位 `<text>` 注入，`gomathgo+cjk-slot-text`）**：
  - 将 `\text{速度 }` 等含非 ASCII 文本替换为空白占位符，在 `formula.MathML` 输出中改写为 `<mstyle mathcolor="#fa00xx"><mrow style="border-top:0.05em solid;padding-top:0.1em"><mspace width="W" height="0.65em" depth="0.18em"/></mrow></mstyle>`；经 `mathsvg.FromMathML` 排版后，精确识别 SVG 中对应 `#fa00xx` 矩形的 `(x, y, height)`，反算 `scale = h / 50` 与**精确局部基线 `baselineY = y + 800 * scale`**，原位替换为 Y-down SVG `<text font-size="900*scale" font-family="sans-serif">` 并交给 MyGo `svgFonts`（OS 原生文本栈）绘制。
  - **为什么通用性完胜水平拼接**：因为占位盒参与 `gomathgo` 内部 `mtable` / `mfrac` / `msub` 完整几何排版，因此 **多行 `aligned` 的 `&=` 列对齐、`align` 多行、分式分子分母、以及下标 `v_{\text{平均}}` 的自动缩放（实测 `"平均"` `fontSize = 630.00` vs 正文 `900.00`）全部天然成立**！
  - **宿主测量 vs 离线估算宽距实测（`SLOT_WIDTH_COMPARE`）**：接入 `ui.Current().ShapeText` 后，`ShapeText` 会修剪末尾空格；补偿末尾 `+0.25em` 后，“速度 ” 实测槽宽 `2.100em (33.60 px)` 与离线东亚字宽估算 `2.148em (34.37 px)` 仅差 **`0.77 px`**，“旋转矩阵 ” 差 `1.34 px`，“路程/平均” 仅差 `0.74 px`。
- **方案 2（对照实测：平铺式原生 `ui.Painter` 直接拼接，`TryFlatNativeSplice`）**：
  - 对平铺公式 `\text{速度 } v = \frac{s}{t}` 拆出 `ui.Painter.ShapeText/Text` + `gomathgo` SVG 共享基线绘制：实测行内（`14px`）`textBaseY=859.00 vs mathBaseY=859.00`（**偏差 `0.00 px`**），块级（`16px`）`textBaseY=856.91 vs mathBaseY=856.91`（**偏差 `0.00 px`**）。
  - **客观卡点**：当结构含 `\begin{aligned}` 或 `\frac{\text{路程}}{\text{时间}} = v_{\text{平均}}` 时，平铺分段必然破坏 `&=` 对齐或分式结构（实测 `TryFlatNativeSplice` 主动拒绝：`multiline/aligned environment cannot be flat-spliced` 与 `non-ASCII inside nested group`），故全能主路径应采用方案 1。

#### B. 全语料逐条实测矩阵（`CGO_ENABLED=0 go test -v ./spike6_math_degrade`，14/14 PASS）

| 用例 ID | LaTeX 输入 | 模式 | 路由层级 / 方法 | 编译耗时 | SVG 字节 | `ui.ParseSVG` (`unsup`) | 尺寸 (`W / H / D em`) | 暗色实测（亮 px / 红 px）与要点 |
| :--- | :--- | :---: | :--- | ---: | ---: | :---: | :--- | :--- |
| `inline_emc2` | `E = mc^2` | Inline | `TierDirect` / `gomathgo` | **143.2 µs** | 1,926 B | `[]` | `3.570 / 0.830 / 0.012` | 62 px；与行内 CJK 基线差 **`0.00 px`** |
| `display_sum` | `\sum_{n=1}^{\infty} \frac{1}{n^2} = \frac{\pi^2}{6}` | Display | `TierDirect` / `gomathgo` | **310.1 µs** | 4,004 B | `[]` | `5.615 / 1.549 / 1.081` | 170 px，未触及任何降级逻辑 |
| `inline_cjk` | `\text{速度 } v = \frac{s}{t}` | Inline | `TierDegradeRender` / `cjk-slot-text` | **128.3 µs** | 1,490 B | `[]` | `4.390 / 0.947 / 0.591` | 148 px（行内画布 114 px）；基线 **`74.30 px` 零偏移** |
| `display_cjk` | `\text{速度 } v = \frac{s}{t}` | Display | `TierDegradeRender` / `cjk-slot-text` | **127.1 µs** | 1,519 B | `[]` | `4.454 / 1.119 / 0.649` | 160 px；`速度` 与 `v` 间距自然 |
| `display_tag1` | `x^2 + y^2 = 1 \tag{1}` | Display | `TierDegradeRender` / `macro-rewrite` | **164.6 µs** | 2,233 B | `[]` | `4.843 / 0.830 / 0.220` | 61 px；`(1)` 右对齐原生渲染（31 px），**连续 3 次非缓存输出逐字节一致，零重号** |
| `display_aligned_cjk_int` | `\begin{aligned} \text{动能 } E_k &= \frac{1}{2} m v^2 \\ \int_0^{\infty} e^{-x^2}\,dx &= \frac{\sqrt{\pi}}{2} \end{aligned}` | Display | `TierDegradeRender` / `cjk-slot-text` | **557.1 µs** | 7,846 B | `[]` | `9.656 / 3.086 / 2.570` | 386 px；`&=` 上下对齐严格保持 |
| `display_align_tags` | `\begin{align} \text{位移 } s &= vt \tag{1} \\ \text{速度 } v &= \frac{s}{t} \tag{2} \end{align}` | Display | `TierDegradeRender` / `cjk-slot-text` | **220.4 µs** | 2,851 B | `[]` | `5.570 / 2.105 / 1.589` | 287 px；`RowTags=[(1) (2)]` 右侧两枚标签可见（62 px） |
| `display_matrix_cjk` | `\text{旋转矩阵 } R(\theta) = \begin{pmatrix} \cos\theta & -\sin\theta \\ \sin\theta & \cos\theta \end{pmatrix}` | Display | `TierDegradeRender` / `cjk-slot-text` | **510.2 µs** | 7,408 B | `[]` | `14.599 / 1.462 / 0.946` | 536 px；大括号矩阵对齐完整 |
| `display_nested_frac_sub_cjk` | `\frac{\text{路程}}{\text{时间}} = v_{\text{平均}}` | Display | `TierDegradeRender` / `cjk-slot-text` | **123.0 µs** | 1,072 B | `[]` | `5.168 / 1.440 / 0.906` | 252 px；分子/分母 `900`、下标 `平均` 自动缩为 `630` |
| `display_hex_color_cjk` | `\textcolor{#ff6b6b}{\text{重点}}:\; x^2 + y^2 = 1` | Display | `TierDegradeRender` / `cjk-slot-text` | **198.4 µs** | 2,591 B | `[]` | `7.817 / 0.830 / 0.220` | 63 亮 px + **111 红 px**（#ff6b6b 精确保留） |
| `display_strip_wrappers` | `\colorbox{yellow}{a + b} + \textcolor{notacolor}{c} + \bm{x}` | Display | `TierDegradeRender` / `macro-rewrite` | **158.1 µs** | 2,300 B | `[]` | `5.599 / 0.705 / 0.040` | 112 px；自动剥离背景色/未知色并保留主体 `a+b+c+\bm{x}` |
| `display_boxed_cancel` | `\boxed{E = mc^2} + \cancel{x}` | Display | **`TierDirect`** / `gomathgo` | **176.6 µs** | 2,896 B | `[]` | `5.824 / 1.090 / 0.272` | 270 px（原生态支持，无需降级） |
| `display_mhchem` | `\ce{CO2 + H2O <=> H2CO3}` | Display | `TierSourcePill` | **299 ns** | — | — | — | 中性源码胶囊卡片可读，零 JS VM |
| `broken_braces` | `\frac{1}{` | Display | `TierErrorCard` | **9.18 µs** | — | — | — | 暗红报错卡 (`unbalanced-braces`)，零 JS VM |

#### C. 暗色主题视觉与零死锁核验（`TestDarkThemeVisualBaselineAndNoDeadlock`）
- 通过 `ui.NewTesterWith(..., 940, 960, ui.TesterOptions{Dark: true})`（背景 `#0D1117`、正文 `#E6EDF3`）设置 `15s` 死锁看门狗，全程耗时 **`0.13s`**（零死锁），产出暗色截图 `$SCRATCH/spike6-dark-math-degrade.png` 与 `$SCRATCH/spike6-dark-math-degrade-zoom.png`。
- **死锁与色彩守则闭环验证**：所有含 `<text>` 槽位的 SVG 经 `WithExplicitColor(svg, "#E6EDF3")` 显式着色后交由 `ui.Image` / `p.Image` 绘制，实测全部块级/行内/标签及对照拼接均正常显色（无黑字隐身、无 `Painter.Icon` `text.System.mu` 自锁）。

### 8.4 性能基准、冷启动/RSS 与三端交叉编译实测

- **Go Benchmark 实测（`benchtime=2s`，`i5-9300H`）**：
  - `BenchmarkRender_Direct_Simple` (`E=mc^2`)：**`73.28 µs/op`** (`58,064 B / 570 allocs`) —— 与基线 `74.88 µs` 完全一致，`Precheck` 仅 `12.70 ns`（占比 `< 0.02%`）；
  - `BenchmarkRender_Direct_Sum`：**`168.50 µs/op`**；
  - `BenchmarkRender_Degrade_InlineCJK`：**`71.81 µs/op`**；`BenchmarkRender_Degrade_Tag1`：**`84.44 µs/op`**；
  - `BenchmarkRender_Degrade_AlignedCJK`：**`564.14 µs/op`**；`BenchmarkRender_Degrade_HexColorCJK`：**`132.57 µs/op`**；
  - `BenchmarkRender_SourcePill_Mhchem`：**`366.2 ns/op`**；`BenchmarkRender_ErrorCard_Syntax`：**`2.17 µs/op`**；
  - `BenchmarkMyGoParseSVG_DegradeCJK`：**`57.73 µs/op`**；`BenchmarkRender_CacheHit`：**`311.4 ns/op`**（`1 alloc`）。
- **独立冷启动与 `VmRSS` 探针（`cmd/degrade-bench` 两次独立进程运行）**：
  - 启动基线 `VmRSS`：`8.57 MiB` → 仅初始化 `stixtwo` 耗时 **`1.23–1.33 ms`**，`VmRSS = 11.09–11.16 MiB` → 跑完含 CJK/`aligned`/`\tag`/`\textcolor`/`\ce`/`\frac{1}{` 全部语料后 **`VmRSS = 12.42–12.47 MiB`（`HeapAlloc = 0.71 MiB`）** → 连续无缓存渲染 100 条不重样 CJK+积分+tag 公式并 GC 后 `HeapAlloc = 0.38 MiB`、`VmRSS = 15.46–15.90 MiB`。**相比 `sobek` 方案节省 ~55–57 MiB RSS 与 ~290 ms 冷启动。**
- **三端 `CGO_ENABLED=0` 交叉编译与依赖纯净检查（`cmd/spanmd-spike-degrade`）**：
  - `go list -deps ./cmd/spanmd-spike-degrade | grep -iE 'sobek|wazero|qjs|mathjax'` 输出为空（确认零 JS/Wasm 链接）。

| 目标平台 | 编译环境 | 降级版成品大小 | 较纯基线 (Spike 4) | 较 `sobek` (Spike 5) | 单次编译耗时 | 状态 |
| :--- | :--- | ---: | ---: | ---: | ---: | :---: |
| `linux/amd64` | `CGO_ENABLED=0 GOOS=linux GOARCH=amd64` | **16.44 MiB** (`17,236,231 B`) | **+0.09 MiB** | **-10.80 MiB** | 940 ms | **PASS** |
| `windows/amd64` | `CGO_ENABLED=0 GOOS=windows GOARCH=amd64` | **17.22 MiB** (`18,054,144 B`) | **+0.10 MiB** | **-11.07 MiB** | 1,356 ms | **PASS** |
| `darwin/arm64` | `CGO_ENABLED=0 GOOS=darwin GOARCH=arm64` | **15.41 MiB** (`16,153,922 B`) | **+0.08 MiB** | **-10.56 MiB** | 1,709 ms | **PASS** |

### 8.5 已知体验损失清单（Explicit UX Loss Inventory）

选用分级降级而不引入 `sobek + MathJax` 的明确代偿边界如下，工程评审需一并接受：
1. **领域 DSL 公式不可图形化渲染**：`\ce{CO2 + H2O <=> H2CO3}` / `\pu{...}` 化学式以及 `\begin{tikzpicture}` / `\begin{CD}` 等绘图环境会显示为可读源码胶囊，无化合价箭头/矢量化学式图形。
2. **多行 `align` 含不均等行高时的 `\tag` 垂直位置微偏**：剥离 `\tag{1}`、`\\` 后由原生 `ui.Text` 在右侧栏通过弹性均分（`SpaceAround`）摆放；若第一行极矮、第二行有较高分式，`RowTags` 标签在垂直方向上可能相对行视觉中心偏移 `2–6 px`（需更精细时可后续解析 `gomathgo` MathML `<mtable>` 行盒坐标导出每行中线）。
3. **离线估算字宽在“中英符号混杂于同一 `\text{...}`”时存在微米级误差**：虽然在 UI 渲染态有 `ui.Current().ShapeText` 给出精确像素宽度（经末尾空格补偿后与真实宽一致），但在极少数纯离线后台批量预渲染（无 UI `Context`）场景下，若 `\text{v_0 速度！}` 同时混入斜体标点/全角符号，静态 EAW 估算可能造成 ±`1–3 px` 的多余右侧留白或略紧。
4. **纯视觉装饰宏降级丢信息**：`\colorbox{yellow}{a+b}` 会失去黄色背景高亮只保留 `a+b`；`\textcolor{customname}{c}`（不在 `#hex`/`rgb`/`RGB`/xcolor 闭集中的私有宏色名）会丢失颜色只保留文本；`\sout`/`\uline`/`\href` 丢失删除线/下划线/超链接交互（并在式末给出一行小字降级提示）。
5. **非内置高阶 TeX 语法不可展开**：用户自定义的 `\newcommand` / `\def`、复杂 LaTeX 宏包命令（`\SI{10}{m/s}`、`\cancel` 之外的 `mathtools` 生僻环境）、跨公式 `\label`/`\eqref` 自动编号与点击跳转会退化为静态标签文本或 `TierSourcePill` 源码胶囊（`Tier 2`）。

### 8.6 日后切回 `sobek + MathJax`（Plan B）的触发条件建议

由于第 7.6 节 `RenderEngine` 接口已将渲染策略与 `ui/markdown`/`ui/editor` 彻底解耦，**v1 无需返工即可在满足以下任一量化条件时通过构建标签或按需模块激活 `math_sobek_planb`**：
1. **语料触顶阈值**：真实用户反馈或匿名本地统计显示，核心文档集中需退回 `TierSourcePill`（无法槽位救回的非语法报错，如 `\ce` / 自定义扩展宏 / 复杂矩阵宏）的公式占全站/个人知识库公式总数 **> 5%–8%**，或化学/物理工程笔记高频受阻；
2. **降级反馈集中度**：公开 Issue 中围绕公式“不支持宏/标签/化学式”或中文混排微差排入 Top 3 高票诉求连续 **>= 2 个迭代周期**；
3. **替代轻量化运行时就绪**：社区出现可直接离线嵌入 `< 2–3 MiB` 二进制、无需手写重 FFI、栈深 ≥ 512 KiB 的纯 WASI / 纯 Go TeX-SVG 渲染产物，可将增量从 `+10.9 MiB` 压低至 `<= 3 MiB`；
4. **分级分发策略落地**：即便在桌面端开启全兼容，也可优先采用 **构建期特性开关 / 可选离线插件包**（保持基础极速版维持 `~16.4 MiB`），而非强制全量用户一律背负 `+57 MiB RSS`。

### 8.7 已知坑位与本节小结（衔接第 9–10 节）
- 第 3.2 节 3 个 MyGo 框架坑（`editor.Block` `Width(0)` 测量、`ui.Dynamic` 丢焦点、隐藏工作区 `idle` 滞后）与第 2.1 节 `st.Select` 需配 `st.Refresh()`、`Painter.Icon` 对 `<text>` SVG 死锁坑已全数登记进第 9 节 Phase G1/G2 准入前提；
- 全套复现目录、测试命令、日志文件与实拍截图索引集中列于 **第 10 节**。


---

## 9. 最终裁决、Phase G1 进入门槛与未验证项清单

### 9.1 现行唯一最终裁决

**有条件 Go（Conditional Go）** —— 启动 **Clean-Room Port（Go + MyGo 1.0 Native UI, `CGO_ENABLED=0`）**；**v1 公式管线正式采纳第 8 节「`gomathgo` 主路径 + 确定性预检 + 4 级原生降级体系」**（全端产物 `15.41–17.22 MiB`、`VmRSS ~12.4 MiB`、零 JS 冷启动），第 7 节验证通过的 `sobek + MathJax` 严格退居 `RenderEngine` 接口背后的 Plan B 储备，不纳入现阶段构建产物。

### 9.2 “有条件 Go”的 5 项硬前提（Conditions Checklist）

1. **C1 · 渲染抽象边界与黄金视觉回归**：严禁 `ui/`、`doc/` 直接耦合 `gomathgo`、`go-mermaid` 类型；全部收敛于 `internal/render`（第 7.6 节 `RenderEngine` 接口 + 第 8 节 `Tier`/`HasTextElement`/`RowTags` 字段），并配备至少覆盖中文槽位公式、`\tag`、8 类 Mermaid 图的无头像素与截图回归测试。
2. **C2 · `Painter.Icon` `<text>` 死锁红线**：所有含 `<text>` 的 SVG（Tier 1 槽位中文公式与 Mermaid 图）**严禁**调用 `ui.Icon` / `p.Icon`（避免 `text.System.mu` 自锁死锁），一律先经 `WithExplicitColor(svg, fgHex)` 显式着色，再由 `ui.Image` / `p.Image` 绘制。
3. **C3 · Rust M1–M3 黄金基线保留期**：现有 Rust + GPUI 实现（42/42 闭环测试）保留为行为参考基线（Golden Oracle），在 Go 新栈未全部通过 M1–M3 等价验收前不删除 Rust 源码。
4. **C4 · `CGO_ENABLED=0` 与依赖纯净 CI 门禁**：CI 每次提交强制跑通 `linux/amd64`、`windows/amd64`、`darwin/arm64` 三端 `CGO_ENABLED=0` 编译，并校验 `go list -deps` 不含 `sobek` / `wazero` / `qjs` / `gotreesitter` / CGo 传递依赖。
5. **C5 · 已知框架坑与 WSL2 轮询补齐**：`internal/fs` 必须针对 Windows `\\wsl.localhost\` UNC/9P 路径启用 `500–1000 ms` `Stat` 轮询兜底；`internal/ui` 早期即封装 `Select+Refresh()`、固定列宽表布局与菜单级全局快捷键，彻底绕开第 2.1 / 3.2 节实测出的 4 个 `mygo v1.0.0-beta.10` 行为细节。

### 9.3 Phase G1 进入门槛与建议范围

- **进入前提（Entry Gate）**：团队评审确认本报告第 8.5 节列出的 5 项已知体验损失边界，并在仓库内冻结 `RenderEngine` 与 `WorkspaceFs` 契约定义。
- **Phase G1 建议落地范围**：
  1. 初始化纯 Go 模块与三端 `CGO_ENABLED=0` + 依赖纯净检查脚本；
  2. 落地 `internal/fs`（平移现有 `crates/spanmd-fs/tests/integration.rs` 全部测试用例，包含 symlink、`LF`/`CRLF`、`.gitignore` 剪枝与 WSL2 UNC 轮询）；
  3. 落地 `internal/render`（`RenderEngine` + `Precheck` + 4 级公式降级 + `go-mermaid` + `SHA-256` LRU 缓存与暗色基线黄金测试）。
- **明确不放入 Phase G1 的事项**：不引入 `sobek`/`mathjax`；不破坏或删除现有 Rust crates；不硬做 Windows/macOS 真机自动化 UI 回归（归属 Phase G3）。

### 9.4 尚未完成 / 待真机验证清单（Deferred Verification Matrix）

| 未验证项 | 当前替代证据 | 计划验证阶段 |
| :--- | :--- | :---: |
| **Windows 11 + WSL2 真机窗口、`DirectWrite`/`Direct3D` 与 9P `Stat` 轮询** | `CGO_ENABLED=0 GOOS=windows GOARCH=amd64` 交叉编过；源码核对 `internal/windows/watch.go` | **Phase G3** |
| **macOS (`darwin/arm64`) 真机 Metal / CoreText 排版与 IME** | `CGO_ENABLED=0 GOOS=darwin GOARCH=arm64` 交叉编过；零 CGo 静态产物检查通过 | **Phase G3** |
| **系统剪贴板 PNG 图片写入/读取 E2E 粘贴落盘** | Spike 3 因检测到宿主剪贴板正被 `pid/3569` 占用而主动跳过 `wl-copy` 覆写；已验证 `mygo.Clipboard.Formats()` 与 `transfer.PNG` 接口编译通过 | **Phase G2 / G3** |
| **Hyprland `fcitx5` 中文候选窗实时坐标跟随与多屏异构 DPI** | Spike 3 已用 `plugins/automation` `input` 验证中文上屏与 `LivePreview` 提交，真机实体 IME 候选框与多屏 DPI 待实测 | **Phase G3** |
| **200 KB+ 长文档高频率滚动帧率与 GC 稳态压测** | Spike 2 测得 200 KB `parser` 增量 `0.515 ms`、Spike 3 测得 145 ms 首帧 GC；长文真机长滚动压测待补 | **Phase G4** |

---

## 10. 可复现性与实测证据索引（Reproducibility & Provenance）

### 10.1 统一测量环境与条件声明

- **测试硬件与系统**：Omarchy (Arch Linux + Hyprland)，`Intel(R) Core(TM) i5-9300H CPU @ 2.40GHz`，`go 1.27.4` (`linux/amd64`)，`gtk4 4.24.2`。
- **所有测试与构建均开启 `CGO_ENABLED=0`**；体积探针与三端分发构建统一追加 **`-trimpath -ldflags="-s -w"`**，字节数取自 Linux `stat -c%s`（MiB 按 `bytes / 1048576` 换算）。
- **Benchmark 参数**：Spike 1/2/5/6 基准均在同一主机以 `go test -run=^$ -bench=. -benchmem -benchtime=2s` 执行，非外部估计值。
- **Hyprland E2E 隔离参数**：`HYPRUSE_BACKGROUND=1 HYPRUSE_CONFINE=launched MYGO_FRAME_STATS=all`（隔离运行于后台工作区 `99`，退出自动清理进程与 Socket）。
- **隔离 Spike 工作目录**：
  `$SCRATCH = /home/yang/.t3/userdata/providers/antigravity/ac0a3dfd6dddb20962cecff6ee5fe65e19d3923be20e52c5ab52ff877f7e4c32/antigravity-acp/brain/e82c41fa-f36f-4646-987a-47d9009fa83e/scratch/mygo-spikes`

### 10.2 全量 Spike 1–6 复跑路径、命令与原始证据清单

| Spike | 源码 / 脚本位置 (`$SCRATCH/...`) | 可复跑验证 / 构建命令（在 `$SCRATCH` 下执行） | 原始实测日志 | 二进制 / 截图证据 |
| :--- | :--- | :--- | :--- | :--- |
| **Spike 1**（离线数学/Mermaid & SVG） | `spike1_render/render_test.go` | `CGO_ENABLED=0 go test -v -bench=. -benchmem ./spike1_render` | `spike1_results.txt` | — |
| **体积探针**（`base`/`math`/`mermaid`/`wazero`/`treesitter`） | `probes/{base,math,mermaid,wazero,treesitter}` | `CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o bin/probe_<name> ./probes/<name>` | `probe_sizes.txt` | `bin/probe_{base,math,mermaid,wazero,treesitter,treesitter_subset}` |
| **Spike 2**（行尾保真/LivePreview/解析基准） | `spike2_editor/editor_test.go`、`livepreview/preview.go` | `CGO_ENABLED=0 go test -v -bench=. -benchmem ./spike2_editor` | `spike2_results.txt` | — |
| **Spike 3**（Hyprland Wayland/Vulkan/Automation） | `cmd/spanmd-spike/main.go`、`cmd/autoclient/`、`spike3_e2e.sh` | `./spike3_e2e.sh`（自动编译 `bin/spanmd-spike`、`HYPRUSE_BACKGROUND=1` 启窗与采集） | `spike3_results.txt`、`spike3_app.log`、`spike3_tree.json` | `spike3-automation.png`、`spike3-livepreview.png`、`spike3-hyprland.png` |
| **Spike 4**（`WatchFiles` & 3 端基线跨编） | `spike4_fs/watch_test.go`、`cmd/spanmd-spike/` | `CGO_ENABLED=0 go test -v ./spike4_fs` 与三端 `GOOS=... GOARCH=... go build -trimpath -ldflags="-s -w"` | `spike4_results.txt` | `bin/spanmd-{linux-amd64,windows-amd64.exe,darwin-arm64}` |
| **Spike 5**（Plan B · `sobek+MathJax`） | `spike5_math_fallback/{mathjax.go,router.go,spike5_test.go,spike5_bench_test.go,assets/}`、`cmd/{mathfb-bench,spanmd-spike-mathfb}/` | `CGO_ENABLED=0 go test -v ./spike5_math_fallback`、`go test -run=TestMemoryFootprint -bench=. -benchmem -benchtime=2s ./spike5_math_fallback`、构建并跑 `./bin/mathfb-bench` | `spike5_test_results.txt`、`spike5_bench_results.txt`、`spike5_cold_results.txt` | `spike5-dark-math-{render,zoom}.png`、`bin/spanmd-spike-mathfb-{linux-amd64,windows-amd64.exe,darwin-arm64}` |
| **Spike 6**（**v1 现行方案** · 4 级原生降级） | `spike6_math_degrade/{precheck.go,degrade.go,splice_native.go,spike6_test.go,spike6_bench_test.go}`、`cmd/{degrade-bench,spanmd-spike-degrade}/` | `CGO_ENABLED=0 go test -v -count=1 ./spike6_math_degrade`；`go test -run=^$ -bench=. -benchmem -benchtime=2s ./spike6_math_degrade`；`go list -deps ./cmd/spanmd-spike-degrade \| grep -iE 'sobek\|wazero\|qjs\|mathjax'`；三端交叉构建 | `spike6_test_results.txt`、`spike6_bench_results.txt`、`spike6_cold_results.txt`、`spike6_cross_results.txt` | `spike6-dark-math-degrade{,-zoom}.png`、`bin/degrade-bench`、`bin/spanmd-spike-degrade-{linux-amd64,windows-amd64.exe,darwin-arm64}` |

### 10.3 数据真实性与零越界核验声明

1. 本报告所有性能延迟、内存占用（`/proc/self/status` `VmRSS` / `runtime.MemStats`）、暗色画布像素统计与三端体积字节均直接取自上表对应原始日志文件，**未作外推或美化估算**。
2. 对依赖包行为的机制判定（如 `gomathgo/formula` 原生命令列表与 `FromMathML` 支持 `#rrggbb`、`mygo` `ui/image.go:826` `<text>` SVG 死锁链路、`mygo` `internal/windows/watch.go` 基于 `ReadDirectoryChangesW`、`qjs.wasm` 数据段与 64 KiB C 栈指针）均已核对 Go 模块缓存一手源码或反汇编二进制段，实证无误。
3. 现有 Rust + GPUI 仓库源码（`Cargo.toml`、`Cargo.lock`、`crates/`、`AGENTS.md`、`docs/spec/SPEC.md`、`scripts/`）在本轮调研与定稿全过程中保持 **零改动**，仓库内无任何 Phase G1 Go 代码。
