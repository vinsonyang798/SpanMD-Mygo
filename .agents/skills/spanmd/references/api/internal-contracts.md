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

- **已落地实现（`PR-02`，`PR-11` 与 `PR-A0` 并发/边界加固）**：
  - 源码目录：`internal/fs/{types,line_ending,path,gitignore,local,wsl,poll_watcher,crashlog}.go` + `read_{unix,other}.go` + `hardlink_{unix,windows,other}.go`，测试 `fs_test.go`、`bench_test.go`、`crashlog_test.go`、`hardening_p0_unix_test.go`。
  - 哨兵错误与上限：`ErrNotFound`、`ErrInvalidPath`、`ErrInvalidUTF8`、`ErrWatch`、`ErrNonRegularFile`、`ErrFileTooLarge`（经 `FsError.Unwrap()` 支持 `errors.Is`），以及 `DefaultMaxDocumentBytes` (`32 << 20`)、`DefaultMaxBinaryBytes` (`64 << 20`)。
  - 构造、崩损日志与 WSL 助手：`NewDefaultFs()`、`NewLocalFs()`、`NewWinUncWslFs(pollInterval)`、`WatchByPoll(ctx, path, interval)`、`ResolveWslRootRelativeAsset(docPath, relFromRoot)`、`ListWslDistros(ctx)`、`DecodeWslOutput(raw)`、`DefaultListDirOptions()`、`SingleFileParentListDirOptions()`、`CrashLogDir(appName)`、`OpenCrashLog(appName, now)`（返回 `*CrashLogHandle`，保留最多 10 份非空、正常退出删空）；`SavePastedImage` 经 `writeSyncedTempFile` + 原子 `os.Link` 保证唯一落盘；`readRegularFileBounded` 在 Unix 使用 `O_NONBLOCK` + `fstat` + `LimitReader` 拒绝 FIFO 与超限文件；`atomicWriteBytes` 在 `fileLinkCount > 1` 时改走 `writeInPlaceSynced` 保留硬链接 inode；`LocalFs.Watch` 对 `mygo.FileRename` 上报 `OldPath` 移除事件（`WatchRemoved`），目录巡检跳过 `os.ModeIrregular`。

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

type LineEnding string

const (
	LineEndingLF    LineEnding = "LF"
	LineEndingCRLF  LineEnding = "CRLF"
	LineEndingMixed LineEnding = "MIXED"
)

type DocumentSession struct {
	FilePath      string
	LineEnding    LineEnding
	Dirty         bool
	MissingOnDisk bool
	Mode          EditorMode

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
  - `DocumentSession.MarkMissingOnDisk(missing bool)` 在文件外部删除/改名时设 `MissingOnDisk = true` 并使 `SyncASTIfNeeded`/`ApplyEdit` 保持 `Dirty = true`，在 `MarkSaved()` 与 `ApplyExternalReload(..., true)` 中自动清零；
  - 外部磁盘热重载必须经 `Buffer.EditRemote(...)` 提交，不可清空/污染本地 Undo 栈；
  - **盘面序列化唯一通道**：`SerializedBytes()` / `SerializedString()`（内部走 `Buffer.WriteTo`）才能写回真实 `LF`/`CRLF`/`MIXED`；`Buffer.String()` 返回内部 `\n` 规范串，严禁用于存盘；
  - `LivePreview` 内表格 `editor.Block` 必须定宽列布局（见 [mygo-pitfalls.md](../mygo-pitfalls.md#L25-L29)）。
- **已落地实现（`PR-05` + `PR-06`，`PR-11` 图像扩展 + `$interrogate` Batch 4 加固）**：
  - 源码目录：`internal/doc/{mode,session,outline,search,scroll_sync,formatting,live_preview,table_block}.go`，测试 `session_test.go`、`live_preview_test.go`、`bench_test.go`、`interrogate_batch4_test.go`、`interrogate_batch5_test.go`。
  - `PR-05` 核心：`EditorMode` 4 态切换与 JSON、`NewDocumentSession` / `BufferLineEnding` / `SerializedString()`、`ClampByte`（4 字节栈缓冲 `snap.Chunks` 零分配对齐 UTF-8 边界）、`ApplyEdit`（入口先 `SyncASTIfNeeded()` + `beforeLen` 防错位再直驱 `AST.Edit`）、`SyncASTIfNeeded`、`ApplyExternalReload`（Myers 行 diff + 共享尾换行缩边，早退同样校正 AST，保真多行 `CRLF` 替换与本地 `CanUndo`）、`HeadingItem` / `SlugifyHeading`（与 `mygo/ui/markdown.Slug` + `parser.PlainText` + 碰撞顺延后缀严格一致）/ `NextHeading` / `PrevHeading`、`SearchState` / `FindMatches`（`unicode.SimpleFold` 字节精确检索）、`BlockSpans` `O(log N)` 单调同步，以及 `ToggleBold` / `ToggleItalic` / `ToggleInlineCode` / `ToggleStrikethrough`。
  - `PR-06` + `PR-11` 实时预览：`RenderHooks`（含 `RenderImage func(dest, alt string)` 与局部隔离 `*parser.Document` `RenderTable` 回调）、`ProjectionResult`、`LivePreviewProjector` (`DefaultLivePreviewProjector` / `NewLivePreviewProjector()`) 经 `advanceLineCursor` 单调扫描支持标题/代码块 `LineStyles`+`LineBackgrounds`、内联分隔符折叠与行内 `$...$` 原子步进、块级 `$$`/`mermaid` 与纯图像段落卡片替换（支持 EOF 无尾换行、按 `b.Start` 隔离列表项前缀与嵌套子块区间防止 `SetReplacements` 冲突）、可点击 `[ ]`/`[x]` 任务项、Enter 空行稳定块追踪与 `ActivateBlock` / `StepPrevBlock` / `StepNextBlock`；`ExtractTableSnapshot` + `BuildFixedWidthTableSnapshot` 预提取不可变 `TableSnapshot` 并全程显式定宽（零 `Width(0)+Grow(1)`，实测 GFM 表格高 **`133.00 px`**）。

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

## 4. `internal/ui` 与 `cmd/spanmd` 安全边界组件（Phase G2 已全部合入 `master`：`PR-08`..`PR-11`，`$interrogate` Batch 5–6 加固）

- **源码落地**：`internal/ui/{typography,theme,editor_controller,render_bridge,image_decode,actions,clipboard,workspace_model,read_pane,source_pane,split_pane,live_preview_pane,sidebar,outline_panel,tabs_bar,search_bar,shell}.go` + `{lock_order,mygo_guardrails,ui_m1,clipboard,sidebar,outline_panel,tabs_bar,search_bar,source_pane,split_pane,live_preview_pane,ui_m2,ui_m3,interrogate_batch1,interrogate_batch5,interrogate_batch6,hardening_p0}_test.go`，以及 `cmd/spanmd/{main,native_dialog,portal_linux,portal_other,main_test,crashlog_test}.go`。
- **静态红线（Gate 2/3 & AST 单测）**：`internal/ui` 严禁直接导入 `gomathgo`/`go-mermaid`、`os.(ReadFile|WriteFile|Open|OpenFile|Create|CreateTemp|ReadDir|Mkdir|MkdirAll|Remove|RemoveAll|Rename|Stat|Lstat|Chmod|Chown|Lchown|Chtimes|Truncate|Symlink|Link|Readlink|DirFS|OpenRoot|OpenInRoot|CopyFS)`、`filepath.(Walk|WalkDir|EvalSymlinks|Glob)`、`slices.SortFunc`、非 `internal/doc/` 内 `.Buffer.String()`、或生产/测试中的 `ui.Icon`/`p.Icon`；除 `editor_controller.go` 外严禁裸调 `.Select(`、`.Insert(` 或 `editor.State.ScrollTo(`；除 `cmd/spanmd/native_dialog.go` 外严禁直调 `mygo.Dialog.*`；`check-gates.sh` Gate 3 扫描前先剥离 Go 注释与字面量（常规/字符/原始字符串）以避免报错串误报，并对 `i2`/`i3`/`i6`/`pitfall-3`/`pitfall-4`/`pitfall-19`/`pitfall-21`/`pitfall-23` 严格校验行内 `spanmd:<rule>-exception`（`reason`、`approved` 与未过期 `expires=YYYY-MM-DD` 缺一/过期即失败）；`lock_order_test.go` 与 `mygo_guardrails_test.go` 分别经 `go/ast`（含 `pitfall-10`/`pitfall-20`/`pitfall-23` 例外解析）拦截 `m.mu` 持锁重入、`DrawOver` 内同步布局调用及 Pitfall 23 泛型单态化膨胀（硬编码限定 `ui.List[previewBlockItem]` / `ui.Watch[uint64]` / `ui.DynamicOn[string]`、禁用 `ui.WatchFunc`）。**已知启发式边界**：`.Select`/`.Insert` 暂不做接收者感知直到引入下拉框控件；正则别名/AST 跨函数及 `DrawOver` 包装辅助函数属于防无心之失的启发式护栏而非形式化证明；`scripts/*.sh`（`check-gates.sh` 除外）的操作注释保持保留。
- **关键符号与边界**：
  - **`ThemeTypography` (`typography.go`, `I5`)**：`TypographyForOS(goos)`、`DefaultTypography()` 分别映射 Linux (`Noto Sans CJK SC`/`JetBrains Mono`)、Windows (`Microsoft YaHei UI`/`Cascadia Mono`)、macOS (`PingFang SC`/`SF Mono`)；
  - **`SpanMDTheme` (`theme.go`)**：`NewSpanMDTheme(dark, typo)`、`MarkdownTheme()`、`EditorTheme()` 提供统一明暗色板、公式前景 `ForegroundHex` 与 H1–H6 排版；
  - **`EditorController` (`editor_controller.go`, Pitfall 3)**：`SelectAndRefresh(start, end)`（经 `clampUTF8Offset` 严格对齐 UTF-8 rune 边界）、`MoveCaretAndRefresh(offset)` 与 `InsertAtSelectionAndRefresh(text string) bool`（强绑定 `st.Select`/`st.Insert` + `st.Refresh()`），`CaretRect()` 同样对齐 UTF-8 边界；
  - **`RenderBridge` & `image_decode` (`render_bridge.go`, `image_decode.go`, `I6`)**：维护 256 上限 GPU `*ui.SVG` LRU（键 `(sha256, display, fgHex)`，`clearHandleCache()` 包内私有）及 64 上限 `DefaultImageCacheCapacity` 图像源缓存（键 `(docPath, rawLink, assetRev)`，`ClearImageCache()` 递增 `imageEpoch` 并清空缓存），提供返回不透明 `ExplicitSVG`（仅暴露 `Valid`/`Size`/`Draw`/`Image`）的 `ResolveExplicitSVG`、`RenderInlineMath`、`BuildDisplayMathBlock`（4 态含对称 3 列 `RowTags`、`DegradeNotes`、`TierSourcePill`、`TierErrorCard`）、`BuildMermaidBlock`、`LoadMarkdownImage` / `LoadMarkdownImageForDoc`（全走 `WorkspaceFs.ResolveAsset` / `ReadBytes`、严格上限 `MaxImageFileBytes` (`64 MiB`)、`decodeBoundedBitmap` 预检 <= `16384` px 边长 / `40M` 像素、支持静态 WebP 与动画 `VP8X+ANMF` 首帧合成及大小写无关 `data:` URI 解码，零 `Icon` 调用）、`BuildImageBlock`（启动异步加载前锁定 `(docPath, imageEpoch)` 防跨页签污染与失效回填）及 `MarkdownOptions(ctx)`（含 `sync.Map` 不得按值拷贝，挂载 `AnchorBlock: resolveSpanMDAnchorBlock`）；
  - **`Clipboard` 剪切与粘贴管道（`clipboard.go`, `PR-11` + Batch 5–6）**：`ClipboardProvider` 接口与可选 `ClipboardWriter`（`WriteText(string) error`）及其三种实现（`NewMyGoClipboardProvider()`、`NewContextClipboardProvider(ctx)`、`MemoryClipboardProvider`）、`ValidatePNGPayload`、`DecodeBase64PNG`、`ReadClipboardPayload`（严格 `transfer.PNG` 优先于 `transfer.Text`，空/损坏 PNG 返回 `ErrEmptyPNGPayload`/`ErrInvalidPNGPayload`）、`PasteImageTarget`（在 `PreparePasteImage` 锁外记录调用时选区 `Selection` 与 `ExpectedVersion` 并由 `CompletePasteImage` 按原选区落笔）、`FormatPastedImageMarkdown`（按 `mygo/ui/markdown` `imagesOnly` 规则隔离独立图像段落，包括光标位于普通段落前一空行时补 `\n`）及 `PasteDispatchPayload`；
  - **M3 编辑面板与虚拟化（`PR-10` + `PR-11` + Batch 5–6）**：
    - `BuildSourcePane` (`editor.source_pane`)：切换时清空 LivePreview 行内装饰并同步 `editor.View(st)` 变更，顶部显示 IME preedit 横幅；各可编辑窗格（Source/Split/LivePreview）均挂载 `SetFocusEditorCallback`/`ClearFocusEditorCallback`（经 `ui.OnCleanup` 回收），使 `CloseSearch` 在可编辑模式把焦点还给 `editor.View`；
    - `BuildSplitPane`：左 `editor.source_pane` + 右 `editor.preview_pane` 等分全高（`Align(Stretch)` + `Height(Fill)`）；`extractLinkRefDefsBlock` / `appendLinkRefDefsIfNeeded` 为分块（`<=64`）与 `ui.List` 虚拟化（`>64`）注入整文链接定义；`LargeDocSig` 驱动 `ReadPane`/`SplitPane` 跨 `64` 块动态切换虚拟化；`splitScrollSync` 实现 Source<->Preview 双向比例滚动与 `<=64` `ScrollIntoView` 块同步（零回环振荡）；
    - `BuildLivePreviewPane` (`editor.active_block`)：通过 `ui.Watch` 驱动 `DefaultLivePreviewProjector`，经 `publishLivePreviewBounds` 与指纹去重 `DrawOver->ctx.Post`（Pitfall 20）发布基于 `[StartLine, EndLine)` `LineTop`、相对容器原点、视口裁剪且剔除离屏块的 `editor.preview.block.<n>` 边界，并在 `AssetRevSig` 变更与 `BuildImageBlock` 异步解码完成时经 `ctx.Post(st.Refresh)` 重排占位块高度；
  - **`Actions` & `WorkspaceModel` & `Shell`（含 M2 + M3 + PR-11 + Batch 5–6 + PR-A0 扩展）**：`NewShell(nil, nil)` / `Shell.Build()` 带 nil-model 护栏；`BuildAppMenu`（含 File 菜单 `Open File...` `CmdOrCtrl+O`，禁止绑定 `CmdOrCtrl+C/V/X/Z/Shift+Z/Y/A` 文本编辑快捷键）+ 单一作用域 `RegisterRootShortcuts(dispatch, isEditable, isEditorFocused)`（在 `Shell.Build` 按 `canvasEl.Valid() && canvasEl.FocusWithin()` 作用域绑定可编辑格式化/撤销/剪切/粘贴快捷键，保护 `SearchBar` 与 Chrome 控件）挂载全局快捷键；`WorkspaceModel` 内含唯一安全重载入口 `ApplyReloadChecked`（已删除吞错包装 `ApplyReload`）、`tabBook`（`CloseTabIndex` 与 `Welcome` eviction 调 `clearSessionCachesLocked` 清空 `cachedBlocksSess`/`cachedContentSess` 防百万字标签关页滞留内存，且仅在 `activeChanged` 时重置 `ReadScroll` 与 watcher）、`chromeState`、`lastSavedDisk`（消除 `SaveCurrent` + 紧接着键入造成的自写延迟冲突误报）、成对幂等存盘令牌 `PrepareSave() (*SaveTx, bool)` / `(*SaveTx).Complete(writeErr)`、双槽 `WatchCoordinator`（`rootWatch` + `fileWatch`，捕获 `WatchRemoved` 含子目录移动并置位 `MissingOnDisk`，且收紧 `isWatchedAssetExt` 仅监控 `.png/.jpg/.jpeg/.gif/.webp/.svg`）、可注入 `OpenFileDialogFunc`/`DefaultOpenDir`/`OpenFromDialog`、`CutSelection`、`scrollReadPreviewToMatch`、锁外同步规范；`cmd/spanmd` 启动时经 `installCrashLog` 安装崩溃日志（`debug.SetCrashOutput`），并在 UI 线程读取 `mygo.Clipboard` 后异步保存并在完成时通过 `w.Update` / `mygo.RunOnMain` 回填，同时通过 [`cmd/spanmd/native_dialog.go`](../../../../cmd/spanmd/native_dialog.go) `openNativeFileDialog` 在后台协程/IPC 线程调用 `mygo.Dialog.Open`（Pitfall 19/21）。

## 5. `internal/automation` & `cmd/spmdctl` 自省契约（已落地：`PR-07`，`PR-08` 与 Batch 7 加固）

- **纯标准库约束**：`internal/automation` 与 `cmd/spmdctl` 严禁引入 `github.com/egoist/mygo` 或外部 Win32 封装库，保证 `bin/spmdctl` 保持极小体积（实测 `3.31 MiB`）及跨三端 `CGO_ENABLED=0` 零依赖通信。
- **源码落地**：`internal/automation/{semantic_ids,protocol,protocol_unix,protocol_windows,mygo_client,bridge,bootstrap_unix,bootstrap_other}.go` + `{bridge,interrogate_batch7,interrogate_batch7_unix}_test.go`，以及 `cmd/spmdctl/{main,main_test}.go`。
- **关键符号与边界**：
  - `semantic_ids.go`：`EnvAutomationSock = "SPANMD_SOCK"`、`EnvMyGoAutomation = "MYGO_AUTOMATION"`、`ProtocolVersion = 1`、全部 9 个标准 `SemanticId`（`SemanticWorkspaceSidebar` 等）+ `SemanticSearchBar`、`ActionWindowForceRepaint = "window.force_repaint"`、`CanonicalSemanticIDs()`、`IsCanonicalSemanticID()`；
  - `protocol.go` / `protocol_unix.go` / `protocol_windows.go`：`Request`/`Response`（`ping`/`get_state`/`list_bounds`/`get_bounds`/`dispatch_action`/`capture`）、23 键精确对齐 Rust 的 `AppStateSnapshot`（`MarshalJSON` 强制将 `nil OpenTabs` 规范化为 `[]`）、`DefaultAppStateSnapshot()`、`defaultSocketEndpointForOS` / `normalizeEndpointForOS`（Unix 裸名映射 `os.TempDir()`，Windows 裸名及 `\\.\pipe\...` 映射 Named Pipe `\\.\pipe\<name>`，同时支持 `tcp:` 与 `@abstract`）、基于纯标准库 `syscall`/`unsafe` 重叠 I/O 的 `winPipeListener`/`winPipeConn`、`SendRequest(ctx, endpoint, req)`、`ParseAutomationSockArg`、`DeriveMyGoSocketPath` / `deriveMyGoSocketPathForOS`（规范化后超 98 字节或非文件型端点均哈希落盘 `os.TempDir()`/`/tmp` 规避 Unix `sun_path` 上限）；
  - `mygo_client.go`：`MyGoBackend`、`NewMyGoClient(endpoint)`（`Windows`、`Tree`、`Idle`、`Capture`，持久化重连）、`ExtractSemanticBounds(tree)`（含 `isSemanticKey` `[a-zA-Z0-9._-]` 白名单，过滤 `ui.For` 内部结构体字符串键）；
  - `bridge.go`：线程安全双缓冲 `Registry`（`BeginFrame`、`RecordBounds`、`CommitFrame`、`ReplaceBounds`、`ListBounds`、`GetBounds`、`UpdateState`、`SetState`、`DispatchAction` 锁外回调防死锁）与 `Bridge`（`StartBridge` 记录 `endpoint` 与 `boundAddr`、`HandleRequest`、归并 `Registry` 与实时 `MyGoBackend` 树、`settleMyGo` 在隐藏工作区 `Idle` 250ms 超时时回落同步 `Tree` 完成 `Settle()`、`Close()` 同步清理连接与按 `isFSUnix` 清理 `boundAddr` 文件）；
  - `bootstrap_unix.go` / `bootstrap_other.go`：`BootstrapMyGoEnv(args)` 在 Unix 上检测 `--automation-sock` / `SPANMD_SOCK`，先按 `0o700` 创建文件系统 `derived` 父目录后通过带防循环标记的 `syscall.Exec` 一次性注入 `MYGO_AUTOMATION`，确保先于 `plugins/automation.init()` 生效；
  - `cmd/spmdctl`：`--sock` 支持置前/置后与 `SPANMD_SOCK` 环境变量回退，支持 `ping`、`state`、`bounds [semantic_id]`、`action <name>`、`capture <out.png>`。
