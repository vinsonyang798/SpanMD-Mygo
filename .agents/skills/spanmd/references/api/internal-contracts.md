# 内部模块核心 Go 接口与自动化契约

> 权威来源：[`SPEC-MYGO.md` §4](../../../../../docs/spec/SPEC-MYGO.md#L126-L430)

## 1. `internal/fs`：`WorkspaceFs`（不变量 `I3`）

```go
package fs

import "context"

type LineEnding string

const (
	LineEndingLF    LineEnding = "LF"
	LineEndingCRLF  LineEnding = "CRLF"
	LineEndingMixed LineEnding = "MIXED" // editor.Buffer 按行原样保留并上报状态栏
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
	LocalPath string // 已做归一化 / WSL 根映射 / symlink 解析
	RawURI    string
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

// WorkspaceFs 是 UI 与磁盘 / WSL2 交互的唯一异步边界。
type WorkspaceFs interface {
	NormalizePath(ctx context.Context, path string) string
	Metadata(ctx context.Context, path string) (isDir bool, size int64, err error)
	ReadDocument(ctx context.Context, path string) (content string, ending LineEnding, normalizedPath string, err error)
	WriteDocument(ctx context.Context, path string, content string, expectedEnding LineEnding) error
	ReadBytes(ctx context.Context, path string) ([]byte, error)
	WriteBytes(ctx context.Context, path string, data []byte) error
	SavePastedImage(ctx context.Context, docPath string, pngBytes []byte) (absPath, relMarkdownLink string, err error)
	ListDir(ctx context.Context, root string, opts ListDirOptions) ([]DirEntry, error)
	ResolveAsset(ctx context.Context, docPath string, rawLink string) (ResolvedAsset, error)
	Watch(ctx context.Context, path string) (events <-chan WatchEvent, stop func(), err error)
}
```

- **已落地实现（`PR-02`）**：
  - 源码目录：`internal/fs/{types,line_ending,path,gitignore,local,wsl,poll_watcher}.go`，测试 `fs_test.go`、`bench_test.go`。
  - 哨兵错误：`ErrNotFound`、`ErrInvalidPath`、`ErrInvalidUTF8`、`ErrWatch`（经 `FsError.Unwrap()` 支持 `errors.Is`）。
  - 构造与 WSL 助手：`NewDefaultFs()`、`NewLocalFs()`、`NewWinUncWslFs(pollInterval)`、`WatchByPoll(ctx, path, interval)`、`ResolveWslRootRelativeAsset(docPath, relFromRoot)`、`ListWslDistros(ctx)`、`DecodeWslOutput(raw)`、`DefaultListDirOptions()`、`SingleFileParentListDirOptions()`。

## 2. `internal/doc`：`DocumentSession` & `LivePreviewProjector`（不变量 `I2`）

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

	Buffer  *editor.Buffer
	State   *editor.State
	AST     *parser.Document // Extensions: parser.Default | parser.ExtDollarMath | parser.ExtFrontmatter
	LastVer uint64
	Outline []HeadingItem
}

type LivePreviewProjector interface {
	SyncASTIfNeeded(s *DocumentSession) bool
	Project(s *DocumentSession, sels []editor.Selection, hooks RenderHooks) ProjectionResult
}
```

- **不可打破的编辑契约**：
  - 外部磁盘热重载必须经 `Buffer.EditRemote(...)` 提交，不可清空/污染本地 Undo 栈；
  - **盘面序列化唯一通道**：`SerializedBytes()` / `SerializedString()`（内部走 `Buffer.WriteTo`）才能写回真实 `LF`/`CRLF`/`MIXED`；`Buffer.String()` 返回内部 `\n` 规范串，严禁用于存盘；
  - `LivePreview` 内表格 `editor.Block` 必须定宽列布局（见 [mygo-pitfalls.md](../mygo-pitfalls.md#L25-L29)）。
- **已落地实现（`PR-05` + `PR-06`）**：
  - 源码目录：`internal/doc/{mode,session,outline,search,scroll_sync,formatting,live_preview,table_block}.go`，测试 `session_test.go`、`live_preview_test.go`、`bench_test.go`。
  - `PR-05` 核心：`EditorMode` 4 态切换与 JSON、`NewDocumentSession` / `BufferLineEnding` / `SerializedString()`、`ClampByte`（4 字节栈缓冲 `snap.Chunks` 零分配对齐 UTF-8 边界）、`ApplyEdit`（直驱 `AST.Edit` + `\r` 局部规范化）、`SyncASTIfNeeded`、`ApplyExternalReload`（Myers 行 diff + 共享尾换行缩边，保真多行 `CRLF` 替换与本地 `CanUndo`）、`HeadingItem` / `SlugifyHeading` / `NextHeading` / `PrevHeading`、`SearchState` / `FindMatches`（`unicode.SimpleFold` 字节精确检索）、`BlockSpans` `O(log N)` 单调同步，以及 `ToggleBold` / `ToggleItalic` / `ToggleInlineCode` / `ToggleStrikethrough`。
  - `PR-06` 实时预览：`RenderHooks`、`ProjectionResult`、`LivePreviewProjector` (`DefaultLivePreviewProjector` / `NewLivePreviewProjector()`) 经 `advanceLineCursor` 单调扫描支持标题/代码块 `LineStyles`+`LineBackgrounds`、内联分隔符折叠与行内 `$...$` 原子步进、块级 `$$`/`mermaid` 替换与可点击 `[ ]`/`[x]` 任务项、Enter 空行稳定块追踪与 `ActivateBlock` / `StepPrevBlock` / `StepNextBlock`；`TableColumnWidths`（CJK 2x/ASCII 1x 权重、最小列宽 `72 px`）+ `BuildFixedWidthTableBlock` 全程显式定宽（零 `Width(0)+Grow(1)`，实测 GFM 表格高 **`133.00 px`**）。

## 3. `internal/render`：`RenderEngine` & 4 级降级产物（不变量 `I6`/`I7`）

```go
package render

import (
	"context"
	"time"
)

type Tier uint8

const (
	TierDirect Tier = iota
	TierDegradeRender
	TierSourcePill
	TierErrorCard
)

type PrecheckReason uint16

const (
	ReasonNone PrecheckReason = 0
	ReasonNonASCII PrecheckReason = 1 << 0
	ReasonTag PrecheckReason = 1 << 1
	ReasonUnsupportedColor PrecheckReason = 1 << 2
	ReasonWrapperMacro PrecheckReason = 1 << 3
	ReasonSemanticDSL PrecheckReason = 1 << 4
	ReasonEmptyInput PrecheckReason = 1 << 5
)

type RenderMethod string

const (
	MethodGoMathGoDirect  RenderMethod = "gomathgo-direct"
	MethodGoMathGoSlotSVG RenderMethod = "gomathgo+cjk-slot-text"
	MethodGoMathGoRewrite RenderMethod = "gomathgo+macro-rewrite"
	MethodSourcePill      RenderMethod = "degrade-source-pill"
	MethodErrorCard       RenderMethod = "degrade-error-card"
	MethodPlanBSobek      RenderMethod = "mathjax-sobek-purego" // //go:build math_sobek_planb
)

type TextMeasureFunc func(text string, bold, italic, mono bool) (widthEm float64, ok bool)

type MathRequest struct {
	LaTeX        string
	Display      bool
	FontSizePx   float32
	MeasureText  TextMeasureFunc
	MeasureEpoch uint64 // 0 = 离线 EAW 估算或一次性 MeasureText（不入缓存）；>=1 = UI 字体/DPI 世代缓存键隔离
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
	SVG            []byte
	HasTextElement bool     // true 时严禁进 Icon()
	RowTags        []string // \tag / align 标签序列，无标签行以 "" 占位
	DegradeNotes   []string // 剥离装饰宏或未知色提示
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
	IsFallback bool
	ErrorMsg   string
	Duration   time.Duration
}

type RenderEngine interface {
	RenderMath(ctx context.Context, req MathRequest) (*MathArtifact, error)
	RenderMermaid(ctx context.Context, src string, dark bool) (*DiagramArtifact, error)
	Close() error
}

// WithExplicitColor 将 fill="currentColor" 转换为主题前景色 fgHex，同时保留多色 hex 属性。
func WithExplicitColor(svgBytes []byte, fgHex string) []byte
```

- **已落地实现（`PR-03` + `PR-04`）**：
  - 源码目录：`internal/render/{types,precheck,color,eaw,degrade,mermaid,cache,engine,math_sobek_planb}.go`，测试 `precheck_test.go`、`degrade_test.go`、`mermaid_test.go`、`engine_test.go`、`visual_baseline_test.go`。
  - 已提供：`Precheck(latex)`、`WithExplicitColor(svgBytes, fgHex)`、`NewMathRenderer()` / `(*MathRenderer).RenderUncached(ctx, req)`、`NewMermaidRenderer()` / `(*MermaidRenderer).RenderUncached(ctx, src, dark)`、`NewEngineService(opts ...EngineOption)`（统一 `RenderEngine` 实现，内置 `byteLRU` 默认 512 公式 / 128 图表、`WithMathCacheCapacity`、`WithMermaidCacheCapacity`、`ClearCache()`、`Stats() EngineStats`、`Close()` 幂等并返回 `ErrEngineClosed`），以及 `//go:build math_sobek_planb` 编译标签隔离的 `planBMathEngine` 占位桩（零 `sobek` 依赖）。

## 4. `internal/ui` 安全边界组件

- **`ThemeTypography`**：统一解析 `ProseFont()`、`MonoFont()`、`BaseFontSize()`、`CodeFontSize()`（`I5`）。
- **`EditorController.SelectAndRefresh(start, end)`**：集中封装 `st.Select(...)` + `st.Refresh()`，所有搜索、大纲跳转与视图状态切换禁止直接裸调 `st.Select()`。
- **`RenderBridge`**：
  - 维护有限容量 GPU `*ui.SVG` LRU（建议 **256**），以 `(hash, display, fgHex)` 为键调用 `WithExplicitColor`；
  - 行内公式构建 `markdown.InlineObject{Width: float32(m.WidthEm)*size, Height: float32(m.HeightEm)*size, Depth: float32(m.DepthEm)*size, Draw: ...}` 内调 `p.Image(expSVG, r, ui.Contain)`；
  - 块级呈现 4 态：居中卡片 `ui.Image`、3 列对称 `ui.Row` 右对齐 `RowTags` + 底部柔和 `DegradeNotes`、中性深灰蓝 `TierSourcePill`、暗红边框 `TierErrorCard`。

## 5. `internal/automation` & `cmd/spmdctl` 自省契约（已落地：`PR-07`）

- **纯标准库约束**：`internal/automation` 与 `cmd/spmdctl` 严禁引入 `github.com/egoist/mygo`，以保证 `bin/spmdctl` 保持极小体积（实测 `3.30 MiB`）及跨三端 `CGO_ENABLED=0` 零依赖通信。
- **源码落地**：`internal/automation/{semantic_ids,protocol,mygo_client,bridge,bootstrap_unix,bootstrap_other}.go` + `bridge_test.go`，以及 `cmd/spmdctl/{main,main_test}.go`。
- **关键符号与边界**：
  - `semantic_ids.go`：`EnvAutomationSock = "SPANMD_SOCK"`、`EnvMyGoAutomation = "MYGO_AUTOMATION"`、`ProtocolVersion = 1`、全部 9 个标准 `SemanticId`（`SemanticWorkspaceSidebar` 等）+ `SemanticSearchBar`、`ActionWindowForceRepaint = "window.force_repaint"`、`CanonicalSemanticIDs()`、`IsCanonicalSemanticID()`；
  - `protocol.go`：`Request`/`Response`（`ping`/`get_state`/`list_bounds`/`get_bounds`/`dispatch_action`/`capture`）、23 键精确对齐 Rust 的 `AppStateSnapshot`（`MarshalJSON` 强制将 `nil OpenTabs` 规范化为 `[]`）、`DefaultAppStateSnapshot()`、`SendRequest(ctx, endpoint, req)`、`ParseAutomationSockArg`、`DeriveMyGoSocketPath`（超 98 字节哈希落盘 `/tmp` 规避 Unix `sun_path` 上限）；
  - `mygo_client.go`：`MyGoBackend`、`NewMyGoClient(endpoint)`（`Windows`、`Tree`、`Idle`、`Capture`，持久化重连）、`ExtractSemanticBounds(tree)`；
  - `bridge.go`：线程安全双缓冲 `Registry`（`BeginFrame`、`RecordBounds`、`CommitFrame`、`ReplaceBounds`、`ListBounds`、`GetBounds`、`UpdateState`、`SetState`、`DispatchAction` 锁外回调防死锁）与 `Bridge`（`StartBridge`、`HandleRequest`、归并 `Registry` 与实时 `MyGoBackend` 树、`window.force_repaint` 与 `capture` 前触发 `MyGo.Idle` / `Settle()`、`Close()` 同步清理连接与 Socket 文件）；
  - `bootstrap_unix.go` / `bootstrap_other.go`：`BootstrapMyGoEnv(args)` 在 Unix 上检测 `--automation-sock` / `SPANMD_SOCK` 后通过带防循环标记的 `syscall.Exec` 一次性注入 `MYGO_AUTOMATION`，确保先于 `plugins/automation.init()` 生效；
  - `cmd/spmdctl`：`--sock` 支持置前/置后与 `SPANMD_SOCK` 环境变量回退，支持 `ping`、`state`、`bounds [semantic_id]`、`action <name>`、`capture <out.png>`。
