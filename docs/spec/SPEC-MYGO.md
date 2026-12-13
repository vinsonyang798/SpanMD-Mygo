# SpanMD 技术重构架构与工程规格说明书（`SPEC-MYGO.md`）

- **文档编号**：`SPEC-MYGO-v1.0`
- **定稿日期**：2026-12-10
- **工程状态**：**Approved for Phase G1 Entry（有条件 Go）**
- **实证依据**：[`docs/research/mygo-pure-go-spike-report.md`](../research/mygo-pure-go-spike-report.md)（Spike 1–6 全量实测与 `ADR-2026-12-10`）
- **行为黄金基线（Golden Oracle）**：[`archive/rust-gpui/docs/spec/SPEC.md`](../../archive/rust-gpui/docs/spec/SPEC.md) 及已归档的 Rust + GPUI M1–M3 实现（42/42 全量测试；Go 新栈未达全量等效前保留 [`archive/rust-gpui/`](../../archive/rust-gpui/README.md) 源码不删）

---

## 1. 总体定位、不变量与锁定技术栈（Overview, Invariants & Pinned Stack）

**SpanMD（MyGo 版）** 是从原 Rust + GPUI（M1–M3）净室重构（Clean-Room Port）的跨平台原生 GPU Markdown 查看与编辑器，基于 **纯 Go（`CGO_ENABLED=0`）+ MyGo 1.0 Native UI（零 WebView / 零 Electron / 零运行期 JS VM）**。依托 MyGo 原生 `ui/editor`、`ui/markdown`、`ui/syntax` 与 `plugins/automation`，在不牺牲 Wayland 原生呈现、行尾字节保真与亚毫秒级增量的前提下，显著削减自研编辑器/自动化基础设施维护面，并实现 Linux 单机直接交叉编译三端可执行产物。

### 1.1 目标平台与运行约定

| 目标维度 | 阶段 1 主开发与验证主机 | 阶段 2 / 3 跨平台目标 |
| :--- | :--- | :--- |
| **Linux（首选主机）** | **Omarchy (Arch Linux + Hyprland)** · 原生 Wayland + Vulkan DMA-BUF（动态 `dlopen` `libgtk-4.so.1` ≥ 4.14 与 `libvulkan.so.1`，无 Vulkan 时退回多核 CPU 光栅） | — |
| **Windows 11 + WSL2** | `CGO_ENABLED=0` 交叉构建门禁（G1 起） | Win32 + Direct3D + DirectWrite；一等公民支持 `\\wsl.localhost\<Distro>\` 与 `\\wsl$\` |
| **macOS (Apple Silicon)** | `CGO_ENABLED=0` 交叉构建门禁（G1 起） | Metal + CoreText（G3 真机验证） |
| **二进制与窗口标识** | 主程序 `spanmd`（Wayland `app_id` / Hyprland `class` 严格等于 `spanmd`）；无头 CLI `spmdctl` | 窗口标题统一格式：`<filename>[*] [<Mode>] - SpanMD` |
| **自动化通信端点** | `SPANMD_SOCK`（`/tmp/spanmd-<id>.sock` / Windows Named Pipe `spanmd-<pid>`）+ MyGo `MYGO_AUTOMATION` | 上层 `spmdctl` CLI 维持与 Rust 版 1:1 命令与 JSON 契约兼容 |

### 1.2 不可违背的 7 条架构不变量（Invariants `I1`–`I7`）

在前版 `SPEC.md` 5 条不变量（`I1`–`I5`）基础上，结合 Spike 1–6 实测陷阱追加 **`I6`–`I7`**：

1. **`I1` — Linux 原生 Wayland（`xwayland: false`）**：Linux Wayland 会话下必须以原生 Wayland 客户端运行（`hyprctl clients -j` 中 `xwayland == false`、`class == "spanmd"`）；严禁强制 XWayland 回退，避免 `hypruse` 无法在后台工作区隔离投递快捷键。
2. **`I2` — 纯文本单一真源与行尾无损保真**：`editor.Buffer`（持久化 Rope + 逐行 `lineEnds`）是文档文本的唯一规范真源。加载时识别 `LF`、`CRLF` 或混合行尾并在保存时逐行原样写回；外部修改热重载必须走 `EditRemote`（不污染本地撤销栈），严禁静默改写未触碰行或未识别的 Markdown/LaTeX 语法。
3. **`I3` — UI 层零直接文件系统 I/O**：`internal/ui`、`internal/doc` 与 `cmd/spanmd` **严禁**调用 `os.ReadFile`/`os.WriteFile`/`filepath.WalkDir`、直接调用 `wsl.exe` 或硬编码 `/` / `\` 拼接；一切读写、`.gitignore` 剪枝遍历、文件监听、图片落盘与资源解析必须异步经过 `internal/fs` (`WorkspaceFs`) 在后台 goroutine 执行。
4. **`I4` — 100% Action 驱动与可自省 UI**：所有用户可触发能力（模式切换、打开/保存、大纲跳转、查找、格式化、强制重绘等）均须封装统一 `Action` + 平台快捷键；全部核心控件必须绑定稳定 `SemanticId`（MyGo `.Key(...)` + `.Role(...)`），确保无头 CLI (`spmdctl`) 与键盘测试可 100% 驱动全功能。
5. **`I5` — 平台字体彻底解耦**：任何视图与排版回调不得硬编码 OS 字体名，必须统一通过 `ThemeTypography` 按平台解析：
   - Linux：`Noto Sans CJK SC`（正文/UI）+ `JetBrains Mono`（代码）
   - Windows：`Microsoft YaHei UI` + `Cascadia Mono`
   - macOS：`PingFang SC` + `SF Mono`
6. **`I6` — `<text>` SVG 零死锁与暗色显式着色红线（Spike 5/6 新立）**：MyGo `Painter.Icon`（`ui/image.go:826`）在持有 `text.System.mu` 锁时执行 SVG 绘制，遇到含 `<text>` 元素的 SVG 会重入 `sys.Shape` 产生永久自锁；同时 `currentColor` 在自定义 `InlineObject.Draw` 调 `p.Image` 时会退黑。因此强制规定：**所有含 `<text>` 的 SVG（Tier 1 中文槽位公式、Mermaid 图、Plan B MathJax）严禁调用 `ui.Icon` / `p.Icon`；一切渲染公式 SVG 进入绘制前须先经 `WithExplicitColor(svg, fgHex)` 显式着主题色，再统一交由 `ui.Image` / `p.Image(..., ui.Contain)` 绘制**。
7. **`I7` — 纯 Go 零 JS/Wasm 膨胀门禁（v1，ADR-2026-12-10 新立）**：三端发布产物必须满足 `CGO_ENABLED=0`；`go list -deps ./cmd/spanmd` **严禁**包含 `grafana/sobek`、`wazero`、`qjs`、`mathjax` 或 `gotreesitter`，守住 `~16.4 MiB` 体积与零冷启动红线。

### 1.3 锁定依赖基线与禁用依赖红线

| 类别 | 依赖模块 / 工具链 | 锁定版本 / 约束 | 职责说明 |
| :--- | :--- | :--- | :--- |
| Go 工具链 | `go` | **`>= 1.27.4`**（`CGO_ENABLED=0`） | 纯静态单机三端交叉编译 |
| Native UI 框架 | `github.com/egoist/mygo` | **`v1.0.0-beta.10`**（随正式版升级） | Vulkan/D3D/Metal 引擎、`ui/editor`、`ui/markdown`、`ui/syntax`、`plugins/automation`、`WatchFiles`、`Clipboard` |
| 主数学引擎 | `github.com/polestorm/gomathgo` | **`v0.0.0-20261202113617-650a163ea8d8`** | `formula` + `mathsvg` + `fonts/stixtwo`（OpenType MATH SVG；**v1 唯一构建内数学引擎**） |
| 图表引擎 | `github.com/zkrebbekx/go-mermaid` | **`v0.1.6`** | Mermaid 离线矢量 SVG 直出（含 `flowchart`/`sequence`/`class`/`state`/`er`/`gantt`/`pie`/`mindmap` 等 `go-mermaid` 全族） |
| **禁用依赖（CI 拦截）** | `grafana/sobek`、`tetratelabs/wazero`、`fastschema/qjs` | **禁止打入 v1 默认构建** | 仅允许在 `math_sobek_planb.go` 通过 `//go:build math_sobek_planb` 隔离预留 |
| **禁用依赖（已弃用）** | `odvcencio/gotreesitter` | **永久移出主路径** | 默认 `+9.42 MiB`、冷解析比 `ui/markdown/parser` 慢 12–14× |

---

## 2. `$architect` 架构形态推演与单一状态归属（Architecture & Ownership）

针对跨模块耦合最重的三条中轴，在进入编码前比较备选形态并锁定**单一状态所有者、单一执行路径、调用方最少感知**的架构形状：

### 2.1 三大核心架构轴的双向选型（Two-Shape Trade-off）

| 架构决策轴 | 被淘汰形态（Shape 1 · Why Rejected） | **最终选定形态（Shape 2 · Chosen）** | 选定原因（状态归属 / 最小接口面） |
| :--- | :--- | :--- | :--- |
| **A. 文档状态与 Live Preview 归属** | 自建双副本 Rope + 与 `editor.Buffer` 事件同步总线<br>*(双写竞争、`EditRemote` 撤销栈容易错位、选区偏移需反复换算)* | **`DocumentSession` 单一封装 `*editor.Buffer` + `*parser.Document`** | 文档字节真源唯一归属 `editor.Buffer`；只通过 `EditorController` 统一调用 `Select + Refresh()` 与 `EditRemote`，消除双源漂移 |
| **B. 渲染库隔离与防死锁边界** | `ui/markdown` 视图直调 `gomathgo`/`mermaid` 并自行管理 `ui.Icon` 与颜色<br>*(零 star 依赖直漏 UI、易误踩 `<text>` SVG 死锁与 `currentColor` 退黑)* | **`internal/render.RenderEngine`（纯字节进出） + `ui.RenderBridge`（单一安全绘制口）** | 第三方库类型不越出 `internal/render`；`RenderBridge` 垄断 `WithExplicitColor` + `*ui.SVG` 句柄上限与 `ui.Image`/`p.Image` 绘制，UI 调用方无从误用 `Icon` |
| **C. 自动化自省与 `spmdctl` 兼容** | 复刻 Rust 版独立双缓冲 `AutomationRegistry` + 手写全部几何采集器<br>*(维护两套边界真源，与 MyGo `ui/markdown` 内部块坐标不一致)* | **以 MyGo `plugins/automation` 为唯一几何/动作真源 + 轻薄 `spmdctl` 门面适配器** | 复用 Spike 3 实测自带的 54+ 无障碍语义节点与 `Settle()` 渲染同步能力；`spmdctl` 与 `SPANMD_SOCK` 仅做命令与 `AppStateSnapshot` 映射 |

### 2.2 核心状态单一归属矩阵（State Ownership Matrix）

| 运行时状态 | 唯一所有者（Owner） | 唯一写入者（Sole Mutator） | 只读消费者（Readers） | 生命周期 / 并发约束 |
| :--- | :--- | :--- | :--- | :--- |
| 文档原文、行尾 (`LF`/`CRLF`/Mixed)、本地 Undo/Redo 栈 | `doc.DocumentSession.Buffer` (`*editor.Buffer`) | `DocumentSession`（本地编辑 `Edit`、外部重载 `EditRemote`） | `LivePreview`、`MarkdownPane`、`StatusBar`、`Automation` | UI 主线程持有；磁盘读写全部异步经 `WorkspaceFs` 后回到 UI 线程提交 |
| 增量 AST、标题大纲、全文搜索匹配索引 | `doc.DocumentSession.AST` (`*parser.Document`) | `DocumentSession.SyncAST()`（按 `Buffer.Version()` 增量重解析） | `Outline`、`SearchBar`、`ScrollSync`、`LivePreview` | 仅随 `Version()` 变更增量刷新，禁止在绘制期全量重扫 |
| 活动标签列表、当前模式 (`EditorMode`)、分栏/面板开关、脏状态 | `ui.WorkspaceModel` | `ui.CommandDispatcher`（执行 `Action`） | 标题栏、`Tabs`、`StatusBar`、`spmdctl` | 每个 `Action` 只有一条状态迁移函数，禁止控件局部私藏模式状态 |
| 数学公式 & Mermaid 原始 SVG `[]byte`、几何 `WidthEm/HeightEm/DepthEm`、`RowTags` | `render.EngineService` (`ByteLRU`) | `render.EngineService` 后台 Worker 池 | `ui.RenderBridge` | 缓存仅存无指针 `[]byte` 与值类型结构体，降低 GC 扫描压力 |
| 已解析的 GPU `*ui.SVG` 显式着色句柄 | `ui.RenderBridge` (`HandleCache`) | `ui.RenderBridge.ResolveSVG()` | `MarkdownPane`、`LivePreview` | 按 `(hash, display, fgHex)` 键值隔离并设固定容量上限（防 `e.pictures` 就地覆写冲突） |
| 控件实时逻辑边界 (`LogicalBounds`) 与无障碍动作派发 | MyGo `plugins/automation` + `automation.Bridge` | UI 元素构建 `.Key(...)`/`.Role(...)` 与视图生命周期 | `spmdctl` CLI / `autoclient` | 无手写第二套边界缓存；窗口 `capture` 自动触发 `Settle()` |

---

## 3. 模块目录结构与严格依赖 DAG（Package Boundaries）

新架构直接位于仓库根目录（原 Rust 仓库已整体归档于 [`archive/rust-gpui/`](../../archive/rust-gpui/README.md)，互不冲突）：

```text
SpanMD-Mygo/
├── go.mod                                # module spanmd, go 1.27.4, CGO_ENABLED=0
├── AGENTS.md                             # Go + MyGo 架构守护规范
├── cmd/
│   ├── spanmd/                           # GUI 主入口（构建产物命名为 spanmd 以保 app_id=spanmd）
│   └── spmdctl/                          # 无头自动化 CLI（ping / state / bounds / action / capture）
├── internal/
│   ├── fs/                               # [Zero UI / Zero render] WorkspaceFs, LocalFs, WinUncWslFs, PollWatcher, LineEnding
│   ├── wiki/                             # [Zero UI / Zero FS] 纯 stdlib `[[wikilink]]`/`![[embed]]` 扫描、工作区索引与无损改名规划
│   ├── doc/                              # [Zero UI Views] DocumentSession, LivePreview 投影, 固定列宽表块, Outline, Search, ScrollSync
│   ├── render/                           # [Zero UI / Zero FS] RenderEngine 接口, Precheck, DegradeMathEngine, MermaidEngine, ByteLRU
│   │   └── math_sobek_planb.go           # //go:build math_sobek_planb（v1 默认不编译）
│   ├── automation/                       # SemanticID 常量, AppStateSnapshot, MyGo automation <-> SPANMD_SOCK 协议桥
│   ├── ctl/                              # [Zero UI / Zero render] 无头 Space 检索/编辑、统一工具注册表、MCP Server 与 Ask AI
│   └── ui/                               # AppShell, Action/Keymap, ThemeTypography, EditorController, RenderBridge, 各视图面板
├── docs/                                 # 现行 Go 架构规格与实证调研报告
└── archive/rust-gpui/                    # 只读归档：原 Rust + GPUI M1-M3 源码、脚本、SPEC.md 与研究文档
```

### 包依赖有向无环图（Dependency DAG）

```mermaid
flowchart TD
    CMD_GUI["cmd/spanmd (Main GUI Shell)"] --> UI["internal/ui (MyGo Views, Actions, RenderBridge)"]
    CMD_GUI --> AUTO["internal/automation (SPANMD_SOCK & StateSnapshot)"]
    CMD_CTL["cmd/spmdctl (CLI / MCP / Ask AI)"] --> CTL["internal/ctl (Space, ToolRegistry, MCP, Ask)"]
    CMD_CTL --> AUTO
    CTL --> AUTO
    CTL --> FS["internal/fs (WorkspaceFs, LocalFs, WinUncWslFs)"]

    UI --> DOC["internal/doc (Buffer Session, LivePreview, Outline, Search)"]
    UI --> WIKI["internal/wiki (Pure-Stdlib Wikilink/Embed/Backlinks/Rename)"]
    UI --> RENDER["internal/render (RenderEngine, Precheck, Degrade & Mermaid)"]
    UI --> FS
    UI --> AUTO

    DOC --> WIKI
    DOC --> PRE["MyGo ui/editor & ui/markdown/parser"]
    RENDER -.-> GOMATH["gomathgo / go-mermaid (Encapsulated)"]
    AUTO -.-> MYGO_AUTO["MyGo plugins/automation"]
```

**包边界硬规则（CI 静态门禁检查）**：
- `internal/fs` **禁止**导入 `mygo/ui`、`internal/doc`、`internal/render`、`internal/ui`。
- `internal/render` **禁止**导入 `internal/fs`、`internal/doc`、MyGo `ui/editor`/`ui/markdown`；对外仅暴露纯字节/值语义产物，不暴露 `*formula.Error`、`*mathsvg.Font` 等第三方包类型。
- `internal/ui` **禁止**直接导入 `os` 文件读写 API、**禁止**导入 `polestorm/gomathgo` 或 `zkrebbekx/go-mermaid`。
- `cmd/spanmd` 在默认构建 tag 下 `go list -deps ./cmd/spanmd` **禁止**包含 `sobek`、`wazero`、`qjs`、`mathjax`、`gotreesitter`。

---

## 4. 核心模块接口与详细设计规格（Types, Signatures & Algorithms）

### 4.1 `internal/fs`（虚拟文件系统与 WSL2 适配）

直接继承 Rust 版 `spanmd-fs` 契约，支持 `LF`、`CRLF` 与逐行混合行尾无损检测：

```go
package fs

import (
	"context"
	"path/filepath"
	"time"
)

type LineEnding string

const (
	LineEndingLF    LineEnding = "LF"
	LineEndingCRLF  LineEnding = "CRLF"
	LineEndingMixed LineEnding = "MIXED" // editor.Buffer 按行保留原状，显式向状态栏上报
)

type ListDirOptions struct {
	MaxDepth   int // 默认 6
	MaxEntries int // 默认 5000
}

type AssetKind uint8

const (
	AssetLocal AssetKind = iota
	AssetDataURI
	AssetExternal
)

type ResolvedAsset struct {
	Kind      AssetKind
	LocalPath string // AssetLocal 时已做归一化/symlink 解析
	RawURI    string // AssetDataURI / AssetExternal
}

type WatchOp uint8

const (
	WatchCreated WatchOp = iota
	WatchModified
	WatchRemoved
)

type WatchEvent struct {
	Path string
	Op   WatchOp
}

// WorkspaceFs 是 UI 与磁盘/WSL2 交互的唯一异步通道（不变量 I3）。
type WorkspaceFs interface {
	NormalizePath(ctx context.Context, path string) string
	Metadata(ctx context.Context, path string) (isDir bool, size int64, err error)
	ReadDocument(ctx context.Context, path string) (content string, ending LineEnding, normalizedPath string, err error)
	WriteDocument(ctx context.Context, path string, content string, expectedEnding LineEnding) error
	ReadBytes(ctx context.Context, path string) ([]byte, error)
	WriteBytes(ctx context.Context, path string, data []byte) error
	// SavePastedImage 将 PNG 写入 <docDir>/assets/paste-<ts>-<hash>.png，返回 (绝对路径, "./assets/...")
	SavePastedImage(ctx context.Context, docPath string, pngBytes []byte) (absPath, relMarkdownLink string, err error)
	ListDir(ctx context.Context, root string, opts ListDirOptions) ([]DirEntry, error)
	ResolveAsset(ctx context.Context, docPath string, rawLink string) (ResolvedAsset, error)
	Rename(ctx context.Context, oldPath, newPath string) error
	Watch(ctx context.Context, path string) (events <-chan WatchEvent, stop func(), err error)
}
```

- **路径清洗与根路径映射**：
  - 所有 Windows 路径剥离 `\\?\` 与 `\\?\UNC\` 扩展前缀，保留 `\\wsl.localhost\<Distro>\` 与 `\\wsl$\<Distro>\` 结构并记录发行版根 `WslRoot`。
  - 当 Markdown 引用根相对路径 `/assets/fig.png` 时：`ResolveAsset` 若检测到文档位于 `\\wsl.localhost\<Distro>\...`，将其映射至 `\\wsl.localhost\<Distro>\assets\fig.png`，禁止落回宿主 `C:\assets\fig.png`。
- **`LocalFs` vs `WinUncWslFs` 监听策略**：
  - 本地磁盘（ext4 / NTFS 本地盘 / APFS）封装 `mygo.WatchFiles`，内置 `Ignore` 规则剪枝 `.git`、`node_modules`、`target`，支持原地写与 `tmp + os.Rename` 原子保存；
  - 经核查 `mygo/internal/windows/watch.go` 基于 `ReadDirectoryChangesW` 会静默丢失 WSL2 9P 事件：凡路径命中 `IsWslUncPath(path)`，自动切至 **`PollWatcher`（默认周期 `750 ms`，支持 `500–1000 ms` 配置，比对活跃标签的 `Size` + `ModTime`）**；枚举发行版经异步 `wsl.exe -l -q` 加 `context.WithTimeout`（2s），禁止冷启动发行版阻塞 UI。

---

### 4.2 `internal/doc`（单一缓冲区引擎与 Live Preview 投影）

```go
package doc

import (
	"github.com/egoist/mygo/ui/editor"
	"github.com/egoist/mygo/ui/markdown/parser"
)

type EditorMode uint8

const (
	ModeRead EditorMode = iota
	ModeSource
	ModeSplit
	ModeLivePreview
)

type DocumentSession struct {
	FilePath   string
	LineEnding string // "LF" | "CRLF" | "MIXED"
	Dirty      bool
	Mode       EditorMode

	Buffer   *editor.Buffer
	State    *editor.State
	AST      *parser.Document // Extensions: parser.Default | parser.ExtDollarMath | parser.ExtFrontmatter
	LastVer  uint64
	Outline  []HeadingItem
}

type LivePreviewProjector interface {
	SyncASTIfNeeded(s *DocumentSession) bool
	Project(s *DocumentSession, sels []editor.Selection, hooks RenderHooks) ProjectionResult
}
```

- **不变量 `I2` 读写契约**：
  - 打开文件后用 `editor.NewBuffer(rawContent)` 承载；MyGo `editor.Buffer` 逐行记录 `lineEnds`，**禁止预先全文 `.Replace("\r\n", "\n")`**。保存时直接使用 `buf.WriteTo` / `buf.String()` 逐行原样写盘；遇到混合行尾保持未修改行零改动。
  - 文件监听器捕获外部修改时，通过 `buf.EditRemote(...)`（先与内存当前内容按行 diff 后打补丁或整段替换）注入变更，保证本地 `CanUndo()` 栈只回滚用户自己的编辑。
- **Live Preview 核心规则与避坑实现**：
  - 使用 `ui/markdown/parser` 的**精确字节跨度**生成 `SetLineStyles`（标题放大、代码块底色）、`SetReplacements`（行内 `**`/`*`/`` ` ``/`$...$` 在光标所在块之外折叠；光标通过 `KeyRight`/`KeyLeft` 原子跨越不被字素切碎）与 `SetBlocks`（块级 `$$...$$`、Mermaid、表格与任务复选框）。
  - **强制定宽表格 Block（避开 Spike 3 `bh=760 px` 坑）**：在 `LivePreview` 的 `editor.Block` 内绘制 Markdown 表格时，**严禁**对单元格 `ui.Text` 设置 `style.Width(0) + style.Grow(1)`；必须使用基于容器有效宽度测算的固定百分比/像素列宽。
  - **表格视图态列宽拖拽 & 2D 跨格选区（`PR-A4`，严守 `I2` 零 HTML `<table>`）**：列宽比例 (`customColRatios`) 仅存 `mountedTableState` 视图态（相邻列和守恒、最小 `48 px`、`<= 6 px` 吸附 `50/50`、双击列缝/Dispatch 等分复位），绝不序列化 HTML `<table>` 或改写缓冲/置脏；经 `RangeSig` 维护显式 2D `TableCellRange`（指针拖选 / `Shift+Click` / `Shift+Arrow`、`Cmd/Ctrl+C` TSV 复制、`Backspace`/`Delete` 原子清空单步撤销、`Insert/Delete Row/Col` 保护表头与分隔行并保持 `LF`/`CRLF`/`MIXED` 行尾）；凡修改挂载块内部子元素布局状态必须经 `RefreshView` 调 `st.Refresh()` 以越过 MyGo `placedByEditor` `flagVirtual` 边界。
  - **纯标准库双向链接 `[[ ]]`、章节嵌入 `![[ ]]`、反链面板与拖放打开（`PR-A5`）**：`internal/wiki` 纯 stdlib 扫描代码块/行内代码之外的 `[[target#heading|alias]]`、`![[target#section]]` 与相对 `.md` 链接；`ExpandForPreview` 无 `[[` 零分配短路，有则展开为可点击 `spanmd-wiki:` 链接与去循环引用块引用章节；`Read`/`Split` 经 `RenderBridge.SetOnLink` + `markdown.Options.OnLink` 支持外链/锚点/跨文档跳转，`LivePreview` 未聚焦块折叠 `[[...]]`/`![[...]]` 并挂可点击 `↗` 徽章；`OutlinePanel` 底部通过共享 `ui.List[previewBlockItem]`（Pitfall 23）展示实时（含未存盘 `WithLive` 叠加）反链与源码行跳转；窗口根节点 `.OnFileDrop` 路由至 `WorkspaceFs`（守恒 `I3`）；`RenameDocument` 先 `WorkspaceFs.Rename`（拒绝覆写已存在文件），再仅替换目标链接 `TargetStart..TargetEnd`（开窗单步撤销、闭盘保留原 `LF`/`CRLF`/`MIXED` 行尾）。
  - **多 Space 隔离、最深路径优先与显式 External 清单（`PR-A6`）**：`WorkspaceModel` 将单 `tabBook`/`chrome` 升级为 `spaceSession` 映射（文件夹原位成 Space 绝不强写欢迎文件，移除仅解绑绝不删盘）；`OpenPath`/`HandleFileDrop` 按最长 `Root` 前缀路由命中已知 Folder Space，未命中且已存在 Folder Space 时归入内置 `"external"` Space（仅展平/监听显式打开的外部文件，严禁扫描或监视 `~/Downloads` 等父目录）；切换 Space 隔离保存/恢复未存盘脏缓冲、Undo 栈、`wikiGraph` 与单活监听器；经 `WorkspaceFs` 读写精简 `v1` `spaces.json`（含 `ConfigDir`），启动仅水合活跃 Space，非活跃 Space 零磁盘读盘直至切入懒加载。
  - **纯 Sidecar 段落书签与原子查找替换（`PR-A7`）**：[`bookmarks.go`](../../internal/ui/bookmarks.go) 以纯 Sidecar `v1` `bookmarks.json`（经 `WorkspaceFs` + `ConfigDir("spanmd")` / `SPANMD_BOOKMARKS_FILE` 读写，严守 `I2` 绝不向 `.md` 写入 HTML 注释/锚点且不置脏 `.md`，自动化进程默认禁写）持久化段落书签；编辑/重载/`JumpToBookmark` 按 80 rune 空白折叠摘录 (`NormalizeBookmarkExcerpt`) 最近邻重绑定行号，`RenameDocument` 同步迁移 `DocPath`；`OutlinePanel` 顶部以稳态 Key (`outline.bookmark.toggle`、`outline.bookmarks` 复用共享 `ui.List[previewBlockItem]` 守 Pitfall 23) 展示当前文档书签并支持 `Read` 态切换/跳转/删除（绑定 `Cmd/Ctrl+Alt+B`）；`SearchBar` 在可编辑态经 `ui.Show` 展开第二行 Replace 工具条（保持 `ModeRead` 单行 `40px` 高度不变），`ReplaceCurrentMatch` / `ReplaceAllMatches` 通过 `sess.ApplyEdit` / `sess.ApplyEdits` 走单步 `Buffer.Transact` 原子撤销并无损保留 `LF`/`CRLF`/`MIXED` 行尾。
  - **双向滚动同步**：`Split` 模式下由 `parser.Document` 各块 `Start/End` 字节偏移与视口行号建立单调映射，驱动源窗与预览窗双向同步定位。

---

### 4.3 `internal/render`（公式 4 级降级管线、Mermaid 与缓存）

#### A. 对外接口契约（隔离底层库，支持无损切换 Plan B）

```go
package render

import (
	"context"
	"time"
)

type Tier uint8

const (
	TierDirect        Tier = iota // Tier 0: gomathgo 原生直出
	TierDegradeRender             // Tier 1: 预处理 / CJK 槽位 <text> 注入 / \tag 剥离
	TierSourcePill                // Tier 2: 化学式 \ce / 绘图等保留可读源码胶囊
	TierErrorCard                 // Tier 3: 语法错误诊断卡片
)

type PrecheckReason uint16

const (
	ReasonNone             PrecheckReason = 0
	ReasonNonASCII         PrecheckReason = 1 << 0
	ReasonTag              PrecheckReason = 1 << 1
	ReasonUnsupportedColor PrecheckReason = 1 << 2
	ReasonWrapperMacro     PrecheckReason = 1 << 3
	ReasonSemanticDSL      PrecheckReason = 1 << 4
	ReasonEmptyInput       PrecheckReason = 1 << 5
)

type RenderMethod string

const (
	MethodGoMathGoDirect  RenderMethod = "gomathgo-direct"
	MethodGoMathGoSlotSVG RenderMethod = "gomathgo+cjk-slot-text"
	MethodGoMathGoRewrite RenderMethod = "gomathgo+macro-rewrite"
	MethodSourcePill      RenderMethod = "degrade-source-pill"
	MethodErrorCard       RenderMethod = "degrade-error-card"
	MethodPlanBSobek      RenderMethod = "mathjax-sobek-purego" // 仅 Plan B 构建标签启用
)

// TextMeasureFunc 由 UI 宿主注入（包装 ui.Current().ShapeText）；离线单测或异步冷预热传 nil 则回退静态估算表。
type TextMeasureFunc func(text string, bold, italic, mono bool) (widthEm float64, ok bool)

type MathRequest struct {
	LaTeX       string
	Display     bool
	FontSizePx  float32
	MeasureText TextMeasureFunc
}

type MathMetrics struct {
	WidthEm  float64
	HeightEm float64 // Ascent above baseline
	DepthEm  float64 // Descent below baseline
	Display  bool
}

type MathArtifact struct {
	Tier           Tier
	Reason         PrecheckReason
	Method         RenderMethod
	SVG            []byte   // 仅 TierDirect / TierDegradeRender 非空（fill 仍为 currentColor 或多色 hex）
	HasTextElement bool     // 若为 true（如含 CJK <text>），严禁进 Icon()
	RowTags        []string // \tag{1} / 多行 align 拆出的标签序列，空行占位 ""
	DegradeNotes   []string // 剥离装饰宏/未知色的面向用户提示
	Metrics        MathMetrics
	RawLaTeX       string
	ErrorCode      string
	ErrorDetail    string
	Duration       time.Duration
	CacheHit       bool
}

type DiagramArtifact struct {
	SVG        []byte
	WidthPx    float32
	HeightPx   float32
	IsFallback bool // 语法错误等降级为源码显示
	ErrorMsg   string
	Duration   time.Duration
}

type RenderEngine interface {
	RenderMath(ctx context.Context, req MathRequest) (*MathArtifact, error)
	RenderMermaid(ctx context.Context, src string, dark bool) (*DiagramArtifact, error)
	Close() error
}

// WithExplicitColor 在不依赖 MyGo imageCurrent 机制下把 fill="currentColor" 显式转为主题前景色，
// 保留 \textcolor 产生的其他明确 hex 色彩（如 #ff6b6b），彻底规避暗色退黑与 Painter.Icon 死锁。
func WithExplicitColor(svgBytes []byte, fgHex string) []byte
```

#### B. 确定性预检与 4 级路由决策表（`Precheck`）

`Precheck(latex string)` 必须保持**单遍字节/rune 扫描、零正则、ASCII 快路径 `0 allocs/op`**：

| 级别 | 触发条件（精确匹配规则） | 实测耗时（i5-9300H） | 处理逻辑 |
| :--- | :--- | ---: | :--- |
| **`TierDirect`（Tier 0）** | 全部字节 `< 0x80`，且不含下列 Tier 1/2 命令<br>*（明确包含原生支持的 `\boxed`、`\cancel`、`\cancelto`、`\bm`、`\boldsymbol`、`\begin{aligned/align/pmatrix}` 与 xcolor 闭集命名色 `\textcolor{red}`）* | 预检 `12.70–108.3 ns` (`0 allocs`)；渲染 `~73–230 µs` | 直调 `mathsvg.FromLaTeX`；仅当运行期报出未预料结构错时转 Tier 3，能力边界错转 Tier 2 |
| **`TierDegradeRender`（Tier 1）** | ① 含需要字形回退的 non-ASCII 码位（排除 STIX 已内置的希腊字母 `U+0370..03FF` 与数学算符 `U+2000..2BFF`）；<br>② `\tag`、`\tag*`、`\label`、`\nonumber`、`\notag`、`\eqref`、`\ref`；<br>③ `\textcolor` / `\color` 带 `[model]`、`#hex` 或闭集外未知色名；<br>④ 装饰宏 `\colorbox`、`\fcolorbox`、`\href`、`\url`、`\class`、`\htmlClass`、`\cssId`、`\style`、`\substack`、`\sout`、`\uline`、`\smash` | 预检 `29–35 ns` (`0 allocs`)；渲染 `~72–564 µs` | 进入下方 4 遍式无 JS 降级流水线 |
| **`TierSourcePill`（Tier 2）** | 领域 DSL：`\ce{...}`、`\pu{...}`、`\begin{tikzpicture|CD|xymatrix|pgfpicture|circuitikz}`；或 Tier 0/1 执行报出能力边界错（`ErrUnknownCommand`、`ErrUnknownEnvironment`、`ErrUnsupportedCharacter`、`ErrInvalidArgument`、`ErrMissingGlyph`、`ErrUnsupportedElement`） | 预检 `5.28 ns`；端到端 `~366 ns` | 块级返回中性深蓝灰源码胶囊（保留原式）；行内由 `markdown.View` 自动退回源文本 `$...$` |
| **`TierErrorCard`（Tier 3）** | 空白输入或结构性语法错误（`ErrUnbalancedBraces`、`ErrUnbalancedDelimiters`、`ErrUnbalancedEnvironment`、`ErrInvalidDelimiter`、`ErrMissingArgument`、`ErrDoubleSuperscript/Subscript`、`ErrMisplacedLimits/Alignment`、`ErrInputTooLong`、`ErrNestingTooDeep`） | `~2.17–10 µs` | 块级展示暗红边框报错卡 + 原文；行内退回源文本（防打字未闭合 `$` 期间触发错误抖动） |

#### C. Tier 1 四步确定性降级算法（Slot-Anchored SVG `<text>` Injection）

```mermaid
flowchart LR
    P1["Pass 1: 无状态提取 \\tag/\\tag*, 重写 #hex 哨兵色, 剥离 \\colorbox 等装饰宏"] --> P2["Pass 2: 提取 non-ASCII 片段为 \\text{ZZSPMDkZZ} 并测算 Slot 宽 (ShapeText + 0.25em 尾空格补偿)"]
    P2 --> F["formula.MathML 生成 MathML Core AST"]
    F --> P3["Pass 3: 将 mtext 哨兵替换为 mstyle[mathcolor=#faXXXX] + mrow[overline] + mspace, 并还原真实 #hex"]
    P3 --> M["mathsvg.FromMathML 排版 (保持 aligned &= / 分式 / 下标缩放)"]
    M --> P4["Pass 4: 识别 rect[fill=#faXXXX], 反算 scale 与 baselineY, 原位注入 Y-down svg:text"]
```

关键数学与实现不变式（已在 Spike 6 验证）：
1. **无状态标签提取**：每调用重置局部分配表；在 `align/aligned/split/gathered` 中跨 `\\` 计数 `rowIndex`，生成 `RowTags` 交由 UI 原生右对齐绘制，重复渲染严格幂等。
2. **颜色哨兵透传**：遇到 `\textcolor{#ff6b6b}{...}` 或 `{\color[RGB]{...}}` 时，从未出现于源码中的 `gomathgo` 闭集色池（`Purple=#8c24ff`, `Violet=#361fff`, ...）分配哨兵名传入 `formula.MathML`，再在 Pass 3 将 `mathcolor="#8c24ff"` 还原为 `#ff6b6b` 喂给支持 `#rrggbb` 的 `mathsvg.FromMathML`。不支持的命名色与 `\colorbox`/`\href`/`\sout` 则**剥离外壳、递归保留主体**，并将剥离条目记入 `DegradeNotes`。
3. **`ShapeText` 尾空格补偿**：UI 上下文测宽时，因 MyGo `ShapeText` 会修剪末尾空格，凡文本以 `' '` 或 `'\u00A0'` 结尾时对槽位宽统一补偿 **`+0.25em`**（`slotWidthEm = mw*0.90 + 0.05 + 0.25`），保障 `\text{速度 } v` 等中英混排呼吸感，离线回退表采用 East-Asian-Width 估算。
4. **外层 `<mstyle>` 包裹规则（必守）**：因 `gomathgo/internal/layout/layout.go:288` 用父上下文 `c.color` 绘制 `<mrow style="...">`，槽位着色必须写成：
   `<mstyle mathcolor="#faXXXX"><mrow style="border-top:0.05em solid;padding-top:0.1em"><mspace width="<W>em" height="0.6500em" depth="0.1800em"/></mrow></mstyle>`；
   对应 `mathsvg` SVG 中产出 `<rect x="X" y="Y" width="W" height="H" fill="#faXXXX"/>`，Pass 4 按 **`scale = H / 50.0`** 与 **`baselineY = Y + 800.0 * scale`** 原位替换为 Y-down `<text font-size="900*scale" font-family="sans-serif|monospace" xml:space="preserve">`，并标记 `HasTextElement = true`。

#### D. 缓存、并发与 Plan B 插槽
- **无指针字节 LRU 缓存**：键为 `(sha256(latex), display)`（含宿主测宽时可附带字体尺度版本；主题颜色切换由 `RenderBridge` 在 `WithExplicitColor` 后按 `(hash, display, fgHex)` 缓存 `*ui.SVG`，避免重复重编译 LaTeX）。容量固定上限 **512 条**，只保存值与 `[]byte` 以最小化 Go GC 扫描开销。
- **Plan B 预留插槽**：`math_sobek_planb.go` 仅通过 `//go:build math_sobek_planb` 编译，实现相同 `MathEngine` 接口，按第 8 节触发条件启用。

---

### 4.4 `internal/ui` 与 `cmd/spanmd`（视图壳、Action 映射、排版与绘制桥）

#### A. 关键工程子组件职责
1. **`ThemeTypography`（不变量 `I5`）**：集中提供 `ProseFont()`、`MonoFont()`、`BaseFontSize()`、`CodeFontSize()`，供 `markdown.Theme`、`editor.State` 与菜单构建读取；任何业务 view 不得写死字体字符串。
2. **`EditorController`（防选区静默坑）**：统一包装对 `*editor.State` 的全部操作。**规定**：凡程序化更改光标/选区（如打开文件恢复光标、搜索跳转 `NextMatch`、大纲跳转、`livepreview` 折叠定位），一律走 `ctrl.SelectAndRefresh(start, end)`（内部强绑定 `st.Select(...)` + `st.Refresh()`），严禁单独调用 `st.Select(...)`。
3. **`RenderBridge`（防死锁与退黑唯一出口，不变量 `I6`）**：
   - 集中管理限容 `*ui.SVG` 句柄 LRU（建议上限 256 个已光栅化图标句柄，超限逐出，防止 MyGo 显存/纹理池无界上涨）。
   - 行内公式构建 `markdown.InlineObject{Width: float32(m.WidthEm)*size, Height: float32(m.HeightEm)*size, Depth: float32(m.DepthEm)*size, Draw: ...}`，内调 `p.Image(expSVG, r, ui.Contain)`（**绝不用 `p.Icon`**）。
   - 块级公式呈现 4 态：
     - `TierDirect` / `TierDegradeRender` 无标签：居中深色卡片内 `ui.Image(expSVG)`；
     - 含 `RowTags`（`\tag`）：3 列对称 `ui.Row` —— 左 `Grow(1).Basis(0)` 占位 + 中居中公式 `ui.Image` + 右 `Grow(1).Basis(0).Align(End).Justify(SpaceAround).Height(h)` 放原生 `ui.Text(tag)`（保证公式绝对居中且标签靠右对齐）；如有 `DegradeNotes`，在卡片底部附 1 行小号柔和提示；
     - `TierSourcePill`：中性深蓝灰圆角胶囊（标明 `[扩展语法 · 原文保留展示]` + 等宽原始 TeX）；
     - `TierErrorCard`：暗红边框诊断卡片（错误码 + 行列明细 + 原码）。
4. **全局快捷键防丢焦规范**：由于 `ui.Dynamic` 在 `Split` / `Read` / `LivePreview` 间切换会卸载原持有焦点的子视图，所有全局窗口级 `Action`（如 `Ctrl/Cmd+Shift+E` 切模式、`Ctrl/Cmd+1..4`、`Ctrl/Cmd+S`、`Ctrl/Cmd+F`、`Ctrl/Cmd+Shift+B/O`、`Ctrl/Cmd+Shift+R` 强制重绘）必须挂载于 **Window / 应用菜单栏（Menu Shortcuts）或根容器降级捕获**，同时各模式根包装盒切换后主动 `.Focus()`。

#### B. 与 Rust M1–M3 100% 对等的 `Action` 与快捷键总表

与已归档的 [`archive/rust-gpui/crates/spanmd-app/src/actions.rs`](../../archive/rust-gpui/crates/spanmd-app/src/actions.rs) 严格对齐：

| Action / IPC 名称 | Linux / Windows 快捷键 | macOS 快捷键 | 作用域 | 说明 |
| :--- | :--- | :--- | :--- | :--- |
| `editor.cycle_mode` | `Ctrl+Shift+E` | `Cmd+Shift+E` / `Ctrl+Shift+E` | 全局 | 按 `Read -> Source -> Split -> LivePreview` 循环 |
| `editor.mode.{read,source,split,live_preview}` | `Ctrl+1` / `Ctrl+2` / `Ctrl+3` / `Ctrl+4` | `Cmd+1..4` | 全局 | 直达四种模式 |
| `file.open_dialog` / `editor.save` / `document.reload` | `Ctrl+O` / `Ctrl+S` / `Ctrl+R` (`F5`) | `Cmd+O` / `Cmd+S` / `Cmd+R` | 全局 | 全走 `WorkspaceFs` 异步通道 |
| `search.find` / `search.next` / `search.prev` / `search.close` | `Ctrl+F` / `F3` / `Shift+F3` / `Esc` | `Cmd+F` / `Cmd+G` / `Cmd+Shift+G` / `Esc` | 全局/搜索栏 | 驱动文档查找条并跳转选区 |
| `workspace.toggle_sidebar` / `workspace.toggle_outline` | `Ctrl+Shift+B` (`Ctrl+B` 非编辑态) / `Ctrl+Shift+O` | `Cmd+Shift+B` / `Cmd+Shift+O` | 全局 | 开关侧栏文件树 / 大纲树 |
| `pane.toggle_split` / `tabs.{next,prev,close}` | `Ctrl+\` / `Ctrl+(Shift)+Tab` / `Ctrl+W` | `Cmd+\` / `Ctrl+(Shift)+Tab` / `Cmd+W` | 全局 | 分屏与多标签切换 |
| `outline.jump_next` / `outline.jump_prev` | `Alt+PageDown` / `Alt+PageUp` | `Alt+PageDown` / `Alt+PageUp` | 全局 | 标题大纲上下节跳转 |
| `editor.move_lines_up` / `editor.move_lines_down` | `Alt+Up` / `Alt+Down` | `Alt+Up` / `Alt+Down` | `EditorCanvas` | 行/块上下移动（含 IME 预编辑守卫及 LivePreview 表头/原子块保护） |
| `window.force_repaint` | `Ctrl+Shift+R` | `Cmd+Shift+R` | 全局 | 破除后台隐藏工作区帧节流（调用窗口重绘 / `Settle()`） |
| `doc.{read,outline,apply_edit}` / `workspace.info` | （仅 `SPANMD_SOCK` IPC / `spmdctl`） | 同左 | IPC / `EditorCanvas` | 供 `spmdctl mcp` / `ask` 读取活动/打开缓冲（含 `sha256`/行号大纲）、查询工作区打开页签，并在可编辑模式下以单步撤销原子应用改写（保 `I2` 行尾） |
| `editor.{undo,redo,bold,italic,inline_code,paste}` | `Ctrl+Z`, `Ctrl+Shift+Z`/`Y`, `Ctrl+B/I/E`, `Ctrl+V` | `Cmd+...` | `EditorCanvas` | `Ctrl+B` 编辑聚焦时覆盖为加粗；`Ctrl+V` 检出 `transfer.PNG` 时调 `WorkspaceFs.SavePastedImage` 落盘插链 |
| `editor.table.{insert_row_below,delete_row,insert_col_right,delete_col,reset_col_widths}` | 交互 toolbar / `Dispatch`；表格选区 `Cmd/Ctrl+C` (TSV)、`Backspace`/`Delete`、列缝拖拽/双击 | 同左 | `EditorCanvas` / `LivePreview` 表格 | 行列增删与 2D 跨格批量清空均走单步撤销并保护表头/分隔行；列宽拖拽/等分仅存视图态，零 HTML `<table>`（守恒 `I2`） |
| `wiki.open_link:<dest>` / `wiki.backlinks` / `wiki.rename:<json>` | Read/Split `OnLink`、LivePreview `↗`、Outline Backlinks 点击 / 窗口 `OnFileDrop` / `Dispatch` | 同左 | 全局 / `Read`/`Split`/`LivePreview`/`OutlinePanel` | 只读允许（`RequiresEditableMode=false`）；`OpenLink` 路由锚点/外链/`spanmd-wiki:` 与相对 `.md`；`RenameDocument` 经 `WorkspaceFs.Rename` + 目标切片无损替换（开窗单步撤销、闭盘保真行尾） |
| `space.{add,switch,remove}:<arg>` / `space.list` | Sidebar 顶部 Space 切换条（`sidebar.space.*`）/ `Dispatch` / CLI `spaces.json`（`ConfigDir`） | 同左 | 全局 / `WorkspaceSidebar` | 全组只读放行（`RequiresEditableMode=false`）；Folder-as-Space、最深目录空间优先 + 显式 `"external"`（绝不扫父目录）、切出保留脏缓冲/Undo、卸载不删盘、`v1` 配置懒加载 |
| `bookmark.toggle` / `bookmark.{jump,remove}:<id>` / `bookmark.list` | `Ctrl+Alt+B` / `OutlinePanel` `★`/`×` / `Dispatch` | `Cmd+Alt+B` / `OutlinePanel` / `Dispatch` | 全局 / `OutlinePanel` | 只读放行（`RequiresEditableMode=false`）；纯 Sidecar `bookmarks.json`（`ConfigDir`）零 `.md` 修改，支持 80 rune 摘录重绑定与改名迁移 |
| `search.replace_text:<text>` / `search.replace` / `search.replace_all` | `SearchBar` 替换输入框、`Enter`/`Shift+Enter` / 按钮 / `Dispatch` | 同左 | `SearchBar`（仅可编辑态） | `replace` / `replace_all` 受 `RequiresEditableMode=true` 保护；单步 `Buffer.Transact` 撤销并保真 `LF`/`CRLF`/`MIXED` 行尾 |

---

### 4.5 `internal/automation` 与 `cmd/spmdctl`（可自省语义桥）

- **标准 `SemanticId`（沿用 `SPEC.md` + `crates/spanmd-automation` 全集）**：
  - `workspace.sidebar`、`workspace.outline`、`tabs.bar`、`editor.canvas`、`editor.mode_badge`、`statusbar.root`、`editor.source_pane`、`editor.preview_pane`、`editor.active_block`。
  - 以上关键组件在 MyGo 构建阶段必须绑定 `.Key(<SemanticID>)` 与语义 `.Role(...)`。
- **`spmdctl` & `internal/ctl` 协议/工具契约（`PR-A3`）**：
  - `spmdctl` 对外保留 `ping`、`state`、`bounds [semantic_id]`、`action <name>` 及可选 `capture <out.png>` 子命令；并统一承载 `mcp`（stdio 双帧 JSON-RPC：同时自动探测 `NDJSON` 与 `Content-Length`）、`ask`（OpenAI/Anthropic 兼容 + `--dry-run` 本地检索）、`tools`、`search` 与 `read`（共享单一真源 `ToolRegistry` 16 工具，严格禁用 `mygo/ui`/`gomathgo`/`go-mermaid`）；
  - `automation.SendRequest` 经 `DialError`/`IsDialError` 区分未连接与已建连断线：仅在 `IsDialError` 时安全降级至 `internal/fs.WorkspaceFs`（守恒 `I3`/`I2`），已建连则绝不静默降级写盘防脑裂；
  - `automation.Bridge` 将 MyGo `plugins/automation` 运行时暴露的元素边界、文本值与焦点树实时聚合为与 Rust 版兼容的 `AppStateSnapshot` JSON（含 `window_title`, `active_file`, `line_ending`, `editor_mode`, `cursor_line`, `cursor_col`, `block_count`, `dirty`, `frame_seq`, `open_tabs`, `outline_count`, `scroll_offset_y`, `search_*`, `can_undo/can_redo`, `active_block_index`, `last_error`）；
  - 当接收 `spmdctl action window.force_repaint` 时，触发 `automation` 树级同步 `Settle()` 与画布重画标记，保证隐藏工作区下的 `hypruse screenshot` / `capture` 拿到最新帧（规避 Spike 3 坑 3）。

---

## 5. 性能、体积与内存硬指标预算（SLA Budgets）

以下指标均锚定 Spike 1–6 同机实测值并预留合理工程余量，作为 CI 与阶段评审的**一票否决门槛**：

| 指标项 | Spike 实测基准 | **规格硬上限 / SLA 预算** | 测量条件 |
| :--- | :--- | :--- | :--- |
| **`linux/amd64` 二进制体积** | `16.44 MiB` (`17,236,231 B`) | **`<= 30.00 MiB`**（2026-12-13 用户决策从 `18.00 MiB` 放宽至 `30 MiB` 天花板，仍保留 Pitfall 23 瘦身纪律） | `CGO_ENABLED=0 -trimpath -ldflags="-s -w"` |
| **`windows/amd64` 二进制体积** | `17.22 MiB` (`18,054,144 B`) | **`<= 31.50 MiB`**（2026-12-13 等比放宽） | 同上 |
| **`darwin/arm64` 二进制体积** | `15.41 MiB` (`16,153,922 B`) | **`<= 28.50 MiB`**（2026-12-13 等比放宽） | 同上 |
| **`Precheck` 纯 ASCII 预检开销** | `12.70–108.3 ns/op`，`0 allocs` | **`<= 200 ns/op` 且严格 `0 B/op, 0 allocs/op`** | `go test -bench` |
| **直出纯 ASCII 公式渲染 (`E=mc^2` / `\sum`)** | `73.28 µs` / `168.50 µs` | **`<= 300 µs/op`** | 无缓存单次实测 |
| **Tier 1 CJK 槽位 / `\tag` / `aligned` 渲染** | `71.81–564.14 µs` | **单行 `<= 500 µs/op`；多行 `aligned <= 1.5 ms/op`** | 无缓存单次实测 |
| **缓存命中延迟** | `311.4 ns/op` (`1 alloc`) | **`<= 1 µs/op`** | LRU Hit |
| **200 KB Markdown 解析与增量刷新** | 冷 `3.515 ms`，中段 `0.515 ms` (`5 allocs`) | **冷开 `<= 5 ms`；中段增量 `<= 1 ms` (`<= 10 allocs`)** | 200 KB 中英混合文档 |
| **UI 稳态无 GC 帧耗时** | `1.1–4.8 ms`（首帧 GC `145.3 ms`） | **稳态无 GC 帧 `<= 8.3 ms` (120 Hz)** | Hyprland `MYGO_FRAME_STATS=all` |
| **渲染核心进程内存 (`degrade-bench`)** | 跑完全套语料 `12.42–12.47 MiB RSS`；初始化 `1.23–1.33 ms` | **`degrade-bench` `VmRSS <= 20 MiB`；冷初始化 `<= 5 ms`（0 JS VM）** | `/proc/self/status` `VmRSS` |

---

## 6. 强制规避的框架坑位清单（Mandatory Pitfall Guardrails）

全量工程开发与 Code Review 必须逐条对照下列 Spike 期已定位的 6 项一线坑位：

| # | 现象与触发条件 | 一手根因定位 | 强制工程规避规范 | 回归测试护栏 |
| :-: | :--- | :--- | :--- | :--- |
| **1** | 含 `<text>` 的 SVG（中文公式 / Mermaid）调用 `ui.Icon` / `p.Icon` **永久卡死** | `mygo/ui/image.go:826` (`Painter.Icon`) 在 `sys.Mask(...)` 持有 `text.System.mu` 期间回调 `doc.Draw -> svgFonts.Measure -> text.System.Shape` 重入自锁 | 违反不变量 `I6` 即编译/CI 门禁拦截；全项目封禁对 `<text>` SVG 调用 `Icon` | `TestNoDeadlock` 配 `15s` 超时看门狗必跑全量含 `<text>` SVG |
| **2** | 自定义 `Draw` 内直接 `p.Image(currentColorSVG, ...)` 在暗色主题**纯黑隐身** | `mygo/ui/image.go:410` 仅声明式 `ui.Image` 会填充 `p.imageCurrent`；同文档二次着色还会互相覆盖 `e.pictures` | 统一经 `WithExplicitColor(svg, fgHex)` 显式化 `fill` 并按 `(hash, display, fgHex)` 分缓存 | 无头暗色测试校验前景亮像素与 `#ff6b6b` 红像素 `> 0` |
| **3** | 代码调用 `st.Select(...)` 后 `LivePreview` / `Effect` 毫无反应 | `mygo@v1.0.0-beta.10` `editor.State.Select` 不触发 `ed.update()` / `notifyChanges()` | 禁止直接调 `st.Select`，一律经 `EditorController.SelectAndRefresh()` 紧跟 `st.Refresh()` | `LivePreview` 与大纲跳转单测验证选区变更后立即折叠/展开 |
| **4** | `editor.Block` 内嵌表格若用 `s.Width(0) + s.Grow(1)` 高度膨胀至 **760 px** | `editor.Block` 以 `MeasureWithin(p.rect.W, 1e30)` 测高导致零基础宽表格纵向折叠换行 | 表格 Block 严格采用基于容器可用宽的固定均分/实测列宽 | 表格高度回归断言接近 `markdown.View` 原生高度（`~100–130 px`） |
| **5** | `ui.Dynamic` 切视图丢全局快捷键；隐藏 Hyprland 工作区 `idle` 停止推送帧回调 | `Dynamic` 销毁获焦子控件导致窗口根接收不到 `OnKey`；后台工作区无 VSync 返回 `present 0.0` | 全局快捷键绑在 Window 菜单 + 切模式重夺焦点；截图/状态断言走 `automation.Settle()` / `window.force_repaint` | L2/L3 连续切换 `Split -> Read -> LivePreview -> Split` 闭环验收 |
| **6** | `ui.Context.ShapeText("速度 ", ...)` 吃掉尾空格导致 CJK 紧贴变量；`<mrow style="border-top:...">` 内设 `mathcolor` 失效 | `ShapeText` 默认修剪末尾空白；`gomathgo/internal/layout/layout.go:288` 装饰矩形取外层上下文色 `c.color` | 尾空格片段强制 `+0.25em` 槽位补偿；Pass 3 必须外包 `<mstyle mathcolor="#faXXXX">` | `\text{速度 } v` 截图目检空格呼吸感 + `\textcolor{#ff6b6b}{\text{重点}}` 红字断言 |

---

## 7. 分阶段里程碑、三层测试金字塔与验收门禁（Phases G1–G4）

### 7.1 三层自动化验收体系

| 层级 | 技术栈与工具 | 执行速度 | 核心覆盖内容 |
| :--- | :--- | :--- | :--- |
| **L1：进程内与无头 GPU 基准测试** | `CGO_ENABLED=0 go test ./...` + `ui.NewTesterWith(..., ui.TesterOptions{Dark: true})` | 秒级、全平台 CI | `WorkspaceFs`（含 `LF/CRLF`、symlink、`.gitignore`）、`Precheck` 零分配基准、4 级降级与 `0.00 px` 基线断言、暗色像素与 15s 防死锁看门狗、`LivePreview` 按键步进 |
| **L2：语义树与 `spmdctl` IPC 自省** | `spmdctl` / MyGo `plugins/automation` (`MYGO_AUTOMATION`) | 毫秒~百毫秒 | `SemanticId` 非零边界、`AppStateSnapshot`（文件名、行尾、行列、脏位、`frame_seq`）、无头 Action 触发 `mode` 切换/大纲跳转/`Settle()` |
| **L3：实机合成器与端到端脚本** | `hypruse` (Linux Hyprland 后台工作区 `99..90`) + Win11/WSL2 & macOS 真机（G3） | 数秒 | `xwayland: false`、`class == "spanmd"`、Vulkan DMA-BUF、`hypruse keyboard` + `window.force_repaint` + 实拍截图视觉审校 |

### 7.2 分阶段实施路线与准入/准出标准（对应 Rust `SPEC.md` `M1`–`M4` 对等对齐）

#### Phase G1：纯净骨架、`internal/fs` 与 `internal/render`（当前准入目标）
- **范围**：在仓库根目录初始化 `go.mod` 与 CI `CGO_ENABLED=0` 交叉构建/依赖纯净门禁；完整实现 `internal/fs`（平移 [`archive/rust-gpui/crates/spanmd-fs/tests/integration.rs`](../../archive/rust-gpui/crates/spanmd-fs/tests/integration.rs) 全部测试用例 + `PollWatcher` 单测）；完整实现 `internal/render`（`RenderEngine` + `Precheck` + 4 级公式降级 + `go-mermaid` + `ByteLRU`）与 L1 暗色视觉回归集。
- **明确不做的边界**：不建空壳业务界面、不引入 `sobek`/Wasm、不动 [`archive/rust-gpui/`](../../archive/rust-gpui/README.md) 归档代码。
- **退出门槛**：三端 `CGO_ENABLED=0` 编译体积达标第 5 节 SLA；`go list -deps` 零禁用依赖；`internal/fs` 与 `internal/render` 全量 L1 测试与基准达标。

#### Phase G2：原生桌面壳、Read 查看器、Live Preview 与编辑闭环（对标 Rust M1 + M2 + M3）
- **范围**：落地 `internal/doc`（`DocumentSession`、`LivePreview` 定宽表投影、大纲/搜索、双向滚动同步）、`internal/automation` + `spmdctl` 与 `internal/ui`（侧栏文件树、多标签、分屏、四模切换、状态栏、`EditorController`、`RenderBridge`、**系统剪贴板 PNG 粘贴落盘 `./assets/` 的隔离闭环测试**）。
- **退出门槛**：通过 L1/L2 全量测试；完成所有 M1–M3 功能对等检查；剪贴板 PNG 写入/读取/插链在隔离测试环境实测通过（补齐调研 §9.4 未验证项 #3）。

#### Phase G3：Hyprland 实机 E2E 与 Windows 11 + WSL2 / macOS 跨端真机验收（对标 Rust M1/M3 L3 + M4）
- **范围**：基于 `hypruse` + `spmdctl` 重建 `verify-m1/m2/m3-hypruse.sh` 等效 L3 脚本；完成调研报告 §9.4 列出的真机缺口实测：
  1. Linux Hyprland 真机 `fcitx5` 中文候选框光标坐标跟随与多屏异构 DPI 缩放；
  2. **Windows 11 + WSL2 真机**：`Win32 + D3D + DirectWrite` 字体对比、`wsl.exe -l -q` 冷启发行版枚举、`\\wsl.localhost\<Distro>\` 根相对图片解析、`PollWatcher` 跨 9P 外部热重载、`LF` 写回保真；
  3. **macOS (`darwin/arm64`) 真机**：Metal + CoreText 渲染、Cmd 快捷键与中文输入验证。
- **退出门槛**：三端真机 M1–M4 验收用例 100% 绿灯；**仅在此刻起方可评估 Rust 仓库归档**。

#### Phase G4：性能压测加固与 Plan B 阈值持续观测
- **范围**：补齐调研 §9.4 未验证项 #5 —— **200 KB+ 真实长文档（含密集公式与 Mermaid）高频率编辑+滚动的 GC 停顿与显存池长稳压测**；调优 `*ui.SVG` 句柄淘汰策略并持续监测生产语料中 Tier 2 源码胶囊命中率。

---

## 8. v1 体验边界声明与 Plan B 演进契约（Trade-offs & Evolution）

本规格书生效后，v1 默认构建明确接受调研报告 [`mygo-pure-go-spike-report.md`](../research/mygo-pure-go-spike-report.md) 第 8.5 节实测界定的体验折中：
1. `\ce{...}` / `\pu{...}` 化学式及 `tikzpicture` / `CD` 绘图显示为中性可读源码胶囊；
2. 不等高多行 `\begin{align}` 含多枚 `\tag` 时，右侧 `ui.Text` 均匀行间分布可能带来 `2–6 px` 垂直对齐微差；
3. 纯后台无 UI `Context` 离线测宽在极少数混排标点下存在 `~1–3 px` 宽距余量差；
4. 闭集外自定义宏色名与 `\colorbox`/`\href`/`\sout`/`\uline` 剥离外壳保留文本并附提示；
5. 自定义 `\newcommand`/`\def` 与跨公式 `\eqref` 锚点跳转不展开。

### 启用 `sobek + MathJax`（`//go:build math_sobek_planb`）或替换引擎的唯一协议
`internal/ui`、`internal/doc` 与 `internal/fs` 在代码结构上**永不感知公式渲染实现**。当真实工程满足以下任一量化条件时，仅需通过 `RenderEngine` 实现替换或可选特性包启用 Plan B：
- **语料触发**：目标文档集落入 `TierSourcePill`（非语法错误）的公式占比 **> 5%–8%**；
- **反馈触发**：用户围绕宏兼容/化学式/多行标签精确度的高票诉求连续 **>= 2 个迭代周期**位居前列；
- **生态触发**：社区出现可离线内嵌、栈深 ≥ 512 KiB 且静态增量 **`<= 2–3 MiB`** 的纯 WASI / 纯 Go TeX 渲染产物。
