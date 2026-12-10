# SpanMD 架构概览与模块边界

> 本文件基于 [`SPEC-MYGO.md`](../../../../docs/spec/SPEC-MYGO.md)（`SPEC-MYGO-v1.0`）与 [`mygo-pure-go-spike-report.md`](../../../../docs/research/mygo-pure-go-spike-report.md) 整理，记录 Go 净室重写版的锁定技术栈、7 大不变量、单一状态归属与包依赖边界。

## 1. 定位与锁定技术栈

**SpanMD（MyGo 版）** 是从原 Rust + GPUI（M1–M3）净室重构（Clean-Room Port）的跨平台原生 GPU Markdown 查看与编辑器：
- **核心路线**：**纯 Go（`CGO_ENABLED=0`）+ MyGo 1.0 Native UI**，零 WebView、零 Electron、零运行期 JS VM / Wasm。
- **首发与目标平台**：首发 **Omarchy (Arch Linux + Hyprland)** 原生 Wayland（Vulkan DMA-BUF），同步面向 **Windows 11 + WSL2**（Win32 + Direct3D + DirectWrite）与 **macOS (`darwin/arm64`)**（Metal + CoreText），并支持从 Linux 单机直接交叉编译三端静态产物。
- **阶段定位**：**Phase G2 Underway（PR-01..PR-07 已合入 `master`；PR-08 在审查门禁分支 `pr/08-ui-m1-read-shell` 完成实测等待放行）**。`PR-01`–`PR-04` 已完成基线地基、`internal/fs` 与完整 `internal/render`（Phase G1 全绿放行）；`PR-05`–`PR-07` 已落地 `internal/doc` 全量与纯标准库 `internal/automation`/`cmd/spmdctl` 并合入 `master`；`PR-08` 已落地 `internal/ui` (`RenderBridge`、`ThemeTypography`、`EditorController`、`WorkspaceModel`、`Shell`) 与原生 Wayland Vulkan `cmd/spanmd`（三端静态体积 **`15.87 / 16.64 / 14.93 MiB`**，Hyprland 稳态无 GC 帧中位 **`0.90 ms`**），待视觉门禁放行。原 Rust + GPUI 实现（M1–M3，42/42 全量闭环测试）只读保留于 [`archive/rust-gpui/`](../../../../archive/rust-gpui/README.md) 作为行为黄金基线（Golden Oracle）。

| 类别 | 依赖模块 / 工具链 | 锁定版本 / 约束 | 职责说明 |
| :--- | :--- | :--- | :--- |
| **Go 工具链** | `go` | `>= 1.27.4`（`CGO_ENABLED=0`） | 纯静态单机三端交叉编译 |
| **Native UI 框架** | `github.com/egoist/mygo` | `v1.0.0-beta.10`（随 1.0 正式版升级） | Vulkan/D3D/Metal 绘制、`ui/editor`（Rope + `lineEnds` + `EditRemote`）、`ui/markdown`（含 `parser`）、`ui/syntax`（35+ 语言）、`plugins/automation`、`WatchFiles`、`Clipboard` |
| **主数学引擎** | `github.com/polestorm/gomathgo` | `v0.0.0-20261202113617-650a163ea8d8` | `formula` + `mathsvg` + `fonts/stixtwo`（v1 唯一构建内数学引擎） |
| **图表引擎** | `github.com/zkrebbekx/go-mermaid` | `v0.1.6` | 8 类 Mermaid 暗色矢量 SVG 离线直出 |
| **禁用依赖（CI 拦截）** | `grafana/sobek`、`tetratelabs/wazero`、`fastschema/qjs` | 禁止打入 v1 默认构建 | 仅允许在 `math_sobek_planb.go` 通过 `//go:build math_sobek_planb` 隔离预留 |
| **已弃用依赖** | `odvcencio/gotreesitter` | 永久移出主路径 | 默认体积 `+9.42 MiB`（subset 仍 `+6.30 MiB`），冷解析比 `ui/markdown/parser` 慢 `12–14×` |

## 2. 七条不可违背的架构不变量（`I1`–`I7`）

1. **`I1` — Linux 原生 Wayland（`xwayland: false`）**：Wayland 会话下必须原生运行（`hyprctl clients -j` 中 `xwayland == false`、`class == "spanmd"`）；严禁强制 XWayland 回退。
2. **`I2` — 纯文本单一真源与行尾无损保真**：`editor.Buffer`（持久化 Rope + 逐行 `lineEnds`）是文档文本的唯一规范真源。原样保留 `LF`、`CRLF` 或混合行尾并在保存时逐行写回；外部热重载必须走 `EditRemote`（不污染本地 Undo 栈），禁止预先全局替换 `\r\n -> \n`。
3. **`I3` — UI/文档层零直接文件系统 I/O**：`internal/ui`、`internal/doc` 与 `cmd/spanmd` 严禁直接调用 `os.*` 读写/遍历、直接调用 `wsl.exe` 或手拼 `/` 与 `\`；一切文件访问、`.gitignore` 剪枝、监听、粘贴图落盘与资源解析必须经 `internal/fs` (`WorkspaceFs`) 异步执行。
4. **`I4` — 100% Action 驱动与可自省 UI**：全部用户动作均封装为统一 `Action` + 平台快捷键；关键控件必须绑定稳定 `SemanticId`（`.Key(...)` + `.Role(...)`），窗口标题严格保持 `<filename>[*] [<Mode>] - SpanMD`。
5. **`I5` — 平台字体彻底解耦**：严禁硬编码系统字体名，一律通过 `ThemeTypography` 解析（Linux: `Noto Sans CJK SC`/`JetBrains Mono`；Windows: `Microsoft YaHei UI`/`Cascadia Mono`；macOS: `PingFang SC`/`SF Mono`）。
6. **`I6` — `<text>` SVG 零死锁与暗色显式着色红线**：MyGo `Painter.Icon`（`ui/image.go:826`）在持有 `text.System.mu` 期间回调绘制，遇 `<text>` SVG 会重入自锁；同时自定义 `Draw` 调用 `p.Image(currentColorSVG)` 在暗色主题会退黑。**严禁对任何含 `<text>` 的 SVG（Tier 1 槽位公式、Mermaid、Plan B MathJax）调用 `ui.Icon` / `p.Icon`**；所有公式 SVG 进入绘制前必须经 `WithExplicitColor(svg, fgHex)` 着色后走 `ui.Image` / `p.Image(..., ui.Contain)`。
7. **`I7` — 纯 Go 零 JS/Wasm 膨胀门禁（v1）**：三端构建必须 `CGO_ENABLED=0`；`go list -deps ./cmd/spanmd` 严禁出现 `sobek`、`wazero`、`qjs`、`mathjax`、`gotreesitter`。

## 3. `$architect` 核心架构选型与单一状态归属

| 架构决策轴 | 淘汰方案 | 选定方案 | 核心收益 |
| :--- | :--- | :--- | :--- |
| **A. 文档状态归属** | 自建双副本 Rope + 事件同步总线 | `DocumentSession` 封装单一 `*editor.Buffer` + `*parser.Document` | 消除双写竞争与撤销栈错位；通过 `EditorController` 统一 `Select + Refresh()` 与 `EditRemote` |
| **B. 渲染库与防死锁边界** | `ui/markdown` 直调 `gomathgo`/`go-mermaid` 与 `ui.Icon` | `internal/render.RenderEngine`（纯字节/值语义进出）+ `ui.RenderBridge` | 隔离低 star 第三方库；垄断 `WithExplicitColor` + `HandleCache` 与 `Image` 安全出口 |
| **C. 自动化自省桥** | 复刻独立双缓冲 `AutomationRegistry` | MyGo `plugins/automation` 作唯一几何/动作真源 + 薄 `spmdctl` 适配器 | 复用原生 54+ 无障碍节点与 `Settle()`，对外维持 `spmdctl` + `SPANMD_SOCK` 兼容契约 |

### 单一状态归属矩阵

| 状态 | 唯一所有者（Owner） | 唯一写入者（Sole Mutator） | 只读消费者 |
| :--- | :--- | :--- | :--- |
| 文档原文、行尾、本地 Undo/Redo | `doc.DocumentSession.Buffer` (`*editor.Buffer`) | `DocumentSession`（`Edit` / `EditRemote`） | `LivePreview`、`MarkdownPane`、`StatusBar`、`Automation` |
| 增量 AST、标题大纲、搜索索引 | `doc.DocumentSession.AST` (`*parser.Document`) | `DocumentSession.SyncASTIfNeeded()`（按 `Buffer.Version()`） | `Outline`、`SearchBar`、`ScrollSync`、`LivePreview` |
| 活动标签、当前 `EditorMode`、面板开关、脏状态 | `ui.WorkspaceModel` | `ui.CommandDispatcher`（执行 `Action`） | 标题栏、`Tabs`、`StatusBar`、`spmdctl` |
| 公式 & Mermaid 原 SVG `[]byte` / 几何度量 / `RowTags` | `render.EngineService` (`ByteLRU`，上限 512) | `render.EngineService` 后台 Worker 池 | `ui.RenderBridge` |
| 已解析 GPU `*ui.SVG` 显式着色句柄 | `ui.RenderBridge` (`HandleCache`，建议上限 256) | `ui.RenderBridge.ResolveSVG()` | `MarkdownPane`、`LivePreview` |
| 控件实时 `LogicalBounds` 与语义动作 | MyGo `plugins/automation` + `automation.Bridge` | UI 元素 `.Key()`/`.Role()` 构建 | `spmdctl` CLI / `autoclient` |

## 4. 规划目录结构与包依赖 DAG

Phase G1 根目录规划（`go.mod`、`go.sum`、`cmd/{spanmd,spmdctl}/main.go`、`scripts/check-gates.sh`、`internal/fs/` 与 `internal/render/` 公式降级部分已于 PR-01..PR-03 落地）：

```text
SpanMD-Mygo/
├── go.mod                                # module spanmd, go 1.27.4, CGO_ENABLED=0
├── AGENTS.md                             # Go + MyGo 代理开发守则
├── cmd/
│   ├── spanmd/                           # GUI 主入口（构建产物命名为 spanmd 以保 app_id=spanmd）
│   └── spmdctl/                          # 无头自动化 CLI（ping / state / bounds / action / capture）
├── internal/
│   ├── fs/                               # [Zero UI / Zero render] WorkspaceFs, LocalFs, WinUncWslFs, PollWatcher
│   ├── doc/                              # [Zero UI Views] DocumentSession, LivePreview, 定宽表格 Block, Outline, Search
│   ├── render/                           # [Zero UI / Zero FS] RenderEngine, Precheck, 4 级降级, go-mermaid, ByteLRU
│   │   └── math_sobek_planb.go           # //go:build math_sobek_planb（v1 默认不编译）
│   ├── automation/                       # SemanticID 常量, AppStateSnapshot, SPANMD_SOCK <-> MyGo automation
│   └── ui/                               # AppShell, Action/Keymap, ThemeTypography, EditorController, RenderBridge
├── docs/                                 # SPEC-MYGO.md 与实证调研报告
└── archive/rust-gpui/                    # 只读归档：原 Rust + GPUI M1-M3（不可在 G3 验收前修改或删除）
```

**CI 强制依赖 DAG 红线**：
- `internal/fs` 禁止导入 `mygo/ui`、`internal/doc`、`internal/render`、`internal/ui`。
- `internal/render` 禁止导入 `internal/fs`、`internal/doc`、MyGo `ui/editor`/`ui/markdown`，且对外不得泄露 `gomathgo`/`go-mermaid` 类型。
- `internal/ui` 禁止直接导入 `os` 文件读写、禁止导入 `polestorm/gomathgo` 或 `zkrebbekx/go-mermaid`。
- `cmd/spanmd` 默认构建禁止链接 `sobek`、`wazero`、`qjs`、`mathjax`、`gotreesitter`。

## 5. 与归档 Rust 黄金基线的关系

- 原 Rust + GPUI（Edition 2024，`spanmd-fs`、`spanmd-core`、`spanmd-render`、`spanmd-automation`、`spanmd-app`，42/42 测试）已完整归档于 [`archive/rust-gpui/`](../../../../archive/rust-gpui/README.md)。
- 在新 Go 栈通过 Phase G3 三端 M1–M4 对等验收前，**严禁修改或删除 `archive/rust-gpui/`**。
- `internal/fs` 测试用例平移基准：[`archive/rust-gpui/crates/spanmd-fs/tests/integration.rs`](../../../../archive/rust-gpui/crates/spanmd-fs/tests/integration.rs)；快捷键与 Action 基准：[`archive/rust-gpui/crates/spanmd-app/src/actions.rs`](../../../../archive/rust-gpui/crates/spanmd-app/src/actions.rs)。
