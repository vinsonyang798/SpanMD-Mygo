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
	Rename(ctx context.Context, oldPath, newPath string) error
	Watch(ctx context.Context, path string) (events <-chan WatchEvent, stop func(), err error)
}
```

- **已落地实现（`PR-02`，`PR-11`、`PR-A0`、`PR-A5` 与 `PR-A6`）**：
  - 源码目录：`internal/fs/{types,line_ending,path,gitignore,local,wsl,poll_watcher,crashlog}.go` + `read_{unix,other}.go` + `hardlink_{unix,windows,other}.go`，测试 `fs_test.go`、`bench_test.go`、`crashlog_test.go`、`hardening_p0_unix_test.go`。
  - 哨兵错误与上限：`ErrNotFound`、`ErrInvalidPath`、`ErrInvalidUTF8`、`ErrWatch`、`ErrNonRegularFile`、`ErrFileTooLarge`（经 `FsError.Unwrap()` 支持 `errors.Is`），以及 `DefaultMaxDocumentBytes` (`32 << 20`)、`DefaultMaxBinaryBytes` (`64 << 20`)。
  - 构造、崩损日志与 WSL 助手：`NewDefaultFs()`、`NewLocalFs()`、`NewWinUncWslFs(pollInterval)`、`WatchByPoll(ctx, path, interval)`、`ResolveWslRootRelativeAsset(docPath, relFromRoot)`、`ListWslDistros(ctx)`、`DecodeWslOutput(raw)`、`DefaultListDirOptions()`、`SingleFileParentListDirOptions()`、`CrashLogDir(appName)`、`ConfigDir(appName)`、`OpenCrashLog(appName, now)`（返回 `*CrashLogHandle`，保留最多 10 份非空、正常退出删空）；`SavePastedImage` 经 `writeSyncedTempFile` + 原子 `os.Link` 保证唯一落盘；`Rename(ctx, oldPath, newPath)` 校验源存在并拒绝覆盖不同已存在目标（`ErrExist`）、自动创建父目录并原子 `os.Rename`；`readRegularFileBounded` 在 Unix 使用 `O_NONBLOCK` + `fstat` + `LimitReader` 拒绝 FIFO 与超限文件；`atomicWriteBytes` 在 `fileLinkCount > 1` 时改走 `writeInPlaceSynced` 保留硬链接 inode；`LocalFs.Watch` 对 `mygo.FileRename` 上报 `OldPath` 移除事件（`WatchRemoved`），目录巡检跳过 `os.ModeIrregular`。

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

	Buffer      *editor.Buffer
	State       *editor.State
	AST         *parser.Document // Extensions: parser.Default | parser.ExtDollarMath | parser.ExtFrontmatter
	LastVer     uint64
	LastUndoVer uint64
	Outline     []HeadingItem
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
  - **已落地实现（`PR-05` + `PR-06`、`PR-11` 图像扩展、`$interrogate` Batch 4、`PR-A1`、`PR-A2`、`PR-A4`）**：
  - 源码目录：`internal/doc/{mode,session,outline,search,scroll_sync,formatting,live_preview,table_block,move_lines,inline_code}.go`，测试 `session_test.go`、`live_preview_test.go`、`bench_test.go`、`interrogate_batch4_test.go`、`interrogate_batch5_test.go`、`perf_a1_test.go`、`pr_a2_test.go`、`pr_a4_test.go`。
  - `PR-05` + `PR-A1` + `PR-A2` + `PR-A4` 核心：`EditorMode` 4 态切换与 JSON、`NewDocumentSession` / `BufferLineEnding` / `SerializedString()`（纯 LF 且版本匹配 `AST.Source()` 时零拷贝直出，保真 `CRLF`/`MIXED`；未触及行经编辑/改表严格保留原换行，仅多行插入按上游 `mygo` `lineEnds.made` 继承局部末行结束符）、`LastUndoVer`（`ApplyEdit` 清零、`Undo`/`Redo` 写最新版本号供离表撤销恢复焦点）、`ClampByte`（4 字节栈缓冲 `snap.Chunks` 零分配对齐 UTF-8 边界）、`ApplyEdit`（入口先 `SyncASTIfNeeded()` + `beforeLen` 防错位再直驱 `AST.Edit`）与 **`ApplyEdits`**（`sort.Slice` 降序 + 非重叠校验 + 单次 `Buffer.Transact` 单步撤销）、`SyncASTIfNeeded`（`diffSnapshotAgainstString` 零分配 `snap.Chunks` 前缀+指数窗口后缀 diff 驱动 `AST.Edit`，仅超过 `max(len/2, 64KiB)` 或含 `\r` 回退 `AST.Set`）、`syncOutlineInPlace`（`hashHeadingSpan` 双 64 位原始跨度哈希 + `baseSlug` 复用跳过非标题编辑时的 `O(H^2)` `parser.oldInl` 与 `Slug` 重建）、`ApplyExternalReload`（Myers 行 diff + 共享尾换行缩边，早退同样校正 AST，保真多行 `CRLF` 替换与本地 `CanUndo`）、`HeadingItem` / `SlugifyHeading`（与 `mygo/ui/markdown.Slug` + `parser.PlainText` + 碰撞顺延后缀严格一致）/ `NextHeading` / `PrevHeading`、`SearchState` / `FindMatches`（`forEachSnapshotLine` 零拷贝分块流扫描 + ASCII 折叠字节快路径与 Unicode `SimpleFold` 检索）、`BlockSpans` `O(log N)` 单调同步、`MoveLinesPlan` / `PlanMoveLines`（`Alt+Up/Down` 保护 LivePreview 表格表头/分隔线与围栏原子块跨行跳转）、`InlineCodeSpan` / `InlineCodeSpanAt` / `InsertLiteralBacktickInInlineCode`（CommonMark 双反引号升级与空格填充），以及 `ToggleBold` / `ToggleItalic` / `ToggleInlineCode` / `ToggleStrikethrough`。
  - `PR-06` + `PR-11` + `PR-A1` + `PR-A2` + `PR-A4` 实时预览与交互表格：`RenderHooks`（含 `RenderImage func(dest, alt string)` 与局部隔离 `*parser.Document` `RenderTable` 回调）、`ProjectionResult`、`LivePreviewProjector` (`DefaultLivePreviewProjector` / `NewLivePreviewProjector()`) 经 `advanceLineCursor` 单调扫描支持标题/代码块 `LineStyles`+`LineBackgrounds`、内联分隔符折叠与行内 `$...$` 原子步进、块级 `$$`/`mermaid` 与纯图像段落卡片替换；`extractTableSnapshotWithLines` 避免重复 `strings.Count`、`TableLineRangeAt`/`FindTableSnapshotAtLine` 二分定位 `BlockSpans()`、`BuildFixedWidthTableSnapshot` 预提取不可变 `TableSnapshot` 并全程显式定宽（零 `Width(0)+Grow(1)`，实测 GFM 表格高 **`133.00 px`**）；`PR-A4` 在 [`table_block.go`](../../../../internal/doc/table_block.go) 新增 `EqualTableColRatios` / `ResolveTableColWidths` / `ResizeAdjacentTableCols`（`MinTableColResizePx=48`、`TableResizeSnapPx=6`）、`TableCellRange` (`RangeSig`)、`ExportTableCellRangeTSV`、`ClearTableCellRange`、`InsertTableRow`、`DeleteTableRow`、`InsertTableColumn`、`DeleteTableColumn`、`TableEditController.PerformStructureOp`/`EngagedTableLine`/`LastResizedTableLine` 及 `TableEditCallbacks.{ClearCellRangeAt,CopyText,InsertRowAt,DeleteRowAt,InsertColAt,DeleteColAt,RefreshView}`（见 [mygo-pitfalls.md](../mygo-pitfalls.md#pitfall-25editorblock-内挂载子元素更新动态-stylewidthfunc-时被-placedbyeditor-虚拟边界吞并-dirtylayoutpr-a4)）；[`workspace_model.go`](../../../../internal/ui/workspace_model.go) 新增 `TableActionSig`、`SetLiveTableMounted`/`ClearLiveTableMounted`、`CopyTextToClipboard`（锁外写剪贴板，守 Pitfall 10）与 5 个 `ActionTable*` 分发。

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

- **源码落地**：`internal/ui/{typography,theme,editor_controller,render_bridge,image_decode,actions,clipboard,workspace_model,wiki_workspace,spaces,bookmarks,read_pane,source_pane,split_pane,live_preview_pane,sidebar,outline_panel,tabs_bar,search_bar,shell}.go` + `{lock_order,mygo_guardrails,ui_m1,clipboard,sidebar,outline_panel,tabs_bar,search_bar,source_pane,split_pane,live_preview_pane,ui_m2,ui_m3,interrogate_batch1,interrogate_batch5,interrogate_batch6,hardening_p0,perf_a1,pr_a2,pr_a4,pr_a5,pr_a6,pr_a7}_test.go`，以及 `cmd/spanmd/{main,native_dialog,portal_linux,portal_other,main_test,crashlog_test}.go`。
- **静态红线（Gate 2/3 & AST 单测）**：`internal/ui` 严禁直接导入 `gomathgo`/`go-mermaid`、`os.(ReadFile|WriteFile|Open|OpenFile|Create|CreateTemp|ReadDir|Mkdir|MkdirAll|Remove|RemoveAll|Rename|Stat|Lstat|Chmod|Chown|Lchown|Chtimes|Truncate|Symlink|Link|Readlink|DirFS|OpenRoot|OpenInRoot|CopyFS)`、`filepath.(Walk|WalkDir|EvalSymlinks|Glob)`、`slices.SortFunc`、非 `internal/doc/` 内 `.Buffer.String()`、或生产/测试中的 `ui.Icon`/`p.Icon`；除 `editor_controller.go` 外严禁裸调 `.Select(`、`.Insert(` 或 `editor.State.ScrollTo(`；除 `cmd/spanmd/native_dialog.go` 外严禁直调 `mygo.Dialog.*`；`check-gates.sh` Gate 3 扫描前先剥离 Go 注释与字面量（常规/字符/原始字符串）以避免报错串误报，并对 `i2`/`i3`/`i6`/`pitfall-3`/`pitfall-4`/`pitfall-19`/`pitfall-21`/`pitfall-23` 严格校验行内 `spanmd:<rule>-exception`（`reason`、`approved` 与未过期 `expires=YYYY-MM-DD` 缺一/过期即失败）；`lock_order_test.go` 与 `mygo_guardrails_test.go` 分别经 `go/ast`（含 `pitfall-10`/`pitfall-20`/`pitfall-23` 例外解析）拦截 `m.mu` 持锁重入（含 `Run`/`RunCommand`/`RunCommandAndRefresh`/`focusReadFn`）、`DrawOver` 内同步布局调用及 Pitfall 23 泛型单态化膨胀（硬编码限定 `ui.List[previewBlockItem]` / `ui.Watch[uint64]` / `ui.DynamicOn[string]`、禁用 `ui.WatchFunc`）。**已知启发式边界**：`.Select`/`.Insert` 暂不做接收者感知直到引入下拉框控件；正则别名/AST 跨函数及 `DrawOver` 包装辅助函数属于防无心之失的启发式护栏而非形式化证明；`scripts/*.sh`（`check-gates.sh` 除外）的操作注释保持保留。
- **关键符号与边界**：
  - **`ThemeTypography` (`typography.go`, `I5`)**：`TypographyForOS(goos)`、`DefaultTypography()` 分别映射 Linux (`Noto Sans CJK SC`/`JetBrains Mono`)、Windows (`Microsoft YaHei UI`/`Cascadia Mono`)、macOS (`PingFang SC`/`SF Mono`)；
  - **`SpanMDTheme` (`theme.go`)**：`NewSpanMDTheme(dark, typo)`、`MarkdownTheme()`、`EditorTheme()` 提供统一明暗色板、公式前景 `ForegroundHex` 与 H1–H6 排版；
  - **`EditorController` (`editor_controller.go`, Pitfall 3)**：`SelectAndRefresh(start, end)`（经 `clampUTF8Offset` 严格对齐 UTF-8 rune 边界）、`MoveCaretAndRefresh(offset)`、`InsertAtSelectionAndRefresh(text string) bool`、`RunCommand(cmd)` 与 `RunCommandAndRefresh(cmd)`（强绑定 `st.Select`/`st.Insert`/`st.Run` + `st.Refresh()`），`CaretRect()` 同样对齐 UTF-8 边界；
  - **`RenderBridge` & `image_decode` (`render_bridge.go`, `image_decode.go`, `I6`)**：维护 256 上限 GPU `*ui.SVG` LRU（键 `(sha256, display, fgHex)`，`clearHandleCache()` 包内私有）及 64 上限 `DefaultImageCacheCapacity` 图像源缓存（键 `(docPath, rawLink, assetRev)`，`ClearImageCache()` 递增 `imageEpoch` 并清空缓存），提供返回不透明 `ExplicitSVG`（暴露 `Valid`/`Size`/`Draw`/`Element`/`Image`，内部经 `snapFittedSVGRect` 将拟合原点与宽高对齐设备整像素以锁定 `e.pictures` 缓存命中不随分数滚动抖动重绘）的 `ResolveExplicitSVG`、`RenderInlineMath`、`BuildDisplayMathBlock`、`BuildMermaidBlock`（优先按 `maxW=820` 缩放并守卫 `minReadableScale=0.55`，高超过 `maxViewportH=480` 或超宽时外包 `Overflow(style.Scroll)` 并标示 `"Mermaid Diagram (scroll)"`）、`LoadMarkdownImage` / `LoadMarkdownImageForDoc`、`BuildImageBlock` 及 `MarkdownOptions(ctx)`（含 `sync.Map` 不得按值拷贝，挂载 `AnchorBlock: resolveSpanMDAnchorBlock`）；
  - **`Clipboard` 剪切与粘贴管道（`clipboard.go`, `PR-11` + Batch 5–6）**：`ClipboardProvider` 接口与可选 `ClipboardWriter`（`WriteText(string) error`）及其三种实现（`NewMyGoClipboardProvider()`、`NewContextClipboardProvider(ctx)`、`MemoryClipboardProvider`）、`ValidatePNGPayload`、`DecodeBase64PNG`、`ReadClipboardPayload`、`PasteImageTarget`、`FormatPastedImageMarkdown` 及 `PasteDispatchPayload`；
  - **M3 编辑面板与虚拟化（`PR-10` + `PR-11` + Batch 5–6 + `PR-A1` + `PR-A2`）**：
    - `BuildSidebar` (`workspace.sidebar`)：`previewBlockItem` 新增 `Path`/`IsDir` 字段（严守 Pitfall 23 单一 `ui.List[previewBlockItem]`），`RowHeight(26)`/`Overscan(8)` 虚拟化侧栏 5000+ 文件树；
    - `BuildReadPane` (`editor.preview_pane`)：通过 `SetFocusReadCallback`/`ClearFocusReadCallback` 注册当前滚动容器（`>64` 虚拟 `listEl.Element` 与 `<=64` `col`），关闭 Search/OpenPath 叠层时设为 `.TabStop(false).FocusRing(false).AutoFocus(PreventScroll: true)`，保证 Read 首屏 `Space`/`Shift+Space` 直接翻页；
    - `BuildSourcePane` (`editor.source_pane`)：切换时清空 LivePreview 行内装饰并同步 `editor.View(st)` 变更，顶部显示 IME preedit 横幅；各可编辑窗格（Source/Split/LivePreview）均挂载 `SetFocusEditorCallback`/`ClearFocusEditorCallback`；
    - `BuildSplitPane`：左 `editor.source_pane` + 右 `editor.preview_pane` 等分全高；流式 `extractLinkRefDefsAndLabels` + 零分配 `normalizeLinkRefLabelBuf` + `buildPreviewBlockItemsCached`（仅对命中引用标签且未改写的块复用拼接串，避免留存旧 `AST.Source()` 内存）；`splitScrollSync` 以 `sourceBlockAndFracAtY`/`sourceYForBlockFrac` 替代线性比例，结合 `blockEls`/`gtBlockEls`、`listEl.ScrollTo(..., style.Start)` 与异步防回环实现 `LE64`/`GT64` 零漂移双向同步；
    - `BuildLivePreviewPane` (`editor.active_block`)：通过 `ui.Watch` 驱动 `DefaultLivePreviewProjector`，经 `publishLivePreviewBounds` 与指纹去重 `DrawOver->ctx.Post`（Pitfall 20）发布基于 `[StartLine, EndLine)` `LineTop`、相对容器原点、视口裁剪且剔除离屏块的 `editor.preview.block.<n>` 边界；挂载 `MoveRowAt: m.MoveTableRowAt`，并结合 `handledUndoVer` + `sess.LastUndoVer` 消费与 `wasTableActive` 守卫实现离表撤销恢复格焦（`P1-13`）及活动表行退化还焦编辑器；
  - **`Actions` & `WorkspaceModel` & `Shell`（含 M2..PR-A3）**：`NewShell(nil, nil)` / `Shell.Build()` 带 nil-model 护栏、`warmEditorFonts` 预热 `ProseFont@13`/`MonoFont@12`、`canvasEl.ObserveInput` 跟踪原生 `ui.InputCompose`/`InputText`/`InputPointerDown`；`BuildAppMenu` + 单一作用域 `RegisterRootShortcuts(dispatch, isEditable, isEditorFocused)`（`Alt+Up/Down` 走 `fireEditable` 驱动行/块移动，`Alt+PageDown/Up` 驱动大纲跳转）；新增 IPC 动作 `doc.read` / `doc.read:<path>` / `doc.outline` / `workspace.info` / `doc.apply_edit:<json>`（`ActionDocApplyEditPrefix` 受 `RequiresEditableMode` 保护、`expected_sha256` 并发守卫与 `Buffer.Transact` 单步撤销）；`WorkspaceModel` 内含 `ApplyReloadChecked`、`OutlineSig` 结构比较器 `outlineStructureEqual`、`runTreeRefreshLoop`、`cachedTreeRows`/`treeRev`、`tabBook`、`lastSavedDisk`、成对存盘令牌 `PrepareSave() (*SaveTx, bool)` / `(*SaveTx).Complete(writeErr)`、双槽 `WatchCoordinator`、`searchSyncedSess`/`searchSyncedVer`（`P1-11`）、`backtickPairTracker`（`P1-07`）、`SetFocusReadCallback`/`FocusReadPane`（`P2-06`）、`SetNativeIMEComposing`/`IsNativeIMEComposing`、`MoveLines`/`MoveTableRowAt`（`B1`）与 `undoRedo`（`LastUndoVer`）；`cmd/spanmd` 安装崩溃日志 `installCrashLog`（`debug.SetCrashOutput`）并经 `native_dialog.go` 在非主线程调用 `mygo.Dialog.Open`。

## 5. `internal/automation`、`internal/ctl` & `cmd/spmdctl` 自省、MCP 与 Ask 契约（`PR-07`/`PR-08`/Batch 7/`PR-A3`）

- **依赖边界约束**：`internal/automation` 严禁引入 `github.com/egoist/mygo` 或三方库，保持纯 stdlib 双向通信；`internal/ctl` 与 `cmd/spmdctl` 仅依赖 `internal/automation`、`internal/fs`（`I3`）与 Go stdlib，严禁引入 `mygo/ui`、`gomathgo`、`go-mermaid`、`internal/ui`、`internal/doc`、`internal/render` 或 `slices.SortFunc`。
- **源码落地**：`internal/automation/{semantic_ids,protocol,protocol_unix,protocol_windows,mygo_client,bridge,bootstrap_unix,bootstrap_other}.go`、`internal/ctl/{markdown,search,workspace,tools,mcp,ask}.go` + `ctl_test.go`，以及 `cmd/spmdctl/{main,main_test}.go`。
- **关键符号与边界**：
  - `semantic_ids.go`：`EnvAutomationSock = "SPANMD_SOCK"`、`EnvMyGoAutomation = "MYGO_AUTOMATION"`、`ProtocolVersion = 1`、全部 9 个标准 `SemanticId`（`SemanticWorkspaceSidebar` 等）+ `SemanticSearchBar`、`ActionWindowForceRepaint = "window.force_repaint"`、`CanonicalSemanticIDs()`、`IsCanonicalSemanticID()`；
  - `protocol.go` / `protocol_unix.go` / `protocol_windows.go`：`DialError` / `IsDialError(err)`（严格区分建连前拨号失败与已建连断线，支撑 `!connected` 安全降级防脑裂）、`Request`/`Response`（`ping`/`get_state`/`list_bounds`/`get_bounds`/`dispatch_action`/`capture`）、23 键精确对齐 Rust 的 `AppStateSnapshot`（`MarshalJSON` 强制将 `nil OpenTabs` 规范化为 `[]`）、`DefaultAppStateSnapshot()`、`defaultSocketEndpointForOS` / `normalizeEndpointForOS`（Unix 裸名映射 `os.TempDir()`，Windows 裸名及 `\\.\pipe\...` 映射 Named Pipe `\\.\pipe\<name>`，同时支持 `tcp:` 与 `@abstract`）、基于纯标准库 `syscall`/`unsafe` 重叠 I/O 的 `winPipeListener`/`winPipeConn`、`SendRequest(ctx, endpoint, req)`、`ParseAutomationSockArg`、`DeriveMyGoSocketPath` / `deriveMyGoSocketPathForOS`；
  - `internal/ctl`：
    - `markdown.go` & `search.go`：Pure-Go 1-based `ExtractOutline`（跳过 frontmatter 与 fenced 代码块，匹配 SpanMD slug）、`SliceLines`/`ExtractSection` 与 BM25 + CJK bigram `SearchWorkspace`（`sort.Slice`）；
    - `workspace.go`：`Space` / `NewSpace` 经 `sendLive`（仅 `IsDialError` 时回退 headless `WorkspaceFs`）、`ResolveWithinRoot`（符号链接逃逸阻断）及 `replacePreservingMixed`/`replaceRawLines`（无损保留 `MIXED`/`CRLF`/`LF`）；
    - `tools.go`：`ToolRegistry` / `NewToolRegistry(readOnly)` 单一真源 16 工具 Schema（8 只读 + 8 写/控，供 `MCPServer` 与 `Ask` 共用，`--read-only` 剔除并拦截写调用）；
    - `mcp.go`：`MCPServer.Serve` 自动探测并按原格式回复 `NDJSON` 与 `Content-Length` 帧，支持 `initialize`/`ping`/`tools/{list,call}`/`resources/{list,read}`（`spanmd:///...`）；
    - `ask.go`：`Ask(ctx, space, cfg, question)` 支持 `openai`、Anthropic `anthropic`（`SPANMD_AI_API_KEY`/`SPANMD_AI_BASE_URL`/环境变量回退）、`MaxSteps` / `MaxContextChars` 预算与无网络 `--dry-run`。
  - `cmd/spmdctl`：完整兼容 `ping`、`state`、`bounds`、`action`、`capture`，并新增 `mcp`、`ask`、`tools`、`search`、`read` 与 `--root`。

## 6. `internal/wiki`：纯 stdlib 双向链接、章节嵌入、反链与无损改名（`PR-A5`）

- **依赖边界约束**：`internal/wiki` 仅导入 Go 标准库（`net/url`、`path`、`sort`、`strconv`、`strings`、`unicode`、`unicode/utf8`），严禁磁盘 I/O（`I3`）、严禁 `slices.SortFunc`（Pitfall 23）、无 `[[` 文本走 0 分配快路径。
- **源码与 UI 集成**：
  - `internal/wiki/{scan,resolve,index}.go` + `wiki_test.go`：`ScanLinks`、`ExtractTitle`、`ExtractSection`、`BuildGraph` / `WithLive`、`ResolveTarget`、`Backlinks`、`ReferrerPaths`、`ExpandForPreview`（4 层防环嵌入）、`PlanRenameFileEdits` / `ApplyByteEdits`、`ParseWikiURI` / `EncodeWikiURIWithLine`。
  - [`internal/doc/session.go`](../../../internal/doc/session.go) `EditSource()` + [`outline.go`](../../../internal/doc/outline.go) `FindHeadingByAnchor` + [`live_preview.go`](../../../internal/doc/live_preview.go) `OnOpenWikiLink`；[`internal/ui/wiki_workspace.go`](../../../internal/ui/wiki_workspace.go) `RebuildWikiIndex`、`OpenLink`、`HandleFileDrop`（`Shell.OnFileDrop`）、`RenameDocument`（开窗单步撤销 + 闭盘保留原行尾）；`RenderBridge.SetOnLink` + `markdown.Options.OnLink`；`OutlinePanel` 共享 `ui.List[previewBlockItem]` 展示反链；动作 `wiki.open_link:`、`wiki.backlinks`、`wiki.rename:`。
  - **多 Space 隔离与 `v1` 持久化（`PR-A6`）**：[`internal/ui/spaces.go`](../../../internal/ui/spaces.go) 定义 `SpaceConfig`/`SpaceRecord`/`SpaceSummary`/`spaceSession`（Folder-as-Space + `"external"` 显式列表，严守 Pitfall 10/23）；`AddSpace`、`SwitchSpace`（懒水合未激活 Space，零磁盘预读）、`RemoveSpace`（不删盘）、`SetSpaceStorePath`/`LoadSpacesConfig`/`SaveSpacesConfig`（走 `WorkspaceFs` + `ConfigDir("spanmd")`）、`matchDeepestFolderSpace`（`OpenPath` 最深目录优先否则入 `"external"`）；[`sidebar.go`](../../../internal/ui/sidebar.go) `sidebar.spaces` 药丸切换条；动作 `space.add:`、`space.switch:`、`space.remove:`、`space.list`。
  - **纯 Sidecar 段落书签与原子查找替换（`PR-A7`）**：[`internal/ui/bookmarks.go`](../../../internal/ui/bookmarks.go) 定义 `BookmarkStore`/`Bookmark`、`NormalizeBookmarkExcerpt`（空白折叠、80 rune 上限）、`SetBookmarkStorePath`/`LoadBookmarks`/`SaveBookmarks`（严格经 `WorkspaceFs.{ReadBytes,WriteBytes}`，无 `os.*`）、`ToggleBookmarkAtCursor`（`ModeRead` 可用且零 `.md` 改写/置脏）、`RebindBookmarksForText`（编辑/重载/跳转时最近邻摘录重绑定）、`JumpToBookmark`、`RemoveBookmark`、`ActiveDocBookmarks`/`AllBookmarks`/`BookmarkListItems`（复用 `previewBlockItem` 守 Pitfall 23）与 `migrateBookmarksOnRename`；[`cmd/spanmd/main.go`](../../../cmd/spanmd/main.go) 新增 `resolveBookmarksStorePath`（`SPANMD_BOOKMARKS_FILE` / `ConfigDir("spanmd")/bookmarks.json`，自动化进程默认禁写）；[`outline_panel.go`](../../../internal/ui/outline_panel.go) 挂载稳态 Key 书签区（`outline.bookmark.toggle`、`outline.bookmarks` 共享 `ui.List[previewBlockItem]`、`outline.bookmark.<id>`）；[`workspace_model.go`](../../../internal/ui/workspace_model.go) 新增 `BookmarksRevSig`、`SearchReplaceSig`、`UpdateSearchReplaceText`、`ReplaceCurrentMatch`、`ReplaceAllMatches`（`sess.ApplyEdit`/`sess.ApplyEdits` 单步撤销保 `LF`/`CRLF`/`MIXED`）并在 `parseDispatchAction` 放行 `search.replace_text:` 原样空白；[`search_bar.go`](../../../internal/ui/search_bar.go) 新增仅可编辑态显示的 `search.replace_bar`（`ModeRead` 保持单行 `40px`）；动作 `bookmark.{toggle,jump:,remove:,list}`、`search.{replace_text:,replace,replace_all}`。
