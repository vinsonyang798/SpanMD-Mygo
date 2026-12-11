package ui

import (
	"context"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/egoist/mygo/ui/markdown"

	"spanmd/internal/automation"
	"spanmd/internal/doc"
	spanfs "spanmd/internal/fs"
	"spanmd/internal/render"
)

// WelcomeFileName is displayed in the title bar when no disk file is open.
const WelcomeFileName = "Welcome.md"

// WelcomeMarkdown provides built-in M1 parity demonstration content when launched with no arguments.
const WelcomeMarkdown = `# Welcome to SpanMD

SpanMD is a pure Go (` + "`CGO_ENABLED=0`" + `) + MyGo 1.0 native GPU Markdown viewer and editor.

Inline physics: $E = mc^2$ and CJK slot measurement $\text{速度 } v = \frac{s}{t}$.

$$x^2 + y^2 = 1 \tag{1}$$

| Shortcut | Mode / Action |
| :--- | :--- |
| Ctrl+1..4 | Read / Source / Split / LivePreview |
| Ctrl+Shift+E | Cycle viewing modes |
| Ctrl+Shift+R | Force repaint / settle frame |

` + "```mermaid" + `
flowchart LR
    A["WorkspaceFs"] --> B["RenderBridge (I6)"]
    B --> C["MyGo GPU"]
` + "```" + `
`

// TabItem is the view-model entry rendered in the workspace tab bar.
type TabItem struct {
	Path   string
	Title  string
	Active bool
	Dirty  bool
}

// SidebarRow is a flattened directory or file row rendered in the workspace sidebar.
type SidebarRow struct {
	Path     string
	Name     string
	Depth    int
	IsDir    bool
	Expanded bool
}

// ReadScrollTarget identifies a virtualized Read-mode outline jump without polluting PreviewSyncBlock.
type ReadScrollTarget struct {
	Seq   uint64
	Block int
}

// OpenFileDialogFunc prompts the user for a Markdown file or workspace path and returns the chosen path
// (or empty string on cancellation).
type OpenFileDialogFunc func(ctx context.Context, defaultDir string) (string, error)

type watchSlot struct {
	target string
	stop   func()
	cancel context.CancelFunc
	gen    uint64
}

type inFlightSave struct {
	sess    *doc.DocumentSession
	version uint64
	ending  string
	content string
}

type savedDiskRecord struct {
	content string
	savedAt time.Time
}

// LoadedDocument holds disk bytes/metadata read off the UI thread before mounting.
type LoadedDocument struct {
	Path               string
	RawContent         string
	Ending             spanfs.LineEnding
	WorkspaceRoot      string
	Tree               []spanfs.DirEntry
	ExpectedSession    *doc.DocumentSession
	ExpectedVersion    uint64
	HasExpectedVersion bool
}

type tabBook struct {
	order    []string
	sessions map[string]*doc.DocumentSession
	active   string
}

type chromeState struct {
	sidebarOpen      bool
	outlineOpen      bool
	searchOpen       bool
	openPathOpen     bool
	openPathValue    string
	workspaceRoot    string
	tree             []spanfs.DirEntry
	collapsedDirs    map[string]bool
	search           doc.SearchState
	activeHeadingIdx int
	splitPrevMode    doc.EditorMode
}

// FormatWindowTitle formats the canonical window title: "<filename>[*] [<Mode>] - SpanMD".
func FormatWindowTitle(filePath string, dirty bool, mode doc.EditorMode) string {
	name := WelcomeFileName
	trimmed := strings.TrimSpace(filePath)
	if trimmed != "" {
		base := filepath.Base(trimmed)
		if base != "" && base != "." && base != string(filepath.Separator) {
			name = base
		}
	}
	star := ""
	if dirty {
		star = "*"
	}
	return fmt.Sprintf("%s%s [%s] - SpanMD", name, star, mode.String())
}

// WorkspaceModel owns open workspace state, reactive UI signals, DocumentSession tabs,
// EditorController, RenderBridge, WatchCoordinator, and automation.Registry synchronization.
type WorkspaceModel struct {
	fs       spanfs.WorkspaceFs
	engine   render.RenderEngine
	registry *automation.Registry

	Theme               SpanMDTheme
	Bridge              *RenderBridge
	Controller          *EditorController
	ContentSig          *ui.Signal[string]
	ModeSig             *ui.Signal[doc.EditorMode]
	TitleSig            *ui.Signal[string]
	StatusSig           *ui.Signal[string]
	DocPathSig          *ui.Signal[string]
	ErrorSig            *ui.Signal[string]
	FrameTickSig        *ui.Signal[uint64]
	SidebarOpenSig      *ui.Signal[bool]
	OutlineOpenSig      *ui.Signal[bool]
	SearchOpenSig        *ui.Signal[bool]
	SearchQuerySig       *ui.Signal[string]
	SearchCountSig       *ui.Signal[string]
	SearchFocusTickSig   *ui.Signal[uint64]
	OpenPathOpenSig      *ui.Signal[bool]
	OpenPathValueSig     *ui.Signal[string]
	OpenPathFocusTickSig *ui.Signal[uint64]
	TableSourceToggleSig *ui.Signal[uint64]
	TreeSig              *ui.Signal[[]SidebarRow]
	OutlineSig          *ui.Signal[[]doc.HeadingItem]
	ActiveHeadingIdxSig *ui.Signal[int]
	TabsSig             *ui.Signal[[]TabItem]
	WorkspaceRootSig    *ui.Signal[string]
	AssetRevSig         *ui.Signal[uint64]
	ActiveBlockSig      *ui.Signal[int]
	PreviewSyncBlockSig *ui.Signal[int]
	ReadScrollTargetSig *ui.Signal[ReadScrollTarget]
	LargeDocSig         *ui.Signal[bool]
	IMEMarkedTextSig    *ui.Signal[string]
	ReadScroll          *ui.ScrollState

	mu               sync.Mutex
	tabs             tabBook
	chrome           chromeState
	scrollOffsetY    float32
	lastError        string
	cursorState      *editor.State
	cursorPos        editor.Pos
	cursorSel        editor.Selection
	activeBlockIdx   *int
	previewSyncBlock *int
	readScrollSeq   uint64
	outlineJumpSeq  atomic.Uint64
	jumpPinnedBlock int
	imeMarkedText   *string
	savingPaths      map[string]int
	inFlightSaves    map[string][]inFlightSave
	lastSavedDisk    map[string]savedDiskRecord
	projector        doc.LivePreviewProjector
	clipboard        ClipboardProvider
	openDialogFn     OpenFileDialogFunc
	titleFn          func(string)
	repaintFn        func()
	quitFn           func()
	focusRootFn      func()
	focusEditorFn    func() bool
	focusEditorToken uint64
	runOnMainFn      func(func())
	markdownView     atomic.Pointer[markdown.ViewElement]

	rootWatch watchSlot
	fileWatch watchSlot

	cachedContentSess      *doc.DocumentSession
	cachedContentVer       uint64
	cachedContentEnding    string
	cachedContentEndingRev uint64
	cachedContentStr       string

	cachedBlocksSess *doc.DocumentSession
	cachedBlocksVer  uint64
	cachedBlocksRaw  string
	cachedBlocks     []previewBlockItem
}

// PreviewBlockItems returns block slices for virtualized Read/Split lists, memoized by session and AST version.
func (m *WorkspaceModel) PreviewBlockItems(sess *doc.DocumentSession, rawContent string) []previewBlockItem {
	if sess == nil {
		return nil
	}
	sess.SyncASTIfNeeded()
	ver := sess.LastVer

	m.mu.Lock()
	if m.cachedBlocksSess == sess && m.cachedBlocksVer == ver && m.cachedBlocksRaw == rawContent {
		items := m.cachedBlocks
		m.mu.Unlock()
		return items
	}
	m.mu.Unlock()

	items := buildPreviewBlockItems(sess, rawContent)

	m.mu.Lock()
	m.cachedBlocksSess = sess
	m.cachedBlocksVer = ver
	m.cachedBlocksRaw = rawContent
	m.cachedBlocks = items
	m.mu.Unlock()
	return items
}

// NewWorkspaceModel constructs a WorkspaceModel initialized with Welcome.md in Read mode.
func NewWorkspaceModel(workspaceFS spanfs.WorkspaceFs, engine render.RenderEngine, reg *automation.Registry) *WorkspaceModel {
	if reg == nil {
		reg = automation.NewRegistry()
	}
	theme := NewSpanMDTheme(true, DefaultTypography())
	bridge := NewRenderBridge(engine, workspaceFS, theme, DefaultHandleCacheCapacity)
	sess := doc.NewDocumentSession(WelcomeFileName, WelcomeMarkdown, doc.ModeRead)
	ctrl := NewEditorController(sess.State)

	m := &WorkspaceModel{
		fs:                  workspaceFS,
		engine:              engine,
		registry:            reg,
		Theme:               theme,
		Bridge:              bridge,
		Controller:          ctrl,
		ContentSig:          ui.NewSignal(WelcomeMarkdown),
		ModeSig:             ui.NewSignal(doc.ModeRead),
		TitleSig:            ui.NewSignal(FormatWindowTitle(WelcomeFileName, false, doc.ModeRead)),
		StatusSig:           ui.NewSignal(""),
		DocPathSig:          ui.NewSignal(WelcomeFileName),
		ErrorSig:            ui.NewSignal(""),
		FrameTickSig:        ui.NewSignal[uint64](0),
		SidebarOpenSig:      ui.NewSignal(true),
		OutlineOpenSig:      ui.NewSignal(true),
		SearchOpenSig:        ui.NewSignal(false),
		SearchQuerySig:       ui.NewSignal(""),
		SearchCountSig:       ui.NewSignal(""),
		SearchFocusTickSig:   ui.NewSignal[uint64](0),
		OpenPathOpenSig:      ui.NewSignal(false),
		OpenPathValueSig:     ui.NewSignal(""),
		OpenPathFocusTickSig: ui.NewSignal[uint64](0),
		TableSourceToggleSig: ui.NewSignal[uint64](0),
		TreeSig:             ui.NewSignalFunc[[]SidebarRow](nil, slices.Equal),
		OutlineSig:          ui.NewSignalFunc[[]doc.HeadingItem](nil, slices.Equal),
		ActiveHeadingIdxSig: ui.NewSignal(-1),
		TabsSig:             ui.NewSignalFunc[[]TabItem](nil, slices.Equal),
		WorkspaceRootSig:    ui.NewSignal(""),
		AssetRevSig:         ui.NewSignal[uint64](0),
		ActiveBlockSig:      ui.NewSignal(-1),
		PreviewSyncBlockSig: ui.NewSignal(-1),
		ReadScrollTargetSig: ui.NewSignal(ReadScrollTarget{Block: -1}),
		LargeDocSig:         ui.NewSignal(false),
		IMEMarkedTextSig:    ui.NewSignal(""),
		ReadScroll:          ui.NewScrollState(),
		savingPaths:         make(map[string]int),
		inFlightSaves:       make(map[string][]inFlightSave),
		lastSavedDisk:       make(map[string]savedDiskRecord),
		projector:           doc.NewLivePreviewProjector(),
		jumpPinnedBlock:     -1,
		tabs: tabBook{
			order:    []string{WelcomeFileName},
			sessions: map[string]*doc.DocumentSession{WelcomeFileName: sess},
			active:   WelcomeFileName,
		},
		chrome: chromeState{
			sidebarOpen:      true,
			outlineOpen:      true,
			searchOpen:       false,
			collapsedDirs:    make(map[string]bool),
			search:           doc.SearchState{Active: -1},
			activeHeadingIdx: -1,
			splitPrevMode:    doc.ModeRead,
		},
	}
	sigSnap, _, _ := m.collectSignalsAndSnapshotLocked()
	m.applySignals(sigSnap)
	return m
}

func (m *WorkspaceModel) activeSessionLocked() *doc.DocumentSession {
	if m.tabs.active == "" || m.tabs.sessions == nil {
		return nil
	}
	return m.tabs.sessions[m.tabs.active]
}

// SetTitleCallback registers a callback invoked whenever window_title changes.
func (m *WorkspaceModel) SetTitleCallback(fn func(string)) {
	m.mu.Lock()
	m.titleFn = fn
	m.mu.Unlock()
}

// SetRepaintCallback registers a callback invoked on window.force_repaint.
func (m *WorkspaceModel) SetRepaintCallback(fn func()) {
	m.mu.Lock()
	m.repaintFn = fn
	m.mu.Unlock()
}

// SetQuitCallback registers a callback invoked on app.quit.
func (m *WorkspaceModel) SetQuitCallback(fn func()) {
	m.mu.Lock()
	m.quitFn = fn
	m.mu.Unlock()
}

// SetFocusRootCallback registers a callback invoked when returning focus to the root view (e.g. CloseSearch).
func (m *WorkspaceModel) SetFocusRootCallback(fn func()) {
	m.mu.Lock()
	m.focusRootFn = fn
	m.mu.Unlock()
}

// SetFocusEditorCallback registers a callback returning focus to the active mounted editor view.
func (m *WorkspaceModel) SetFocusEditorCallback(fn func() bool) uint64 {
	m.mu.Lock()
	m.focusEditorToken++
	tok := m.focusEditorToken
	m.focusEditorFn = fn
	m.mu.Unlock()
	return tok
}

// ClearFocusEditorCallback removes the active editor focus callback if token still matches the owner.
func (m *WorkspaceModel) ClearFocusEditorCallback(token uint64) {
	m.mu.Lock()
	if m.focusEditorToken == token {
		m.focusEditorFn = nil
	}
	m.mu.Unlock()
}

// SetOpenFileDialogFunc registers the native or mock file-picker callback used by ActionFileOpenDialog.
func (m *WorkspaceModel) SetOpenFileDialogFunc(fn OpenFileDialogFunc) {
	m.mu.Lock()
	m.openDialogFn = fn
	m.mu.Unlock()
}

// OpenFileDialogFunc returns the registered file-picker callback, if any.
func (m *WorkspaceModel) OpenFileDialogFunc() OpenFileDialogFunc {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.openDialogFn
}

// DefaultOpenDir returns a sensible initial directory for Open File dialogs.
func (m *WorkspaceModel) DefaultOpenDir() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	if sess := m.activeSessionLocked(); sess != nil && sess.FilePath != "" && sess.FilePath != WelcomeFileName {
		return filepath.Dir(sess.FilePath)
	}
	return m.chrome.workspaceRoot
}

func defaultOpenInputValue(defaultDir string) string {
	trimmed := strings.TrimSpace(defaultDir)
	if trimmed == "" {
		return ""
	}
	clean := filepath.Clean(trimmed)
	if strings.HasSuffix(clean, string(filepath.Separator)) {
		return clean
	}
	return clean + string(filepath.Separator)
}

func (m *WorkspaceModel) restoreWorkspaceFocus(editable bool, focusEditor func() bool, focusRoot func()) {
	if editable && focusEditor != nil && focusEditor() {
		return
	}
	if focusRoot != nil {
		focusRoot()
	}
}

// OpenPathFallback activates the inline path input bar seeded with defaultDir and, when
// reason is non-empty, surfaces the failure message in ErrorSig/LastError.
func (m *WorkspaceModel) OpenPathFallback(defaultDir, reason string) {
	if strings.TrimSpace(defaultDir) == "" {
		defaultDir = m.DefaultOpenDir()
	}
	prefill := defaultOpenInputValue(defaultDir)

	m.mu.Lock()
	m.chrome.searchOpen = false
	m.chrome.search.Clear()
	m.chrome.openPathOpen = true
	if prefill != "" || m.chrome.openPathValue == "" {
		m.chrome.openPathValue = prefill
	}
	if msg := strings.TrimSpace(reason); msg != "" {
		m.lastError = msg
	}
	sigSnap, title, titleCb := m.collectSignalsAndSnapshotLocked()
	m.mu.Unlock()

	m.applySignals(sigSnap)
	if m.OpenPathFocusTickSig != nil {
		m.OpenPathFocusTickSig.Update(func(n uint64) uint64 { return n + 1 })
	}
	if titleCb != nil {
		titleCb(title)
	}
}

// UpdateOpenPathValue stores val from either direct model calls or OpenPathBar input edits.
func (m *WorkspaceModel) UpdateOpenPathValue(val string) {
	m.mu.Lock()
	changed := m.chrome.openPathValue != val
	m.chrome.openPathValue = val
	if changed {
		m.buildAndPublishSnapshotLocked()
	}
	m.mu.Unlock()
	if m.OpenPathValueSig != nil && m.OpenPathValueSig.Peek() != val {
		m.OpenPathValueSig.Set(val)
	}
}

// CloseOpenPathBar hides the inline path input bar and restores keyboard focus to the active pane.
func (m *WorkspaceModel) CloseOpenPathBar() bool {
	m.mu.Lock()
	if !m.chrome.openPathOpen {
		m.mu.Unlock()
		return false
	}
	m.chrome.openPathOpen = false
	sess := m.activeSessionLocked()
	editable := sess != nil && sess.Mode.IsEditable()
	focusEditor := m.focusEditorFn
	focusRoot := m.focusRootFn
	sigSnap, title, titleCb := m.collectSignalsAndSnapshotLocked()
	m.mu.Unlock()

	m.applySignals(sigSnap)
	if titleCb != nil {
		titleCb(title)
	}
	m.restoreWorkspaceFocus(editable, focusEditor, focusRoot)
	return true
}

func (m *WorkspaceModel) ResolveOpenPathInput() (string, error) {
	var raw string
	if m.OpenPathValueSig != nil {
		raw = m.OpenPathValueSig.Peek()
	}
	if strings.TrimSpace(raw) == "" {
		m.mu.Lock()
		raw = m.chrome.openPathValue
		m.mu.Unlock()
	}
	trimmed := strings.TrimSpace(raw)
	baseDir := m.DefaultOpenDir()
	if trimmed == "" || (baseDir != "" && trimmed == defaultOpenInputValue(baseDir)) {
		return "", fmt.Errorf("enter a file path to open")
	}
	if strings.HasPrefix(trimmed, "~/") {
		if home := strings.TrimSpace(os.Getenv("HOME")); home != "" {
			trimmed = filepath.Join(home, trimmed[2:])
		}
	}
	if !filepath.IsAbs(trimmed) && !strings.HasPrefix(trimmed, `\\`) && !strings.HasPrefix(trimmed, "//") && !strings.HasPrefix(trimmed, "file://") && baseDir != "" {
		trimmed = filepath.Join(baseDir, trimmed)
	}
	return trimmed, nil
}

// OpenFromDialog prompts via OpenFileDialogFunc and opens the selected path (returning opened=false on cancel).
// On error, timeout, or missing handler, it surfaces the error reason and opens the inline path fallback bar.
func (m *WorkspaceModel) OpenFromDialog(ctx context.Context) (activeFile string, opened bool, err error) {
	if ctx == nil {
		ctx = context.Background()
	}
	defaultDir := m.DefaultOpenDir()
	fn := m.OpenFileDialogFunc()
	if fn == nil {
		err := fmt.Errorf("file open dialog unavailable")
		m.OpenPathFallback(defaultDir, err.Error())
		return "", false, err
	}
	type dialogResult struct {
		chosen string
		err    error
	}
	ch := make(chan dialogResult, 1)
	go func() {
		chosen, dlgErr := fn(ctx, defaultDir)
		ch <- dialogResult{chosen: chosen, err: dlgErr}
	}()
	var res dialogResult
	select {
	case res = <-ch:
	case <-ctx.Done():
		err := ctx.Err()
		m.OpenPathFallback(defaultDir, fmt.Sprintf("file open dialog unavailable: %v", err))
		return "", false, err
	}
	if res.err != nil {
		m.OpenPathFallback(defaultDir, res.err.Error())
		return "", false, res.err
	}
	if strings.TrimSpace(res.chosen) == "" {
		return m.DocPathSig.Peek(), false, nil
	}
	if err := m.OpenPath(ctx, res.chosen); err != nil {
		return "", false, err
	}
	return m.DocPathSig.Peek(), true, nil
}

// SetMainThreadRunner registers the UI main-thread scheduler (e.g. mygo.RunOnMain) used by WatchCoordinator.
func (m *WorkspaceModel) SetMainThreadRunner(fn func(func())) {
	m.mu.Lock()
	m.runOnMainFn = fn
	m.mu.Unlock()
}

// SetClipboardProvider configures the clipboard source used by editor.paste.
func (m *WorkspaceModel) SetClipboardProvider(p ClipboardProvider) {
	m.mu.Lock()
	m.clipboard = p
	m.mu.Unlock()
}

// SetFallbackClipboardProvider configures a clipboard source only when none is already set.
func (m *WorkspaceModel) SetFallbackClipboardProvider(p ClipboardProvider) {
	m.mu.Lock()
	if m.clipboard == nil {
		m.clipboard = p
	}
	m.mu.Unlock()
}

// ClipboardProvider returns the configured clipboard source, if any.
func (m *WorkspaceModel) ClipboardProvider() ClipboardProvider {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.clipboard
}

// SetMarkdownView stores the mounted markdown.ViewElement for anchor scrolling from outline jumps.
func (m *WorkspaceModel) SetMarkdownView(v *markdown.ViewElement) {
	m.markdownView.Store(v)
}

// SetScrollOffsetY updates the tracked vertical scroll offset without touching UI signals.
func (m *WorkspaceModel) SetScrollOffsetY(y float32) {
	m.mu.Lock()
	if m.scrollOffsetY == y {
		m.mu.Unlock()
		return
	}
	m.scrollOffsetY = y
	m.buildAndPublishSnapshotLocked()
	m.mu.Unlock()
}

// WorkspaceRoot returns the current workspace directory path, if any.
func (m *WorkspaceModel) WorkspaceRoot() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.chrome.workspaceRoot
}

// WindowTitle returns the formatted current window title.
func (m *WorkspaceModel) WindowTitle() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	sess := m.activeSessionLocked()
	if sess == nil {
		return FormatWindowTitle(WelcomeFileName, false, doc.ModeRead)
	}
	return FormatWindowTitle(sess.FilePath, sess.Dirty, sess.Mode)
}

// Mode returns the current EditorMode.
func (m *WorkspaceModel) Mode() doc.EditorMode {
	m.mu.Lock()
	defer m.mu.Unlock()
	sess := m.activeSessionLocked()
	if sess == nil {
		return doc.ModeRead
	}
	return sess.Mode
}

// LoadFromPath reads a file or workspace folder asynchronously via WorkspaceFs (safe off UI thread).
func (m *WorkspaceModel) LoadFromPath(ctx context.Context, rawPath string) (LoadedDocument, error) {
	if m.fs == nil {
		return LoadedDocument{}, fmt.Errorf("workspace filesystem unavailable")
	}
	norm := m.fs.NormalizePath(ctx, rawPath)
	if norm == "" {
		return LoadedDocument{}, fmt.Errorf("empty path")
	}
	isDir, _, err := m.fs.Metadata(ctx, norm)
	if err != nil {
		return LoadedDocument{}, err
	}
	if isDir {
		entries, listErr := m.fs.ListDir(ctx, norm, spanfs.DefaultListDirOptions())
		if listErr != nil {
			return LoadedDocument{}, listErr
		}
		chosen, ok := pickInitialWorkspaceFile(entries)
		if !ok {
			return LoadedDocument{}, fmt.Errorf("no markdown file found in %q", norm)
		}
		raw, ending, finalPath, readErr := m.fs.ReadDocument(ctx, chosen)
		if readErr != nil {
			return LoadedDocument{}, readErr
		}
		return LoadedDocument{
			Path:          finalPath,
			RawContent:    raw,
			Ending:        ending,
			WorkspaceRoot: norm,
			Tree:          entries,
		}, nil
	}

	raw, ending, finalPath, err := m.fs.ReadDocument(ctx, norm)
	if err != nil {
		return LoadedDocument{}, err
	}
	loaded := LoadedDocument{
		Path:       finalPath,
		RawContent: raw,
		Ending:     ending,
	}
	if m.WorkspaceRoot() == "" {
		parentDir := filepath.Dir(finalPath)
		if entries, listErr := m.fs.ListDir(ctx, parentDir, spanfs.SingleFileParentListDirOptions()); listErr == nil {
			loaded.WorkspaceRoot = parentDir
			loaded.Tree = entries
		}
	}
	return loaded, nil
}

func pickInitialWorkspaceFile(entries []spanfs.DirEntry) (string, bool) {
	var firstMD string
	var walk func([]spanfs.DirEntry) (string, bool)
	walk = func(list []spanfs.DirEntry) (string, bool) {
		for _, e := range list {
			if e.IsDir {
				continue
			}
			if strings.EqualFold(e.Name, "README.md") {
				return e.Path, true
			}
			lower := strings.ToLower(e.Name)
			if firstMD == "" && (strings.HasSuffix(lower, ".md") || strings.HasSuffix(lower, ".markdown")) {
				firstMD = e.Path
			}
		}
		for _, e := range list {
			if e.IsDir {
				if p, ok := walk(e.Children); ok {
					return p, true
				}
			}
		}
		return "", false
	}
	if p, ok := walk(entries); ok {
		return p, true
	}
	if firstMD != "" {
		return firstMD, true
	}
	return "", false
}

// ApplyLoadedDocument activates or opens loaded in the tabBook on the UI thread.
// Re-opening an already open path switches to the existing session without losing edits or undo history.
func (m *WorkspaceModel) ApplyLoadedDocument(loaded LoadedDocument) {
	path := loaded.Path
	if m.fs != nil && path != "" && path != WelcomeFileName {
		if norm := m.fs.NormalizePath(context.Background(), path); norm != "" {
			path = norm
		}
	}

	m.mu.Lock()
	if m.tabs.sessions == nil {
		m.tabs.sessions = make(map[string]*doc.DocumentSession)
	}
	if existing, ok := m.tabs.sessions[path]; ok && existing != nil {
		m.tabs.active = path
		m.Controller.Bind(existing.State)
		m.resetCursorCacheLocked(existing)
		m.Bridge.SetDocPath(path)
		m.lastError = ""
		m.imeMarkedText = nil
		m.chrome.openPathOpen = false
		m.jumpPinnedBlock = -1
		_, sel := m.activeCursorLocked(existing)
		m.chrome.activeHeadingIdx = existing.OutlineIndexAtByte(existing.ClampByte(sel.Head))
		if loaded.WorkspaceRoot != "" && m.chrome.workspaceRoot == "" {
			m.chrome.workspaceRoot = loaded.WorkspaceRoot
			m.chrome.tree = loaded.Tree
		}
		m.recomputeSearchLocked(existing)
		m.syncModeBlocksOnSwitchLocked(existing, existing.Mode)
		sigSnap, title, titleCb := m.collectSignalsAndSnapshotLocked()
		m.mu.Unlock()

		m.applySignals(sigSnap)
		if titleCb != nil {
			titleCb(title)
		}
		m.syncWatchTarget()
		m.syncSignalsOnly()
		return
	}

	mode := doc.ModeRead
	if cur := m.activeSessionLocked(); cur != nil {
		mode = cur.Mode
	}
	sess := doc.NewDocumentSession(path, loaded.RawContent, mode)
	if loaded.Ending != "" {
		sess.LineEnding = string(loaded.Ending)
	}
	if len(m.tabs.order) == 1 && m.tabs.order[0] == WelcomeFileName {
		if ws := m.tabs.sessions[WelcomeFileName]; ws != nil && !ws.Dirty && path != WelcomeFileName {
			delete(m.tabs.sessions, WelcomeFileName)
			m.tabs.order = nil
		}
	}
	if !slices.Contains(m.tabs.order, path) {
		m.tabs.order = append(m.tabs.order, path)
	}
	m.tabs.sessions[path] = sess
	m.tabs.active = path
	if path != "" && path != WelcomeFileName {
		if m.lastSavedDisk == nil {
			m.lastSavedDisk = make(map[string]savedDiskRecord)
		}
		m.lastSavedDisk[path] = savedDiskRecord{content: loaded.RawContent, savedAt: time.Now()}
	}
	m.Controller.Bind(sess.State)
	m.resetCursorCacheLocked(sess)
	m.Bridge.SetDocPath(path)
	m.lastError = ""
	m.imeMarkedText = nil
	m.chrome.openPathOpen = false
	m.jumpPinnedBlock = -1
	m.chrome.activeHeadingIdx = sess.OutlineIndexAtByte(0)
	m.scrollOffsetY = 0
	if loaded.WorkspaceRoot != "" && m.chrome.workspaceRoot != loaded.WorkspaceRoot {
		m.chrome.workspaceRoot = loaded.WorkspaceRoot
		m.chrome.tree = loaded.Tree
		m.chrome.collapsedDirs = make(map[string]bool)
	}
	m.recomputeSearchLocked(sess)
	m.syncModeBlocksOnSwitchLocked(sess, sess.Mode)
	sigSnap, title, titleCb := m.collectSignalsAndSnapshotLocked()
	m.mu.Unlock()

	m.applySignals(sigSnap)
	if m.ReadScrollTargetSig != nil {
		m.ReadScrollTargetSig.Set(ReadScrollTarget{Block: -1})
	}
	if m.ReadScroll != nil {
		m.ReadScroll.ScrollTo(0, 0)
	}
	if titleCb != nil {
		titleCb(title)
	}
	m.syncWatchTarget()
}

// OpenPath loads rawPath via WorkspaceFs (or switches to it if already open) and activates it.
func (m *WorkspaceModel) OpenPath(ctx context.Context, rawPath string) error {
	if m.fs != nil {
		norm := m.fs.NormalizePath(ctx, rawPath)
		if norm != "" {
			m.mu.Lock()
			if existing, ok := m.tabs.sessions[norm]; ok && existing != nil {
				m.activateExistingTabLocked(norm, existing)
				sigSnap, title, titleCb := m.collectSignalsAndSnapshotLocked()
				m.mu.Unlock()
				m.applySignals(sigSnap)
				if titleCb != nil {
					titleCb(title)
				}
				m.syncWatchTarget()
				m.syncSignalsOnly()
				return nil
			}
			m.mu.Unlock()
		}
	}

	loaded, err := m.LoadFromPath(ctx, rawPath)
	if err != nil {
		m.RecordError(err.Error())
		return err
	}
	m.ApplyLoadedDocument(loaded)
	return nil
}

func (m *WorkspaceModel) activateExistingTabLocked(path string, sess *doc.DocumentSession) {
	m.tabs.active = path
	m.Controller.Bind(sess.State)
	m.resetCursorCacheLocked(sess)
	m.Bridge.SetDocPath(path)
	m.lastError = ""
	m.imeMarkedText = nil
	m.chrome.openPathOpen = false
	m.jumpPinnedBlock = -1
	_, sel := m.activeCursorLocked(sess)
	m.chrome.activeHeadingIdx = sess.OutlineIndexAtByte(sess.ClampByte(sel.Head))
	m.scrollOffsetY = 0
	m.recomputeSearchLocked(sess)
	m.syncModeBlocksOnSwitchLocked(sess, sess.Mode)
}

// PrepareReload checks active document state and reads fresh content off the UI thread.
func (m *WorkspaceModel) PrepareReload(ctx context.Context) (LoadedDocument, bool, error) {
	m.mu.Lock()
	sess := m.activeSessionLocked()
	var activePath string
	var expectedVer uint64
	var hasVer bool
	dirty := false
	if sess != nil {
		activePath = sess.FilePath
		dirty = sess.Dirty || (sess.Buffer != nil && sess.Buffer.Modified())
		if sess.Buffer != nil {
			expectedVer = sess.Buffer.Version()
			hasVer = true
		}
	}
	m.mu.Unlock()

	if activePath == "" || activePath == WelcomeFileName {
		return LoadedDocument{}, false, nil
	}
	if dirty {
		return LoadedDocument{}, true, fmt.Errorf("cannot reload while document has unsaved changes")
	}
	loaded, err := m.LoadFromPath(ctx, activePath)
	if err != nil {
		return LoadedDocument{}, false, err
	}
	loaded.ExpectedSession = sess
	loaded.ExpectedVersion = expectedVer
	loaded.HasExpectedVersion = hasVer
	return loaded, false, nil
}

// ApplyReload applies externally loaded disk content onto the matching session via EditRemote,
// aborting safely if concurrent local edits happened while disk read was in flight.
func (m *WorkspaceModel) ApplyReload(loaded LoadedDocument) {
	_ = m.ApplyReloadChecked(loaded)
}

// ApplyReloadChecked applies loaded disk content unless concurrent local edits modified the buffer.
func (m *WorkspaceModel) ApplyReloadChecked(loaded LoadedDocument) error {
	if loaded.Path == "" {
		return nil
	}
	path := loaded.Path
	if m.fs != nil {
		if norm := m.fs.NormalizePath(context.Background(), path); norm != "" {
			path = norm
		}
	}

	m.mu.Lock()
	syncActive := false
	var abortErr error
	if sess := m.tabs.sessions[path]; sess != nil {
		bufModified := sess.Buffer != nil && sess.Buffer.Modified()
		verChanged := loaded.HasExpectedVersion && sess.Buffer != nil && sess.Buffer.Version() != loaded.ExpectedVersion
		sessChanged := loaded.ExpectedSession != nil && sess != loaded.ExpectedSession
		if sess.Dirty || bufModified || verChanged || sessChanged {
			if bufModified {
				sess.Dirty = true
			}
			if sessChanged {
				abortErr = fmt.Errorf("document session changed before reload completed")
			} else {
				abortErr = fmt.Errorf("cannot reload while document has unsaved changes")
			}
			m.lastError = abortErr.Error()
		} else {
			sess.ApplyExternalReload(loaded.RawContent, true)
			if loaded.Ending != "" {
				sess.LineEnding = string(loaded.Ending)
			}
			if m.lastSavedDisk == nil {
				m.lastSavedDisk = make(map[string]savedDiskRecord)
			}
			m.lastSavedDisk[path] = savedDiskRecord{content: loaded.RawContent, savedAt: time.Now()}
			if sess == m.activeSessionLocked() {
				m.lastError = ""
				m.recomputeSearchLocked(sess)
				syncActive = true
			}
		}
	}
	sigSnap, title, titleCb := m.collectSignalsAndSnapshotLocked()
	m.mu.Unlock()

	m.applySignals(sigSnap)
	if titleCb != nil {
		titleCb(title)
	}
	if syncActive {
		m.SyncFromEditor()
	}
	return abortErr
}

// ReloadCurrent reloads the active disk document via EditRemote when unmodified.
func (m *WorkspaceModel) ReloadCurrent(ctx context.Context) error {
	loaded, _, err := m.PrepareReload(ctx)
	if err != nil {
		m.RecordError(err.Error())
		return err
	}
	return m.ApplyReloadChecked(loaded)
}

// NextTab switches to the next open tab, wrapping around.
func (m *WorkspaceModel) NextTab() string {
	m.mu.Lock()
	if len(m.tabs.order) <= 1 {
		active := m.tabs.active
		m.mu.Unlock()
		return active
	}
	idx := slices.Index(m.tabs.order, m.tabs.active)
	if idx < 0 {
		idx = 0
	} else {
		idx = (idx + 1) % len(m.tabs.order)
	}
	m.mu.Unlock()
	m.SelectTabIndex(idx)
	return m.DocPathSig.Peek()
}

// PrevTab switches to the previous open tab, wrapping around.
func (m *WorkspaceModel) PrevTab() string {
	m.mu.Lock()
	if len(m.tabs.order) <= 1 {
		active := m.tabs.active
		m.mu.Unlock()
		return active
	}
	idx := slices.Index(m.tabs.order, m.tabs.active)
	if idx < 0 {
		idx = 0
	} else {
		idx = (idx + len(m.tabs.order) - 1) % len(m.tabs.order)
	}
	m.mu.Unlock()
	m.SelectTabIndex(idx)
	return m.DocPathSig.Peek()
}

// SelectTabIndex activates the tab at idx if in range.
func (m *WorkspaceModel) SelectTabIndex(idx int) bool {
	m.mu.Lock()
	if idx < 0 || idx >= len(m.tabs.order) {
		m.mu.Unlock()
		return false
	}
	target := m.tabs.order[idx]
	sess := m.tabs.sessions[target]
	if sess == nil {
		m.mu.Unlock()
		return false
	}
	m.activateExistingTabLocked(target, sess)
	sigSnap, title, titleCb := m.collectSignalsAndSnapshotLocked()
	m.mu.Unlock()

	m.applySignals(sigSnap)
	if m.ReadScrollTargetSig != nil {
		m.ReadScrollTargetSig.Set(ReadScrollTarget{Block: -1})
	}
	if m.ReadScroll != nil {
		m.ReadScroll.ScrollTo(0, 0)
	}
	if titleCb != nil {
		titleCb(title)
	}
	m.syncWatchTarget()
	m.syncSignalsOnly()
	return true
}

// CloseTabIndex removes the tab at idx, activating an adjacent tab or resetting to Welcome.md if empty.
func (m *WorkspaceModel) CloseTabIndex(idx int) bool {
	m.mu.Lock()
	if idx < 0 || idx >= len(m.tabs.order) {
		m.mu.Unlock()
		return false
	}
	prevMode := doc.ModeRead
	if cur := m.activeSessionLocked(); cur != nil {
		prevMode = cur.Mode
	}
	prevActive := m.tabs.active
	removed := m.tabs.order[idx]
	m.tabs.order = append(m.tabs.order[:idx], m.tabs.order[idx+1:]...)
	delete(m.tabs.sessions, removed)
	delete(m.lastSavedDisk, removed)

	activeChanged := false
	if len(m.tabs.order) == 0 {
		ws := doc.NewDocumentSession(WelcomeFileName, WelcomeMarkdown, prevMode)
		m.tabs.order = []string{WelcomeFileName}
		m.tabs.sessions[WelcomeFileName] = ws
		m.tabs.active = WelcomeFileName
		m.activateExistingTabLocked(WelcomeFileName, ws)
		activeChanged = true
	} else if removed == prevActive {
		nextIdx := idx
		if nextIdx >= len(m.tabs.order) {
			nextIdx = len(m.tabs.order) - 1
		}
		nextPath := m.tabs.order[nextIdx]
		if nextSess := m.tabs.sessions[nextPath]; nextSess != nil {
			m.activateExistingTabLocked(nextPath, nextSess)
		}
		activeChanged = true
	}

	sigSnap, title, titleCb := m.collectSignalsAndSnapshotLocked()
	m.mu.Unlock()

	m.applySignals(sigSnap)
	if titleCb != nil {
		titleCb(title)
	}
	if activeChanged {
		if m.ReadScrollTargetSig != nil {
			m.ReadScrollTargetSig.Set(ReadScrollTarget{Block: -1})
		}
		if m.ReadScroll != nil {
			m.ReadScroll.ScrollTo(0, 0)
		}
		m.syncWatchTarget()
		m.syncSignalsOnly()
	}
	return true
}

// CloseActiveTab closes the currently active tab.
func (m *WorkspaceModel) CloseActiveTab() bool {
	m.mu.Lock()
	idx := slices.Index(m.tabs.order, m.tabs.active)
	m.mu.Unlock()
	if idx < 0 {
		return false
	}
	return m.CloseTabIndex(idx)
}

func (m *WorkspaceModel) resolveTabIndex(arg string) (int, bool) {
	trimmed := strings.TrimSpace(arg)
	if trimmed == "" {
		return -1, false
	}
	m.mu.Lock()
	idx := slices.Index(m.tabs.order, trimmed)
	m.mu.Unlock()
	if idx >= 0 {
		return idx, true
	}
	if m.fs != nil {
		if norm := m.fs.NormalizePath(context.Background(), trimmed); norm != "" {
			m.mu.Lock()
			idx = slices.Index(m.tabs.order, norm)
			m.mu.Unlock()
			if idx >= 0 {
				return idx, true
			}
		}
	}
	if parsed, err := strconv.Atoi(trimmed); err == nil {
		return parsed, true
	}
	return -1, false
}

// SetMode switches EditorMode and synchronizes title, status, and automation snapshot.
func (m *WorkspaceModel) SetMode(mode doc.EditorMode) {
	st, pos, sel, hasCursor := m.readActiveCursorOutsideLock()
	needRefresh := false

	m.mu.Lock()
	if sess := m.activeSessionLocked(); sess != nil {
		m.storeCursorCacheLocked(sess, st, pos, sel, hasCursor)
		prevMode := sess.Mode
		if mode == doc.ModeSplit && prevMode != doc.ModeSplit {
			m.chrome.splitPrevMode = prevMode
		}
		sess.SetMode(mode)
		m.syncModeBlocksOnSwitchLocked(sess, prevMode)
		needRefresh = true
	}
	sigSnap, title, titleCb := m.collectSignalsAndSnapshotLocked()
	m.mu.Unlock()

	m.applySignals(sigSnap)
	if titleCb != nil {
		titleCb(title)
	}
	if needRefresh {
		m.Controller.Refresh()
	}
}

// CycleMode advances mode through Read -> Source -> Split -> LivePreview -> Read.
func (m *WorkspaceModel) CycleMode() doc.EditorMode {
	st, pos, sel, hasCursor := m.readActiveCursorOutsideLock()
	needRefresh := false

	m.mu.Lock()
	next := doc.ModeRead
	if sess := m.activeSessionLocked(); sess != nil {
		m.storeCursorCacheLocked(sess, st, pos, sel, hasCursor)
		prevMode := sess.Mode
		next = prevMode.Next()
		if next == doc.ModeSplit && prevMode != doc.ModeSplit {
			m.chrome.splitPrevMode = prevMode
		}
		sess.SetMode(next)
		m.syncModeBlocksOnSwitchLocked(sess, prevMode)
		needRefresh = true
	}
	sigSnap, title, titleCb := m.collectSignalsAndSnapshotLocked()
	m.mu.Unlock()

	m.applySignals(sigSnap)
	if titleCb != nil {
		titleCb(title)
	}
	if needRefresh {
		m.Controller.Refresh()
	}
	return next
}

// ToggleSplitPane toggles between ModeSplit and the previously active EditorMode (default ModeRead).
func (m *WorkspaceModel) ToggleSplitPane() doc.EditorMode {
	st, pos, sel, hasCursor := m.readActiveCursorOutsideLock()
	needRefresh := false

	m.mu.Lock()
	next := doc.ModeSplit
	if sess := m.activeSessionLocked(); sess != nil {
		m.storeCursorCacheLocked(sess, st, pos, sel, hasCursor)
		prevMode := sess.Mode
		if prevMode == doc.ModeSplit {
			prev := m.chrome.splitPrevMode
			if prev == doc.ModeSplit {
				prev = doc.ModeRead
			}
			next = prev
		} else {
			m.chrome.splitPrevMode = prevMode
			next = doc.ModeSplit
		}
		sess.SetMode(next)
		m.syncModeBlocksOnSwitchLocked(sess, prevMode)
		needRefresh = true
	}
	sigSnap, title, titleCb := m.collectSignalsAndSnapshotLocked()
	m.mu.Unlock()

	m.applySignals(sigSnap)
	if titleCb != nil {
		titleCb(title)
	}
	if needRefresh {
		m.Controller.Refresh()
	}
	return next
}

// ToggleSidebar toggles sidebar visibility.
func (m *WorkspaceModel) ToggleSidebar() bool {
	m.mu.Lock()
	m.chrome.sidebarOpen = !m.chrome.sidebarOpen
	open := m.chrome.sidebarOpen
	sigSnap, title, titleCb := m.collectSignalsAndSnapshotLocked()
	m.mu.Unlock()

	m.applySignals(sigSnap)
	if titleCb != nil {
		titleCb(title)
	}
	return open
}

// ToggleOutline toggles outline panel visibility.
func (m *WorkspaceModel) ToggleOutline() bool {
	m.mu.Lock()
	m.chrome.outlineOpen = !m.chrome.outlineOpen
	open := m.chrome.outlineOpen
	sigSnap, title, titleCb := m.collectSignalsAndSnapshotLocked()
	m.mu.Unlock()

	m.applySignals(sigSnap)
	if titleCb != nil {
		titleCb(title)
	}
	return open
}

// ToggleDir toggles expansion state of a directory row in the sidebar tree.
func (m *WorkspaceModel) ToggleDir(path string) {
	if path == "" {
		return
	}
	m.mu.Lock()
	if m.chrome.collapsedDirs == nil {
		m.chrome.collapsedDirs = make(map[string]bool)
	}
	if m.chrome.collapsedDirs[path] {
		delete(m.chrome.collapsedDirs, path)
	} else {
		m.chrome.collapsedDirs[path] = true
	}
	rows := flattenTreeRows(m.chrome.tree, m.chrome.collapsedDirs)
	m.mu.Unlock()

	m.TreeSig.Set(rows)
}

// ApplyTree updates the workspace root and directory tree entries and publishes TreeSig.
func (m *WorkspaceModel) ApplyTree(root string, entries []spanfs.DirEntry) {
	m.mu.Lock()
	rows := m.applyTreeLocked(root, entries)
	m.mu.Unlock()

	m.WorkspaceRootSig.Set(root)
	m.TreeSig.Set(rows)
	m.syncWatchTarget()
}

func (m *WorkspaceModel) applyTreeLocked(root string, entries []spanfs.DirEntry) []SidebarRow {
	if m.chrome.workspaceRoot != root {
		m.chrome.collapsedDirs = make(map[string]bool)
	}
	m.chrome.workspaceRoot = root
	m.chrome.tree = entries
	return flattenTreeRows(entries, m.chrome.collapsedDirs)
}

// RefreshTree re-lists WorkspaceRoot via WorkspaceFs off the UI lock and applies the updated tree.
func (m *WorkspaceModel) RefreshTree(ctx context.Context) error {
	root := m.WorkspaceRoot()
	if root == "" || m.fs == nil {
		return nil
	}
	entries, err := m.fs.ListDir(ctx, root, spanfs.DefaultListDirOptions())
	if err != nil {
		return err
	}
	m.ApplyTree(root, entries)
	return nil
}

// OpenSearch opens the in-document search bar and bumps SearchFocusTickSig.
func (m *WorkspaceModel) OpenSearch() {
	m.mu.Lock()
	m.chrome.openPathOpen = false
	m.chrome.searchOpen = true
	sigSnap, title, titleCb := m.collectSignalsAndSnapshotLocked()
	m.mu.Unlock()

	m.applySignals(sigSnap)
	m.SearchFocusTickSig.Update(func(n uint64) uint64 { return n + 1 })
	if titleCb != nil {
		titleCb(title)
	}
}

// CloseSearch closes the search bar, clears matches, and restores focus to the
// active editor view in editable modes (falling back to rootFocusFn in Read mode).
// If SearchBar is already closed while OpenPathBar is open, it dismisses OpenPathBar instead.
func (m *WorkspaceModel) CloseSearch() {
	m.mu.Lock()
	if !m.chrome.searchOpen {
		openPathOpen := m.chrome.openPathOpen
		m.mu.Unlock()
		if openPathOpen {
			m.CloseOpenPathBar()
		}
		return
	}
	m.chrome.searchOpen = false
	m.chrome.search.Clear()
	sess := m.activeSessionLocked()
	editable := sess != nil && sess.Mode.IsEditable()
	focusEditor := m.focusEditorFn
	focusRoot := m.focusRootFn
	sigSnap, title, titleCb := m.collectSignalsAndSnapshotLocked()
	m.mu.Unlock()

	m.applySignals(sigSnap)
	if titleCb != nil {
		titleCb(title)
	}
	m.restoreWorkspaceFocus(editable, focusEditor, focusRoot)
}

func (m *WorkspaceModel) scrollReadPreviewToMatch(match doc.SearchMatch) {
	m.mu.Lock()
	sess := m.activeSessionLocked()
	if sess == nil || sess.Mode != doc.ModeRead {
		m.mu.Unlock()
		return
	}
	mv := m.markdownView.Load()
	if mv != nil {
		m.mu.Unlock()
		mv.ScrollToAnchor(searchLineAnchorPrefix + strconv.Itoa(match.Line))
		return
	}
	if m.ReadScrollTargetSig != nil {
		sess.SyncASTIfNeeded()
		if blockIdx, ok := sess.BlockIndexForByte(match.Start); ok {
			m.readScrollSeq++
			m.jumpPinnedBlock = blockIdx
			target := ReadScrollTarget{Seq: m.readScrollSeq, Block: blockIdx}
			m.mu.Unlock()
			m.ReadScrollTargetSig.Set(target)
			return
		}
	}
	m.mu.Unlock()
}

// UpdateSearchQuery updates the search query and jumps to the first match (idempotent when query unchanged).
func (m *WorkspaceModel) UpdateSearchQuery(query string) {
	m.mu.Lock()
	if m.chrome.searchOpen && m.chrome.search.Query == query {
		m.mu.Unlock()
		return
	}
	m.chrome.searchOpen = true
	sess := m.activeSessionLocked()
	var match doc.SearchMatch
	hasMatch := false
	if sess != nil && sess.Buffer != nil {
		m.chrome.search.Update(sess.Buffer.Snapshot(), query, false)
		if cur, ok := m.chrome.search.Current(); ok {
			match = cur
			hasMatch = true
		}
	} else {
		m.chrome.search.Clear()
		m.chrome.search.Query = query
	}
	sigSnap, title, titleCb := m.collectSignalsAndSnapshotLocked()
	m.mu.Unlock()

	if hasMatch {
		m.outlineJumpSeq.Add(1)
		m.Controller.SelectAndRefresh(match.Start, match.End)
		m.Controller.ScrollToLine(match.Line)
		m.syncSignalsOnly()
		m.scrollReadPreviewToMatch(match)
		return
	}
	m.applySignals(sigSnap)
	if titleCb != nil {
		titleCb(title)
	}
}

// SearchNext advances to the next match (wrapping) and selects it via EditorController.
func (m *WorkspaceModel) SearchNext() {
	m.mu.Lock()
	var match doc.SearchMatch
	hasMatch := false
	if cur, ok := m.chrome.search.Next(); ok {
		match = cur
		hasMatch = true
	}
	sigSnap, title, titleCb := m.collectSignalsAndSnapshotLocked()
	m.mu.Unlock()

	if hasMatch {
		m.outlineJumpSeq.Add(1)
		m.Controller.SelectAndRefresh(match.Start, match.End)
		m.Controller.ScrollToLine(match.Line)
		m.syncSignalsOnly()
		m.scrollReadPreviewToMatch(match)
		return
	}
	m.applySignals(sigSnap)
	if titleCb != nil {
		titleCb(title)
	}
}

// SearchPrev steps to the previous match (wrapping) and selects it via EditorController.
func (m *WorkspaceModel) SearchPrev() {
	m.mu.Lock()
	var match doc.SearchMatch
	hasMatch := false
	if cur, ok := m.chrome.search.Prev(); ok {
		match = cur
		hasMatch = true
	}
	sigSnap, title, titleCb := m.collectSignalsAndSnapshotLocked()
	m.mu.Unlock()

	if hasMatch {
		m.outlineJumpSeq.Add(1)
		m.Controller.SelectAndRefresh(match.Start, match.End)
		m.Controller.ScrollToLine(match.Line)
		m.syncSignalsOnly()
		m.scrollReadPreviewToMatch(match)
		return
	}
	m.applySignals(sigSnap)
	if titleCb != nil {
		titleCb(title)
	}
}

func (m *WorkspaceModel) recomputeSearchLocked(sess *doc.DocumentSession) {
	if !m.chrome.searchOpen || m.chrome.search.Query == "" {
		return
	}
	if sess == nil || sess.Buffer == nil {
		m.chrome.search.Matches = nil
		m.chrome.search.Active = -1
		return
	}
	m.chrome.search.Update(sess.Buffer.Snapshot(), m.chrome.search.Query, m.chrome.search.CaseSensitive)
}

// OutlineJump moves the caret and view scroll to outline heading idx.
func (m *WorkspaceModel) OutlineJump(idx int) error {
	m.mu.Lock()
	sess := m.activeSessionLocked()
	if sess == nil {
		m.mu.Unlock()
		return fmt.Errorf("no active document")
	}
	sess.SyncASTIfNeeded()
	if idx < 0 || idx >= len(sess.Outline) {
		n := len(sess.Outline)
		m.mu.Unlock()
		return fmt.Errorf("outline index %d out of range (len=%d)", idx, n)
	}
	h := sess.Outline[idx]
	m.chrome.activeHeadingIdx = idx
	m.outlineJumpSeq.Add(1)
	mv := m.markdownView.Load()
	mode := sess.Mode
	blockIdx, hasBlock := sess.BlockIndexForByte(h.Start)
	var scrollTarget ReadScrollTarget
	hasScrollTarget := false
	if mode == doc.ModeRead && mv == nil && hasBlock && m.ReadScrollTargetSig != nil {
		m.readScrollSeq++
		scrollTarget = ReadScrollTarget{Seq: m.readScrollSeq, Block: blockIdx}
		hasScrollTarget = true
	}
	m.mu.Unlock()

	m.Controller.MoveCaretAndRefresh(h.Start)
	m.Controller.ScrollToLine(h.Line)
	m.SyncFromEditor()
	if mv != nil {
		if !mv.ScrollToAnchor(h.AnchorID) {
			mv.ScrollToAnchor(searchLineAnchorPrefix + strconv.Itoa(h.Line))
		}
	} else if hasScrollTarget && m.ReadScrollTargetSig != nil {
		m.mu.Lock()
		m.jumpPinnedBlock = blockIdx
		m.mu.Unlock()
		m.ReadScrollTargetSig.Set(scrollTarget)
	}
	return nil
}

// OutlineJumpNext jumps to the next outline heading (wrapping around).
func (m *WorkspaceModel) OutlineJumpNext() bool {
	st, pos, sel, hasCursor := m.readActiveCursorOutsideLock()
	m.mu.Lock()
	sess := m.activeSessionLocked()
	if sess == nil {
		m.mu.Unlock()
		return false
	}
	m.storeCursorCacheLocked(sess, st, pos, sel, hasCursor)
	sess.SyncASTIfNeeded()
	n := len(sess.Outline)
	if n == 0 {
		m.mu.Unlock()
		return false
	}
	cur := m.chrome.activeHeadingIdx
	if cur < 0 || cur >= n {
		if sess.State != nil {
			_, cachedSel := m.activeCursorLocked(sess)
			cur = sess.OutlineIndexAtByte(cachedSel.Head)
		}
	}
	next := 0
	if cur >= 0 {
		next = (cur + 1) % n
	}
	m.mu.Unlock()
	return m.OutlineJump(next) == nil
}

// OutlineJumpPrev jumps to the previous outline heading (wrapping around).
func (m *WorkspaceModel) OutlineJumpPrev() bool {
	st, pos, sel, hasCursor := m.readActiveCursorOutsideLock()
	m.mu.Lock()
	sess := m.activeSessionLocked()
	if sess == nil {
		m.mu.Unlock()
		return false
	}
	m.storeCursorCacheLocked(sess, st, pos, sel, hasCursor)
	sess.SyncASTIfNeeded()
	n := len(sess.Outline)
	if n == 0 {
		m.mu.Unlock()
		return false
	}
	cur := m.chrome.activeHeadingIdx
	if cur < 0 || cur >= n {
		if sess.State != nil {
			_, cachedSel := m.activeCursorLocked(sess)
			cur = sess.OutlineIndexAtByte(cachedSel.Head)
		}
	}
	prev := n - 1
	if cur >= 0 {
		prev = (cur + n - 1) % n
	}
	m.mu.Unlock()
	return m.OutlineJump(prev) == nil
}

// StopWatching stops all active filesystem watchers cleanly without holding m.mu.
func (m *WorkspaceModel) StopWatching() {
	m.mu.Lock()
	rootStop, rootCancel := detachWatchSlotLocked(&m.rootWatch)
	fileStop, fileCancel := detachWatchSlotLocked(&m.fileWatch)
	m.mu.Unlock()

	stopWatchHandles(rootCancel, rootStop)
	stopWatchHandles(fileCancel, fileStop)
}

func detachWatchSlotLocked(slot *watchSlot) (func(), context.CancelFunc) {
	stop := slot.stop
	cancel := slot.cancel
	slot.stop = nil
	slot.cancel = nil
	slot.target = ""
	slot.gen++
	return stop, cancel
}

func stopWatchHandles(cancel context.CancelFunc, stop func()) {
	if cancel != nil {
		cancel()
	}
	if stop != nil {
		stop()
	}
}

func isPathWithinDir(filePath, dirPath string) bool {
	if filePath == "" || dirPath == "" {
		return false
	}
	cleanFile := filepath.Clean(filePath)
	cleanDir := filepath.Clean(dirPath)
	rel, err := filepath.Rel(cleanDir, cleanFile)
	if err != nil || rel == "" || rel == ".." {
		return false
	}
	return !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func (m *WorkspaceModel) runOnMain(fn func()) {
	if fn == nil {
		return
	}
	m.mu.Lock()
	runner := m.runOnMainFn
	m.mu.Unlock()
	if runner != nil {
		runner(fn)
		return
	}
	fn()
}

func (m *WorkspaceModel) syncWatchTarget() {
	m.mu.Lock()
	if m.fs == nil {
		m.mu.Unlock()
		return
	}
	rootTarget := ""
	if m.chrome.workspaceRoot != "" && !spanfs.IsWslUncPath(m.chrome.workspaceRoot) {
		rootTarget = m.chrome.workspaceRoot
	}
	fileTarget := ""
	if sess := m.activeSessionLocked(); sess != nil && sess.FilePath != "" && sess.FilePath != WelcomeFileName {
		if rootTarget == "" || !isPathWithinDir(sess.FilePath, rootTarget) {
			fileTarget = sess.FilePath
		}
	}
	m.mu.Unlock()

	m.reconcileWatchSlot(&m.rootWatch, rootTarget, false)
	m.reconcileWatchSlot(&m.fileWatch, fileTarget, true)
}

func (m *WorkspaceModel) reconcileWatchSlot(slot *watchSlot, target string, isFileSlot bool) {
	m.mu.Lock()
	if m.fs == nil {
		m.mu.Unlock()
		return
	}
	if target == slot.target {
		m.mu.Unlock()
		return
	}
	oldStop, oldCancel := detachWatchSlotLocked(slot)
	slot.target = target
	gen := slot.gen
	m.mu.Unlock()

	stopWatchHandles(oldCancel, oldStop)
	if target == "" {
		return
	}

	watchCtx, cancel := context.WithCancel(context.Background())
	events, stop, err := m.fs.Watch(watchCtx, target)
	if err != nil {
		cancel()
		m.mu.Lock()
		if slot.gen == gen {
			slot.target = ""
		}
		m.mu.Unlock()
		return
	}

	m.mu.Lock()
	if slot.gen != gen {
		m.mu.Unlock()
		stopWatchHandles(cancel, stop)
		return
	}
	slot.stop = stop
	slot.cancel = cancel
	m.mu.Unlock()

	go m.runWatchLoop(watchCtx, slot, isFileSlot, gen, events)
}

func (m *WorkspaceModel) runWatchLoop(watchCtx context.Context, slot *watchSlot, isFileSlot bool, gen uint64, events <-chan spanfs.WatchEvent) {
	for {
		var ev spanfs.WatchEvent
		var ok bool
		select {
		case <-watchCtx.Done():
			return
		case ev, ok = <-events:
			if !ok {
				return
			}
		}

		evPath := ev.Path
		if m.fs != nil && evPath != "" {
			if norm := m.fs.NormalizePath(watchCtx, evPath); norm != "" {
				evPath = norm
			}
		}

		m.mu.Lock()
		if slot.gen != gen {
			m.mu.Unlock()
			return
		}
		sess, isOpenTab := m.tabs.sessions[evPath]
		isDirty := isOpenTab && sess != nil && sess.Dirty
		isActive := evPath == m.tabs.active
		wsRoot := m.chrome.workspaceRoot
		m.mu.Unlock()

		if isOpenTab && ev.Op != spanfs.WatchRemoved {
			if !isDirty {
				raw, ending, _, readErr := m.fs.ReadDocument(watchCtx, evPath)
				if readErr == nil && watchCtx.Err() == nil {
					m.runOnMain(func() {
						m.mu.Lock()
						if slot.gen != gen {
							m.mu.Unlock()
							return
						}
						curSess := m.tabs.sessions[evPath]
						if curSess == nil || curSess.Dirty {
							m.mu.Unlock()
							return
						}
						changed := curSess.ApplyExternalReload(raw, true)
						if ending != "" {
							curSess.LineEnding = string(ending)
						}
						if m.lastSavedDisk == nil {
							m.lastSavedDisk = make(map[string]savedDiskRecord)
						}
						m.lastSavedDisk[evPath] = savedDiskRecord{content: raw, savedAt: time.Now()}
						var repaintCb func()
						syncActive := changed && evPath == m.tabs.active
						if syncActive {
							m.lastError = ""
							m.recomputeSearchLocked(curSess)
							repaintCb = m.repaintFn
						}
						sigSnap, title, titleCb := m.collectSignalsAndSnapshotLocked()
						m.mu.Unlock()

						m.applySignals(sigSnap)
						if titleCb != nil {
							titleCb(title)
						}
						if syncActive {
							m.SyncFromEditor()
						}
						if repaintCb != nil {
							repaintCb()
						}
					})
				}
			} else if isActive && watchCtx.Err() == nil && !m.isSavingPath(evPath) {
				raw, _, _, readErr := m.fs.ReadDocument(watchCtx, evPath)
				if readErr == nil && watchCtx.Err() == nil {
					m.runOnMain(func() {
						m.mu.Lock()
						if slot.gen != gen || m.isSavingPathLocked(evPath) {
							m.mu.Unlock()
							return
						}
						if curSess := m.tabs.sessions[evPath]; curSess != nil && curSess.Dirty && evPath == m.tabs.active {
							if raw == curSess.SerializedString() {
								m.mu.Unlock()
								return
							}
							if rec, ok := m.lastSavedDisk[evPath]; ok && raw == rec.content {
								m.mu.Unlock()
								return
							}
							m.lastError = "file changed on disk while buffer has unsaved changes"
							sigSnap, title, titleCb := m.collectSignalsAndSnapshotLocked()
							m.mu.Unlock()
							m.applySignals(sigSnap)
							if titleCb != nil {
								titleCb(title)
							}
							return
						}
						m.mu.Unlock()
					})
				}
			}
		}

		ext := strings.ToLower(filepath.Ext(evPath))
		if isWatchedAssetExt(ext) && watchCtx.Err() == nil {
			m.runOnMain(func() {
				m.mu.Lock()
				if slot.gen != gen {
					m.mu.Unlock()
					return
				}
				bridge := m.Bridge
				repaintCb := m.repaintFn
				m.mu.Unlock()

				// Disk .svg image assets live in bridge.images; never wipe bridge.handles
				// (which retains math/Mermaid *ui.SVG handles sharing mygo e.pictures).
				if bridge != nil {
					bridge.ClearImageCache()
				}
				m.AssetRevSig.Update(func(n uint64) uint64 { return n + 1 })
				m.FrameTickSig.Update(func(n uint64) uint64 { return n + 1 })
				if repaintCb != nil {
					repaintCb()
				}
			})
		}

		if !isFileSlot && wsRoot != "" && isPathWithinDir(evPath, wsRoot) &&
			(ev.Op == spanfs.WatchCreated || ev.Op == spanfs.WatchRemoved || filepath.Base(evPath) == ".gitignore") {
			entries, listErr := m.fs.ListDir(watchCtx, wsRoot, spanfs.DefaultListDirOptions())
			if listErr == nil && watchCtx.Err() == nil {
				m.runOnMain(func() {
					m.mu.Lock()
					if slot.gen != gen || m.chrome.workspaceRoot != wsRoot {
						m.mu.Unlock()
						return
					}
					rows := m.applyTreeLocked(wsRoot, entries)
					m.mu.Unlock()

					m.WorkspaceRootSig.Set(wsRoot)
					m.TreeSig.Set(rows)
				})
			}
		}
	}
}

func isWatchedAssetExt(ext string) bool {
	switch ext {
	case ".png", ".jpg", ".jpeg", ".gif", ".webp", ".svg", ".bmp", ".ico":
		return true
	default:
		return false
	}
}

// ActiveSession returns the currently active DocumentSession, if any.
func (m *WorkspaceModel) ActiveSession() *doc.DocumentSession {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.activeSessionLocked()
}

// Projector returns the workspace LivePreviewProjector.
func (m *WorkspaceModel) Projector() doc.LivePreviewProjector {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.projector == nil {
		m.projector = doc.NewLivePreviewProjector()
	}
	return m.projector
}

// ConfigureEditorState applies SpanMD theme, typography, wrap, ReadOnly, and
// OnInput shortcut interception (before editor DefaultBindings) to sess.State.
func (m *WorkspaceModel) ConfigureEditorState(sess *doc.DocumentSession, dispatch func(string)) {
	if sess == nil || sess.State == nil {
		return
	}
	if dispatch == nil {
		dispatch = func(action string) {
			_, _ = m.Dispatch(context.Background(), action)
		}
	}
	sess.State.Theme = m.Theme.EditorTheme()
	sess.State.Font = editor.Font{
		Family: m.Theme.Typography.MonoFont,
		Size:   m.Theme.Typography.CodeFontSize,
	}
	sess.State.SoftWrap = true
	sess.State.NoScrollPastEnd = true
	sess.State.ReadOnly = !sess.Mode.IsEditable()
	sess.State.OnInput = func(ev editor.InputEvent) bool {
		if action, ok := matchEditorShortcut(ev); ok {
			dispatch(action)
			return true
		}
		return false
	}
}

func matchEditorShortcut(ev editor.InputEvent) (string, bool) {
	if ev.Kind == editor.InputCommand {
		if ev.Text == "cut" {
			return ActionEditorCut, true
		}
		if ev.Text == "paste" || ev.Text == "pasteAndMatchStyle" {
			return ActionEditorPaste, true
		}
		return "", false
	}
	if ev.Kind != editor.InputKeyDown {
		return "", false
	}
	switch ev.Mods {
	case ui.Cmd:
		switch ev.Key {
		case ui.KeyO:
			return ActionFileOpenDialog, true
		case ui.KeyB:
			return ActionEditorBold, true
		case ui.KeyI:
			return ActionEditorItalic, true
		case ui.KeyE:
			return ActionEditorCode, true
		case ui.KeyX:
			return ActionEditorCut, true
		case ui.KeyV:
			return ActionEditorPaste, true
		case ui.KeyS:
			return ActionEditorSave, true
		case ui.KeyF:
			return ActionSearchFind, true
		case ui.Key1:
			return ActionModeRead, true
		case ui.Key2:
			return ActionModeSource, true
		case ui.Key3:
			return ActionModeSplit, true
		case ui.Key4:
			return ActionModeLivePreview, true
		case ui.KeyBackslash:
			return ActionToggleSplitPane, true
		case ui.KeyW:
			return ActionTabsClose, true
		case ui.KeyR:
			return ActionReloadDocument, true
		}
	case ui.Cmd | ui.Shift:
		switch ev.Key {
		case ui.KeyE:
			return ActionCycleMode, true
		case ui.KeyB:
			return ActionToggleSidebar, true
		case ui.KeyO:
			return ActionToggleOutline, true
		case ui.KeyR:
			return ActionForceRepaint, true
		}
	case 0:
		if ev.Key == ui.KeyF3 {
			return ActionSearchNext, true
		}
	case ui.Shift:
		if ev.Key == ui.KeyF3 {
			return ActionSearchPrev, true
		}
	case ui.Alt:
		switch ev.Key {
		case ui.KeyDown:
			return ActionOutlineJumpNext, true
		case ui.KeyUp:
			return ActionOutlineJumpPrev, true
		}
	case ui.Ctrl:
		if ev.Key == ui.KeyTab {
			return ActionTabsNext, true
		}
	case ui.Ctrl | ui.Shift:
		if ev.Key == ui.KeyTab {
			return ActionTabsPrev, true
		}
	}
	return "", false
}

// ApplyTableCellEdit updates one cell inside the rendered GFM table at tableLine
// while keeping AST/line endings/alignment delimiter row intact.
func (m *WorkspaceModel) ApplyTableCellEdit(tableLine, rowIdx, colIdx int, newRaw string) (uint64, int, bool) {
	m.mu.Lock()
	sess := m.activeSessionLocked()
	if sess == nil || !sess.Mode.IsEditable() {
		m.mu.Unlock()
		return 0, 0, false
	}
	ver, caretByte, applied := doc.ApplyTableCellEdit(sess, tableLine, rowIdx, colIdx, newRaw)
	m.mu.Unlock()
	if applied {
		m.Controller.Refresh()
		m.SyncFromEditor()
	}
	return ver, caretByte, applied
}

// AppendTableRowAt appends a blank body row to the GFM table at tableLine.
func (m *WorkspaceModel) AppendTableRowAt(tableLine int) (uint64, int, bool) {
	m.mu.Lock()
	sess := m.activeSessionLocked()
	if sess == nil || !sess.Mode.IsEditable() {
		m.mu.Unlock()
		return 0, 0, false
	}
	ver, newRowIdx, applied := doc.AppendTableRow(sess, tableLine)
	m.mu.Unlock()
	if applied {
		m.Controller.Refresh()
		m.SyncFromEditor()
	}
	return ver, newRowIdx, applied
}

// DeleteTrailingEmptyTableRowAt removes an empty trailing body row on double-Enter.
func (m *WorkspaceModel) DeleteTrailingEmptyTableRowAt(tableLine int) (uint64, int, bool) {
	m.mu.Lock()
	sess := m.activeSessionLocked()
	if sess == nil || !sess.Mode.IsEditable() {
		m.mu.Unlock()
		return 0, 0, false
	}
	ver, focusByte, applied := doc.DeleteTrailingEmptyTableRow(sess, tableLine)
	m.mu.Unlock()
	if applied {
		m.Controller.Refresh()
		m.SyncFromEditor()
	}
	return ver, focusByte, applied
}

// ExitBelowTableAt returns a safe editor caret offset below the GFM table at tableLine.
func (m *WorkspaceModel) ExitBelowTableAt(tableLine int) (int, bool) {
	m.mu.Lock()
	sess := m.activeSessionLocked()
	if sess == nil || !sess.Mode.IsEditable() {
		m.mu.Unlock()
		return 0, false
	}
	prevVer := sess.Buffer.Version()
	focusByte, ok := doc.ExitBelowTable(sess, tableLine)
	mutated := sess.Buffer.Version() != prevVer
	m.mu.Unlock()
	if mutated {
		m.Controller.Refresh()
		m.SyncFromEditor()
	}
	return focusByte, ok
}

// LivePreviewRenderHooks builds doc.RenderHooks wired to RenderBridge and WorkspaceModel edits.
func (m *WorkspaceModel) LivePreviewRenderHooks(ctx *ui.Context, tableWidthPx float32) doc.RenderHooks {
	if tableWidthPx <= 0 {
		tableWidthPx = doc.DefaultTableWidthPx
	}
	return doc.RenderHooks{
		BaseFontSize:   m.Theme.Typography.BaseFontSize,
		CodeFontFamily: m.Theme.Typography.MonoFont,
		TableWidthPx:   tableWidthPx,
		Dark:           m.Theme.Dark,
		OnToggleTask: func(start, end int, nextText string) {
			m.mu.Lock()
			sess := m.activeSessionLocked()
			if sess == nil || !sess.Mode.IsEditable() {
				m.mu.Unlock()
				return
			}
			applied := sess.ApplyEdit(start, end, nextText)
			m.mu.Unlock()
			if applied {
				m.Controller.Refresh()
				m.SyncFromEditor()
			}
		},
		RenderMath: func(tex string) {
			if m.Bridge != nil {
				m.Bridge.BuildDisplayMathBlock(ctx, tex)
			}
		},
		RenderMermaid: func(src string) {
			if m.Bridge != nil {
				m.Bridge.BuildMermaidBlock(src)
			}
		},
		RenderImage: func(dest, alt string) {
			if m.Bridge != nil {
				m.Bridge.BuildImageBlock(ctx, dest, alt, func() {
					if sess := m.ActiveSession(); sess != nil && sess.State != nil {
						sess.State.Refresh()
					}
				})
			}
		},
		RenderInlineMath: func(tex string, size float32) (float32, func(e ui.Element, r editor.Replacement)) {
			if m.Bridge == nil {
				return 0, nil
			}
			obj, ok := m.Bridge.RenderInlineMath(ctx, tex, size)
			if !ok || obj.Draw == nil || obj.Width <= 0 {
				return 0, nil
			}
			return obj.Width, func(e ui.Element, _ editor.Replacement) {
				// Invariant I6: obj.Draw paints via p.Image, NEVER ui.Icon/p.Icon.
				e.Style(style.Width(style.Fill), style.Height(style.Fill)).
					Draw(func(p *ui.Painter, rect ui.Rect) {
						obj.Draw(p, rect)
					})
			}
		},
	}
}

// SyncFromEditor synchronizes AST, active/sync block indices, reactive signals,
// automation snapshot, and window title after an editor buffer or cursor change.
func (m *WorkspaceModel) SyncFromEditor() {
	m.syncEditorState(true)
}

func (m *WorkspaceModel) syncSignalsOnly() {
	m.syncEditorState(false)
}

func (m *WorkspaceModel) readActiveCursorOutsideLock() (*editor.State, editor.Pos, editor.Selection, bool) {
	m.mu.Lock()
	var st *editor.State
	if sess := m.activeSessionLocked(); sess != nil {
		st = sess.State
	}
	m.mu.Unlock()
	if st == nil {
		return nil, editor.Pos{}, editor.Selection{}, false
	}
	return st, st.CursorPos(), st.Selection(), true
}

func (m *WorkspaceModel) storeCursorCacheLocked(sess *doc.DocumentSession, st *editor.State, pos editor.Pos, sel editor.Selection, ok bool) {
	if !ok || sess == nil || sess.State == nil {
		if sess == nil || sess.State == nil {
			m.cursorState = nil
			m.cursorPos = editor.Pos{}
			m.cursorSel = editor.Selection{}
		}
		return
	}
	if sess.State == st {
		m.cursorState = st
		m.cursorPos = pos
		m.cursorSel = sel
	}
}

func (m *WorkspaceModel) resetCursorCacheLocked(sess *doc.DocumentSession) {
	if sess == nil || sess.State == nil {
		m.cursorState = nil
		m.cursorPos = editor.Pos{}
		m.cursorSel = editor.Selection{}
		return
	}
	if m.cursorState != sess.State {
		m.cursorState = sess.State
		m.cursorPos = editor.Pos{}
		m.cursorSel = editor.Selection{}
	}
}

func (m *WorkspaceModel) activeCursorLocked(sess *doc.DocumentSession) (editor.Pos, editor.Selection) {
	if sess == nil || sess.State == nil || m.cursorState != sess.State {
		return editor.Pos{}, editor.Selection{}
	}
	return m.cursorPos, m.cursorSel
}

func (m *WorkspaceModel) syncEditorState(allowRecomputeSearch bool) {
	st, pos, sel, hasCursor := m.readActiveCursorOutsideLock()

	m.mu.Lock()
	if sess := m.activeSessionLocked(); sess != nil {
		m.storeCursorCacheLocked(sess, st, pos, sel, hasCursor)
		astChanged := sess.SyncASTIfNeeded()
		if allowRecomputeSearch && astChanged {
			m.recomputeSearchLocked(sess)
		}
		m.syncBlocksFromCursorLocked(sess)
	} else {
		m.cursorState = nil
		m.cursorPos = editor.Pos{}
		m.cursorSel = editor.Selection{}
		m.activeBlockIdx = nil
		m.previewSyncBlock = nil
	}
	sigSnap, title, titleCb := m.collectSignalsAndSnapshotLocked()
	m.mu.Unlock()

	m.applySignals(sigSnap)
	if titleCb != nil {
		titleCb(title)
	}
}

// RecordPreviewBlockBounds publishes element bounds into the automation registry.
func (m *WorkspaceModel) RecordPreviewBlockBounds(recs []automation.ElementRecord) {
	if m.registry != nil {
		m.registry.ReplaceBounds(recs)
	}
}

// ClearPreviewBlockBounds clears published bounds from the automation registry.
func (m *WorkspaceModel) ClearPreviewBlockBounds() {
	if m.registry != nil {
		m.registry.ReplaceBounds(nil)
	}
}

func lineEndingFromString(s string) spanfs.LineEnding {
	switch strings.ToUpper(strings.TrimSpace(s)) {
	case "CRLF":
		return spanfs.LineEndingCRLF
	case "MIXED":
		return spanfs.LineEndingMixed
	default:
		return spanfs.LineEndingLF
	}
}

func (m *WorkspaceModel) isSavingPathLocked(path string) bool {
	return m.savingPaths != nil && m.savingPaths[path] > 0
}

func (m *WorkspaceModel) isSavingPath(path string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.isSavingPathLocked(path)
}

// PrepareSave snapshots the active document's serialized bytes and line ending (Invariant I2)
// and marks the path as in-flight so WatchCoordinator suppresses self-triggered dirty warnings.
func (m *WorkspaceModel) PrepareSave() (path, content string, ending spanfs.LineEnding, ok bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	sess := m.activeSessionLocked()
	if sess == nil || sess.FilePath == "" || sess.FilePath == WelcomeFileName {
		return "", "", "", false
	}
	path = sess.FilePath
	content = sess.SerializedString()
	ending = lineEndingFromString(sess.LineEnding)
	if m.savingPaths == nil {
		m.savingPaths = make(map[string]int)
	}
	m.savingPaths[path]++
	if m.inFlightSaves == nil {
		m.inFlightSaves = make(map[string][]inFlightSave)
	}
	var ver uint64
	if sess.Buffer != nil {
		ver = sess.Buffer.Version()
	}
	m.inFlightSaves[path] = append(m.inFlightSaves[path], inFlightSave{
		sess:    sess,
		version: ver,
		ending:  sess.LineEnding,
		content: content,
	})
	return path, content, ending, true
}

// CompleteSave finalizes an in-flight async save on the UI thread, clearing Dirty/lastError
// only when the buffer still matches the PrepareSave snapshot without concurrent edits.
func (m *WorkspaceModel) CompleteSave(path string, writeErr error) {
	m.mu.Lock()
	if m.savingPaths != nil && path != "" {
		if c := m.savingPaths[path]; c <= 1 {
			delete(m.savingPaths, path)
		} else {
			m.savingPaths[path] = c - 1
		}
	}
	var snapSave inFlightSave
	hasSnap := false
	if m.inFlightSaves != nil && path != "" {
		if q := m.inFlightSaves[path]; len(q) > 0 {
			snapSave = q[0]
			hasSnap = true
			if len(q) == 1 {
				delete(m.inFlightSaves, path)
			} else {
				m.inFlightSaves[path] = q[1:]
			}
		}
	}
	if writeErr != nil {
		m.mu.Unlock()
		m.RecordError(writeErr.Error())
		return
	}
	if sess := m.tabs.sessions[path]; sess != nil {
		unchanged := true
		if hasSnap {
			if snapSave.sess != nil && snapSave.sess != sess {
				unchanged = false
			} else if sess.Buffer != nil && (sess.Buffer.Version() != snapSave.version || sess.LineEnding != snapSave.ending) {
				unchanged = sess.SerializedString() == snapSave.content
			}
		}
		if unchanged {
			sess.MarkSaved()
			m.lastError = ""
		} else {
			sess.Dirty = true
		}
		if hasSnap && path != "" && path != WelcomeFileName {
			if m.lastSavedDisk == nil {
				m.lastSavedDisk = make(map[string]savedDiskRecord)
			}
			m.lastSavedDisk[path] = savedDiskRecord{content: snapSave.content, savedAt: time.Now()}
		}
	}
	sigSnap, title, titleCb := m.collectSignalsAndSnapshotLocked()
	m.mu.Unlock()

	m.applySignals(sigSnap)
	if titleCb != nil {
		titleCb(title)
	}
}

// SaveCurrent persists the active disk document through WorkspaceFs preserving line endings (Invariant I2).
func (m *WorkspaceModel) SaveCurrent(ctx context.Context) error {
	path, content, ending, ok := m.PrepareSave()
	if !ok {
		return nil
	}
	if m.fs == nil {
		err := fmt.Errorf("workspace filesystem unavailable")
		m.CompleteSave(path, err)
		return err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	err := m.fs.WriteDocument(ctx, path, content, ending)
	m.CompleteSave(path, err)
	return err
}

func (m *WorkspaceModel) formatInline(toggle func(s *doc.DocumentSession, start, end int) (int, int, bool)) bool {
	st, pos, sel, hasCursor := m.readActiveCursorOutsideLock()
	m.mu.Lock()
	sess := m.activeSessionLocked()
	if sess == nil || sess.State == nil || !sess.Mode.IsEditable() || !hasCursor {
		m.mu.Unlock()
		return false
	}
	m.storeCursorCacheLocked(sess, st, pos, sel, hasCursor)
	_, cachedSel := m.activeCursorLocked(sess)
	ns, ne, changed := toggle(sess, cachedSel.Start(), cachedSel.End())
	m.mu.Unlock()
	if changed {
		m.Controller.SelectAndRefresh(ns, ne)
		m.SyncFromEditor()
	}
	return changed
}

// FormatBold toggles Markdown bold (`**...**`) around the active editor selection.
func (m *WorkspaceModel) FormatBold() bool {
	return m.formatInline((*doc.DocumentSession).ToggleBold)
}

// FormatItalic toggles Markdown italic (`*...*`) around the active editor selection.
func (m *WorkspaceModel) FormatItalic() bool {
	return m.formatInline((*doc.DocumentSession).ToggleItalic)
}

// FormatInlineCode toggles Markdown inline code ("`...`") around the active editor selection.
func (m *WorkspaceModel) FormatInlineCode() bool {
	return m.formatInline((*doc.DocumentSession).ToggleInlineCode)
}

// Undo reverts the latest edit transaction in the active editable document.
func (m *WorkspaceModel) Undo() bool {
	m.mu.Lock()
	sess := m.activeSessionLocked()
	if sess == nil || !sess.Mode.IsEditable() {
		m.mu.Unlock()
		return false
	}
	ok := sess.Undo()
	m.mu.Unlock()
	if ok {
		m.Controller.Refresh()
		m.SyncFromEditor()
	}
	return ok
}

// Redo reapplies the last undone edit transaction in the active editable document.
func (m *WorkspaceModel) Redo() bool {
	m.mu.Lock()
	sess := m.activeSessionLocked()
	if sess == nil || !sess.Mode.IsEditable() {
		m.mu.Unlock()
		return false
	}
	ok := sess.Redo()
	m.mu.Unlock()
	if ok {
		m.Controller.Refresh()
		m.SyncFromEditor()
	}
	return ok
}

// InsertText inserts text at the active editor selection when in an editable mode.
func (m *WorkspaceModel) InsertText(text string) bool {
	m.mu.Lock()
	sess := m.activeSessionLocked()
	if sess == nil || sess.State == nil || !sess.Mode.IsEditable() {
		m.mu.Unlock()
		return false
	}
	st := sess.State
	buf := sess.Buffer
	var beforeVer uint64
	if buf != nil {
		beforeVer = buf.Version()
	}
	m.mu.Unlock()

	st.Insert(text)
	changed := buf != nil && buf.Version() != beforeVer
	if changed || text != "" {
		m.SyncFromEditor()
	}
	return changed
}

// CutSelection writes the currently selected text to the clipboard (when ClipboardWriter
// is supported) and deletes the selected range as an undoable edit.
func (m *WorkspaceModel) CutSelection() (cutText string, changed bool, err error) {
	_, _, sel, hasCursor := m.readActiveCursorOutsideLock()

	m.mu.Lock()
	sess := m.activeSessionLocked()
	if sess == nil || sess.State == nil || sess.Buffer == nil {
		m.mu.Unlock()
		return "", false, nil
	}
	if !sess.Mode.IsEditable() {
		m.mu.Unlock()
		msg := "cannot cut in Read mode; switch to Source, Split, or LivePreview"
		m.RecordError(msg)
		return "", false, fmt.Errorf("%s", msg)
	}
	start := sess.ClampByte(sel.Start())
	end := sess.ClampByte(sel.End())
	clip := m.clipboard
	if !hasCursor || start >= end {
		m.mu.Unlock()
		return "", false, nil
	}
	cutText = sess.Buffer.Slice(start, end)
	m.mu.Unlock()

	if cw, ok := clip.(ClipboardWriter); ok {
		if writeErr := cw.WriteText(cutText); writeErr != nil {
			m.RecordError(writeErr.Error())
			return "", false, writeErr
		}
	}

	m.mu.Lock()
	if cur := m.activeSessionLocked(); cur != sess {
		m.mu.Unlock()
		return "", false, nil
	}
	applied := sess.ApplyEdit(start, end, "")
	m.mu.Unlock()
	if applied {
		if m.Controller != nil {
			m.Controller.MoveCaretAndRefresh(start)
		}
		m.SyncFromEditor()
	}
	return cutText, applied, nil
}

// PasteText inserts plain clipboard text at the active editor selection outside m.mu.
func (m *WorkspaceModel) PasteText(text string) PasteResult {
	m.mu.Lock()
	sess := m.activeSessionLocked()
	if sess == nil || sess.State == nil || !sess.Mode.IsEditable() {
		m.mu.Unlock()
		return PasteResult{}
	}
	ctrl := m.Controller
	st := sess.State
	buf := sess.Buffer
	m.mu.Unlock()

	if text == "" {
		return PasteResult{Kind: ClipboardText}
	}

	var changed bool
	if ctrl != nil && ctrl.State() == st {
		changed = ctrl.InsertAtSelectionAndRefresh(text)
	} else {
		var beforeVer uint64
		if buf != nil {
			beforeVer = buf.Version()
		}
		st.Insert(text)
		st.Refresh()
		changed = buf != nil && buf.Version() != beforeVer
	}
	if changed {
		m.SyncFromEditor()
	}
	return PasteResult{
		Kind:     ClipboardText,
		Inserted: text,
		Changed:  changed,
	}
}

// PreparePasteImage validates editable state, captures invocation-time selection/version
// outside m.mu (Pitfall 10), and returns target metadata before async PNG save.
func (m *WorkspaceModel) PreparePasteImage() (PasteImageTarget, error) {
	st, _, sel, hasCursor := m.readActiveCursorOutsideLock()

	m.mu.Lock()
	sess := m.activeSessionLocked()
	if sess == nil || sess.State == nil {
		m.mu.Unlock()
		err := fmt.Errorf("no active document")
		m.RecordError(err.Error())
		return PasteImageTarget{}, err
	}
	if !sess.Mode.IsEditable() {
		m.mu.Unlock()
		err := fmt.Errorf("cannot paste image in Read mode; switch to Source, Split, or LivePreview")
		m.RecordError(err.Error())
		return PasteImageTarget{}, err
	}
	if sess.FilePath == "" || sess.FilePath == WelcomeFileName {
		m.mu.Unlock()
		m.RecordError(ErrUnsavedDocument.Error())
		return PasteImageTarget{}, ErrUnsavedDocument
	}
	target := PasteImageTarget{
		DocPath: sess.FilePath,
		Session: sess,
	}
	if hasCursor && sess.State == st {
		s := sess.ClampByte(sel.Start())
		e := sess.ClampByte(sel.End())
		target.Selection = editor.Selection{Anchor: s, Head: e}
		target.HasSelection = true
	}
	if sess.Buffer != nil {
		target.ExpectedVersion = sess.Buffer.Version()
		target.HasVersion = true
	}
	m.mu.Unlock()
	return target, nil
}

// CompletePasteImage inserts the Markdown link for a saved PNG at invocation-time selection on the UI thread,
// invalidates preview image caches, and triggers synchronized preview updates.
func (m *WorkspaceModel) CompletePasteImage(target PasteImageTarget, absPath, relLink string, saveErr error) (PasteResult, error) {
	if saveErr != nil {
		msg := fmt.Sprintf("failed to save pasted image: %v", saveErr)
		m.RecordError(msg)
		return PasteResult{}, fmt.Errorf("%s", msg)
	}
	if target.Session == nil || target.Session.State == nil {
		err := fmt.Errorf("paste target session is unavailable")
		m.RecordError(err.Error())
		return PasteResult{}, err
	}

	m.mu.Lock()
	current := m.tabs.sessions[target.DocPath]
	if current != target.Session || !current.Mode.IsEditable() {
		m.mu.Unlock()
		err := fmt.Errorf("document changed or switched to Read mode before image paste completed")
		m.RecordError(err.Error())
		return PasteResult{}, err
	}
	activeSess := m.activeSessionLocked()
	ctrl := m.Controller
	m.mu.Unlock()

	// Pitfall 10: read Selection() and mutate editor.State strictly outside m.mu.
	sel := target.Session.State.Selection()
	if target.HasSelection {
		s := target.Session.ClampByte(target.Selection.Start())
		e := target.Session.ClampByte(target.Selection.End())
		sel = editor.Selection{Anchor: s, Head: e}
	}
	before, after := selectionContextAround(target.Session, sel)
	mdText := FormatPastedImageMarkdown(before, after, relLink)

	var changed bool
	if activeSess == target.Session && ctrl != nil && ctrl.State() == target.Session.State {
		if target.HasSelection {
			ctrl.SelectAndRefresh(sel.Start(), sel.End())
		}
		changed = ctrl.InsertAtSelectionAndRefresh(mdText)
	} else if target.HasSelection {
		m.mu.Lock()
		changed = target.Session.ApplyEdit(sel.Start(), sel.End(), mdText)
		m.mu.Unlock()
		if changed {
			target.Session.State.Refresh()
		}
	} else {
		buf := target.Session.Buffer
		var beforeVer uint64
		if buf != nil {
			beforeVer = buf.Version()
		}
		if mdText != "" {
			target.Session.State.Insert(mdText)
		}
		target.Session.State.Refresh()
		changed = buf != nil && buf.Version() != beforeVer
	}

	m.mu.Lock()
	if cur := m.tabs.sessions[target.DocPath]; cur == target.Session && cur != m.activeSessionLocked() {
		cur.SyncASTIfNeeded()
	}
	m.lastError = ""
	repaintCb := m.repaintFn
	m.mu.Unlock()

	// SavePastedImage writes a brand-new unique path, so ContentSig and SyncFromEditor
	// refresh Split/LivePreview/Read without bumping AssetRevSig (which would tear down
	// SplitPane's ui.DynamicOn subtree) or evicting unrelated cached images; external
	// overwrites of existing images continue to bump AssetRevSig in WatchCoordinator.
	m.FrameTickSig.Update(func(n uint64) uint64 { return n + 1 })
	m.SyncFromEditor()
	if repaintCb != nil {
		repaintCb()
	}

	return PasteResult{
		Kind:            ClipboardImagePNG,
		Inserted:        mdText,
		AbsPath:         absPath,
		RelMarkdownLink: relLink,
		Changed:         changed,
	}, nil
}

// PasteImageBytes validates pngBytes, saves them via WorkspaceFs.SavePastedImage, and inserts the link.
func (m *WorkspaceModel) PasteImageBytes(ctx context.Context, pngBytes []byte) (PasteResult, error) {
	if err := ValidatePNGPayload(pngBytes); err != nil {
		m.RecordError(err.Error())
		return PasteResult{}, err
	}
	target, err := m.PreparePasteImage()
	if err != nil {
		return PasteResult{}, err
	}
	if m.fs == nil {
		fsErr := fmt.Errorf("workspace filesystem unavailable")
		return m.CompletePasteImage(target, "", "", fsErr)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	absPath, relLink, saveErr := m.fs.SavePastedImage(ctx, target.DocPath, pngBytes)
	return m.CompletePasteImage(target, absPath, relLink, saveErr)
}

// PasteFromClipboard negotiates PNG-over-text from ClipboardProvider and applies the paste.
func (m *WorkspaceModel) PasteFromClipboard(ctx context.Context) (PasteResult, error) {
	if !m.Mode().IsEditable() {
		msg := "cannot paste in Read mode; switch to Source, Split, or LivePreview"
		m.RecordError(msg)
		return PasteResult{}, fmt.Errorf("%s", msg)
	}
	payload, err := ReadClipboardPayload(m.ClipboardProvider())
	if err != nil {
		m.RecordError(err.Error())
		return PasteResult{}, err
	}
	switch payload.Kind {
	case ClipboardImagePNG:
		return m.PasteImageBytes(ctx, payload.PNG)
	case ClipboardText:
		return m.PasteText(payload.Text), nil
	default:
		return PasteResult{Kind: ClipboardEmpty}, nil
	}
}

// SetCursorByte moves the primary caret to clamped byte offset off via EditorController.
func (m *WorkspaceModel) SetCursorByte(off int) bool {
	m.mu.Lock()
	sess := m.activeSessionLocked()
	if sess == nil || sess.State == nil {
		m.mu.Unlock()
		return false
	}
	clamped := sess.ClampByte(off)
	m.mu.Unlock()

	m.Controller.MoveCaretAndRefresh(clamped)
	m.SyncFromEditor()
	return true
}

// SelectByteRange selects [start, end) clamped to UTF-8 boundaries via EditorController.
func (m *WorkspaceModel) SelectByteRange(start, end int) bool {
	m.mu.Lock()
	sess := m.activeSessionLocked()
	if sess == nil || sess.State == nil {
		m.mu.Unlock()
		return false
	}
	s := sess.ClampByte(start)
	e := sess.ClampByte(end)
	m.mu.Unlock()

	m.Controller.SelectAndRefresh(s, e)
	m.SyncFromEditor()
	return true
}

// ActivateBlock moves the caret to top-level block idx and updates active/sync block tracking.
func (m *WorkspaceModel) ActivateBlock(idx int) error {
	m.mu.Lock()
	sess := m.activeSessionLocked()
	if sess == nil {
		m.mu.Unlock()
		return fmt.Errorf("no active document")
	}
	sess.SyncASTIfNeeded()
	targetByte, ok := sess.ActivateBlock(idx)
	if !ok {
		n := sess.BlockCount()
		m.mu.Unlock()
		return fmt.Errorf("block index %d out of range (len=%d)", idx, n)
	}
	line := sess.LineForBlockIndex(idx)
	m.mu.Unlock()

	m.Controller.MoveCaretAndRefresh(targetByte)
	m.Controller.ScrollToLine(line)

	st, pos, sel, hasCursor := m.readActiveCursorOutsideLock()

	m.mu.Lock()
	if cur := m.activeSessionLocked(); cur == sess {
		m.storeCursorCacheLocked(cur, st, pos, sel, hasCursor)
		switch sess.Mode {
		case doc.ModeLivePreview:
			m.activeBlockIdx = intPtr(idx)
		case doc.ModeSplit:
			m.activeBlockIdx = nil
			m.previewSyncBlock = intPtr(idx)
		default:
			m.activeBlockIdx = nil
			m.previewSyncBlock = nil
		}
	}
	sigSnap, title, titleCb := m.collectSignalsAndSnapshotLocked()
	m.mu.Unlock()

	m.applySignals(sigSnap)
	if titleCb != nil {
		titleCb(title)
	}
	return nil
}

// SetIMEPreedit records active IME composition preedit text without modifying the buffer.
func (m *WorkspaceModel) SetIMEPreedit(text string) {
	st, pos, sel, hasCursor := m.readActiveCursorOutsideLock()
	m.mu.Lock()
	m.storeCursorCacheLocked(m.activeSessionLocked(), st, pos, sel, hasCursor)
	if text == "" {
		m.imeMarkedText = nil
	} else {
		cp := text
		m.imeMarkedText = &cp
	}
	sigSnap, title, titleCb := m.collectSignalsAndSnapshotLocked()
	m.mu.Unlock()

	m.applySignals(sigSnap)
	if titleCb != nil {
		titleCb(title)
	}
}

// CommitIME clears IME preedit state and inserts text into the active editable buffer.
func (m *WorkspaceModel) CommitIME(text string) bool {
	m.mu.Lock()
	m.imeMarkedText = nil
	sess := m.activeSessionLocked()
	if sess == nil || sess.State == nil || !sess.Mode.IsEditable() {
		sigSnap, title, titleCb := m.collectSignalsAndSnapshotLocked()
		m.mu.Unlock()
		m.applySignals(sigSnap)
		if titleCb != nil {
			titleCb(title)
		}
		return false
	}
	st := sess.State
	buf := sess.Buffer
	var beforeVer uint64
	if buf != nil {
		beforeVer = buf.Version()
	}
	m.mu.Unlock()

	if text != "" {
		st.Insert(text)
	}
	changed := buf != nil && buf.Version() != beforeVer
	m.SyncFromEditor()
	return changed
}

func intPtr(v int) *int {
	return &v
}

func (m *WorkspaceModel) syncModeBlocksOnSwitchLocked(sess *doc.DocumentSession, prevMode doc.EditorMode) {
	m.jumpPinnedBlock = -1
	if sess == nil {
		m.activeBlockIdx = nil
		m.previewSyncBlock = nil
		return
	}
	sess.SyncASTIfNeeded()
	_, sel := m.activeCursorLocked(sess)
	head := sess.ClampByte(sel.Head)
	switch sess.Mode {
	case doc.ModeLivePreview:
		if bi, ok := sess.BlockIndexForByte(head); ok {
			m.activeBlockIdx = intPtr(bi)
		} else {
			m.activeBlockIdx = nil
		}
		if prevMode != doc.ModeSplit || m.previewSyncBlock == nil || *m.previewSyncBlock < 0 || *m.previewSyncBlock >= sess.BlockCount() {
			m.previewSyncBlock = nil
		}
	case doc.ModeSplit:
		m.activeBlockIdx = nil
		if bi, ok := sess.BlockIndexForByte(head); ok {
			m.previewSyncBlock = intPtr(bi)
		} else {
			m.previewSyncBlock = nil
		}
	default:
		m.activeBlockIdx = nil
		m.previewSyncBlock = nil
	}
}

// OutlineJumpSeq reports the monotonic counter incremented on explicit outline/search jumps
// so programmatic ScrollTo frames do not override the jumped heading highlight.
func (m *WorkspaceModel) OutlineJumpSeq() uint64 {
	return m.outlineJumpSeq.Load()
}

func (m *WorkspaceModel) commitScrolledHeadingLocked(nextIdx int) {
	if nextIdx == m.chrome.activeHeadingIdx {
		m.mu.Unlock()
		return
	}
	m.chrome.activeHeadingIdx = nextIdx
	m.buildAndPublishSnapshotLocked()
	m.mu.Unlock()
	if m.ActiveHeadingIdxSig != nil {
		m.ActiveHeadingIdxSig.Set(nextIdx)
	}
}

// SyncActiveHeadingForVisibleLines updates the highlighted outline heading from the
// current editor viewport lines (or final heading when scrolled to bottom).
func (m *WorkspaceModel) SyncActiveHeadingForVisibleLines(first, last int, atBottom bool) {
	m.mu.Lock()
	sess := m.activeSessionLocked()
	if sess == nil {
		m.mu.Unlock()
		return
	}
	sess.SyncASTIfNeeded()
	targetLine := max(0, first)
	if atBottom {
		targetLine = max(first, last)
	}
	m.commitScrolledHeadingLocked(sess.OutlineIndexAtLine(targetLine))
}

// SyncActiveHeadingForVisibleBlocks updates the highlighted outline heading from a
// virtualized block list's half-open [first, last) visible slice.
func (m *WorkspaceModel) SyncActiveHeadingForVisibleBlocks(first, last int, atBottom bool) {
	m.mu.Lock()
	if m.jumpPinnedBlock >= 0 {
		if m.jumpPinnedBlock >= first && m.jumpPinnedBlock < last {
			m.mu.Unlock()
			return
		}
		m.jumpPinnedBlock = -1
	}
	sess := m.activeSessionLocked()
	if sess == nil {
		m.mu.Unlock()
		return
	}
	sess.SyncASTIfNeeded()
	targetBlock := max(0, first)
	if atBottom && last > first {
		targetBlock = last - 1
	}
	m.commitScrolledHeadingLocked(sess.OutlineIndexAtBlock(targetBlock))
}

// SyncActiveHeadingForScrollRatio estimates the active heading for unvirtualized ScrollViews.
func (m *WorkspaceModel) SyncActiveHeadingForScrollRatio(y, maxY float32) {
	m.mu.Lock()
	sess := m.activeSessionLocked()
	if sess == nil {
		m.mu.Unlock()
		return
	}
	sess.SyncASTIfNeeded()
	lineCount := 0
	if sess.Buffer != nil {
		lineCount = sess.Buffer.LineCount()
	}
	var targetLine int
	if y <= 0.5 || maxY <= 0.5 {
		targetLine = 0
	} else if y >= maxY-2 {
		targetLine = max(0, lineCount-1)
	} else {
		ratio := max(0.0, min(1.0, float64(y)/float64(maxY)))
		targetLine = int(math.Round(ratio * float64(max(0, lineCount-1))))
	}
	m.commitScrolledHeadingLocked(sess.OutlineIndexAtLine(targetLine))
}

func (m *WorkspaceModel) syncBlocksFromCursorLocked(sess *doc.DocumentSession) {
	m.jumpPinnedBlock = -1
	if sess == nil {
		m.activeBlockIdx = nil
		m.previewSyncBlock = nil
		m.chrome.activeHeadingIdx = -1
		return
	}
	_, sel := m.activeCursorLocked(sess)
	head := sess.ClampByte(sel.Head)
	m.chrome.activeHeadingIdx = sess.OutlineIndexAtByte(head)
	switch sess.Mode {
	case doc.ModeLivePreview:
		if bi, ok := sess.BlockIndexForByte(head); ok {
			m.activeBlockIdx = intPtr(bi)
		} else {
			m.activeBlockIdx = nil
		}
		if m.previewSyncBlock != nil && (*m.previewSyncBlock < 0 || *m.previewSyncBlock >= sess.BlockCount()) {
			m.previewSyncBlock = nil
		}
	case doc.ModeSplit:
		m.activeBlockIdx = nil
		if bi, ok := sess.BlockIndexForByte(head); ok {
			m.previewSyncBlock = intPtr(bi)
		} else {
			m.previewSyncBlock = nil
		}
	default:
		m.activeBlockIdx = nil
		m.previewSyncBlock = nil
	}
}

// RecordError updates last_error in signals and Registry without flipping Dirty.
func (m *WorkspaceModel) RecordError(msg string) {
	st, pos, sel, hasCursor := m.readActiveCursorOutsideLock()
	m.mu.Lock()
	m.storeCursorCacheLocked(m.activeSessionLocked(), st, pos, sel, hasCursor)
	m.lastError = msg
	sigSnap, title, titleCb := m.collectSignalsAndSnapshotLocked()
	m.mu.Unlock()
	m.applySignals(sigSnap)
	if titleCb != nil {
		titleCb(title)
	}
}

// SyncSnapshot pushes all 23 canonical fields to automation.Registry and returns the snapshot.
func (m *WorkspaceModel) SyncSnapshot() automation.AppStateSnapshot {
	st, pos, sel, hasCursor := m.readActiveCursorOutsideLock()
	m.mu.Lock()
	defer m.mu.Unlock()
	m.storeCursorCacheLocked(m.activeSessionLocked(), st, pos, sel, hasCursor)
	return m.buildAndPublishSnapshotLocked()
}

type signalSnapshot struct {
	hasSess          bool
	content          string
	contentChanged   bool
	mode             doc.EditorMode
	docPath          string
	status           string
	outline          []doc.HeadingItem
	title            string
	lastError        string
	sidebarOpen      bool
	outlineOpen      bool
	searchOpen       bool
	searchQuery      string
	searchCount      string
	openPathOpen     bool
	openPathValue    string
	activeHeadingIdx int
	workspaceRoot    string
	treeRows         []SidebarRow
	tabs             []TabItem
	activeBlockIdx   int
	previewSyncBlock int
	largeDoc         bool
	imeMarkedText    string
}

func (m *WorkspaceModel) collectSignalsAndSnapshotLocked() (signalSnapshot, string, func(string)) {
	snap := m.buildAndPublishSnapshotLocked()
	activeBlock := -1
	if snap.ActiveBlockIndex != nil {
		activeBlock = *snap.ActiveBlockIndex
	}
	previewSync := -1
	if snap.PreviewSyncBlock != nil {
		previewSync = *snap.PreviewSyncBlock
	}
	imeText := ""
	if snap.IMEMarkedText != nil {
		imeText = *snap.IMEMarkedText
	}
	openPathVal := m.chrome.openPathValue
	if m.chrome.openPathOpen && m.OpenPathValueSig != nil {
		if curVal := m.OpenPathValueSig.Peek(); curVal != "" {
			m.chrome.openPathValue = curVal
			openPathVal = curVal
		}
	}
	out := signalSnapshot{
		title:            snap.WindowTitle,
		lastError:        m.lastError,
		sidebarOpen:      m.chrome.sidebarOpen,
		outlineOpen:      m.chrome.outlineOpen,
		searchOpen:       m.chrome.searchOpen,
		searchQuery:      m.chrome.search.Query,
		searchCount:      formatSearchCount(m.chrome.search),
		openPathOpen:     m.chrome.openPathOpen,
		openPathValue:    openPathVal,
		activeHeadingIdx: m.chrome.activeHeadingIdx,
		workspaceRoot:    m.chrome.workspaceRoot,
		treeRows:         flattenTreeRows(m.chrome.tree, m.chrome.collapsedDirs),
		tabs:             m.buildTabItemsLocked(),
		activeBlockIdx:   activeBlock,
		previewSyncBlock: previewSync,
		imeMarkedText:    imeText,
	}
	if sess := m.activeSessionLocked(); sess != nil {
		out.hasSess = true
		var bufVer uint64
		if sess.Buffer != nil {
			bufVer = sess.Buffer.Version()
		}
		endRev := sess.EndingRev()
		if sess != m.cachedContentSess || bufVer != m.cachedContentVer || sess.LineEnding != m.cachedContentEnding || endRev != m.cachedContentEndingRev {
			m.cachedContentStr = sess.SerializedString()
			m.cachedContentSess = sess
			m.cachedContentVer = bufVer
			m.cachedContentEnding = sess.LineEnding
			m.cachedContentEndingRev = endRev
			out.contentChanged = true
		}
		out.content = m.cachedContentStr
		out.mode = sess.Mode
		out.docPath = sess.FilePath
		out.status = fmt.Sprintf("%s · %s · Ln %d, Col %d · %d blocks",
			sess.Mode.String(), sess.LineEnding,
			snap.CursorLine+1, snap.CursorCol+1, snap.BlockCount)
		out.outline = slices.Clone(sess.Outline)
		out.largeDoc = snap.BlockCount > splitPerBlockThreshold
	} else {
		m.cachedContentSess = nil
		m.cachedContentVer = 0
		m.cachedContentEnding = ""
		m.cachedContentEndingRev = 0
		m.cachedContentStr = ""
	}
	return out, snap.WindowTitle, m.titleFn
}

func (m *WorkspaceModel) applySignals(s signalSnapshot) {
	if s.hasSess {
		if s.contentChanged || m.ContentSig.Peek() != s.content {
			m.ContentSig.Set(s.content)
		}
		m.ModeSig.Set(s.mode)
		m.DocPathSig.Set(s.docPath)
		m.StatusSig.Set(s.status)
		if !slices.Equal(m.OutlineSig.Peek(), s.outline) {
			m.OutlineSig.Set(s.outline)
		}
	} else {
		if len(m.OutlineSig.Peek()) > 0 {
			m.OutlineSig.Set(nil)
		}
	}
	m.TitleSig.Set(s.title)
	m.ErrorSig.Set(s.lastError)
	m.SidebarOpenSig.Set(s.sidebarOpen)
	m.OutlineOpenSig.Set(s.outlineOpen)
	m.SearchOpenSig.Set(s.searchOpen)
	m.SearchQuerySig.Set(s.searchQuery)
	m.SearchCountSig.Set(s.searchCount)
	if m.OpenPathOpenSig != nil {
		m.OpenPathOpenSig.Set(s.openPathOpen)
	}
	if m.OpenPathValueSig != nil && m.OpenPathValueSig.Peek() != s.openPathValue {
		m.OpenPathValueSig.Set(s.openPathValue)
	}
	m.ActiveHeadingIdxSig.Set(s.activeHeadingIdx)
	m.WorkspaceRootSig.Set(s.workspaceRoot)
	if !slices.Equal(m.TreeSig.Peek(), s.treeRows) {
		m.TreeSig.Set(s.treeRows)
	}
	if !slices.Equal(m.TabsSig.Peek(), s.tabs) {
		m.TabsSig.Set(s.tabs)
	}
	m.ActiveBlockSig.Set(s.activeBlockIdx)
	m.PreviewSyncBlockSig.Set(s.previewSyncBlock)
	if m.LargeDocSig != nil {
		m.LargeDocSig.Set(s.largeDoc)
	}
	m.IMEMarkedTextSig.Set(s.imeMarkedText)
}

func (m *WorkspaceModel) buildTabItemsLocked() []TabItem {
	items := make([]TabItem, 0, len(m.tabs.order))
	for _, p := range m.tabs.order {
		sess := m.tabs.sessions[p]
		if sess == nil {
			continue
		}
		title := filepath.Base(p)
		if p == WelcomeFileName || title == "" || title == "." || title == string(filepath.Separator) {
			title = WelcomeFileName
		}
		items = append(items, TabItem{
			Path:   p,
			Title:  title,
			Active: p == m.tabs.active,
			Dirty:  sess.Dirty,
		})
	}
	return items
}

func flattenTreeRows(entries []spanfs.DirEntry, collapsed map[string]bool) []SidebarRow {
	if len(entries) == 0 {
		return nil
	}
	rows := make([]SidebarRow, 0, len(entries))
	var walk func(list []spanfs.DirEntry, depth int)
	walk = func(list []spanfs.DirEntry, depth int) {
		for _, e := range list {
			expanded := e.IsDir && !collapsed[e.Path]
			rows = append(rows, SidebarRow{
				Path:     e.Path,
				Name:     e.Name,
				Depth:    depth,
				IsDir:    e.IsDir,
				Expanded: expanded,
			})
			if e.IsDir && expanded && len(e.Children) > 0 {
				walk(e.Children, depth+1)
			}
		}
	}
	walk(entries, 0)
	return rows
}

func formatSearchCount(st doc.SearchState) string {
	if st.Query == "" {
		return ""
	}
	if len(st.Matches) == 0 {
		return "0 matches"
	}
	active := st.Active
	if active < 0 || active >= len(st.Matches) {
		active = 0
	}
	return fmt.Sprintf("%d / %d", active+1, len(st.Matches))
}

func (m *WorkspaceModel) buildAndPublishSnapshotLocked() automation.AppStateSnapshot {
	snap := automation.DefaultAppStateSnapshot()
	sess := m.activeSessionLocked()
	if sess != nil {
		sess.SyncASTIfNeeded()
		if m.chrome.activeHeadingIdx >= len(sess.Outline) {
			m.chrome.activeHeadingIdx = -1
		}
		active := sess.FilePath
		snap.WindowTitle = FormatWindowTitle(active, sess.Dirty, sess.Mode)
		if active != "" {
			snap.ActiveFile = &active
		}
		snap.LineEnding = sess.LineEnding
		snap.EditorMode = sess.Mode.ID()
		snap.BlockCount = sess.BlockCount()
		snap.Dirty = sess.Dirty
		snap.OutlineCount = len(sess.Outline)
		if sess.Buffer != nil {
			snap.CanUndo = sess.Buffer.CanUndo()
			snap.CanRedo = sess.Buffer.CanRedo()
		}
		if sess.State != nil {
			pos, sel := m.activeCursorLocked(sess)
			snap.CursorLine = pos.Line
			snap.CursorCol = pos.Col
			if sel.Head >= sel.Anchor {
				snap.SelectionLen = sel.Head - sel.Anchor
			} else {
				snap.SelectionLen = sel.Anchor - sel.Head
			}
		}
	}
	snap.ScrollOffsetY = m.scrollOffsetY
	snap.SearchOpen = m.chrome.searchOpen
	snap.SearchQuery = m.chrome.search.Query
	snap.SearchMatchCount = len(m.chrome.search.Matches)
	if len(m.chrome.search.Matches) > 0 && m.chrome.search.Active >= 0 && m.chrome.search.Active < len(m.chrome.search.Matches) {
		snap.SearchActiveMatch = m.chrome.search.Active
	} else {
		snap.SearchActiveMatch = 0
	}
	if len(m.tabs.order) > 0 {
		snap.OpenTabs = slices.Clone(m.tabs.order)
	}
	if m.lastError != "" {
		errCopy := m.lastError
		snap.LastError = &errCopy
	}
	if m.activeBlockIdx != nil {
		v := *m.activeBlockIdx
		snap.ActiveBlockIndex = &v
	}
	if m.previewSyncBlock != nil {
		v := *m.previewSyncBlock
		snap.PreviewSyncBlock = &v
	}
	if m.imeMarkedText != nil {
		v := *m.imeMarkedText
		snap.IMEMarkedText = &v
	}
	if m.registry != nil {
		m.registry.SetState(snap)
		snap.FrameSeq = m.registry.Snapshot().FrameSeq
	}
	return snap
}

// Dispatch executes a named SpanMD or IPC automation action synchronously on the active thread.
func (m *WorkspaceModel) Dispatch(ctx context.Context, action string) (any, error) {
	trimmed := strings.TrimSpace(action)
	if trimmed == "" {
		return nil, fmt.Errorf("empty action")
	}

	if IsMutationAction(action) && m.Mode() == doc.ModeRead {
		msg := "cannot mutate document in Read mode; switch to Source, Split, or LivePreview"
		m.RecordError(msg)
		return nil, fmt.Errorf("%s", msg)
	}

	// Preserve exact leading/trailing spaces for text/query payloads.
	switch {
	case strings.HasPrefix(action, ActionSearchQueryPrefix):
		query := strings.TrimPrefix(action, ActionSearchQueryPrefix)
		m.UpdateSearchQuery(query)
		snap := m.SyncSnapshot()
		return map[string]any{
			"dispatched":   action,
			"search_open":  snap.SearchOpen,
			"query":        snap.SearchQuery,
			"match_count":  snap.SearchMatchCount,
			"active_match": snap.SearchActiveMatch,
		}, nil

	case strings.HasPrefix(action, ActionEditorInsertPrefix):
		payload := strings.TrimPrefix(action, ActionEditorInsertPrefix)
		changed := m.InsertText(payload)
		snap := m.SyncSnapshot()
		return map[string]any{
			"dispatched":  action,
			"inserted":    payload,
			"changed":     changed,
			"dirty":       snap.Dirty,
			"cursor_line": snap.CursorLine,
			"cursor_col":  snap.CursorCol,
		}, nil

	case strings.HasPrefix(action, ActionEditorIMEPreeditPrefix):
		payload := strings.TrimPrefix(action, ActionEditorIMEPreeditPrefix)
		m.SetIMEPreedit(payload)
		snap := m.SyncSnapshot()
		return map[string]any{
			"dispatched":      action,
			"ime_marked_text": snap.IMEMarkedText,
		}, nil

	case strings.HasPrefix(action, ActionEditorIMECommitPrefix):
		payload := strings.TrimPrefix(action, ActionEditorIMECommitPrefix)
		committed := m.CommitIME(payload)
		snap := m.SyncSnapshot()
		return map[string]any{
			"dispatched":      action,
			"committed":       payload,
			"changed":         committed,
			"ime_marked_text": snap.IMEMarkedText,
			"dirty":           snap.Dirty,
		}, nil
	}

	switch {
	case trimmed == ActionForceRepaint:
		m.FrameTickSig.Update(func(n uint64) uint64 { return n + 1 })
		m.mu.Lock()
		cb := m.repaintFn
		m.mu.Unlock()
		if cb != nil {
			cb()
		}
		var nextSeq uint64
		if m.registry != nil {
			nextSeq = m.registry.CommitFrame()
		}
		snap := m.SyncSnapshot()
		return map[string]any{
			"dispatched": trimmed,
			"frame_seq":  max(nextSeq, snap.FrameSeq),
		}, nil

	case trimmed == ActionCycleMode:
		next := m.CycleMode()
		return map[string]any{
			"dispatched":  trimmed,
			"editor_mode": next.ID(),
		}, nil

	case trimmed == ActionModeRead:
		m.SetMode(doc.ModeRead)
		return map[string]any{"dispatched": trimmed, "editor_mode": doc.ModeRead.ID()}, nil

	case trimmed == ActionModeSource:
		m.SetMode(doc.ModeSource)
		return map[string]any{"dispatched": trimmed, "editor_mode": doc.ModeSource.ID()}, nil

	case trimmed == ActionModeSplit:
		m.SetMode(doc.ModeSplit)
		return map[string]any{"dispatched": trimmed, "editor_mode": doc.ModeSplit.ID()}, nil

	case trimmed == ActionModeLivePreview:
		m.SetMode(doc.ModeLivePreview)
		return map[string]any{"dispatched": trimmed, "editor_mode": doc.ModeLivePreview.ID()}, nil

	case trimmed == ActionToggleSplitPane:
		next := m.ToggleSplitPane()
		return map[string]any{"dispatched": trimmed, "editor_mode": next.ID()}, nil

	case trimmed == ActionToggleSidebar:
		open := m.ToggleSidebar()
		return map[string]any{"dispatched": trimmed, "sidebar_open": open}, nil

	case trimmed == ActionToggleOutline:
		open := m.ToggleOutline()
		return map[string]any{"dispatched": trimmed, "outline_open": open}, nil

	case strings.HasPrefix(trimmed, ActionSidebarToggleDirPrefix):
		dirPath := strings.TrimSpace(strings.TrimPrefix(trimmed, ActionSidebarToggleDirPrefix))
		m.ToggleDir(dirPath)
		return map[string]any{"dispatched": trimmed, "path": dirPath}, nil

	case trimmed == ActionSearchFind:
		m.OpenSearch()
		return map[string]any{"dispatched": trimmed, "search_open": true}, nil

	case trimmed == ActionSearchClose:
		m.CloseSearch()
		return map[string]any{"dispatched": trimmed, "search_open": false}, nil

	case trimmed == ActionSearchNext:
		m.SearchNext()
		snap := m.SyncSnapshot()
		return map[string]any{
			"dispatched":   trimmed,
			"match_count":  snap.SearchMatchCount,
			"active_match": snap.SearchActiveMatch,
		}, nil

	case trimmed == ActionSearchPrev:
		m.SearchPrev()
		snap := m.SyncSnapshot()
		return map[string]any{
			"dispatched":   trimmed,
			"match_count":  snap.SearchMatchCount,
			"active_match": snap.SearchActiveMatch,
		}, nil

	case trimmed == ActionTabsNext:
		active := m.NextTab()
		return map[string]any{"dispatched": trimmed, "active_file": active}, nil

	case trimmed == ActionTabsPrev:
		active := m.PrevTab()
		return map[string]any{"dispatched": trimmed, "active_file": active}, nil

	case trimmed == ActionTabsClose:
		m.CloseActiveTab()
		return map[string]any{"dispatched": trimmed, "active_file": m.DocPathSig.Peek()}, nil

	case strings.HasPrefix(trimmed, ActionTabsSelectPrefix):
		arg := strings.TrimSpace(strings.TrimPrefix(trimmed, ActionTabsSelectPrefix))
		idx, ok := m.resolveTabIndex(arg)
		if !ok || !m.SelectTabIndex(idx) {
			return nil, fmt.Errorf("tab not found: %q", arg)
		}
		return map[string]any{"dispatched": trimmed, "active_file": m.DocPathSig.Peek()}, nil

	case strings.HasPrefix(trimmed, ActionTabsClosePrefix):
		arg := strings.TrimSpace(strings.TrimPrefix(trimmed, ActionTabsClosePrefix))
		idx, ok := m.resolveTabIndex(arg)
		if !ok || !m.CloseTabIndex(idx) {
			return nil, fmt.Errorf("tab not found: %q", arg)
		}
		return map[string]any{"dispatched": trimmed, "active_file": m.DocPathSig.Peek()}, nil

	case trimmed == ActionOutlineJumpNext:
		ok := m.OutlineJumpNext()
		return map[string]any{
			"dispatched":     trimmed,
			"jumped":         ok,
			"active_heading": m.ActiveHeadingIdxSig.Peek(),
		}, nil

	case trimmed == ActionOutlineJumpPrev:
		ok := m.OutlineJumpPrev()
		return map[string]any{
			"dispatched":     trimmed,
			"jumped":         ok,
			"active_heading": m.ActiveHeadingIdxSig.Peek(),
		}, nil

	case strings.HasPrefix(trimmed, ActionOutlineJumpPrefix):
		arg := strings.TrimSpace(strings.TrimPrefix(trimmed, ActionOutlineJumpPrefix))
		idx, err := strconv.Atoi(arg)
		if err != nil {
			return nil, fmt.Errorf("invalid outline index %q: %w", arg, err)
		}
		if err := m.OutlineJump(idx); err != nil {
			return nil, err
		}
		return map[string]any{"dispatched": trimmed, "jumped_to_outline": idx}, nil

	case trimmed == ActionEditorSave:
		if err := m.SaveCurrent(ctx); err != nil {
			return nil, err
		}
		snap := m.SyncSnapshot()
		return map[string]any{
			"dispatched": trimmed,
			"saved":      true,
			"dirty":      snap.Dirty,
		}, nil

	case trimmed == ActionEditorUndo:
		ok := m.Undo()
		snap := m.SyncSnapshot()
		return map[string]any{
			"dispatched": trimmed,
			"undone":     ok,
			"dirty":      snap.Dirty,
			"can_undo":   snap.CanUndo,
			"can_redo":   snap.CanRedo,
		}, nil

	case trimmed == ActionEditorRedo:
		ok := m.Redo()
		snap := m.SyncSnapshot()
		return map[string]any{
			"dispatched": trimmed,
			"redone":     ok,
			"dirty":      snap.Dirty,
			"can_undo":   snap.CanUndo,
			"can_redo":   snap.CanRedo,
		}, nil

	case trimmed == ActionToggleTableSource:
		if m.TableSourceToggleSig != nil {
			m.TableSourceToggleSig.Set(m.TableSourceToggleSig.Peek() + 1)
		}
		m.Controller.Refresh()
		return map[string]any{
			"dispatched": trimmed,
			"toggled":    true,
		}, nil

	case trimmed == ActionEditorBold:
		changed := m.FormatBold()
		snap := m.SyncSnapshot()
		return map[string]any{
			"dispatched": trimmed,
			"changed":    changed,
			"dirty":      snap.Dirty,
		}, nil

	case trimmed == ActionEditorItalic:
		changed := m.FormatItalic()
		snap := m.SyncSnapshot()
		return map[string]any{
			"dispatched": trimmed,
			"changed":    changed,
			"dirty":      snap.Dirty,
		}, nil

	case trimmed == ActionEditorCode:
		changed := m.FormatInlineCode()
		snap := m.SyncSnapshot()
		return map[string]any{
			"dispatched": trimmed,
			"changed":    changed,
			"dirty":      snap.Dirty,
		}, nil

	case trimmed == ActionEditorCut:
		cutText, changed, err := m.CutSelection()
		if err != nil {
			return nil, err
		}
		snap := m.SyncSnapshot()
		return map[string]any{
			"dispatched": trimmed,
			"cut":        cutText,
			"changed":    changed,
			"dirty":      snap.Dirty,
			"can_undo":   snap.CanUndo,
		}, nil

	case trimmed == ActionEditorPaste:
		res, err := m.PasteFromClipboard(ctx)
		if err != nil {
			return nil, err
		}
		snap := m.SyncSnapshot()
		return PasteDispatchPayload(trimmed, res, snap.Dirty), nil

	case strings.HasPrefix(trimmed, ActionEditorPasteImageB64Prefix):
		rawB64 := strings.TrimPrefix(trimmed, ActionEditorPasteImageB64Prefix)
		pngBytes, err := DecodeBase64PNG(rawB64)
		if err != nil {
			m.RecordError(err.Error())
			return nil, err
		}
		res, err := m.PasteImageBytes(ctx, pngBytes)
		if err != nil {
			return nil, err
		}
		snap := m.SyncSnapshot()
		return PasteDispatchPayload(trimmed, res, snap.Dirty), nil

	case strings.HasPrefix(trimmed, ActionEditorSetCursorPrefix):
		arg := strings.TrimSpace(strings.TrimPrefix(trimmed, ActionEditorSetCursorPrefix))
		off, err := strconv.Atoi(arg)
		if err != nil || off < 0 {
			return nil, fmt.Errorf("invalid cursor byte offset %q", arg)
		}
		ok := m.SetCursorByte(off)
		snap := m.SyncSnapshot()
		return map[string]any{
			"dispatched":         trimmed,
			"moved":              ok,
			"cursor_line":        snap.CursorLine,
			"cursor_col":         snap.CursorCol,
			"active_block_index": snap.ActiveBlockIndex,
			"preview_sync_block": snap.PreviewSyncBlock,
		}, nil

	case strings.HasPrefix(trimmed, ActionEditorSelectRangePrefix):
		arg := strings.TrimSpace(strings.TrimPrefix(trimmed, ActionEditorSelectRangePrefix))
		startStr, endStr, found := strings.Cut(arg, ":")
		if !found {
			return nil, fmt.Errorf("expected start:end range, got: %q", arg)
		}
		start, err1 := strconv.Atoi(strings.TrimSpace(startStr))
		end, err2 := strconv.Atoi(strings.TrimSpace(endStr))
		if err1 != nil || err2 != nil || start < 0 || end < 0 {
			return nil, fmt.Errorf("invalid selection range %q", arg)
		}
		ok := m.SelectByteRange(start, end)
		snap := m.SyncSnapshot()
		return map[string]any{
			"dispatched":    trimmed,
			"selected":      ok,
			"selection_len": snap.SelectionLen,
			"cursor_line":   snap.CursorLine,
			"cursor_col":    snap.CursorCol,
		}, nil

	case strings.HasPrefix(trimmed, ActionEditorActivateBlockPrefix):
		arg := strings.TrimSpace(strings.TrimPrefix(trimmed, ActionEditorActivateBlockPrefix))
		idx, err := strconv.Atoi(arg)
		if err != nil || idx < 0 {
			return nil, fmt.Errorf("invalid block index %q", arg)
		}
		if err := m.ActivateBlock(idx); err != nil {
			return nil, err
		}
		snap := m.SyncSnapshot()
		return map[string]any{
			"dispatched":         trimmed,
			"block_index":        idx,
			"active_block_index": snap.ActiveBlockIndex,
			"preview_sync_block": snap.PreviewSyncBlock,
			"cursor_line":        snap.CursorLine,
			"cursor_col":         snap.CursorCol,
		}, nil

	case trimmed == ActionReloadDocument:
		if err := m.ReloadCurrent(ctx); err != nil {
			return nil, err
		}
		return map[string]any{"dispatched": trimmed, "reloaded": true}, nil

	case trimmed == ActionFileOpenDialog:
		activeFile, opened, err := m.OpenFromDialog(ctx)
		if err != nil {
			return nil, err
		}
		return map[string]any{
			"dispatched":  trimmed,
			"opened":      opened,
			"cancelled":   !opened,
			"active_file": activeFile,
		}, nil

	case trimmed == ActionFileOpenPathBar:
		m.OpenPathFallback(m.DefaultOpenDir(), "")
		return map[string]any{"dispatched": trimmed, "open_path_open": true}, nil

	case trimmed == ActionFileOpenPathClose:
		closed := m.CloseOpenPathBar()
		return map[string]any{"dispatched": trimmed, "closed": closed, "open_path_open": false}, nil

	case trimmed == ActionFileOpenPathSubmit:
		path, resolveErr := m.ResolveOpenPathInput()
		if resolveErr != nil {
			m.RecordError(resolveErr.Error())
			return nil, resolveErr
		}
		if err := m.OpenPath(ctx, path); err != nil {
			return nil, err
		}
		return map[string]any{"dispatched": trimmed, "active_file": m.DocPathSig.Peek()}, nil

	case strings.HasPrefix(trimmed, ActionFileOpenPrefix):
		path := strings.TrimSpace(strings.TrimPrefix(trimmed, ActionFileOpenPrefix))
		if err := m.OpenPath(ctx, path); err != nil {
			return nil, err
		}
		return map[string]any{"dispatched": trimmed, "active_file": m.DocPathSig.Peek()}, nil

	case trimmed == ActionRenderMetrics:
		var rm render.MetricsSnapshot
		var es render.EngineStats
		if mp, ok := m.engine.(render.MetricsProvider); ok {
			rm = mp.Metrics()
			es = mp.Stats()
		}
		var bs HandleCacheStats
		if m.Bridge != nil {
			bs = m.Bridge.Stats()
		}
		var ms runtime.MemStats
		runtime.ReadMemStats(&ms)
		var lastPauseNs uint64
		if ms.NumGC > 0 {
			lastPauseNs = ms.PauseNs[(ms.NumGC+255)%256]
		}
		return map[string]any{
			"dispatched":     trimmed,
			"render_metrics": rm,
			"engine_stats":   es,
			"bridge_stats":   bs,
			"runtime": map[string]any{
				"num_gc":            ms.NumGC,
				"heap_alloc_bytes":  ms.HeapAlloc,
				"heap_inuse_bytes":  ms.HeapInuse,
				"sys_bytes":         ms.Sys,
				"last_gc_pause_ns":  lastPauseNs,
			},
		}, nil

	case trimmed == ActionQuit:
		m.mu.Lock()
		quitCb := m.quitFn
		m.mu.Unlock()
		if quitCb != nil {
			quitCb()
		}
		return map[string]any{"dispatched": trimmed}, nil

	default:
		return nil, fmt.Errorf("unknown action: %s", trimmed)
	}
}
