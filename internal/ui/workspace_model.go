package ui

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/egoist/mygo/ui"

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

// LoadedDocument holds disk bytes/metadata read off the UI thread before mounting.
type LoadedDocument struct {
	Path       string
	RawContent string
	Ending     spanfs.LineEnding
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

// WorkspaceModel owns open workspace state, reactive UI signals, DocumentSession,
// EditorController, RenderBridge, and automation.Registry synchronization.
type WorkspaceModel struct {
	fs       spanfs.WorkspaceFs
	engine   render.RenderEngine
	registry *automation.Registry

	Theme        SpanMDTheme
	Bridge       *RenderBridge
	Controller   *EditorController
	ContentSig   *ui.Signal[string]
	ModeSig      *ui.Signal[doc.EditorMode]
	TitleSig     *ui.Signal[string]
	StatusSig    *ui.Signal[string]
	DocPathSig   *ui.Signal[string]
	ErrorSig     *ui.Signal[string]
	FrameTickSig *ui.Signal[uint64]

	mu        sync.Mutex
	session   *doc.DocumentSession
	openTabs  []string
	lastError string
	titleFn   func(string)
	repaintFn func()
	quitFn    func()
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
		fs:           workspaceFS,
		engine:       engine,
		registry:     reg,
		Theme:        theme,
		Bridge:       bridge,
		Controller:   ctrl,
		ContentSig:   ui.NewSignal(WelcomeMarkdown),
		ModeSig:      ui.NewSignal(doc.ModeRead),
		TitleSig:     ui.NewSignal(FormatWindowTitle(WelcomeFileName, false, doc.ModeRead)),
		StatusSig:    ui.NewSignal(""),
		DocPathSig:   ui.NewSignal(WelcomeFileName),
		ErrorSig:     ui.NewSignal(""),
		FrameTickSig: ui.NewSignal[uint64](0),
		session:      sess,
		openTabs:     []string{WelcomeFileName},
	}
	m.applySignalsAndSnapshotLocked()
	return m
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

// WindowTitle returns the formatted current window title.
func (m *WorkspaceModel) WindowTitle() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.session == nil {
		return FormatWindowTitle(WelcomeFileName, false, doc.ModeRead)
	}
	return FormatWindowTitle(m.session.FilePath, m.session.Dirty, m.session.Mode)
}

// Mode returns the current EditorMode.
func (m *WorkspaceModel) Mode() doc.EditorMode {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.session == nil {
		return doc.ModeRead
	}
	return m.session.Mode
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
	target := norm
	if isDir {
		entries, listErr := m.fs.ListDir(ctx, norm, spanfs.ListDirOptions{MaxDepth: 2, MaxEntries: 500})
		if listErr != nil {
			return LoadedDocument{}, listErr
		}
		if chosen, ok := pickInitialWorkspaceFile(entries); ok {
			target = chosen
		} else {
			return LoadedDocument{}, fmt.Errorf("no markdown file found in %q", norm)
		}
	}
	raw, ending, finalPath, err := m.fs.ReadDocument(ctx, target)
	if err != nil {
		return LoadedDocument{}, err
	}
	return LoadedDocument{
		Path:       finalPath,
		RawContent: raw,
		Ending:     ending,
	}, nil
}

func pickInitialWorkspaceFile(entries []spanfs.DirEntry) (string, bool) {
	var firstMD string
	var walk func([]spanfs.DirEntry) (string, bool)
	walk = func(list []spanfs.DirEntry) (string, bool) {
		for _, e := range list {
			if e.IsDir {
				if p, ok := walk(e.Children); ok {
					return p, true
				}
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

// ApplyLoadedDocument replaces the active DocumentSession on the UI thread with loaded content.
func (m *WorkspaceModel) ApplyLoadedDocument(loaded LoadedDocument) {
	m.mu.Lock()
	mode := doc.ModeRead
	if m.session != nil {
		mode = m.session.Mode
	}
	sess := doc.NewDocumentSession(loaded.Path, loaded.RawContent, mode)
	if loaded.Ending != "" {
		sess.LineEnding = string(loaded.Ending)
	}
	m.session = sess
	m.Controller.Bind(sess.State)
	m.Bridge.SetDocPath(loaded.Path)
	m.lastError = ""
	if len(m.openTabs) == 1 && m.openTabs[0] == WelcomeFileName {
		m.openTabs = []string{loaded.Path}
	} else if !slices.Contains(m.openTabs, loaded.Path) {
		m.openTabs = append(m.openTabs, loaded.Path)
	}
	title, titleCb := m.applySignalsAndSnapshotLocked()
	m.mu.Unlock()

	if titleCb != nil {
		titleCb(title)
	}
}

// OpenPath loads rawPath via WorkspaceFs and activates the loaded document immediately.
func (m *WorkspaceModel) OpenPath(ctx context.Context, rawPath string) error {
	loaded, err := m.LoadFromPath(ctx, rawPath)
	if err != nil {
		m.RecordError(err.Error())
		return err
	}
	m.ApplyLoadedDocument(loaded)
	return nil
}

// ReloadCurrent reloads the active disk document via EditRemote when unmodified.
func (m *WorkspaceModel) ReloadCurrent(ctx context.Context) error {
	m.mu.Lock()
	var activePath string
	dirty := false
	if m.session != nil {
		activePath = m.session.FilePath
		dirty = m.session.Dirty
	}
	m.mu.Unlock()

	if activePath == "" || activePath == WelcomeFileName {
		return nil
	}
	if dirty {
		errMsg := "cannot reload while document has unsaved changes"
		m.RecordError(errMsg)
		return fmt.Errorf("%s", errMsg)
	}
	loaded, err := m.LoadFromPath(ctx, activePath)
	if err != nil {
		m.RecordError(err.Error())
		return err
	}

	m.mu.Lock()
	if m.session != nil && m.session.FilePath == loaded.Path {
		m.session.ApplyExternalReload(loaded.RawContent, true)
		if loaded.Ending != "" {
			m.session.LineEnding = string(loaded.Ending)
		}
		m.lastError = ""
	}
	title, titleCb := m.applySignalsAndSnapshotLocked()
	m.mu.Unlock()

	if titleCb != nil {
		titleCb(title)
	}
	return nil
}

// SetMode switches EditorMode and synchronizes title, status, and automation snapshot.
func (m *WorkspaceModel) SetMode(mode doc.EditorMode) {
	m.mu.Lock()
	if m.session != nil {
		m.session.SetMode(mode)
	}
	title, titleCb := m.applySignalsAndSnapshotLocked()
	m.mu.Unlock()

	if titleCb != nil {
		titleCb(title)
	}
}

// CycleMode advances mode through Read -> Source -> Split -> LivePreview -> Read.
func (m *WorkspaceModel) CycleMode() doc.EditorMode {
	m.mu.Lock()
	next := doc.ModeRead
	if m.session != nil {
		next = m.session.Mode.Next()
		m.session.SetMode(next)
	}
	title, titleCb := m.applySignalsAndSnapshotLocked()
	m.mu.Unlock()

	if titleCb != nil {
		titleCb(title)
	}
	return next
}

// RecordError updates last_error in signals and Registry without flipping Dirty.
func (m *WorkspaceModel) RecordError(msg string) {
	m.mu.Lock()
	m.lastError = msg
	title, titleCb := m.applySignalsAndSnapshotLocked()
	m.mu.Unlock()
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

func (m *WorkspaceModel) applySignalsAndSnapshotLocked() (string, func(string)) {
	snap := m.buildAndPublishSnapshotLocked()
	if m.session != nil {
		m.ContentSig.Set(m.session.SerializedString())
		m.ModeSig.Set(m.session.Mode)
		m.DocPathSig.Set(m.session.FilePath)
		m.StatusSig.Set(fmt.Sprintf("%s · %s · Ln %d, Col %d · %d blocks",
			m.session.Mode.String(), m.session.LineEnding,
			snap.CursorLine+1, snap.CursorCol+1, snap.BlockCount))
	}
	m.TitleSig.Set(snap.WindowTitle)
	m.ErrorSig.Set(m.lastError)
	return snap.WindowTitle, m.titleFn
}

func (m *WorkspaceModel) buildAndPublishSnapshotLocked() automation.AppStateSnapshot {
	snap := automation.DefaultAppStateSnapshot()
	if m.session != nil {
		m.session.SyncASTIfNeeded()
		active := m.session.FilePath
		snap.WindowTitle = FormatWindowTitle(active, m.session.Dirty, m.session.Mode)
		if active != "" {
			snap.ActiveFile = &active
		}
		snap.LineEnding = m.session.LineEnding
		snap.EditorMode = m.session.Mode.ID()
		snap.BlockCount = m.session.BlockCount()
		snap.Dirty = m.session.Dirty
		snap.OutlineCount = len(m.session.Outline)
		if m.session.Buffer != nil {
			snap.CanUndo = m.session.Buffer.CanUndo()
			snap.CanRedo = m.session.Buffer.CanRedo()
		}
		if m.session.State != nil {
			pos := m.session.State.CursorPos()
			snap.CursorLine = pos.Line
			snap.CursorCol = pos.Col
			sel := m.session.State.Selection()
			if sel.Head >= sel.Anchor {
				snap.SelectionLen = sel.Head - sel.Anchor
			} else {
				snap.SelectionLen = sel.Anchor - sel.Head
			}
		}
	}
	if len(m.openTabs) > 0 {
		snap.OpenTabs = slices.Clone(m.openTabs)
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
