package ui

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/egoist/mygo/ui"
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

// LoadedDocument holds disk bytes/metadata read off the UI thread before mounting.
type LoadedDocument struct {
	Path          string
	RawContent    string
	Ending        spanfs.LineEnding
	WorkspaceRoot string
	Tree          []spanfs.DirEntry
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
	SearchOpenSig       *ui.Signal[bool]
	SearchQuerySig      *ui.Signal[string]
	SearchCountSig      *ui.Signal[string]
	SearchFocusTickSig  *ui.Signal[uint64]
	TreeSig             *ui.Signal[[]SidebarRow]
	OutlineSig          *ui.Signal[[]doc.HeadingItem]
	ActiveHeadingIdxSig *ui.Signal[int]
	TabsSig             *ui.Signal[[]TabItem]
	WorkspaceRootSig    *ui.Signal[string]
	AssetRevSig         *ui.Signal[uint64]
	ReadScroll          *ui.ScrollState

	mu            sync.Mutex
	tabs          tabBook
	chrome        chromeState
	scrollOffsetY float32
	lastError     string
	titleFn       func(string)
	repaintFn     func()
	quitFn        func()
	focusRootFn   func()
	runOnMainFn   func(func())
	markdownView  atomic.Pointer[markdown.ViewElement]

	watchTarget string
	watchStop   func()
	watchCancel context.CancelFunc
	watchGen    uint64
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
		SearchOpenSig:       ui.NewSignal(false),
		SearchQuerySig:      ui.NewSignal(""),
		SearchCountSig:      ui.NewSignal(""),
		SearchFocusTickSig:  ui.NewSignal[uint64](0),
		TreeSig:             ui.NewSignalFunc[[]SidebarRow](nil, slices.Equal),
		OutlineSig:          ui.NewSignalFunc[[]doc.HeadingItem](nil, slices.Equal),
		ActiveHeadingIdxSig: ui.NewSignal(-1),
		TabsSig:             ui.NewSignalFunc[[]TabItem](nil, slices.Equal),
		WorkspaceRootSig:    ui.NewSignal(""),
		AssetRevSig:         ui.NewSignal[uint64](0),
		ReadScroll:          ui.NewScrollState(),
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

// SetMainThreadRunner registers the UI main-thread scheduler (e.g. mygo.RunOnMain) used by WatchCoordinator.
func (m *WorkspaceModel) SetMainThreadRunner(fn func(func())) {
	m.mu.Lock()
	m.runOnMainFn = fn
	m.mu.Unlock()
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
		m.Bridge.SetDocPath(path)
		m.lastError = ""
		m.chrome.activeHeadingIdx = -1
		if loaded.WorkspaceRoot != "" && m.chrome.workspaceRoot == "" {
			m.chrome.workspaceRoot = loaded.WorkspaceRoot
			m.chrome.tree = loaded.Tree
		}
		m.recomputeSearchLocked(existing)
		sigSnap, title, titleCb := m.collectSignalsAndSnapshotLocked()
		m.mu.Unlock()

		m.applySignals(sigSnap)
		if titleCb != nil {
			titleCb(title)
		}
		m.syncWatchTarget()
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
	m.Controller.Bind(sess.State)
	m.Bridge.SetDocPath(path)
	m.lastError = ""
	m.chrome.activeHeadingIdx = -1
	m.scrollOffsetY = 0
	if loaded.WorkspaceRoot != "" && m.chrome.workspaceRoot != loaded.WorkspaceRoot {
		m.chrome.workspaceRoot = loaded.WorkspaceRoot
		m.chrome.tree = loaded.Tree
		m.chrome.collapsedDirs = make(map[string]bool)
	}
	m.recomputeSearchLocked(sess)
	sigSnap, title, titleCb := m.collectSignalsAndSnapshotLocked()
	m.mu.Unlock()

	m.applySignals(sigSnap)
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
	m.Bridge.SetDocPath(path)
	m.lastError = ""
	m.chrome.activeHeadingIdx = -1
	m.scrollOffsetY = 0
	m.recomputeSearchLocked(sess)
}

// PrepareReload checks active document state and reads fresh content off the UI thread.
func (m *WorkspaceModel) PrepareReload(ctx context.Context) (LoadedDocument, bool, error) {
	m.mu.Lock()
	sess := m.activeSessionLocked()
	var activePath string
	dirty := false
	if sess != nil {
		activePath = sess.FilePath
		dirty = sess.Dirty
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
	return loaded, false, nil
}

// ApplyReload applies externally loaded disk content onto the matching session via EditRemote.
func (m *WorkspaceModel) ApplyReload(loaded LoadedDocument) {
	if loaded.Path == "" {
		return
	}
	path := loaded.Path
	if m.fs != nil {
		if norm := m.fs.NormalizePath(context.Background(), path); norm != "" {
			path = norm
		}
	}

	m.mu.Lock()
	if sess := m.tabs.sessions[path]; sess != nil {
		sess.ApplyExternalReload(loaded.RawContent, true)
		if loaded.Ending != "" {
			sess.LineEnding = string(loaded.Ending)
		}
		if sess == m.activeSessionLocked() {
			m.lastError = ""
			m.recomputeSearchLocked(sess)
		}
	}
	sigSnap, title, titleCb := m.collectSignalsAndSnapshotLocked()
	m.mu.Unlock()

	m.applySignals(sigSnap)
	if titleCb != nil {
		titleCb(title)
	}
}

// ReloadCurrent reloads the active disk document via EditRemote when unmodified.
func (m *WorkspaceModel) ReloadCurrent(ctx context.Context) error {
	loaded, _, err := m.PrepareReload(ctx)
	if err != nil {
		m.RecordError(err.Error())
		return err
	}
	m.ApplyReload(loaded)
	return nil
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
	if m.ReadScroll != nil {
		m.ReadScroll.ScrollTo(0, 0)
	}
	if titleCb != nil {
		titleCb(title)
	}
	m.syncWatchTarget()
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
	removed := m.tabs.order[idx]
	m.tabs.order = append(m.tabs.order[:idx], m.tabs.order[idx+1:]...)
	delete(m.tabs.sessions, removed)

	if len(m.tabs.order) == 0 {
		ws := doc.NewDocumentSession(WelcomeFileName, WelcomeMarkdown, prevMode)
		m.tabs.order = []string{WelcomeFileName}
		m.tabs.sessions[WelcomeFileName] = ws
		m.tabs.active = WelcomeFileName
		m.activateExistingTabLocked(WelcomeFileName, ws)
	} else if removed == m.tabs.active {
		nextIdx := idx
		if nextIdx >= len(m.tabs.order) {
			nextIdx = len(m.tabs.order) - 1
		}
		nextPath := m.tabs.order[nextIdx]
		if nextSess := m.tabs.sessions[nextPath]; nextSess != nil {
			m.activateExistingTabLocked(nextPath, nextSess)
		}
	}

	sigSnap, title, titleCb := m.collectSignalsAndSnapshotLocked()
	m.mu.Unlock()

	m.applySignals(sigSnap)
	if m.ReadScroll != nil {
		m.ReadScroll.ScrollTo(0, 0)
	}
	if titleCb != nil {
		titleCb(title)
	}
	m.syncWatchTarget()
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
	m.mu.Lock()
	if sess := m.activeSessionLocked(); sess != nil {
		if mode == doc.ModeSplit && sess.Mode != doc.ModeSplit {
			m.chrome.splitPrevMode = sess.Mode
		}
		sess.SetMode(mode)
	}
	sigSnap, title, titleCb := m.collectSignalsAndSnapshotLocked()
	m.mu.Unlock()

	m.applySignals(sigSnap)
	if titleCb != nil {
		titleCb(title)
	}
}

// CycleMode advances mode through Read -> Source -> Split -> LivePreview -> Read.
func (m *WorkspaceModel) CycleMode() doc.EditorMode {
	m.mu.Lock()
	next := doc.ModeRead
	if sess := m.activeSessionLocked(); sess != nil {
		next = sess.Mode.Next()
		if next == doc.ModeSplit && sess.Mode != doc.ModeSplit {
			m.chrome.splitPrevMode = sess.Mode
		}
		sess.SetMode(next)
	}
	sigSnap, title, titleCb := m.collectSignalsAndSnapshotLocked()
	m.mu.Unlock()

	m.applySignals(sigSnap)
	if titleCb != nil {
		titleCb(title)
	}
	return next
}

// ToggleSplitPane toggles between ModeSplit and the previously active EditorMode (default ModeRead).
func (m *WorkspaceModel) ToggleSplitPane() doc.EditorMode {
	m.mu.Lock()
	next := doc.ModeSplit
	if sess := m.activeSessionLocked(); sess != nil {
		if sess.Mode == doc.ModeSplit {
			prev := m.chrome.splitPrevMode
			if prev == doc.ModeSplit {
				prev = doc.ModeRead
			}
			next = prev
		} else {
			m.chrome.splitPrevMode = sess.Mode
			next = doc.ModeSplit
		}
		sess.SetMode(next)
	}
	sigSnap, title, titleCb := m.collectSignalsAndSnapshotLocked()
	m.mu.Unlock()

	m.applySignals(sigSnap)
	if titleCb != nil {
		titleCb(title)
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
	m.chrome.searchOpen = true
	sigSnap, title, titleCb := m.collectSignalsAndSnapshotLocked()
	m.mu.Unlock()

	m.applySignals(sigSnap)
	m.SearchFocusTickSig.Update(func(n uint64) uint64 { return n + 1 })
	if titleCb != nil {
		titleCb(title)
	}
}

// CloseSearch closes the search bar, clears matches, and invokes focusRootFn if set.
// It is a safe no-op when search is already closed.
func (m *WorkspaceModel) CloseSearch() {
	m.mu.Lock()
	if !m.chrome.searchOpen {
		m.mu.Unlock()
		return
	}
	m.chrome.searchOpen = false
	m.chrome.search.Clear()
	focusRoot := m.focusRootFn
	sigSnap, title, titleCb := m.collectSignalsAndSnapshotLocked()
	m.mu.Unlock()

	m.applySignals(sigSnap)
	if titleCb != nil {
		titleCb(title)
	}
	if focusRoot != nil {
		focusRoot()
	}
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
	if sess != nil && sess.Buffer != nil {
		m.chrome.search.Update(sess.Buffer.Snapshot(), query, false)
		if match, ok := m.chrome.search.Current(); ok {
			m.Controller.SelectAndRefresh(match.Start, match.End)
			m.Controller.ScrollToLine(match.Line)
		}
	} else {
		m.chrome.search.Clear()
		m.chrome.search.Query = query
	}
	sigSnap, title, titleCb := m.collectSignalsAndSnapshotLocked()
	m.mu.Unlock()

	m.applySignals(sigSnap)
	if titleCb != nil {
		titleCb(title)
	}
}

// SearchNext advances to the next match (wrapping) and selects it via EditorController.
func (m *WorkspaceModel) SearchNext() {
	m.mu.Lock()
	if match, ok := m.chrome.search.Next(); ok {
		m.Controller.SelectAndRefresh(match.Start, match.End)
		m.Controller.ScrollToLine(match.Line)
	}
	sigSnap, title, titleCb := m.collectSignalsAndSnapshotLocked()
	m.mu.Unlock()

	m.applySignals(sigSnap)
	if titleCb != nil {
		titleCb(title)
	}
}

// SearchPrev steps to the previous match (wrapping) and selects it via EditorController.
func (m *WorkspaceModel) SearchPrev() {
	m.mu.Lock()
	if match, ok := m.chrome.search.Prev(); ok {
		m.Controller.SelectAndRefresh(match.Start, match.End)
		m.Controller.ScrollToLine(match.Line)
	}
	sigSnap, title, titleCb := m.collectSignalsAndSnapshotLocked()
	m.mu.Unlock()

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
	m.Controller.MoveCaretAndRefresh(h.Start)
	m.Controller.ScrollToLine(h.Line)
	mv := m.markdownView.Load()
	sigSnap, title, titleCb := m.collectSignalsAndSnapshotLocked()
	m.mu.Unlock()

	m.applySignals(sigSnap)
	if mv != nil {
		mv.ScrollToAnchor(h.AnchorID)
	}
	if titleCb != nil {
		titleCb(title)
	}
	return nil
}

// OutlineJumpNext jumps to the next outline heading (wrapping around).
func (m *WorkspaceModel) OutlineJumpNext() bool {
	m.mu.Lock()
	sess := m.activeSessionLocked()
	if sess == nil {
		m.mu.Unlock()
		return false
	}
	sess.SyncASTIfNeeded()
	n := len(sess.Outline)
	if n == 0 {
		m.mu.Unlock()
		return false
	}
	cur := m.chrome.activeHeadingIdx
	if cur < 0 || cur >= n {
		if sess.State != nil {
			cur = sess.OutlineIndexAtByte(sess.State.Selection().Head)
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
	m.mu.Lock()
	sess := m.activeSessionLocked()
	if sess == nil {
		m.mu.Unlock()
		return false
	}
	sess.SyncASTIfNeeded()
	n := len(sess.Outline)
	if n == 0 {
		m.mu.Unlock()
		return false
	}
	cur := m.chrome.activeHeadingIdx
	if cur < 0 || cur >= n {
		if sess.State != nil {
			cur = sess.OutlineIndexAtByte(sess.State.Selection().Head)
		}
	}
	prev := n - 1
	if cur >= 0 {
		prev = (cur + n - 1) % n
	}
	m.mu.Unlock()
	return m.OutlineJump(prev) == nil
}

// StopWatching stops any active filesystem watcher cleanly without holding m.mu.
func (m *WorkspaceModel) StopWatching() {
	m.mu.Lock()
	stop := m.watchStop
	cancel := m.watchCancel
	m.watchStop = nil
	m.watchCancel = nil
	m.watchTarget = ""
	m.watchGen++
	m.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	if stop != nil {
		stop()
	}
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
	target := ""
	if m.chrome.workspaceRoot != "" && !spanfs.IsWslUncPath(m.chrome.workspaceRoot) {
		target = m.chrome.workspaceRoot
	} else if sess := m.activeSessionLocked(); sess != nil && sess.FilePath != "" && sess.FilePath != WelcomeFileName {
		target = sess.FilePath
	}
	if target == m.watchTarget {
		m.mu.Unlock()
		return
	}
	oldStop := m.watchStop
	oldCancel := m.watchCancel
	m.watchStop = nil
	m.watchCancel = nil
	m.watchTarget = target
	m.watchGen++
	gen := m.watchGen
	m.mu.Unlock()

	if oldCancel != nil {
		oldCancel()
	}
	if oldStop != nil {
		oldStop()
	}
	if target == "" {
		return
	}

	watchCtx, cancel := context.WithCancel(context.Background())
	events, stop, err := m.fs.Watch(watchCtx, target)
	if err != nil {
		cancel()
		return
	}

	m.mu.Lock()
	if m.watchGen != gen {
		m.mu.Unlock()
		cancel()
		if stop != nil {
			stop()
		}
		return
	}
	m.watchStop = stop
	m.watchCancel = cancel
	m.mu.Unlock()

	go m.runWatchLoop(watchCtx, gen, events)
}

func (m *WorkspaceModel) runWatchLoop(watchCtx context.Context, gen uint64, events <-chan spanfs.WatchEvent) {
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
		if m.watchGen != gen {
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
						if m.watchGen != gen {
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
						var repaintCb func()
						if changed && evPath == m.tabs.active {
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
						if repaintCb != nil {
							repaintCb()
						}
					})
				}
			} else if isActive && watchCtx.Err() == nil {
				m.runOnMain(func() {
					m.mu.Lock()
					if m.watchGen != gen {
						m.mu.Unlock()
						return
					}
					if curSess := m.tabs.sessions[evPath]; curSess != nil && curSess.Dirty && evPath == m.tabs.active {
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

		ext := strings.ToLower(filepath.Ext(evPath))
		if isWatchedAssetExt(ext) && watchCtx.Err() == nil {
			m.runOnMain(func() {
				m.mu.Lock()
				if m.watchGen != gen {
					m.mu.Unlock()
					return
				}
				bridge := m.Bridge
				repaintCb := m.repaintFn
				m.mu.Unlock()

				if ext == ".svg" && bridge != nil {
					bridge.ClearHandleCache()
				}
				m.AssetRevSig.Update(func(n uint64) uint64 { return n + 1 })
				m.FrameTickSig.Update(func(n uint64) uint64 { return n + 1 })
				if repaintCb != nil {
					repaintCb()
				}
			})
		}

		if wsRoot != "" && (ev.Op == spanfs.WatchCreated || ev.Op == spanfs.WatchRemoved || filepath.Base(evPath) == ".gitignore") {
			entries, listErr := m.fs.ListDir(watchCtx, wsRoot, spanfs.DefaultListDirOptions())
			if listErr == nil && watchCtx.Err() == nil {
				m.runOnMain(func() {
					m.mu.Lock()
					if m.watchGen != gen || m.chrome.workspaceRoot != wsRoot {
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

// RecordError updates last_error in signals and Registry without flipping Dirty.
func (m *WorkspaceModel) RecordError(msg string) {
	m.mu.Lock()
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
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.buildAndPublishSnapshotLocked()
}

type signalSnapshot struct {
	hasSess          bool
	content          string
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
	activeHeadingIdx int
	workspaceRoot    string
	treeRows         []SidebarRow
	tabs             []TabItem
}

func (m *WorkspaceModel) collectSignalsAndSnapshotLocked() (signalSnapshot, string, func(string)) {
	snap := m.buildAndPublishSnapshotLocked()
	out := signalSnapshot{
		title:            snap.WindowTitle,
		lastError:        m.lastError,
		sidebarOpen:      m.chrome.sidebarOpen,
		outlineOpen:      m.chrome.outlineOpen,
		searchOpen:       m.chrome.searchOpen,
		searchQuery:      m.chrome.search.Query,
		searchCount:      formatSearchCount(m.chrome.search),
		activeHeadingIdx: m.chrome.activeHeadingIdx,
		workspaceRoot:    m.chrome.workspaceRoot,
		treeRows:         flattenTreeRows(m.chrome.tree, m.chrome.collapsedDirs),
		tabs:             m.buildTabItemsLocked(),
	}
	if sess := m.activeSessionLocked(); sess != nil {
		out.hasSess = true
		out.content = sess.SerializedString()
		out.mode = sess.Mode
		out.docPath = sess.FilePath
		out.status = fmt.Sprintf("%s · %s · Ln %d, Col %d · %d blocks",
			sess.Mode.String(), sess.LineEnding,
			snap.CursorLine+1, snap.CursorCol+1, snap.BlockCount)
		out.outline = slices.Clone(sess.Outline)
	}
	return out, snap.WindowTitle, m.titleFn
}

func (m *WorkspaceModel) applySignals(s signalSnapshot) {
	if s.hasSess {
		m.ContentSig.Set(s.content)
		m.ModeSig.Set(s.mode)
		m.DocPathSig.Set(s.docPath)
		m.StatusSig.Set(s.status)
		m.OutlineSig.Set(s.outline)
	} else {
		m.OutlineSig.Set(nil)
	}
	m.TitleSig.Set(s.title)
	m.ErrorSig.Set(s.lastError)
	m.SidebarOpenSig.Set(s.sidebarOpen)
	m.OutlineOpenSig.Set(s.outlineOpen)
	m.SearchOpenSig.Set(s.searchOpen)
	m.SearchQuerySig.Set(s.searchQuery)
	m.SearchCountSig.Set(s.searchCount)
	m.ActiveHeadingIdxSig.Set(s.activeHeadingIdx)
	m.WorkspaceRootSig.Set(s.workspaceRoot)
	m.TreeSig.Set(s.treeRows)
	m.TabsSig.Set(s.tabs)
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
			pos := sess.State.CursorPos()
			snap.CursorLine = pos.Line
			snap.CursorCol = pos.Col
			sel := sess.State.Selection()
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
	if m.registry != nil {
		m.registry.SetState(snap)
		snap.FrameSeq = m.registry.Snapshot().FrameSeq
	}
	return snap
}

// Dispatch executes a named SpanMD or IPC automation action synchronously on the active thread.
func (m *WorkspaceModel) Dispatch(ctx context.Context, action string) (any, error) {
	if strings.HasPrefix(action, ActionSearchQueryPrefix) {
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
	}

	trimmed := strings.TrimSpace(action)
	if trimmed == "" {
		return nil, fmt.Errorf("empty action")
	}

	if IsMutationAction(trimmed) && m.Mode() == doc.ModeRead {
		msg := "cannot mutate document in Read mode; switch to Source, Split, or LivePreview"
		m.RecordError(msg)
		return nil, fmt.Errorf("%s", msg)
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

	case trimmed == ActionReloadDocument:
		if err := m.ReloadCurrent(ctx); err != nil {
			return nil, err
		}
		return map[string]any{"dispatched": trimmed, "reloaded": true}, nil

	case strings.HasPrefix(trimmed, ActionFileOpenPrefix):
		path := strings.TrimSpace(strings.TrimPrefix(trimmed, ActionFileOpenPrefix))
		if err := m.OpenPath(ctx, path); err != nil {
			return nil, err
		}
		return map[string]any{"dispatched": trimmed, "active_file": m.DocPathSig.Peek()}, nil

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
