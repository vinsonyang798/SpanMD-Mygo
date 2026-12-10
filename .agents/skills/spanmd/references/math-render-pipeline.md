# 公式 4 级原生降级与 Mermaid 渲染管线

> 权威来源：[`SPEC-MYGO.md` §4.3 & §8](../../../../docs/spec/SPEC-MYGO.md#L254-L385) · [`mygo-pure-go-spike-report.md` §8](../../../../docs/research/mygo-pure-go-spike-report.md#L435-L537)

## 1. `ADR-2026-12-10` 核心决策与实测代价对比

尽管备选 Plan B（`grafana/sobek` + 内嵌模块化 ES5 `mathjax@3.2.2`）在 Spike 5 中跑通全量公式与化学式（`0.00 px` 基线、`unsup=[]`），但其代价现阶段不可接受，因此 **v1 正式采纳 Spike 6 验证通过的「`gomathgo` 主路径 + 确定性预检 + 4 级原生降级体系」**：

| 对比维度 | 纯 `gomathgo` 基线 (Spike 4) | **v1 正式方案：4 级降级 (Spike 6)** | Plan B：`sobek + MathJax` (Spike 5) |
| :--- | ---: | ---: | ---: |
| **`linux/amd64` 体积** | `16.34 MiB` (`17,137,927 B`) | **`16.44 MiB` (`17,236,231 B`)** (`+0.09 MiB`) | `27.23 MiB` (`+10.89 MiB`) |
| **`windows` / `darwin` 体积** | `17.12` / `15.33 MiB` | **`17.22` / `15.41 MiB`** | `28.29` / `25.97 MiB` |
| **链接 JS/Wasm 依赖** | 无 | **零 JS VM / 零 Wasm**（`go list -deps` 洁净） | 含 `sobek` + `regexp2` + `mathjax.js.gz` |
| **冷启动耗时** | `~1.2–1.3 ms` | **`1.23–1.33 ms`**（仅 `stixtwo` 字体，0 ms 额外延迟） | `288.2–292.1 ms` |
| **渲染核心进程 `VmRSS`** | `13.17–13.19 MiB` | **`12.42–12.47 MiB`** (`HeapAlloc 0.71 MiB`) | `68.51–70.48 MiB` (`+55.34~57.36 MiB`) |
| `\text{速度 } v = \frac{s}{t}` | 失败 (`U+901F`) | **`71.81 µs`**（快 `sobek` **108×**） | `7.77 ms` |
| `aligned` + 积分 + `\text{动能}` | 失败 (`U+52A8`) | **`564.14 µs`**（快 `sobek` **66×**） | `37.52 ms` |
| `\ce{CO2 + H2O <=> H2CO3}` | 失败 | **`366.2 ns`**（可读源码胶囊，不唤醒 VM） | `81.69 ms` |

## 2. 确定性预检与 4 级降级路由规则（`Precheck`）

`Precheck(latex string)` 采用**单遍线性字节/rune 扫描、零正则、ASCII 快路径 `0 allocs/op`**。经核实 `gomathgo/formula` 一手源码，**`\boxed`、`\cancel`、`\cancelto`、`\bm`、`\boldsymbol`、`\begin{aligned/align/pmatrix}` 与 xcolor 闭集命名色（`\textcolor{red}{...}`）均已原生支持**，全数保留在 Tier 0 快路径。

| 级别 (`Tier`) | 精确触发规则 | `Precheck` / 渲染实测 | 实际处理与视觉形态 |
| :--- | :--- | ---: | :--- |
| **`TierDirect` (Tier 0)** | 全部字节 `< 0x80` 且不含 Tier 1/2 特殊命令 | Precheck **`12.70–108.3 ns` (`0 allocs`)**；渲染 `73.28–168.5 µs` | 直调 `gomathgo/mathsvg.FromLaTeX`，零重写损耗 |
| **`TierDegradeRender` (Tier 1)** | ① 需回退的非 ASCII 码位（排除 STIX 已内置希腊字母 `U+0370..03FF` 与数学算符 `U+2000..2BFF`）；<br>② `\tag` / `\tag*` / `\label` / `\nonumber` / `\notag` / `\eqref` / `\ref`；<br>③ 带 `[model]`、`#hex` 或未知色名的 `\textcolor`/`\color`；<br>④ 装饰宏 `\colorbox` / `\fcolorbox` / `\href` / `\url` / `\class` / `\htmlClass` / `\cssId` / `\style` / `\substack` / `\sout` / `\uline` / `\smash` | Precheck **`29.28–34.74 ns` (`0 allocs`)**；渲染 `71.81–564.14 µs` | 进入四步槽位 `<text>` 注入、`RowTags` 无状态抽取、`#hex` 哨兵重写与外壳剥离 |
| **`TierSourcePill` (Tier 2)** | 领域 DSL（`\ce{`、`\pu{`、`\begin{tikzpicture\|CD\|xymatrix\|pgfpicture\|circuitikz}`）或运行期能力边界错（`ErrUnknownCommand`、`ErrUnknownEnvironment`、`ErrUnsupportedCharacter`、`ErrInvalidArgument`、`ErrMissingGlyph`、`ErrUnsupportedElement`） | Precheck **`5.28 ns`**；端到端 `366.2 ns` | 块级渲染中性深灰蓝圆角胶囊 `[扩展语法 · 原文保留展示]` + 等宽源码；行内退回源 TeX 文本，零 JS VM 唤醒 |
| **`TierErrorCard` (Tier 3)** | 空白输入或结构性语法错误（`ErrUnbalancedBraces`、`ErrUnbalancedDelimiters`、`ErrUnbalancedEnvironment`、`ErrInvalidDelimiter`、`ErrMissingArgument`、`ErrDoubleSuperscript/Subscript`、`ErrMisplacedLimits/Alignment`、`ErrInputTooLong`、`ErrNestingTooDeep`） | **`2.17–9.18 µs`** | 块级渲染暗红边框报错卡 + 错误码 + 原文；行内退回源文本（避免键入未闭合 `$` 产生错误抖动） |

## 3. Tier 1 四步槽位 `<text>` 注入算法（核心机制）

主方案采用 **MathML 颜色哨兵槽位 `<text>` 注入（`gomathgo+cjk-slot-text`）**，对比平铺式原生 `Painter` 拼接（`TryFlatNativeSplice`）的决定性优势在于：**占位盒直接参与 `gomathgo` 内部 `mtable`、`mfrac`、`msub` 几何排版**，因此 `aligned` `&=` 对齐、矩阵括号缩放、`v_{\text{平均}}` 下标自动缩为 `630/900` 全部天然成立，且行内基线偏差实测 `0.00 px`（与平铺拼接在单行等价均为 `0.00 px`，但平铺会拒绝嵌套与多行场景）。

1. **Pass 1（预处理与无状态标签）**：每次调用重置局部计数状态，提取 `align/aligned/split/gathered` 跨 `\\` 的 `\tag`/`\tag*` 为 `RowTags`（重复渲染输出逐字节一致、零重号）；将 `\textcolor{#ff6b6b}{...}` 或 `{\color[RGB]{...}}` 暂映射为源码未使用的内置闭集哨兵色名（如 `Purple=#8c24ff`）；剥离 `\colorbox`/`\href`/`\sout` 等外壳并记入 `DegradeNotes`。
2. **Pass 2（CJK 槽位提取与测宽）**：由 `chooseSafeSlotPrefix` 避开用户输入中的 `ZZSPMD*`，`allocSlot` 的 `nextFreeSlotHex` 避开 `usedUserHex` 与源码 hex 字面量（`#faXXXX`），再用 `emitTextWrapperSlots` / `walkTextWrapper` 递归拆出 `\text{...}` 内的 `\textcolor`/`{\color}`/`\textbf`/`\textit`/`\texttt`（`\bm`/`\boldsymbol` 同样标粗并反转义 `\%`/`\&`/`\_` 等 TeX 符号），无嵌套块则分配占位符 `ZZSPMD<prefix>kZZ` 并测算槽宽 `slotWidthEm = mw*0.90 + 0.05`（有宿主 `ui.Current().ShapeText` 时实测；离线批次使用东亚字宽 EAW 表，仅差 `0.74–1.34 px`）。**若片段以 ASCII `' '` 或 `'\u00A0'` 结尾，统一补偿 `+0.25em` 抵消 `ShapeText` 末尾裁剪**。
3. **Pass 3（MathML AST 槽位改写与 `#hex` 还原）**：由 `formula.MathML` 生成 MathML Core AST 后，按精确 `markerToSlot` 查找表把哨兵 `<mtext>` 改写为：
   `<mstyle mathcolor="#faXXXX"><mrow style="border-top:0.05em solid;padding-top:0.1em"><mspace width="<W>em" height="0.6500em" depth="0.1800em"/></mrow></mstyle>`（**必须有外层 `<mstyle>`**，详见 [mygo-pitfalls.md](mygo-pitfalls.md#L39-L46)），同时把哨兵 `mathcolor="#8c24ff"` 还原为真实 `#ff6b6b` 喂给支持 `#rrggbb` 的 `mathsvg.FromMathML`。
4. **Pass 4（SVG 坐标反算与 Y-down `<text>` 注入）**：在 `mathsvg` 产出的 SVG 中定位且仅消费一次匹配的 `rect[fill=#faXXXX]`（校验 `width > 0 && height > 0`），反算 **`scale = H / 50.0`** 与精确局部基线 **`baselineY = Y + 800.0 * scale`**，原位替换为 `<text x="X" y="baselineY" font-size="900*scale" font-family="sans-serif|monospace" xml:space="preserve">...</text>`（保持所在 `fill` 颜色以透传 `\textcolor{#ff6b6b}`），设 `HasTextElement = true`。

### 块级标签布局 & 暗色着色守则
- **含 `RowTags` 块级公式布局**：UI 侧采用 3 列对称 `ui.Row` —— 左 `Grow(1).Basis(0)` 占位 + 中居中 `ui.Image(expSVG)` + 右 `Grow(1).Basis(0).Align(End).Justify(SpaceAround).Height(h)` 放置原生 `ui.Text(tag)`。
- **零死锁 & 显式着色**：全部公式/Mermaid 进入 `ui.ParseSVG` 绘制前，先通过 `WithExplicitColor(svg, fgHex)` 把 `fill="currentColor"` 替换为当前主题前景色（保留 `\textcolor` 自带其他 hex），且绝不传入 `ui.Icon` / `p.Icon`（不变量 `I6`）。
- **实现进度（`PR-03` + `PR-04` + `$interrogate` Batch 3 加固）**：`internal/render/{types,precheck,color,eaw,degrade,mermaid,cache,engine,math_sobek_planb}.go` 已全量落地；在 Batch 3 中进一步补齐 `Precheck`/Pass 1/Pass 2 未转义 `%...\n` 注释跳过（保持 0 allocs）、`\ref`/`\eqref` 安全 `\text{...}` 转义、`colorToSentinel` 复用、`\fcolorbox[model]`、拒绝 `NaN`/`±Inf` 颜色、未标 `\tag` 子环境（`aligned`/`gathered`/`split`）后恢复 `rowCount` 及哨兵无碰撞隔离。

## 4. `go-mermaid` 图表与缓存设计

- **`go-mermaid@v0.1.6`（`internal/render/mermaid.go`）**：8/8 类合法图表（`flowchart` ASCII/CJK、`sequence_cjk`、`class`、`state_v2`、`er`、`gantt`、`pie`）+ YAML frontmatter 暗色/亮色矢量 SVG 全数通过 `ui.ParseSVG`（`unsup=[]`、`foreignObject=false`、`filter=false`）；`BenchmarkMermaid_FlowchartCJK` Batch 3 后实测 **`100.7–107.1 µs/op`**；语法错误/空白输入及 Batch 3 新增 `validatePieSource` + `validateMermaidSVG`（检查 NUL 字节、`encoding/xml` 合法性、几何属性 `nan`/`inf` 及正尺寸）安全返回 `DiagramArtifact{IsFallback: true}` 不崩。注：`er_diagram` 中 `0..N`/`contains` 标签在纵线上略有压线属上游 `go-mermaid@v0.1.6` 已知排版特征（可读无裁剪，v1 验收放行不做 workaround）。同样含 `<text>`，严禁走 `Icon()`。
- **两级解耦缓存**：
  - `internal/render`（`byteLRU` + `EngineService`，公式默认上限 **512** 条、Mermaid 默认上限 **128** 条）：公式键为 `(sha256(latex), display, measureEpoch, hasMeasurer)`（`hasMeasurer` 隔离离线 EAW 与宿主实测，仅 `MeasureText == nil || MeasureEpoch != 0` 入缓存），Mermaid 键为 `(sha256(src), dark)`；底层使用连续切片 + int32 双向链索引、入池与命中出池均使用 `cloneMathArtifact`/`cloneDiagramArtifact` 深拷贝切片、并用 `closeMu sync.RWMutex` 阻塞关闭期写入防竞态，Batch 3 实测 `BenchmarkRender_CacheHit` **`773.8–781.1 ns/op` (`1744 B/op, 2 allocs/op`)**；独立冷进程 `./scripts/verify-render-rss.sh`（5 次实测）冷启 **`1.836 ms`**、全语料 100 次后 `VmRSS` **`11.34 MiB`**（限额 `<= 20 MiB`）。
  - `internal/ui` `RenderBridge`（`HandleCache`，建议上限 **256** 条）：按 `(hash, display, fgHex)` 隔离已着色的 GPU `*ui.SVG`，防止复用 `*ui.SVG` 覆写 `e.pictures` 与显存无界增长。

## 5. v1 已知体验损失与切换 Plan B（`sobek + MathJax`）阈值

### 已知体验损失清单（5 项）
1. **领域 DSL**：`\ce{...}` / `\pu{...}` 化学式及 `tikzpicture` / `CD` / `xymatrix` 显示为可读源码胶囊。
2. **不等高 `align` 的多 `\tag` 偏差**：右侧 `ui.Text` 弹性 `SpaceAround` 对极矮首行 + 高分式二行场景可能有 **`2–6 px`** 垂直中心偏移（未读 MathML `<mtable>` 行盒 y 坐标）。
3. **纯离线无 `Context` 测宽误差**：无 `ui.Current().ShapeText` 的批量预热下，若 `\text{...}` 混入斜体标点/全角符号，静态 EAW 表会有约 **`1–3 px`** 宽距微差。
4. **纯装饰宏丢样式**：`\colorbox`、`\fcolorbox`、`\href`、`\sout`、`\uline` 及闭集外自定义宏色名剥离外框保留文本并附提示文字。
5. **自定义与交叉引用宏不展开**：`\newcommand`、`\def` 与跨公式 `\eqref` 自动跳链不展开。

### 触发切换 `math_sobek_planb` 或换芯的量化条件
`RenderEngine` 接口使 UI/Doc 与渲染引擎彻底零耦合，仅当以下任一条件成立时再按构建标签或可选离线插件包切回 Plan B：
1. 真实语料中非语法错的 `TierSourcePill` 公式占比 **> 5%–8%**；
2. 围绕宏/化学式/多行标签精确度的用户高票 Issue 连续 **>= 2 个迭代周期**位居 Top 3；
3. 社区出现可离线内嵌、栈深 `>= 512 KiB` 且二进制增量 **`<= 2–3 MiB`** 的纯 WASI / 纯 Go TeX-SVG 替代产物。
