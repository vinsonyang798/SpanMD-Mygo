package ui

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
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
	"spanmd/internal/wiki"
)

const WelcomeFileName = "Welcome.md"

const missingOnDiskErrorMsg = "file removed or renamed on disk; buffer preserved in memory"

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

type TabItem struct {
	Path   string
	Title  string
	Active bool
	Dirty  bool
}

type SidebarRow struct {
	Path     string
	Name     string
	Depth    int
	IsDir    bool
	Expanded bool
}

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
	ending  doc.LineEnding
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

type WorkspaceModel struct {
	fs       spanfs.WorkspaceFs
	engine   render.RenderEngine
	registry *automation.Registry

	Theme                SpanMDTheme
	Bridge               *RenderBridge
	Controller           *EditorController
	ContentSig           *ui.Signal[string]
	ModeSig              *ui.Signal[doc.EditorMode]
	TitleSig             *ui.Signal[string]
	StatusSig            *ui.Signal[string]
	DocPathSig           *ui.Signal[string]
	ErrorSig             *ui.Signal[string]
	FrameTickSig         *ui.Signal[uint64]
	SidebarOpenSig       *ui.Signal[bool]
	OutlineOpenSig       *ui.Signal[bool]
	SearchOpenSig        *ui.Signal[bool]
	SearchQuerySig       *ui.Signal[string]
	SearchCountSig       *ui.Signal[string]
	SearchFocusTickSig   *ui.Signal[uint64]
	OpenPathOpenSig      *ui.Signal[bool]
	OpenPathValueSig     *ui.Signal[string]
	OpenPathFocusTickSig *ui.Signal[uint64]
	TableSourceToggleSig *ui.Signal[uint64]
	TableActionSig       *ui.Signal[uint64]
	TreeSig              *ui.Signal[[]SidebarRow]
	OutlineSig           *ui.Signal[[]doc.HeadingItem]
	ActiveHeadingIdxSig  *ui.Signal[int]
	TabsSig              *ui.Signal[[]TabItem]
	WorkspaceRootSig     *ui.Signal[string]
	AssetRevSig          *ui.Signal[uint64]
	ActiveBlockSig       *ui.Signal[int]
	PreviewSyncBlockSig  *ui.Signal[int]
	ReadScrollTargetSig  *ui.Signal[ReadScrollTarget]
	LargeDocSig          *ui.Signal[bool]
	IMEMarkedTextSig     *ui.Signal[string]
	PreviewContentSig    *ui.Signal[string]
	BacklinksRevSig      *ui.Signal[uint64]
	SpacesRevSig         *ui.Signal[uint64]
	BookmarksRevSig      *ui.Signal[uint64]
	SearchReplaceSig     *ui.Signal[string]
	ReadScroll           *ui.ScrollState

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
	readScrollSeq    uint64
	outlineJumpSeq   atomic.Uint64
	jumpPinnedBlock  int
	imeMarkedText    *string
	savingPaths      map[string]int
	inFlightSaves    map[string][]inFlightSave
	lastSavedDisk    map[string]savedDiskRecord
	projector        doc.LivePreviewProjector
	clipboard        ClipboardProvider
	openDialogFn     OpenFileDialogFunc
	titleFn          func(string)
	repaintFn        func()
	quitFn           func()
	focusRootFn            func()
	focusReadFn            func() bool
	focusReadToken         uint64
	focusEditorFn          func() bool
	focusEditorToken       uint64
	nativeIMEComposing     atomic.Bool
	runOnMainFn            func(func())
	fallbackRunOnMainFn    func(func())
	fallbackRunOnMainToken uint64
	markdownView           atomic.Pointer[markdown.ViewElement]
	searchSyncedSess       *doc.DocumentSession
	searchSyncedVer        uint64
	backtickPair           backtickPairTracker
	pendingTableAction     string
	liveTableMountToken    atomic.Uint64
	liveTableMountedSeq    uint64

	rootWatch watchSlot
	fileWatch watchSlot

	cachedContentSess      *doc.DocumentSession
	cachedContentVer       uint64
	cachedContentEnding    doc.LineEnding
	cachedContentEndingRev uint64
	cachedContentStr       string

	cachedBlocksSess       *doc.DocumentSession
	cachedBlocksVer        uint64
	cachedBlocksRaw        string
	cachedBlocks           []previewBlockItem
	cachedBlocksRefDefs    string
	cachedBlocksRefEntries map[refBlockKey]string

	lastOutlineSess *doc.DocumentSession
	lastOutlineSnap []doc.HeadingItem
	hasOutlineSnap  bool

	cachedTreeRows []SidebarRow
	treeRev        uint64
	appliedTreeRev atomic.Uint64

	wikiGraph               *wiki.Graph
	wikiRoot                string
	wikiRev                 atomic.Uint64
	appliedWikiRev          atomic.Uint64
	lastPreviewDoc          string
	lastPreviewExpanded     string
	lastBacklinksDoc        string
	appliedBacklinksWikiRev uint64
	cachedBlocksWikiRev     uint64

	spacesOrder     []string
	spaces          map[string]*spaceSession
	activeSpaceID   string
	spaceSeq        uint64
	spaceStorePath  string
	spaceRev        atomic.Uint64
	appliedSpaceRev atomic.Uint64

	bookmarks          []Bookmark
	bookmarkSeq        uint64
	bookmarkStorePath  string
	bookmarkRev        atomic.Uint64
	appliedBookmarkRev atomic.Uint64
	searchReplaceText  string
}

type backtickPairTracker struct {
	sess          *doc.DocumentSession
	armed         bool
	openAt        int
	beforeVer     uint64
	beforeLen     int
	pairConfirmed bool
	closeAt       int
	pairVer       uint64
}

func outlineStructureEqual(a, b []doc.HeadingItem) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].Level != b[i].Level || a[i].Title != b[i].Title || a[i].AnchorID != b[i].AnchorID {
			return false
		}
	}
	return true
}

func (m *WorkspaceModel) clearSessionCachesLocked(sess *doc.DocumentSession) {
	if sess == nil {
		return
	}
	if m.cachedBlocksSess == sess {
		m.cachedBlocksSess = nil
		m.cachedBlocksVer = 0
		m.cachedBlocksRaw = ""
		m.cachedBlocks = nil
		m.cachedBlocksRefDefs = ""
		m.cachedBlocksRefEntries = nil
	}
	if m.lastOutlineSess == sess {
		m.lastOutlineSess = nil
		m.lastOutlineSnap = nil
		m.hasOutlineSnap = false
	}
	if m.cachedContentSess == sess {
		m.cachedContentSess = nil
		m.cachedContentVer = 0
		m.cachedContentEnding = ""
		m.cachedContentEndingRev = 0
		m.cachedContentStr = ""
	}
	if m.searchSyncedSess == sess {
		m.searchSyncedSess = nil
		m.searchSyncedVer = 0
	}
	if m.backtickPair.sess == sess {
		m.backtickPair = backtickPairTracker{}
	}
}

func (m *WorkspaceModel) PreviewBlockItems(sess *doc.DocumentSession, rawContent string) []previewBlockItem {
	if sess == nil {
		return nil
	}
	sess.SyncASTIfNeeded()
	ver := sess.LastVer

	m.mu.Lock()
	if m.cachedBlocksSess == sess && m.cachedBlocksVer == ver && m.cachedBlocksRaw == rawContent && m.cachedBlocksWikiRev == m.wikiRev.Load() {
		items := m.cachedBlocks
		m.mu.Unlock()
		return items
	}
	var prevRefDefs string
	var prevEntries map[refBlockKey]string
	if m.cachedBlocksSess == sess {
		prevRefDefs = m.cachedBlocksRefDefs
		prevEntries = m.cachedBlocksRefEntries
	}
	docPath := sess.FilePath
	m.mu.Unlock()

	items, refDefs, entries := buildPreviewBlockItemsCached(sess, rawContent, prevRefDefs, prevEntries)
	if strings.Contains(rawContent, "[[") {
		expandedItems := make([]previewBlockItem, len(items))
		copy(expandedItems, items)
		for i := range expandedItems {
			expandedItems[i].Text = m.ExpandMarkdownForPreview(docPath, expandedItems[i].Text)
		}
		items = expandedItems
	}
	wikiRev := m.wikiRev.Load()

	m.mu.Lock()
	m.cachedBlocksSess = sess
	m.cachedBlocksVer = ver
	m.cachedBlocksRaw = rawContent
	m.cachedBlocks = items
	m.cachedBlocksRefDefs = refDefs
	m.cachedBlocksRefEntries = entries
	m.cachedBlocksWikiRev = wikiRev
	m.mu.Unlock()
	return items
}

func NewWorkspaceModel(workspaceFS spanfs.WorkspaceFs, engine render.RenderEngine, reg *automation.Registry) *WorkspaceModel {
	if reg == nil {
		reg = automation.NewRegistry()
	}
	theme := NewSpanMDTheme(true, DefaultTypography())
	bridge := NewRenderBridge(engine, workspaceFS, theme, DefaultHandleCacheCapacity)
	sess := doc.NewDocumentSession(WelcomeFileName, WelcomeMarkdown, doc.ModeRead)
	ctrl := NewEditorController(sess.State)

	m := &WorkspaceModel{
		fs:                   workspaceFS,
		engine:               engine,
		registry:             reg,
		Theme:                theme,
		Bridge:               bridge,
		Controller:           ctrl,
		ContentSig:           ui.NewSignal(WelcomeMarkdown),
		ModeSig:              ui.NewSignal(doc.ModeRead),
		TitleSig:             ui.NewSignal(FormatWindowTitle(WelcomeFileName, false, doc.ModeRead)),
		StatusSig:            ui.NewSignal(""),
		DocPathSig:           ui.NewSignal(WelcomeFileName),
		ErrorSig:             ui.NewSignal(""),
		FrameTickSig:         ui.NewSignal[uint64](0),
		SidebarOpenSig:       ui.NewSignal(true),
		OutlineOpenSig:       ui.NewSignal(true),
		SearchOpenSig:        ui.NewSignal(false),
		SearchQuerySig:       ui.NewSignal(""),
		SearchCountSig:       ui.NewSignal(""),
		SearchFocusTickSig:   ui.NewSignal[uint64](0),
		OpenPathOpenSig:      ui.NewSignal(false),
		OpenPathValueSig:     ui.NewSignal(""),
		OpenPathFocusTickSig: ui.NewSignal[uint64](0),
		TableSourceToggleSig: ui.NewSignal[uint64](0),
		TableActionSig:       ui.NewSignal[uint64](0),
		TreeSig:              ui.NewSignalFunc[[]SidebarRow](nil, slices.Equal),
		OutlineSig:           ui.NewSignalFunc[[]doc.HeadingItem](nil, outlineStructureEqual),
		ActiveHeadingIdxSig:  ui.NewSignal(-1),
		TabsSig:              ui.NewSignalFunc[[]TabItem](nil, slices.Equal),
		WorkspaceRootSig:     ui.NewSignal(""),
		AssetRevSig:          ui.NewSignal[uint64](0),
		ActiveBlockSig:       ui.NewSignal(-1),
		PreviewSyncBlockSig:  ui.NewSignal(-1),
		ReadScrollTargetSig:  ui.NewSignal(ReadScrollTarget{Block: -1}),
		LargeDocSig:          ui.NewSignal(false),
		IMEMarkedTextSig:     ui.NewSignal(""),
		PreviewContentSig:    ui.NewSignal(WelcomeMarkdown),
		BacklinksRevSig:      ui.NewSignal[uint64](0),
		SpacesRevSig:         ui.NewSignal[uint64](0),
		BookmarksRevSig:      ui.NewSignal[uint64](0),
		SearchReplaceSig:     ui.NewSignal(""),
		ReadScroll:           ui.NewScrollState(),
		savingPaths:          make(map[string]int),
		inFlightSaves:        make(map[string][]inFlightSave),
		lastSavedDisk:        make(map[string]savedDiskRecord),
		projector:            doc.NewLivePreviewProjector(),
		jumpPinnedBlock:      -1,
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
	bridge.SetOnLink(func(ctx *ui.Context, dest string) {
		_ = m.OpenLink(context.Background(), dest, func(u string) {
			if ctx != nil {
				ctx.OpenURL(u)
			}
		})
	})
	return m
}

func (m *WorkspaceModel) activeSessionLocked() *doc.DocumentSession {
	if m.tabs.active == "" || m.tabs.sessions == nil {
		return nil
	}
	return m.tabs.sessions[m.tabs.active]
}

func (m *WorkspaceModel) SetTitleCallback(fn func(string)) {
	m.mu.Lock()
	m.titleFn = fn
	m.mu.Unlock()
}

func (m *WorkspaceModel) SetRepaintCallback(fn func()) {
	m.mu.Lock()
	m.repaintFn = fn
	m.mu.Unlock()
}

func (m *WorkspaceModel) SetQuitCallback(fn func()) {
	m.mu.Lock()
	m.quitFn = fn
	m.mu.Unlock()
}

func (m *WorkspaceModel) SetFocusRootCallback(fn func()) {
	m.mu.Lock()
	m.focusRootFn = fn
	m.mu.Unlock()
}

func (m *WorkspaceModel) SetFocusEditorCallback(fn func() bool) uint64 {
	m.mu.Lock()
	m.focusEditorToken++
	tok := m.focusEditorToken
	m.focusEditorFn = fn
	m.mu.Unlock()
	return tok
}

func (m *WorkspaceModel) ClearFocusEditorCallback(token uint64) {
	m.mu.Lock()
	if m.focusEditorToken == token {
		m.focusEditorFn = nil
	}
	m.mu.Unlock()
}

func (m *WorkspaceModel) SetFocusReadCallback(fn func() bool) uint64 {
	m.mu.Lock()
	m.focusReadToken++
	tok := m.focusReadToken
	m.focusReadFn = fn
	m.mu.Unlock()
	return tok
}

func (m *WorkspaceModel) ClearFocusReadCallback(token uint64) {
	m.mu.Lock()
	if m.focusReadToken == token {
		m.focusReadFn = nil
	}
	m.mu.Unlock()
}

func (m *WorkspaceModel) SetLiveTableMounted() uint64 {
	m.mu.Lock()
	m.liveTableMountedSeq++
	tok := m.liveTableMountedSeq
	m.liveTableMountToken.Store(tok)
	m.mu.Unlock()
	return tok
}

func (m *WorkspaceModel) ClearLiveTableMounted(token uint64) {
	m.liveTableMountToken.CompareAndSwap(token, 0)
}

func (m *WorkspaceModel) QueueTableAction(op string) {
	m.mu.Lock()
	m.pendingTableAction = op
	m.mu.Unlock()
	if m.TableActionSig != nil {
		m.TableActionSig.Set(m.TableActionSig.Peek() + 1)
	}
	if m.Controller != nil {
		m.Controller.Refresh()
	}
}

func (m *WorkspaceModel) ConsumePendingTableAction() string {
	m.mu.Lock()
	op := m.pendingTableAction
	m.pendingTableAction = ""
	m.mu.Unlock()
	return op
}

func (m *WorkspaceModel) FocusReadPane() bool {
	m.mu.Lock()
	fn := m.focusReadFn
	m.mu.Unlock()
	if fn != nil {
		return fn()
	}
	return false
}

func (m *WorkspaceModel) SetNativeIMEComposing(composing bool) {
	m.nativeIMEComposing.Store(composing)
}

func (m *WorkspaceModel) IsNativeIMEComposing() bool {
	return m.nativeIMEComposing.Load()
}

func (m *WorkspaceModel) SetOpenFileDialogFunc(fn OpenFileDialogFunc) {
	m.mu.Lock()
	m.openDialogFn = fn
	m.mu.Unlock()
}

func (m *WorkspaceModel) OpenFileDialogFunc() OpenFileDialogFunc {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.openDialogFn
}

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

func (m *WorkspaceModel) SetMainThreadRunner(fn func(func())) {
	m.mu.Lock()
	m.runOnMainFn = fn
	m.mu.Unlock()
}

func (m *WorkspaceModel) SetFallbackMainThreadRunner(fn func(func())) uint64 {
	m.mu.Lock()
	m.fallbackRunOnMainToken++
	tok := m.fallbackRunOnMainToken
	m.fallbackRunOnMainFn = fn
	m.mu.Unlock()
	return tok
}

func (m *WorkspaceModel) ClearFallbackMainThreadRunner(token uint64) {
	m.mu.Lock()
	if m.fallbackRunOnMainToken == token {
		m.fallbackRunOnMainFn = nil
	}
	m.mu.Unlock()
}

func (m *WorkspaceModel) SetClipboardProvider(p ClipboardProvider) {
	m.mu.Lock()
	m.clipboard = p
	m.mu.Unlock()
}

func (m *WorkspaceModel) SetFallbackClipboardProvider(p ClipboardProvider) {
	m.mu.Lock()
	if m.clipboard == nil {
		m.clipboard = p
	}
	m.mu.Unlock()
}

func (m *WorkspaceModel) ClipboardProvider() ClipboardProvider {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.clipboard
}

func (m *WorkspaceModel) SetMarkdownView(v *markdown.ViewElement) {
	m.markdownView.Store(v)
}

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

func (m *WorkspaceModel) WorkspaceRoot() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.chrome.workspaceRoot
}

func (m *WorkspaceModel) WindowTitle() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	sess := m.activeSessionLocked()
	if sess == nil {
		return FormatWindowTitle(WelcomeFileName, false, doc.ModeRead)
	}
	return FormatWindowTitle(sess.FilePath, sess.Dirty, sess.Mode)
}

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
		if existing.MissingOnDisk {
			m.lastError = missingOnDiskErrorMsg
		} else {
			m.lastError = ""
		}
		m.imeMarkedText = nil
		m.nativeIMEComposing.Store(false)
		m.chrome.openPathOpen = false
		m.jumpPinnedBlock = -1
		_, sel := m.activeCursorLocked(existing)
		m.chrome.activeHeadingIdx = existing.OutlineIndexAtByte(existing.ClampByte(sel.Head))
		if loaded.WorkspaceRoot != "" && m.chrome.workspaceRoot == "" {
			m.chrome.workspaceRoot = loaded.WorkspaceRoot
			m.chrome.tree = loaded.Tree
			_, _ = m.rebuildTreeRowsLocked()
		}
		m.recomputeSearchLocked(existing)
		m.syncModeBlocksOnSwitchLocked(existing, existing.Mode)
		m.rebindBookmarksLocked(path, existing.EditSource())
		sigSnap, title, titleCb := m.collectSignalsAndSnapshotLocked()
		m.mu.Unlock()

		m.applySignals(sigSnap)
		if titleCb != nil {
			titleCb(title)
		}
		m.syncWatchTarget()
		m.syncWikiAfterLoadLockedCheck(loaded.WorkspaceRoot)
		m.syncSignalsOnly()
		return
	}

	mode := doc.ModeRead
	if cur := m.activeSessionLocked(); cur != nil {
		mode = cur.Mode
	}
	sess := doc.NewDocumentSession(path, loaded.RawContent, mode)
	if loaded.Ending != "" {
		sess.LineEnding = docLineEndingFromFS(loaded.Ending)
	}
	if len(m.tabs.order) == 1 && m.tabs.order[0] == WelcomeFileName {
		if ws := m.tabs.sessions[WelcomeFileName]; ws != nil && !ws.Dirty && path != WelcomeFileName {
			delete(m.tabs.sessions, WelcomeFileName)
			m.clearSessionCachesLocked(ws)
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
	m.nativeIMEComposing.Store(false)
	m.chrome.openPathOpen = false
	m.jumpPinnedBlock = -1
	m.chrome.activeHeadingIdx = sess.OutlineIndexAtByte(0)
	m.scrollOffsetY = 0
	if loaded.WorkspaceRoot != "" && m.chrome.workspaceRoot != loaded.WorkspaceRoot {
		m.chrome.workspaceRoot = loaded.WorkspaceRoot
		m.chrome.tree = loaded.Tree
		m.chrome.collapsedDirs = make(map[string]bool)
		m.ensureInitialFolderSpaceLocked(loaded.WorkspaceRoot, loaded.Tree)
		_, _ = m.rebuildTreeRowsLocked()
	} else if loaded.WorkspaceRoot != "" {
		m.ensureInitialFolderSpaceLocked(loaded.WorkspaceRoot, loaded.Tree)
	}
	m.recomputeSearchLocked(sess)
	m.syncModeBlocksOnSwitchLocked(sess, sess.Mode)
	m.rebindBookmarksLocked(path, sess.EditSource())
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
	m.syncWikiAfterLoadLockedCheck(loaded.WorkspaceRoot)
	m.syncSignalsOnly()
}

func (m *WorkspaceModel) OpenPath(ctx context.Context, rawPath string) error {
	if m.fs != nil {
		norm := m.fs.NormalizePath(ctx, rawPath)
		if norm != "" {
			if isDir, _, statErr := m.fs.Metadata(ctx, norm); statErr == nil {
				if isDir {
					m.mu.Lock()
					existingID, ok := m.findFolderSpaceByRootLocked(norm)
					hasFolders := m.hasFolderSpacesLocked()
					m.mu.Unlock()
					if ok {
						return m.SwitchSpace(ctx, existingID)
					}
					if hasFolders {
						if loaded, loadErr := m.LoadFromPath(ctx, norm); loadErr == nil {
							summary, addErr := m.AddSpace(ctx, norm)
							if addErr != nil {
								return addErr
							}
							_ = summary
							return m.OpenPath(ctx, loaded.Path)
						} else {
							m.RecordError(loadErr.Error())
							return loadErr
						}
					}
				} else {
					matchedID, hasFolders := m.matchDeepestFolderSpace(norm)
					if matchedID != "" {
						if matchedID != m.ActiveSpaceID() {
							if err := m.SwitchSpace(ctx, matchedID); err != nil {
								return err
							}
						}
					} else if hasFolders {
						return m.openFileInExternalSpace(ctx, norm)
					}
				}
			}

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
	if sess.MissingOnDisk {
		m.lastError = missingOnDiskErrorMsg
	} else {
		m.lastError = ""
	}
	m.imeMarkedText = nil
	m.nativeIMEComposing.Store(false)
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
				sess.LineEnding = docLineEndingFromFS(loaded.Ending)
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
			m.rebindBookmarksLocked(path, sess.EditSource())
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

func (m *WorkspaceModel) ReloadCurrent(ctx context.Context) error {
	loaded, _, err := m.PrepareReload(ctx)
	if err != nil {
		m.RecordError(err.Error())
		return err
	}
	return m.ApplyReloadChecked(loaded)
}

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
	removedSess := m.tabs.sessions[removed]
	m.tabs.order = append(m.tabs.order[:idx], m.tabs.order[idx+1:]...)
	delete(m.tabs.sessions, removed)
	delete(m.lastSavedDisk, removed)
	m.clearSessionCachesLocked(removedSess)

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

func (m *WorkspaceModel) rebuildTreeRowsLocked() ([]SidebarRow, uint64) {
	m.cachedTreeRows = flattenTreeRows(m.chrome.tree, m.chrome.collapsedDirs)
	m.treeRev++
	return m.cachedTreeRows, m.treeRev
}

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
	rows, rev := m.rebuildTreeRowsLocked()
	m.mu.Unlock()

	m.appliedTreeRev.Store(rev)
	m.TreeSig.Set(rows)
}

func (m *WorkspaceModel) ApplyTree(root string, entries []spanfs.DirEntry) {
	m.mu.Lock()
	rows, rev := m.applyTreeLocked(root, entries)
	m.mu.Unlock()

	m.WorkspaceRootSig.Set(root)
	m.appliedTreeRev.Store(rev)
	m.TreeSig.Set(rows)
	m.syncWatchTarget()
	m.syncWikiAfterLoadLockedCheck(root)
	m.syncSignalsOnly()
}

func (m *WorkspaceModel) applyTreeLocked(root string, entries []spanfs.DirEntry) ([]SidebarRow, uint64) {
	if m.chrome.workspaceRoot != root {
		m.chrome.collapsedDirs = make(map[string]bool)
	}
	m.chrome.workspaceRoot = root
	m.chrome.tree = entries
	m.ensureInitialFolderSpaceLocked(root, entries)
	return m.rebuildTreeRowsLocked()
}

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

func (m *WorkspaceModel) DismissActiveOverlay() bool {
	m.mu.Lock()
	searchOpen := m.chrome.searchOpen
	openPathOpen := m.chrome.openPathOpen
	m.mu.Unlock()
	if searchOpen {
		m.CloseSearch()
		return true
	}
	if openPathOpen {
		return m.CloseOpenPathBar()
	}
	return false
}

func (m *WorkspaceModel) CloseSearch() {
	m.mu.Lock()
	if !m.chrome.searchOpen {
		m.mu.Unlock()
		return
	}
	m.chrome.searchOpen = false
	m.chrome.search.Clear()
	m.searchSyncedSess = nil
	m.searchSyncedVer = 0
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
		m.searchSyncedSess = sess
		m.searchSyncedVer = sess.Buffer.Version()
		if cur, ok := m.chrome.search.Current(); ok {
			match = cur
			hasMatch = true
		}
	} else {
		m.chrome.search.Clear()
		m.chrome.search.Query = query
		m.searchSyncedSess = nil
		m.searchSyncedVer = 0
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

func (m *WorkspaceModel) UpdateSearchReplaceText(text string) {
	m.mu.Lock()
	m.searchReplaceText = text
	m.mu.Unlock()
	if m.SearchReplaceSig != nil && m.SearchReplaceSig.Peek() != text {
		m.SearchReplaceSig.Set(text)
	}
}

func (m *WorkspaceModel) ReplaceCurrentMatch() (bool, error) {
	var replacement string
	hasSigVal := false
	if m.SearchReplaceSig != nil {
		replacement = m.SearchReplaceSig.Peek()
		hasSigVal = true
	}

	m.mu.Lock()
	sess := m.activeSessionLocked()
	if sess == nil || sess.Buffer == nil {
		m.mu.Unlock()
		return false, fmt.Errorf("no active document")
	}
	if !sess.Mode.IsEditable() {
		msg := "cannot replace in Read mode; switch to Source, Split, or LivePreview"
		m.lastError = msg
		sigSnap, title, titleCb := m.collectSignalsAndSnapshotLocked()
		m.mu.Unlock()
		m.applySignals(sigSnap)
		if titleCb != nil {
			titleCb(title)
		}
		return false, fmt.Errorf("%s", msg)
	}
	if hasSigVal {
		m.searchReplaceText = replacement
	} else {
		replacement = m.searchReplaceText
	}
	curVer := sess.Buffer.Version()
	if !m.chrome.searchOpen || m.searchSyncedSess != sess || m.searchSyncedVer != curVer {
		m.chrome.searchOpen = true
		m.recomputeSearchLocked(sess)
	}
	match, ok := m.chrome.search.Current()
	if !ok {
		m.mu.Unlock()
		return false, nil
	}
	if !sess.ApplyEdit(match.Start, match.End, replacement) {
		m.mu.Unlock()
		return false, nil
	}
	m.recomputeSearchLocked(sess)
	caretTarget := sess.ClampByte(match.Start + len(replacement))
	nextMatch, hasNext := m.chrome.search.SelectNearest(caretTarget)
	caretLine := 0
	if !hasNext {
		src := sess.EditSource()
		caretLine = strings.Count(src[:caretTarget], "\n")
	}
	sigSnap, title, titleCb := m.collectSignalsAndSnapshotLocked()
	m.mu.Unlock()

	if hasNext {
		m.Controller.SelectAndRefresh(nextMatch.Start, nextMatch.End)
		m.Controller.ScrollToLine(nextMatch.Line)
	} else {
		m.Controller.MoveCaretAndRefresh(caretTarget)
		m.Controller.ScrollToLine(caretLine)
	}
	m.applySignals(sigSnap)
	if titleCb != nil {
		titleCb(title)
	}
	m.syncSignalsOnly()
	return true, nil
}

func (m *WorkspaceModel) ReplaceAllMatches() (int, error) {
	var replacement string
	hasSigVal := false
	if m.SearchReplaceSig != nil {
		replacement = m.SearchReplaceSig.Peek()
		hasSigVal = true
	}

	m.mu.Lock()
	sess := m.activeSessionLocked()
	if sess == nil || sess.Buffer == nil {
		m.mu.Unlock()
		return 0, fmt.Errorf("no active document")
	}
	if !sess.Mode.IsEditable() {
		msg := "cannot replace in Read mode; switch to Source, Split, or LivePreview"
		m.lastError = msg
		sigSnap, title, titleCb := m.collectSignalsAndSnapshotLocked()
		m.mu.Unlock()
		m.applySignals(sigSnap)
		if titleCb != nil {
			titleCb(title)
		}
		return 0, fmt.Errorf("%s", msg)
	}
	if hasSigVal {
		m.searchReplaceText = replacement
	} else {
		replacement = m.searchReplaceText
	}
	curVer := sess.Buffer.Version()
	if !m.chrome.searchOpen || m.searchSyncedSess != sess || m.searchSyncedVer != curVer {
		m.chrome.searchOpen = true
		m.recomputeSearchLocked(sess)
	}
	matches := m.chrome.search.Matches
	if len(matches) == 0 {
		m.mu.Unlock()
		return 0, nil
	}
	edits := make([]editor.Edit, len(matches))
	for i, mt := range matches {
		edits[i] = editor.Edit{Start: mt.Start, End: mt.End, Text: replacement}
	}
	if !sess.ApplyEdits(edits) {
		m.mu.Unlock()
		return 0, nil
	}
	m.recomputeSearchLocked(sess)
	count := len(edits)
	sigSnap, title, titleCb := m.collectSignalsAndSnapshotLocked()
	m.mu.Unlock()

	m.Controller.Refresh()
	m.applySignals(sigSnap)
	if titleCb != nil {
		titleCb(title)
	}
	m.syncSignalsOnly()
	return count, nil
}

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
		m.searchSyncedSess = nil
		m.searchSyncedVer = 0
		return
	}
	m.chrome.search.Update(sess.Buffer.Snapshot(), m.chrome.search.Query, m.chrome.search.CaseSensitive)
	m.searchSyncedSess = sess
	m.searchSyncedVer = sess.Buffer.Version()
}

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
	if runner == nil {
		runner = m.fallbackRunOnMainFn
	}
	m.mu.Unlock()
	if runner != nil {
		runner(fn)
	}
}

func (m *WorkspaceModel) syncWatchTarget() {
	m.mu.Lock()
	if m.fs == nil {
		m.mu.Unlock()
		return
	}
	rootTarget := ""
	if m.activeSpaceID != SpaceExternalID && m.chrome.workspaceRoot != "" && !spanfs.IsWslUncPath(m.chrome.workspaceRoot) {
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

const (
	watchTreeDebounceDelay = 60 * time.Millisecond
	watchTreeMaxDelay      = 200 * time.Millisecond
)

func stopTimerSafe(t *time.Timer) {
	if t == nil {
		return
	}
	if !t.Stop() {
		select {
		case <-t.C:
		default:
		}
	}
}

func (m *WorkspaceModel) runTreeRefreshLoop(watchCtx context.Context, slot *watchSlot, gen uint64, triggerCh <-chan string) {
	var debounceTimer *time.Timer
	var maxTimer *time.Timer
	var debounceC <-chan time.Time
	var maxC <-chan time.Time
	pendingRoot := ""

	stopBoth := func() {
		stopTimerSafe(debounceTimer)
		debounceC = nil
		stopTimerSafe(maxTimer)
		maxC = nil
	}
	defer stopBoth()

	flush := func() {
		wsRoot := pendingRoot
		pendingRoot = ""
		stopBoth()
		if wsRoot == "" || m.fs == nil || watchCtx.Err() != nil {
			return
		}
		entries, listErr := m.fs.ListDir(watchCtx, wsRoot, spanfs.DefaultListDirOptions())
		if listErr != nil || watchCtx.Err() != nil {
			return
		}
		m.runOnMain(func() {
			m.mu.Lock()
			if slot.gen != gen || m.chrome.workspaceRoot != wsRoot {
				m.mu.Unlock()
				return
			}
			rows, rev := m.applyTreeLocked(wsRoot, entries)
			m.mu.Unlock()

			m.WorkspaceRootSig.Set(wsRoot)
			m.appliedTreeRev.Store(rev)
			m.TreeSig.Set(rows)
		})
	}

	for {
		select {
		case <-watchCtx.Done():
			return
		case wsRoot, ok := <-triggerCh:
			if !ok {
				return
			}
			pendingRoot = wsRoot
			if debounceTimer == nil {
				debounceTimer = time.NewTimer(watchTreeDebounceDelay)
			} else {
				stopTimerSafe(debounceTimer)
				debounceTimer.Reset(watchTreeDebounceDelay)
			}
			debounceC = debounceTimer.C
			if maxC == nil {
				if maxTimer == nil {
					maxTimer = time.NewTimer(watchTreeMaxDelay)
				} else {
					stopTimerSafe(maxTimer)
					maxTimer.Reset(watchTreeMaxDelay)
				}
				maxC = maxTimer.C
			}
		case <-debounceC:
			flush()
		case <-maxC:
			flush()
		}
	}
}

func (m *WorkspaceModel) runWatchLoop(watchCtx context.Context, slot *watchSlot, isFileSlot bool, gen uint64, events <-chan spanfs.WatchEvent) {
	var treeRefreshCh chan string
	if !isFileSlot {
		treeRefreshCh = make(chan string, 1)
		defer close(treeRefreshCh)
		go m.runTreeRefreshLoop(watchCtx, slot, gen, treeRefreshCh)
	}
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
		bufModified := isOpenTab && sess != nil && sess.Buffer != nil && sess.Buffer.Modified()
		isMissing := isOpenTab && sess != nil && sess.MissingOnDisk
		isActive := evPath == m.tabs.active
		wsRoot := m.chrome.workspaceRoot
		var removedTabPaths []string
		if ev.Op == spanfs.WatchRemoved {
			if isOpenTab {
				removedTabPaths = append(removedTabPaths, evPath)
			}
			for tabPath := range m.tabs.sessions {
				if tabPath != evPath && tabPath != WelcomeFileName && isPathWithinDir(tabPath, evPath) {
					removedTabPaths = append(removedTabPaths, tabPath)
				}
			}
		}
		m.mu.Unlock()

		if ev.Op == spanfs.WatchRemoved && watchCtx.Err() == nil {
			for _, tabPath := range removedTabPaths {
				if watchCtx.Err() != nil || m.isSavingPath(tabPath) {
					continue
				}
				_, _, metaErr := m.fs.Metadata(watchCtx, tabPath)
				if metaErr == nil && tabPath == evPath && watchCtx.Err() == nil {
					ev.Op = spanfs.WatchModified
					continue
				}
				if errors.Is(metaErr, spanfs.ErrNotFound) && watchCtx.Err() == nil {
					removedPath := tabPath
					m.runOnMain(func() {
						m.mu.Lock()
						if slot.gen != gen || m.isSavingPathLocked(removedPath) {
							m.mu.Unlock()
							return
						}
						curSess := m.tabs.sessions[removedPath]
						if curSess == nil {
							m.mu.Unlock()
							return
						}
						delete(m.lastSavedDisk, removedPath)
						curSess.MarkMissingOnDisk(true)
						if removedPath == m.tabs.active {
							m.lastError = missingOnDiskErrorMsg
						}
						sigSnap, title, titleCb := m.collectSignalsAndSnapshotLocked()
						m.mu.Unlock()

						m.applySignals(sigSnap)
						if titleCb != nil {
							titleCb(title)
						}
					})
				}
			}
		}

		if isOpenTab && ev.Op != spanfs.WatchRemoved {
			if !isDirty || (isMissing && !bufModified) {
				raw, ending, _, readErr := m.fs.ReadDocument(watchCtx, evPath)
				if readErr == nil && watchCtx.Err() == nil {
					m.runOnMain(func() {
						m.mu.Lock()
						if slot.gen != gen {
							m.mu.Unlock()
							return
						}
						curSess := m.tabs.sessions[evPath]
						if curSess == nil {
							m.mu.Unlock()
							return
						}
						curBufModified := curSess.Buffer != nil && curSess.Buffer.Modified()
						wasMissing := curSess.MissingOnDisk
						if curSess.Dirty && !(wasMissing && !curBufModified) {
							m.mu.Unlock()
							return
						}
						changed := curSess.ApplyExternalReload(raw, true)
						if ending != "" {
							curSess.LineEnding = docLineEndingFromFS(ending)
						}
						if m.lastSavedDisk == nil {
							m.lastSavedDisk = make(map[string]savedDiskRecord)
						}
						m.lastSavedDisk[evPath] = savedDiskRecord{content: raw, savedAt: time.Now()}
						var repaintCb func()
						syncActive := (changed || wasMissing) && evPath == m.tabs.active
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
							curSess.MarkMissingOnDisk(false)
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

		if treeRefreshCh != nil && wsRoot != "" && isPathWithinDir(evPath, wsRoot) &&
			(ev.Op == spanfs.WatchCreated || ev.Op == spanfs.WatchRemoved || filepath.Base(evPath) == ".gitignore") {
			select {
			case treeRefreshCh <- wsRoot:
			default:
				select {
				case <-treeRefreshCh:
				default:
				}
				select {
				case treeRefreshCh <- wsRoot:
				default:
				}
			}
		}
	}
}

func isWatchedAssetExt(ext string) bool {
	switch ext {
	case ".png", ".jpg", ".jpeg", ".gif", ".webp", ".svg":
		return true
	default:
		return false
	}
}

func (m *WorkspaceModel) ActiveSession() *doc.DocumentSession {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.activeSessionLocked()
}

func (m *WorkspaceModel) Projector() doc.LivePreviewProjector {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.projector == nil {
		m.projector = doc.NewLivePreviewProjector()
	}
	return m.projector
}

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
		if ev.Kind == editor.InputKeyDown && ev.Key == ui.KeyTab && ev.Mods == ui.Shift && !sess.State.ReadOnly {
			if m.Controller != nil && m.Controller.State() == sess.State {
				if m.Controller.RunCommandAndRefresh(editor.Backtab) {
					m.SyncFromEditor()
				}
			} else if sess.State.Run(editor.Backtab) {
				sess.State.Refresh()
				m.SyncFromEditor()
			}
			return true
		}
		if ev.Kind == editor.InputText && ev.Text == "`" && !sess.State.ReadOnly {
			sel := sess.State.Selection()
			if sel.Start() == sel.End() {
				m.mu.Lock()
				if m.activeSessionLocked() == sess && sess.Buffer != nil && sess.Mode.IsEditable() {
					pos := sess.ClampByte(sel.Head)
					sp, found := doc.InlineCodeSpanAt(sess, pos)
					if found && pos >= sp.End-sp.Ticks && pos < sp.End {
						src := sess.NormalizedSource()
						if pos < len(src) && src[pos] == '`' {
							m.backtickPair = backtickPairTracker{}
							m.mu.Unlock()
							m.Controller.MoveCaretAndRefresh(pos + 1)
							m.SyncFromEditor()
							return true
						}
					}
					if found && sess.Mode == doc.ModeLivePreview && sp.Ticks == 1 && pos >= sp.Start+1 && pos < sp.End-1 {
						if newCaret, upgraded := doc.InsertLiteralBacktickInInlineCode(sess, pos); upgraded {
							m.backtickPair = backtickPairTracker{}
							m.mu.Unlock()
							m.Controller.MoveCaretAndRefresh(newCaret)
							m.SyncFromEditor()
							return true
						}
					}
					m.backtickPair = backtickPairTracker{
						sess:      sess,
						armed:     true,
						openAt:    pos,
						beforeVer: sess.Buffer.Version(),
						beforeLen: sess.Buffer.Snapshot().Len(),
					}
				}
				m.mu.Unlock()
			}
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
		case ui.KeyZ:
			return ActionEditorUndo, true
		case ui.KeyY:
			return ActionEditorRedo, true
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
		case ui.KeyZ:
			return ActionEditorRedo, true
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
			return ActionEditorMoveLinesDown, true
		case ui.KeyUp:
			return ActionEditorMoveLinesUp, true
		case ui.KeyPageDown:
			return ActionOutlineJumpNext, true
		case ui.KeyPageUp:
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

func (m *WorkspaceModel) runLockedTableMutation(fn func(*doc.DocumentSession) (uint64, int, bool)) (uint64, int, bool) {
	m.mu.Lock()
	sess := m.activeSessionLocked()
	if sess == nil || !sess.Mode.IsEditable() {
		m.mu.Unlock()
		return 0, 0, false
	}
	ver, idx, applied := fn(sess)
	m.mu.Unlock()
	if applied {
		m.Controller.Refresh()
		m.SyncFromEditor()
	}
	return ver, idx, applied
}

func (m *WorkspaceModel) ClearTableCellRangeAt(tableLine int, rng doc.TableCellRange) (uint64, bool) {
	ver, _, applied := m.runLockedTableMutation(func(sess *doc.DocumentSession) (uint64, int, bool) {
		v, ok := doc.ClearTableCellRange(sess, tableLine, rng)
		return v, 0, ok
	})
	return ver, applied
}

func (m *WorkspaceModel) InsertTableRowAt(tableLine, afterRowIdx int) (uint64, int, bool) {
	return m.runLockedTableMutation(func(sess *doc.DocumentSession) (uint64, int, bool) {
		return doc.InsertTableRow(sess, tableLine, afterRowIdx)
	})
}

func (m *WorkspaceModel) DeleteTableRowAt(tableLine, rowIdx int) (uint64, int, bool) {
	return m.runLockedTableMutation(func(sess *doc.DocumentSession) (uint64, int, bool) {
		return doc.DeleteTableRow(sess, tableLine, rowIdx)
	})
}

func (m *WorkspaceModel) InsertTableColumnAt(tableLine, afterColIdx int) (uint64, int, bool) {
	return m.runLockedTableMutation(func(sess *doc.DocumentSession) (uint64, int, bool) {
		return doc.InsertTableColumn(sess, tableLine, afterColIdx)
	})
}

func (m *WorkspaceModel) DeleteTableColumnAt(tableLine, colIdx int) (uint64, int, bool) {
	return m.runLockedTableMutation(func(sess *doc.DocumentSession) (uint64, int, bool) {
		return doc.DeleteTableColumn(sess, tableLine, colIdx)
	})
}

func (m *WorkspaceModel) CopyTextToClipboard(text string) error {
	m.mu.Lock()
	clip := m.clipboard
	m.mu.Unlock()
	cw, ok := clip.(ClipboardWriter)
	if !ok || cw == nil {
		return nil
	}
	return cw.WriteText(text)
}

func (m *WorkspaceModel) dispatchTableStructureAction(cmd, op string) (any, error) {
	if op != "reset_col_widths" {
		m.mu.Lock()
		sess := m.activeSessionLocked()
		editable := sess != nil && sess.Mode.IsEditable()
		m.mu.Unlock()
		if !editable {
			msg := "table structure edits require an editable mode"
			m.RecordError(msg)
			return nil, fmt.Errorf("%s", msg)
		}
	}

	if op == "reset_col_widths" || (m.Mode() == doc.ModeLivePreview && m.liveTableMountToken.Load() != 0) {
		m.QueueTableAction(op)
		snap := m.SyncSnapshot()
		return map[string]any{
			"dispatched": cmd,
			"queued":     true,
			"dirty":      snap.Dirty,
		}, nil
	}

	_, pos, _, _ := m.readActiveCursorOutsideLock()
	m.mu.Lock()
	sess := m.activeSessionLocked()
	applied := false
	if sess != nil && sess.Mode.IsEditable() {
		if tStart, _, ok := doc.TableLineRangeAt(sess, pos.Line); ok {
			refRow := 0
			if pos.Line >= tStart+2 {
				refRow = pos.Line - tStart - 1
			}
			switch op {
			case "insert_row_below":
				_, _, applied = doc.InsertTableRow(sess, tStart, refRow)
			case "delete_row":
				_, _, applied = doc.DeleteTableRow(sess, tStart, refRow)
			case "insert_col_right":
				_, _, applied = doc.InsertTableColumn(sess, tStart, 0)
			case "delete_col":
				_, _, applied = doc.DeleteTableColumn(sess, tStart, 0)
			}
		}
	}
	m.mu.Unlock()
	if applied {
		m.Controller.Refresh()
		m.SyncFromEditor()
	}
	snap := m.SyncSnapshot()
	return map[string]any{
		"dispatched": cmd,
		"applied":    applied,
		"dirty":      snap.Dirty,
	}, nil
}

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

func (m *WorkspaceModel) MoveTableRowAt(tableLine, rowIdx, dir int) (uint64, int, bool) {
	if dir == 0 {
		return 0, rowIdx, false
	}
	if dir < 0 {
		dir = -1
	} else {
		dir = 1
	}
	m.mu.Lock()
	sess := m.activeSessionLocked()
	if sess == nil || !sess.Mode.IsEditable() || sess.Buffer == nil ||
		m.nativeIMEComposing.Load() || (m.imeMarkedText != nil && *m.imeMarkedText != "") {
		m.mu.Unlock()
		return 0, rowIdx, false
	}
	snap, src, ok := doc.FindTableSnapshotAtLine(sess, tableLine)
	if !ok || len(snap.Rows) == 0 {
		m.mu.Unlock()
		return 0, rowIdx, false
	}
	minBody := 0
	if snap.Rows[0].Header {
		minBody = 1
	}
	targetIdx := rowIdx + dir
	if rowIdx < minBody || rowIdx >= len(snap.Rows) || targetIdx < minBody || targetIdx >= len(snap.Rows) {
		m.mu.Unlock()
		return 0, rowIdx, false
	}
	lo, hi := min(rowIdx, targetIdx), max(rowIdx, targetIdx)
	rLo, rHi := snap.Rows[lo], snap.Rows[hi]
	if rLo.LineEnd < rLo.LineStart || rHi.LineStart < rLo.LineEnd || rHi.LineEnd > len(src) {
		m.mu.Unlock()
		return 0, rowIdx, false
	}
	sep := src[rLo.LineEnd:rHi.LineStart]
	repl := src[rHi.LineStart:rHi.LineEnd] + sep + src[rLo.LineStart:rLo.LineEnd]
	applied := sess.ApplyEdit(rLo.LineStart, rHi.LineEnd, repl)
	ver := sess.Buffer.Version()
	m.mu.Unlock()
	if applied {
		m.Controller.Refresh()
		m.SyncFromEditor()
	}
	return ver, targetIdx, applied
}

func (m *WorkspaceModel) MoveLines(dir int) bool {
	if dir == 0 {
		return false
	}
	if dir < 0 {
		dir = -1
	} else {
		dir = 1
	}
	st, _, sel, _ := m.readActiveCursorOutsideLock()

	m.mu.Lock()
	sess := m.activeSessionLocked()
	if sess == nil || !sess.Mode.IsEditable() || sess.Buffer == nil ||
		m.nativeIMEComposing.Load() || (m.imeMarkedText != nil && *m.imeMarkedText != "") {
		m.mu.Unlock()
		return false
	}
	plan := doc.PlanMoveLines(sess, sel, sess.Mode == doc.ModeLivePreview, dir)
	if !plan.Allowed || plan.Steps <= 0 {
		m.mu.Unlock()
		return false
	}
	buf := sess.Buffer
	sessState := sess.State
	m.mu.Unlock()

	if st == nil || st != sessState || st.ReadOnly || m.Controller == nil || m.Controller.State() != st {
		return false
	}
	cmd := editor.MoveLinesUp
	if dir > 0 {
		cmd = editor.MoveLinesDown
	}
	collapsed := sel.Start() == sel.End()
	if plan.ExpandSelection {
		m.Controller.SelectAndRefresh(plan.BlockSelStart, plan.BlockSelEnd)
	}
	moved := false
	buf.Transact(func() {
		for i := 0; i < plan.Steps; i++ {
			if !m.Controller.RunCommand(cmd) {
				break
			}
			moved = true
		}
	})
	if moved {
		if plan.ExpandSelection && collapsed {
			newSel := m.Controller.Selection()
			target := min(newSel.Start()+plan.CaretRelOffset, newSel.End())
			m.Controller.MoveCaretAndRefresh(target)
		} else {
			m.Controller.Refresh()
		}
		m.SyncFromEditor()
	} else if plan.ExpandSelection {
		m.Controller.SelectAndRefresh(sel.Anchor, sel.Head)
	}
	return moved
}

func (m *WorkspaceModel) LivePreviewRenderHooks(ctx *ui.Context, tableWidthPx float32) doc.RenderHooks {
	if tableWidthPx <= 0 {
		tableWidthPx = doc.DefaultTableWidthPx
	}
	return doc.RenderHooks{
		BaseFontSize:   m.Theme.Typography.BaseFontSize,
		CodeFontFamily: m.Theme.Typography.MonoFont,
		TableWidthPx:   tableWidthPx,
		Dark:           m.Theme.Dark,
		OnOpenWikiLink: func(target, heading string) {
			docPath := m.activeDocPath()
			uri := wiki.EncodeWikiURI(docPath, target, heading)
			_ = m.OpenLink(context.Background(), uri, nil)
		},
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
				e.Style(style.Width(style.Fill), style.Height(style.Fill)).
					Draw(func(p *ui.Painter, rect ui.Rect) {
						obj.Draw(p, rect)
					})
			}
		},
	}
}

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

func (m *WorkspaceModel) processBacktickPairSyncLocked(sess *doc.DocumentSession, sel editor.Selection, hasCursor bool) (int, bool) {
	snap := sess.Buffer.Snapshot()
	curVer := sess.Buffer.Version()
	openAt := m.backtickPair.openAt

	canDedup := hasCursor &&
		sel.Start() == sel.End() &&
		openAt >= 0 &&
		sel.Head > openAt+2 &&
		sel.Head < snap.Len() &&
		snap.Slice(openAt, openAt+1) == "`" &&
		snap.Slice(sel.Head-1, sel.Head+1) == "``" &&
		strings.IndexByte(snap.Slice(openAt+1, sel.Head-1), '`') < 0 &&
		strings.IndexByte(snap.Slice(openAt+1, sel.Head-1), '\n') < 0

	if m.backtickPair.armed {
		if curVer == m.backtickPair.beforeVer {
			return 0, false
		}
		if snap.Len() == m.backtickPair.beforeLen+2 &&
			openAt >= 0 && openAt+2 <= snap.Len() &&
			snap.Slice(openAt, openAt+2) == "``" &&
			hasCursor && sel.Start() == sel.End() && sel.Head == openAt+1 {
			m.backtickPair = backtickPairTracker{
				sess:          sess,
				openAt:        openAt,
				pairConfirmed: true,
				closeAt:       openAt + 1,
				pairVer:       curVer,
			}
			return 0, false
		}
		if snap.Len() > m.backtickPair.beforeLen+2 && canDedup {
			m.backtickPair = backtickPairTracker{}
			if sess.ApplyEdit(sel.Head, sel.Head+1, "") {
				return sel.Head, true
			}
			return 0, false
		}
		m.backtickPair = backtickPairTracker{}
		return 0, false
	}

	if curVer != m.backtickPair.pairVer {
		if canDedup {
			m.backtickPair = backtickPairTracker{}
			if sess.ApplyEdit(sel.Head, sel.Head+1, "") {
				return sel.Head, true
			}
			return 0, false
		}
		if hasCursor && sel.Start() == sel.End() &&
			openAt >= 0 && sel.Head >= openAt+1 && sel.Head < snap.Len() &&
			snap.Slice(openAt, openAt+1) == "`" &&
			snap.Slice(sel.Head, sel.Head+1) == "`" &&
			strings.IndexByte(snap.Slice(openAt+1, sel.Head), '`') < 0 &&
			strings.IndexByte(snap.Slice(openAt+1, sel.Head), '\n') < 0 {
			m.backtickPair.closeAt = sel.Head
			m.backtickPair.pairVer = curVer
			return 0, false
		}
		m.backtickPair = backtickPairTracker{}
		return 0, false
	}
	if hasCursor && (sel.Start() != sel.End() || sel.Head != m.backtickPair.closeAt) {
		m.backtickPair = backtickPairTracker{}
	}
	return 0, false
}

func (m *WorkspaceModel) syncEditorState(allowRecomputeSearch bool) {
	st, pos, sel, hasCursor := m.readActiveCursorOutsideLock()

	dedupDone := false
	dedupCaret := 0

	m.mu.Lock()
	if sess := m.activeSessionLocked(); sess != nil {
		m.storeCursorCacheLocked(sess, st, pos, sel, hasCursor)
		if sess.Buffer != nil && m.backtickPair.sess == sess && (m.backtickPair.armed || m.backtickPair.pairConfirmed) {
			dedupCaret, dedupDone = m.processBacktickPairSyncLocked(sess, sel, hasCursor)
		}
		if !dedupDone {
			astChanged := sess.SyncASTIfNeeded()
			searchOutOfDate := m.chrome.searchOpen && m.chrome.search.Query != "" && sess.Buffer != nil &&
				(m.searchSyncedSess != sess || m.searchSyncedVer != sess.Buffer.Version())
			if allowRecomputeSearch && (astChanged || searchOutOfDate) {
				m.recomputeSearchLocked(sess)
			}
			m.syncBlocksFromCursorLocked(sess)
		}
	} else {
		m.cursorState = nil
		m.cursorPos = editor.Pos{}
		m.cursorSel = editor.Selection{}
		m.activeBlockIdx = nil
		m.previewSyncBlock = nil
	}
	if dedupDone {
		m.mu.Unlock()
		m.Controller.MoveCaretAndRefresh(dedupCaret)
		m.syncEditorState(allowRecomputeSearch)
		return
	}
	sigSnap, title, titleCb := m.collectSignalsAndSnapshotLocked()
	m.mu.Unlock()

	m.applySignals(sigSnap)
	if titleCb != nil {
		titleCb(title)
	}
}

func (m *WorkspaceModel) RecordPreviewBlockBounds(recs []automation.ElementRecord) {
	if m.registry != nil {
		m.registry.ReplaceBounds(recs)
	}
}

func (m *WorkspaceModel) ClearPreviewBlockBounds() {
	if m.registry != nil {
		m.registry.ReplaceBounds(nil)
	}
}

func docLineEndingFromFS(le spanfs.LineEnding) doc.LineEnding {
	switch le {
	case spanfs.LineEndingCRLF:
		return doc.LineEndingCRLF
	case spanfs.LineEndingMixed:
		return doc.LineEndingMixed
	default:
		return doc.LineEndingLF
	}
}

func fsLineEndingFromDoc(le doc.LineEnding) spanfs.LineEnding {
	switch le {
	case doc.LineEndingCRLF:
		return spanfs.LineEndingCRLF
	case doc.LineEndingMixed:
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

type SaveTx struct {
	model   *WorkspaceModel
	Path    string
	Content string
	Ending  spanfs.LineEnding
	done    atomic.Bool
}

func (tx *SaveTx) Complete(writeErr error) {
	if tx == nil || tx.model == nil {
		return
	}
	if !tx.done.CompareAndSwap(false, true) {
		return
	}
	tx.model.completeSave(tx.Path, writeErr)
}

func (m *WorkspaceModel) PrepareSave() (*SaveTx, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	sess := m.activeSessionLocked()
	if sess == nil || sess.FilePath == "" || sess.FilePath == WelcomeFileName {
		return nil, false
	}
	path := sess.FilePath
	content := sess.SerializedString()
	ending := fsLineEndingFromDoc(sess.LineEnding)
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
	return &SaveTx{
		model:   m,
		Path:    path,
		Content: content,
		Ending:  ending,
	}, true
}

func (m *WorkspaceModel) completeSave(path string, writeErr error) {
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
			sess.MarkMissingOnDisk(false)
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

func (m *WorkspaceModel) SaveCurrent(ctx context.Context) error {
	tx, ok := m.PrepareSave()
	if !ok {
		return nil
	}
	if m.fs == nil {
		err := fmt.Errorf("workspace filesystem unavailable")
		tx.Complete(err)
		return err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	err := m.fs.WriteDocument(ctx, tx.Path, tx.Content, tx.Ending)
	tx.Complete(err)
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

func (m *WorkspaceModel) FormatBold() bool {
	return m.formatInline((*doc.DocumentSession).ToggleBold)
}

func (m *WorkspaceModel) FormatItalic() bool {
	return m.formatInline((*doc.DocumentSession).ToggleItalic)
}

func (m *WorkspaceModel) FormatInlineCode() bool {
	return m.formatInline((*doc.DocumentSession).ToggleInlineCode)
}

func (m *WorkspaceModel) undoRedo(redo bool) bool {
	m.mu.Lock()
	sess := m.activeSessionLocked()
	if sess == nil || !sess.Mode.IsEditable() || sess.Buffer == nil {
		m.mu.Unlock()
		return false
	}
	st := sess.State
	prevVer := sess.Buffer.Version()
	m.mu.Unlock()

	if st != nil && !st.ReadOnly && m.Controller != nil && m.Controller.State() == st {
		cmd := editor.Undo
		if redo {
			cmd = editor.Redo
		}
		did := m.Controller.RunCommand(cmd)
		changed := false
		m.mu.Lock()
		if active := m.activeSessionLocked(); active == sess && sess.Buffer != nil && sess.Buffer.Version() != prevVer {
			sess.SyncASTIfNeeded()
			sess.LastUndoVer = sess.Buffer.Version()
			changed = true
		}
		m.mu.Unlock()
		if did || changed {
			m.Controller.Refresh()
			m.SyncFromEditor()
		}
		return did || changed
	}

	m.mu.Lock()
	sess = m.activeSessionLocked()
	if sess == nil || !sess.Mode.IsEditable() {
		m.mu.Unlock()
		return false
	}
	var ok bool
	if redo {
		ok = sess.Redo()
	} else {
		ok = sess.Undo()
	}
	m.mu.Unlock()
	if ok {
		m.Controller.Refresh()
		m.SyncFromEditor()
	}
	return ok
}

func (m *WorkspaceModel) Undo() bool { return m.undoRedo(false) }

func (m *WorkspaceModel) Redo() bool { return m.undoRedo(true) }

func (m *WorkspaceModel) insertTextIntoState(st *editor.State, text string) bool {
	if m.Controller != nil && m.Controller.State() == st {
		return m.Controller.InsertAtSelectionAndRefresh(text)
	}
	return insertEditorTextAndRefresh(st, text)
}

func (m *WorkspaceModel) InsertText(text string) bool {
	m.mu.Lock()
	sess := m.activeSessionLocked()
	if sess == nil || sess.State == nil || !sess.Mode.IsEditable() {
		m.mu.Unlock()
		return false
	}
	st := sess.State
	m.mu.Unlock()

	changed := m.insertTextIntoState(st, text)
	if changed || text != "" {
		m.SyncFromEditor()
	}
	return changed
}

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

func (m *WorkspaceModel) PasteText(text string) PasteResult {
	m.mu.Lock()
	sess := m.activeSessionLocked()
	if sess == nil || sess.State == nil || !sess.Mode.IsEditable() {
		m.mu.Unlock()
		return PasteResult{}
	}
	st := sess.State
	m.mu.Unlock()

	if text == "" {
		return PasteResult{Kind: ClipboardText}
	}

	changed := m.insertTextIntoState(st, text)
	if changed {
		m.SyncFromEditor()
	}
	return PasteResult{
		Kind:     ClipboardText,
		Inserted: text,
		Changed:  changed,
	}
}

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
		changed = insertEditorTextAndRefresh(target.Session.State, mdText)
	}

	m.mu.Lock()
	if cur := m.tabs.sessions[target.DocPath]; cur == target.Session && cur != m.activeSessionLocked() {
		cur.SyncASTIfNeeded()
	}
	m.lastError = ""
	repaintCb := m.repaintFn
	m.mu.Unlock()

	// SavePastedImage writes a unique path, so skip bumping AssetRevSig (which would tear down
	// SplitPane's ui.DynamicOn subtree and flicker); only external overwrites bump AssetRevSig.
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
	m.mu.Unlock()

	changed := m.insertTextIntoState(st, text)
	m.SyncFromEditor()
	return changed
}

func intPtr(v int) *int {
	return &v
}

func (m *WorkspaceModel) syncModeBlocksOnSwitchLocked(sess *doc.DocumentSession, prevMode doc.EditorMode) {
	m.nativeIMEComposing.Store(false)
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
	outlineChanged   bool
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
	treeRev          uint64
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
		treeRows:         m.cachedTreeRows,
		treeRev:          m.treeRev,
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
		if !m.hasOutlineSnap || m.lastOutlineSess != sess || !outlineStructureEqual(m.lastOutlineSnap, sess.Outline) {
			cloned := slices.Clone(sess.Outline)
			m.lastOutlineSnap = cloned
			m.lastOutlineSess = sess
			m.hasOutlineSnap = true
			out.outline = cloned
			out.outlineChanged = true
		}
		out.largeDoc = snap.BlockCount > splitPerBlockThreshold
	} else {
		if m.hasOutlineSnap && len(m.lastOutlineSnap) > 0 {
			out.outlineChanged = true
		}
		m.lastOutlineSess = nil
		m.lastOutlineSnap = nil
		m.hasOutlineSnap = false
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
		if s.outlineChanged {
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
	if m.appliedTreeRev.Load() != s.treeRev {
		m.appliedTreeRev.Store(s.treeRev)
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
	if m.SpacesRevSig != nil {
		curSpaceRev := m.spaceRev.Load()
		if m.appliedSpaceRev.Load() != curSpaceRev {
			m.appliedSpaceRev.Store(curSpaceRev)
			m.SpacesRevSig.Set(curSpaceRev)
		}
	}
	if m.BookmarksRevSig != nil {
		curBmRev := m.bookmarkRev.Load()
		if m.appliedBookmarkRev.Load() != curBmRev {
			m.appliedBookmarkRev.Store(curBmRev)
			m.BookmarksRevSig.Set(curBmRev)
		}
	}
	if s.hasSess {
		m.syncWikiPreviewSignals(s.docPath, s.content, s.contentChanged)
	}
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
		snap.LineEnding = string(sess.LineEnding)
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

func parseDispatchAction(raw string) (cmd, payload string) {
	for _, pfx := range []string{
		ActionSearchQueryPrefix,
		ActionSearchReplaceTextPrefix,
		ActionEditorInsertPrefix,
		ActionEditorIMEPreeditPrefix,
		ActionEditorIMECommitPrefix,
	} {
		if strings.HasPrefix(raw, pfx) {
			return pfx, strings.TrimPrefix(raw, pfx)
		}
	}
	return strings.TrimSpace(raw), ""
}

// Dispatch executes a named SpanMD or IPC automation action synchronously on the active thread.
func (m *WorkspaceModel) Dispatch(ctx context.Context, action string) (any, error) {
	cmd, payload := parseDispatchAction(action)
	if cmd == "" {
		return nil, fmt.Errorf("empty action")
	}

	if RequiresEditableMode(action) && m.Mode() == doc.ModeRead {
		msg := "cannot mutate document in Read mode; switch to Source, Split, or LivePreview"
		m.RecordError(msg)
		return nil, fmt.Errorf("%s", msg)
	}

	switch {
	case cmd == ActionSearchQueryPrefix:
		m.UpdateSearchQuery(payload)
		snap := m.SyncSnapshot()
		return map[string]any{
			"dispatched":   action,
			"search_open":  snap.SearchOpen,
			"query":        snap.SearchQuery,
			"match_count":  snap.SearchMatchCount,
			"active_match": snap.SearchActiveMatch,
		}, nil

	case cmd == ActionEditorInsertPrefix:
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

	case cmd == ActionEditorIMEPreeditPrefix:
		m.SetIMEPreedit(payload)
		snap := m.SyncSnapshot()
		return map[string]any{
			"dispatched":      action,
			"ime_marked_text": snap.IMEMarkedText,
		}, nil

	case cmd == ActionEditorIMECommitPrefix:
		committed := m.CommitIME(payload)
		snap := m.SyncSnapshot()
		return map[string]any{
			"dispatched":      action,
			"committed":       payload,
			"changed":         committed,
			"ime_marked_text": snap.IMEMarkedText,
			"dirty":           snap.Dirty,
		}, nil

	case cmd == ActionForceRepaint:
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
			"dispatched": cmd,
			"frame_seq":  max(nextSeq, snap.FrameSeq),
		}, nil

	case cmd == ActionCycleMode:
		next := m.CycleMode()
		return map[string]any{
			"dispatched":  cmd,
			"editor_mode": next.ID(),
		}, nil

	case cmd == ActionModeRead:
		m.SetMode(doc.ModeRead)
		return map[string]any{"dispatched": cmd, "editor_mode": doc.ModeRead.ID()}, nil

	case cmd == ActionModeSource:
		m.SetMode(doc.ModeSource)
		return map[string]any{"dispatched": cmd, "editor_mode": doc.ModeSource.ID()}, nil

	case cmd == ActionModeSplit:
		m.SetMode(doc.ModeSplit)
		return map[string]any{"dispatched": cmd, "editor_mode": doc.ModeSplit.ID()}, nil

	case cmd == ActionModeLivePreview:
		m.SetMode(doc.ModeLivePreview)
		return map[string]any{"dispatched": cmd, "editor_mode": doc.ModeLivePreview.ID()}, nil

	case cmd == ActionToggleSplitPane:
		next := m.ToggleSplitPane()
		return map[string]any{"dispatched": cmd, "editor_mode": next.ID()}, nil

	case cmd == ActionToggleSidebar:
		open := m.ToggleSidebar()
		return map[string]any{"dispatched": cmd, "sidebar_open": open}, nil

	case cmd == ActionToggleOutline:
		open := m.ToggleOutline()
		return map[string]any{"dispatched": cmd, "outline_open": open}, nil

	case strings.HasPrefix(cmd, ActionSidebarToggleDirPrefix):
		dirPath := strings.TrimSpace(strings.TrimPrefix(cmd, ActionSidebarToggleDirPrefix))
		m.ToggleDir(dirPath)
		return map[string]any{"dispatched": cmd, "path": dirPath}, nil

	case cmd == ActionSearchFind:
		m.OpenSearch()
		return map[string]any{"dispatched": cmd, "search_open": true}, nil

	case cmd == ActionSearchClose:
		m.CloseSearch()
		return map[string]any{"dispatched": cmd, "search_open": false}, nil

	case cmd == ActionDismissOverlay:
		dismissed := m.DismissActiveOverlay()
		return map[string]any{"dispatched": cmd, "dismissed": dismissed}, nil

	case cmd == ActionSearchNext:
		m.SearchNext()
		snap := m.SyncSnapshot()
		return map[string]any{
			"dispatched":   cmd,
			"match_count":  snap.SearchMatchCount,
			"active_match": snap.SearchActiveMatch,
		}, nil

	case cmd == ActionSearchPrev:
		m.SearchPrev()
		snap := m.SyncSnapshot()
		return map[string]any{
			"dispatched":   cmd,
			"match_count":  snap.SearchMatchCount,
			"active_match": snap.SearchActiveMatch,
		}, nil

	case cmd == ActionTabsNext:
		active := m.NextTab()
		return map[string]any{"dispatched": cmd, "active_file": active}, nil

	case cmd == ActionTabsPrev:
		active := m.PrevTab()
		return map[string]any{"dispatched": cmd, "active_file": active}, nil

	case cmd == ActionTabsClose:
		m.CloseActiveTab()
		return map[string]any{"dispatched": cmd, "active_file": m.DocPathSig.Peek()}, nil

	case strings.HasPrefix(cmd, ActionTabsSelectPrefix):
		arg := strings.TrimSpace(strings.TrimPrefix(cmd, ActionTabsSelectPrefix))
		idx, ok := m.resolveTabIndex(arg)
		if !ok || !m.SelectTabIndex(idx) {
			return nil, fmt.Errorf("tab not found: %q", arg)
		}
		return map[string]any{"dispatched": cmd, "active_file": m.DocPathSig.Peek()}, nil

	case strings.HasPrefix(cmd, ActionTabsClosePrefix):
		arg := strings.TrimSpace(strings.TrimPrefix(cmd, ActionTabsClosePrefix))
		idx, ok := m.resolveTabIndex(arg)
		if !ok || !m.CloseTabIndex(idx) {
			return nil, fmt.Errorf("tab not found: %q", arg)
		}
		return map[string]any{"dispatched": cmd, "active_file": m.DocPathSig.Peek()}, nil

	case cmd == ActionOutlineJumpNext:
		ok := m.OutlineJumpNext()
		return map[string]any{
			"dispatched":     cmd,
			"jumped":         ok,
			"active_heading": m.ActiveHeadingIdxSig.Peek(),
		}, nil

	case cmd == ActionOutlineJumpPrev:
		ok := m.OutlineJumpPrev()
		return map[string]any{
			"dispatched":     cmd,
			"jumped":         ok,
			"active_heading": m.ActiveHeadingIdxSig.Peek(),
		}, nil

	case strings.HasPrefix(cmd, ActionOutlineJumpPrefix):
		arg := strings.TrimSpace(strings.TrimPrefix(cmd, ActionOutlineJumpPrefix))
		idx, err := strconv.Atoi(arg)
		if err != nil {
			return nil, fmt.Errorf("invalid outline index %q: %w", arg, err)
		}
		if err := m.OutlineJump(idx); err != nil {
			return nil, err
		}
		return map[string]any{"dispatched": cmd, "jumped_to_outline": idx}, nil

	case cmd == ActionEditorSave:
		if err := m.SaveCurrent(ctx); err != nil {
			return nil, err
		}
		snap := m.SyncSnapshot()
		return map[string]any{
			"dispatched": cmd,
			"saved":      true,
			"dirty":      snap.Dirty,
		}, nil

	case cmd == ActionEditorUndo:
		ok := m.Undo()
		snap := m.SyncSnapshot()
		return map[string]any{
			"dispatched": cmd,
			"undone":     ok,
			"dirty":      snap.Dirty,
			"can_undo":   snap.CanUndo,
			"can_redo":   snap.CanRedo,
		}, nil

	case cmd == ActionEditorRedo:
		ok := m.Redo()
		snap := m.SyncSnapshot()
		return map[string]any{
			"dispatched": cmd,
			"redone":     ok,
			"dirty":      snap.Dirty,
			"can_undo":   snap.CanUndo,
			"can_redo":   snap.CanRedo,
		}, nil

	case cmd == ActionToggleTableSource:
		if m.TableSourceToggleSig != nil {
			m.TableSourceToggleSig.Set(m.TableSourceToggleSig.Peek() + 1)
		}
		m.Controller.Refresh()
		return map[string]any{
			"dispatched": cmd,
			"toggled":    true,
		}, nil

	case cmd == ActionTableInsertRowBelow:
		return m.dispatchTableStructureAction(cmd, "insert_row_below")

	case cmd == ActionTableDeleteRow:
		return m.dispatchTableStructureAction(cmd, "delete_row")

	case cmd == ActionTableInsertColRight:
		return m.dispatchTableStructureAction(cmd, "insert_col_right")

	case cmd == ActionTableDeleteCol:
		return m.dispatchTableStructureAction(cmd, "delete_col")

	case cmd == ActionTableResetColWidths:
		return m.dispatchTableStructureAction(cmd, "reset_col_widths")

	case cmd == ActionEditorBold:
		changed := m.FormatBold()
		snap := m.SyncSnapshot()
		return map[string]any{
			"dispatched": cmd,
			"changed":    changed,
			"dirty":      snap.Dirty,
		}, nil

	case cmd == ActionEditorItalic:
		changed := m.FormatItalic()
		snap := m.SyncSnapshot()
		return map[string]any{
			"dispatched": cmd,
			"changed":    changed,
			"dirty":      snap.Dirty,
		}, nil

	case cmd == ActionEditorCode:
		changed := m.FormatInlineCode()
		snap := m.SyncSnapshot()
		return map[string]any{
			"dispatched": cmd,
			"changed":    changed,
			"dirty":      snap.Dirty,
		}, nil

	case cmd == ActionEditorCut:
		cutText, changed, err := m.CutSelection()
		if err != nil {
			return nil, err
		}
		snap := m.SyncSnapshot()
		return map[string]any{
			"dispatched": cmd,
			"cut":        cutText,
			"changed":    changed,
			"dirty":      snap.Dirty,
			"can_undo":   snap.CanUndo,
		}, nil

	case cmd == ActionEditorMoveLinesUp:
		moved := m.MoveLines(-1)
		snap := m.SyncSnapshot()
		return map[string]any{
			"dispatched": cmd,
			"moved":      moved,
			"dirty":      snap.Dirty,
		}, nil

	case cmd == ActionEditorMoveLinesDown:
		moved := m.MoveLines(1)
		snap := m.SyncSnapshot()
		return map[string]any{
			"dispatched": cmd,
			"moved":      moved,
			"dirty":      snap.Dirty,
		}, nil

	case cmd == ActionEditorPaste:
		res, err := m.PasteFromClipboard(ctx)
		if err != nil {
			return nil, err
		}
		snap := m.SyncSnapshot()
		return PasteDispatchPayload(cmd, res, snap.Dirty), nil

	case strings.HasPrefix(cmd, ActionEditorPasteImageB64Prefix):
		rawB64 := strings.TrimPrefix(cmd, ActionEditorPasteImageB64Prefix)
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
		return PasteDispatchPayload(cmd, res, snap.Dirty), nil

	case strings.HasPrefix(cmd, ActionEditorSetCursorPrefix):
		arg := strings.TrimSpace(strings.TrimPrefix(cmd, ActionEditorSetCursorPrefix))
		off, err := strconv.Atoi(arg)
		if err != nil || off < 0 {
			return nil, fmt.Errorf("invalid cursor byte offset %q", arg)
		}
		ok := m.SetCursorByte(off)
		snap := m.SyncSnapshot()
		return map[string]any{
			"dispatched":         cmd,
			"moved":              ok,
			"cursor_line":        snap.CursorLine,
			"cursor_col":         snap.CursorCol,
			"active_block_index": snap.ActiveBlockIndex,
			"preview_sync_block": snap.PreviewSyncBlock,
		}, nil

	case strings.HasPrefix(cmd, ActionEditorSelectRangePrefix):
		arg := strings.TrimSpace(strings.TrimPrefix(cmd, ActionEditorSelectRangePrefix))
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
			"dispatched":    cmd,
			"selected":      ok,
			"selection_len": snap.SelectionLen,
			"cursor_line":   snap.CursorLine,
			"cursor_col":    snap.CursorCol,
		}, nil

	case strings.HasPrefix(cmd, ActionEditorActivateBlockPrefix):
		arg := strings.TrimSpace(strings.TrimPrefix(cmd, ActionEditorActivateBlockPrefix))
		idx, err := strconv.Atoi(arg)
		if err != nil || idx < 0 {
			return nil, fmt.Errorf("invalid block index %q", arg)
		}
		if err := m.ActivateBlock(idx); err != nil {
			return nil, err
		}
		snap := m.SyncSnapshot()
		return map[string]any{
			"dispatched":         cmd,
			"block_index":        idx,
			"active_block_index": snap.ActiveBlockIndex,
			"preview_sync_block": snap.PreviewSyncBlock,
			"cursor_line":        snap.CursorLine,
			"cursor_col":         snap.CursorCol,
		}, nil

	case cmd == ActionReloadDocument:
		if err := m.ReloadCurrent(ctx); err != nil {
			return nil, err
		}
		return map[string]any{"dispatched": cmd, "reloaded": true}, nil

	case cmd == ActionFileOpenDialog:
		activeFile, opened, err := m.OpenFromDialog(ctx)
		if err != nil {
			return nil, err
		}
		return map[string]any{
			"dispatched":  cmd,
			"opened":      opened,
			"cancelled":   !opened,
			"active_file": activeFile,
		}, nil

	case cmd == ActionFileOpenPathBar:
		m.OpenPathFallback(m.DefaultOpenDir(), "")
		return map[string]any{"dispatched": cmd, "open_path_open": true}, nil

	case cmd == ActionFileOpenPathClose:
		closed := m.CloseOpenPathBar()
		return map[string]any{"dispatched": cmd, "closed": closed, "open_path_open": false}, nil

	case cmd == ActionFileOpenPathSubmit:
		path, resolveErr := m.ResolveOpenPathInput()
		if resolveErr != nil {
			m.RecordError(resolveErr.Error())
			return nil, resolveErr
		}
		if err := m.OpenPath(ctx, path); err != nil {
			return nil, err
		}
		return map[string]any{"dispatched": cmd, "active_file": m.DocPathSig.Peek()}, nil

	case strings.HasPrefix(cmd, ActionFileOpenPrefix):
		path := strings.TrimSpace(strings.TrimPrefix(cmd, ActionFileOpenPrefix))
		if err := m.OpenPath(ctx, path); err != nil {
			return nil, err
		}
		return map[string]any{"dispatched": cmd, "active_file": m.DocPathSig.Peek()}, nil

	case cmd == ActionRenderMetrics:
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
			"dispatched":     cmd,
			"render_metrics": rm,
			"engine_stats":   es,
			"bridge_stats":   bs,
			"runtime": map[string]any{
				"num_gc":           ms.NumGC,
				"heap_alloc_bytes": ms.HeapAlloc,
				"heap_inuse_bytes": ms.HeapInuse,
				"sys_bytes":        ms.Sys,
				"last_gc_pause_ns": lastPauseNs,
			},
		}, nil

	case cmd == ActionDocRead:
		res := m.ReadDocSnapshot(ctx, "")
		res["dispatched"] = cmd
		return res, nil

	case strings.HasPrefix(cmd, ActionDocReadPrefix):
		targetPath := strings.TrimSpace(strings.TrimPrefix(cmd, ActionDocReadPrefix))
		res := m.ReadDocSnapshot(ctx, targetPath)
		res["dispatched"] = cmd
		return res, nil

	case cmd == ActionDocOutline:
		res := m.DocOutlineSnapshot()
		res["dispatched"] = cmd
		return res, nil

	case cmd == ActionWorkspaceInfo:
		res := m.WorkspaceInfoSnapshot()
		res["dispatched"] = cmd
		return res, nil

	case strings.HasPrefix(cmd, ActionDocApplyEditPrefix):
		rawJSON := strings.TrimSpace(strings.TrimPrefix(cmd, ActionDocApplyEditPrefix))
		res, err := m.ApplyDocEdit(ctx, rawJSON)
		if err != nil {
			return nil, err
		}
		res["dispatched"] = cmd
		return res, nil

	case strings.HasPrefix(cmd, ActionOpenLinkPrefix):
		linkPayload := strings.TrimSpace(strings.TrimPrefix(cmd, ActionOpenLinkPrefix))
		if err := m.OpenLink(ctx, linkPayload, nil); err != nil {
			return nil, err
		}
		snap := m.SyncSnapshot()
		return map[string]any{
			"dispatched": action,
			"doc_path":   m.activeDocPath(),
			"line":       snap.CursorLine + 1,
		}, nil

	case cmd == ActionWikiBacklinks:
		backlinks := m.ActiveBacklinks()
		return map[string]any{
			"dispatched": cmd,
			"doc_path":   m.activeDocPath(),
			"count":      len(backlinks),
			"backlinks":  backlinks,
		}, nil

	case strings.HasPrefix(cmd, ActionWikiRenamePrefix):
		rawJSON := strings.TrimSpace(strings.TrimPrefix(cmd, ActionWikiRenamePrefix))
		var req WikiRenameRequest
		if err := json.Unmarshal([]byte(rawJSON), &req); err != nil {
			return nil, fmt.Errorf("invalid wiki.rename payload: %w", err)
		}
		res, err := m.RenameDocument(ctx, req.OldPath, req.NewPath)
		if err != nil {
			return nil, err
		}
		return map[string]any{
			"dispatched":    action,
			"old_path":      res.OldPath,
			"new_path":      res.NewPath,
			"updated_files": res.UpdatedFiles,
			"edits_applied": res.EditsApplied,
		}, nil

	case strings.HasPrefix(cmd, ActionSpaceAddPrefix):
		dirPath := strings.TrimSpace(strings.TrimPrefix(cmd, ActionSpaceAddPrefix))
		sum, err := m.AddSpace(ctx, dirPath)
		if err != nil {
			return nil, err
		}
		return map[string]any{
			"dispatched":      action,
			"active_space_id": sum.ID,
			"space":           sum,
		}, nil

	case strings.HasPrefix(cmd, ActionSpaceSwitchPrefix):
		target := strings.TrimSpace(strings.TrimPrefix(cmd, ActionSpaceSwitchPrefix))
		if err := m.SwitchSpace(ctx, target); err != nil {
			return nil, err
		}
		return map[string]any{
			"dispatched":      action,
			"active_space_id": m.ActiveSpaceID(),
			"spaces":          m.Spaces(),
		}, nil

	case strings.HasPrefix(cmd, ActionSpaceRemovePrefix):
		target := strings.TrimSpace(strings.TrimPrefix(cmd, ActionSpaceRemovePrefix))
		if err := m.RemoveSpace(ctx, target); err != nil {
			return nil, err
		}
		return map[string]any{
			"dispatched":      action,
			"active_space_id": m.ActiveSpaceID(),
			"spaces":          m.Spaces(),
		}, nil

	case cmd == ActionSpaceList:
		return map[string]any{
			"dispatched":      cmd,
			"active_space_id": m.ActiveSpaceID(),
			"spaces":          m.Spaces(),
		}, nil

	case cmd == ActionSearchReplaceTextPrefix:
		m.UpdateSearchReplaceText(payload)
		return map[string]any{
			"dispatched":   action,
			"replace_text": payload,
		}, nil

	case cmd == ActionSearchReplace:
		replaced, err := m.ReplaceCurrentMatch()
		if err != nil {
			return nil, err
		}
		snap := m.SyncSnapshot()
		return map[string]any{
			"dispatched":  cmd,
			"replaced":    replaced,
			"match_count": snap.SearchMatchCount,
			"dirty":       snap.Dirty,
		}, nil

	case cmd == ActionSearchReplaceAll:
		count, err := m.ReplaceAllMatches()
		if err != nil {
			return nil, err
		}
		snap := m.SyncSnapshot()
		return map[string]any{
			"dispatched":     cmd,
			"replaced_count": count,
			"match_count":    snap.SearchMatchCount,
			"dirty":          snap.Dirty,
		}, nil

	case cmd == ActionBookmarkToggle:
		bm, added, err := m.ToggleBookmarkAtCursor(ctx)
		if err != nil {
			return nil, err
		}
		return map[string]any{
			"dispatched": cmd,
			"added":      added,
			"bookmark":   bm,
			"count":      len(m.ActiveDocBookmarks()),
		}, nil

	case cmd == ActionBookmarkList:
		bms := m.ActiveDocBookmarks()
		return map[string]any{
			"dispatched": cmd,
			"doc_path":   m.activeDocPath(),
			"count":      len(bms),
			"bookmarks":  bms,
			"all_count":  len(m.AllBookmarks()),
		}, nil

	case strings.HasPrefix(cmd, ActionBookmarkJumpPrefix):
		id := strings.TrimSpace(strings.TrimPrefix(cmd, ActionBookmarkJumpPrefix))
		if err := m.JumpToBookmark(ctx, id); err != nil {
			return nil, err
		}
		snap := m.SyncSnapshot()
		return map[string]any{
			"dispatched": action,
			"doc_path":   m.activeDocPath(),
			"line":       snap.CursorLine + 1,
		}, nil

	case strings.HasPrefix(cmd, ActionBookmarkRemovePrefix):
		id := strings.TrimSpace(strings.TrimPrefix(cmd, ActionBookmarkRemovePrefix))
		if err := m.RemoveBookmark(ctx, id); err != nil {
			return nil, err
		}
		return map[string]any{
			"dispatched": action,
			"count":      len(m.ActiveDocBookmarks()),
		}, nil

	case cmd == ActionQuit:
		m.mu.Lock()
		quitCb := m.quitFn
		m.mu.Unlock()
		if quitCb != nil {
			quitCb()
		}
		return map[string]any{"dispatched": cmd}, nil

	default:
		return nil, fmt.Errorf("unknown action: %s", cmd)
	}
}

type DocEditRequest struct {
	Path           string `json:"path,omitempty"`
	ExpectedSHA256 string `json:"expected_sha256,omitempty"`
	StartLine      int    `json:"start_line,omitempty"`
	EndLine        int    `json:"end_line,omitempty"`
	OldText        string `json:"old_text,omitempty"`
	NewText        string `json:"new_text"`
	ReplaceAll     bool   `json:"replace_all,omitempty"`
}

func countLFLines(src string) int {
	if src == "" {
		return 1
	}
	return strings.Count(src, "\n") + 1
}

func lfLineStartByte(src string, zeroLine int) int {
	if zeroLine <= 0 {
		return 0
	}
	line := 0
	for i := 0; i < len(src); i++ {
		if src[i] == '\n' {
			line++
			if line == zeroLine {
				return i + 1
			}
		}
	}
	return len(src)
}

func lfLineEndByte(src string, zeroLine int) int {
	start := lfLineStartByte(src, zeroLine)
	for i := start; i < len(src); i++ {
		if src[i] == '\n' {
			return i
		}
	}
	return len(src)
}

func lfLineReplaceSpan(src string, startLine, endLine int, newText string) (startByte, endByte int, repl string, err error) {
	normNew := strings.ReplaceAll(newText, "\r\n", "\n")
	lc := countLFLines(src)
	if endLine == 0 {
		endLine = startLine
	}
	if startLine < 1 || startLine > lc+1 || endLine < startLine-1 || endLine > lc || (startLine == lc+1 && endLine != lc) {
		return 0, 0, "", fmt.Errorf("line range %d..%d out of bounds (total lines %d)", startLine, endLine, lc)
	}
	if startLine == lc+1 {
		repl = normNew
		if src != "" && !strings.HasSuffix(src, "\n") && repl != "" && !strings.HasPrefix(repl, "\n") {
			repl = "\n" + repl
		}
		return len(src), len(src), repl, nil
	}
	if endLine == startLine-1 {
		off := lfLineStartByte(src, startLine-1)
		repl = normNew
		if repl != "" && !strings.HasSuffix(repl, "\n") {
			repl += "\n"
		}
		return off, off, repl, nil
	}
	return lfLineStartByte(src, startLine-1), lfLineEndByte(src, endLine-1), normNew, nil
}

func buildDocOutlinePayload(items []doc.HeadingItem) []map[string]any {
	out := make([]map[string]any, 0, len(items))
	for i, it := range items {
		out = append(out, map[string]any{
			"index":     i,
			"level":     it.Level,
			"title":     it.Title,
			"anchor_id": it.AnchorID,
			"line":      it.Line + 1,
		})
	}
	return out
}

func (m *WorkspaceModel) normalizeDocLookupPath(ctx context.Context, path string) string {
	trimmed := strings.TrimSpace(path)
	if trimmed == "" {
		return ""
	}
	if m.fs != nil {
		if norm := m.fs.NormalizePath(ctx, trimmed); norm != "" {
			return norm
		}
	}
	return trimmed
}

func (m *WorkspaceModel) lookupSessionByPathLocked(rawPath, normPath string) (*doc.DocumentSession, string) {
	if rawPath == "" {
		sess := m.activeSessionLocked()
		if sess != nil {
			return sess, sess.FilePath
		}
		return nil, ""
	}
	if sess, ok := m.tabs.sessions[normPath]; ok && sess != nil {
		return sess, sess.FilePath
	}
	if sess, ok := m.tabs.sessions[rawPath]; ok && sess != nil {
		return sess, sess.FilePath
	}
	if !filepath.IsAbs(rawPath) && m.chrome.workspaceRoot != "" {
		joined := filepath.Clean(filepath.Join(m.chrome.workspaceRoot, rawPath))
		if sess, ok := m.tabs.sessions[joined]; ok && sess != nil {
			return sess, sess.FilePath
		}
		return nil, joined
	}
	return nil, normPath
}

func (m *WorkspaceModel) ReadDocSnapshot(ctx context.Context, path string) map[string]any {
	trimmed := strings.TrimSpace(path)
	norm := m.normalizeDocLookupPath(ctx, trimmed)

	m.mu.Lock()
	sess, resolved := m.lookupSessionByPathLocked(trimmed, norm)
	wsRoot := m.chrome.workspaceRoot
	if sess == nil || sess.Buffer == nil {
		m.mu.Unlock()
		return map[string]any{
			"path":           resolved,
			"workspace_root": wsRoot,
			"is_open":        false,
		}
	}
	sess.SyncASTIfNeeded()
	src := sess.NormalizedSource()
	sum := fmt.Sprintf("%x", sha256.Sum256([]byte(src)))
	res := map[string]any{
		"path":            sess.FilePath,
		"workspace_root":  wsRoot,
		"is_open":         true,
		"dirty":           sess.Dirty,
		"missing_on_disk": sess.MissingOnDisk,
		"line_ending":     string(sess.LineEnding),
		"content":         src,
		"sha256":          sum,
		"line_count":      countLFLines(src),
		"outline":         buildDocOutlinePayload(sess.Outline),
	}
	m.mu.Unlock()
	return res
}

func (m *WorkspaceModel) DocOutlineSnapshot() map[string]any {
	m.mu.Lock()
	sess := m.activeSessionLocked()
	if sess == nil {
		m.mu.Unlock()
		return map[string]any{
			"path":    "",
			"outline": []map[string]any{},
		}
	}
	sess.SyncASTIfNeeded()
	res := map[string]any{
		"path":    sess.FilePath,
		"outline": buildDocOutlinePayload(sess.Outline),
	}
	m.mu.Unlock()
	return res
}

func (m *WorkspaceModel) WorkspaceInfoSnapshot() map[string]any {
	m.mu.Lock()
	openTabs := append([]string(nil), m.tabs.order...)
	openDocs := make([]map[string]any, 0, len(m.tabs.order))
	for _, p := range m.tabs.order {
		s := m.tabs.sessions[p]
		if s == nil || s.Buffer == nil {
			continue
		}
		src := s.NormalizedSource()
		sum := fmt.Sprintf("%x", sha256.Sum256([]byte(src)))
		openDocs = append(openDocs, map[string]any{
			"path":            p,
			"dirty":           s.Dirty,
			"missing_on_disk": s.MissingOnDisk,
			"line_ending":     string(s.LineEnding),
			"sha256":          sum,
			"line_count":      countLFLines(src),
		})
	}
	modeStr := doc.ModeRead.ID()
	if active := m.activeSessionLocked(); active != nil {
		modeStr = active.Mode.ID()
	}
	res := map[string]any{
		"workspace_root": m.chrome.workspaceRoot,
		"active_file":    m.tabs.active,
		"editor_mode":    modeStr,
		"open_tabs":      openTabs,
		"open_docs":      openDocs,
	}
	m.mu.Unlock()
	return res
}

func (m *WorkspaceModel) ApplyDocEdit(ctx context.Context, rawJSON string) (map[string]any, error) {
	if strings.TrimSpace(rawJSON) == "" {
		return nil, errors.New("doc.apply_edit requires JSON payload")
	}
	var req DocEditRequest
	if err := json.Unmarshal([]byte(rawJSON), &req); err != nil {
		return nil, fmt.Errorf("invalid doc.apply_edit JSON: %w", err)
	}
	if req.StartLine > 0 && req.OldText != "" {
		return nil, errors.New("doc.apply_edit: specify either start_line/end_line or old_text, not both")
	}
	if req.StartLine <= 0 && req.OldText == "" {
		return nil, errors.New("doc.apply_edit: require either start_line >= 1 or non-empty old_text")
	}
	trimmedPath := strings.TrimSpace(req.Path)
	normPath := m.normalizeDocLookupPath(ctx, trimmedPath)

	m.mu.Lock()
	sess, resolved := m.lookupSessionByPathLocked(trimmedPath, normPath)
	if sess == nil || sess.Buffer == nil {
		m.mu.Unlock()
		return nil, fmt.Errorf("document %q is not open in GUI", resolved)
	}
	if !sess.Mode.IsEditable() {
		m.mu.Unlock()
		return nil, errors.New("cannot mutate document in Read mode; switch to Source, Split, or LivePreview")
	}
	src := sess.NormalizedSource()
	prevSHA := fmt.Sprintf("%x", sha256.Sum256([]byte(src)))
	if exp := strings.TrimSpace(req.ExpectedSHA256); exp != "" && !strings.EqualFold(exp, prevSHA) {
		m.mu.Unlock()
		return nil, fmt.Errorf("expected_sha256 mismatch: expected %s, actual %s", exp, prevSHA)
	}

	replacements := 0
	if req.StartLine >= 1 {
		startByte, endByte, repl, spanErr := lfLineReplaceSpan(src, req.StartLine, req.EndLine, req.NewText)
		if spanErr != nil {
			m.mu.Unlock()
			return nil, spanErr
		}
		if sess.ApplyEdit(startByte, endByte, repl) {
			replacements = 1
		}
	} else {
		oldLF := strings.ReplaceAll(req.OldText, "\r\n", "\n")
		newLF := strings.ReplaceAll(req.NewText, "\r\n", "\n")
		var offsets []int
		searchFrom := 0
		for searchFrom <= len(src) {
			idx := strings.Index(src[searchFrom:], oldLF)
			if idx < 0 {
				break
			}
			abs := searchFrom + idx
			offsets = append(offsets, abs)
			searchFrom = abs + len(oldLF)
		}
		if len(offsets) == 0 {
			m.mu.Unlock()
			return nil, errors.New("old_text not found in open document")
		}
		if !req.ReplaceAll && len(offsets) > 1 {
			m.mu.Unlock()
			return nil, fmt.Errorf("old_text matched %d times; set replace_all=true or provide larger context", len(offsets))
		}
		sess.Buffer.Transact(func() {
			for i := len(offsets) - 1; i >= 0; i-- {
				off := offsets[i]
				if sess.ApplyEdit(off, off+len(oldLF), newLF) {
					replacements++
				}
			}
		})
	}

	afterSrc := sess.NormalizedSource()
	afterSHA := fmt.Sprintf("%x", sha256.Sum256([]byte(afterSrc)))
	isActive := sess == m.activeSessionLocked()
	res := map[string]any{
		"path":         sess.FilePath,
		"prev_sha256":  prevSHA,
		"sha256":       afterSHA,
		"line_count":   countLFLines(afterSrc),
		"replacements": replacements,
		"dirty":        sess.Dirty,
		"line_ending":  string(sess.LineEnding),
		"can_undo":     sess.CanUndo(),
	}
	m.mu.Unlock()

	if isActive {
		m.Controller.Refresh()
		m.SyncFromEditor()
	} else {
		m.syncSignalsOnly()
	}
	return res, nil
}
