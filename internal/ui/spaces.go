package ui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/egoist/mygo/ui/editor"

	"spanmd/internal/doc"
	spanfs "spanmd/internal/fs"
	"spanmd/internal/wiki"
)

const (
	SpaceExternalID    = "external"
	SpaceConfigVersion = 1
)

type SpaceKind string

const (
	SpaceFolder   SpaceKind = "folder"
	SpaceExternal SpaceKind = "external"
)

type SpaceConfig struct {
	Version       int           `json:"version"`
	ActiveSpaceID string        `json:"active_space_id,omitempty"`
	Spaces        []SpaceRecord `json:"spaces"`
}

type SpaceRecord struct {
	ID            string    `json:"id"`
	Name          string    `json:"name"`
	Kind          SpaceKind `json:"kind"`
	Root          string    `json:"root,omitempty"`
	ExternalFiles []string  `json:"external_files,omitempty"`
	OpenTabs      []string  `json:"open_tabs,omitempty"`
	ActiveTab     string    `json:"active_tab,omitempty"`
}

type SpaceSummary struct {
	ID       string    `json:"id"`
	Name     string    `json:"name"`
	Root     string    `json:"root,omitempty"`
	Kind     SpaceKind `json:"kind"`
	TabCount int       `json:"tab_count"`
	Active   bool      `json:"active"`
	Hydrated bool      `json:"hydrated"`
}

type spaceSession struct {
	id              string
	name            string
	kind            SpaceKind
	root            string
	externalFiles   []string
	tabs            tabBook
	tree            []spanfs.DirEntry
	collapsedDirs   map[string]bool
	treeLoaded      bool
	wikiGraph       *wiki.Graph
	wikiRoot        string
	search          doc.SearchState
	activeHeading   int
	splitPrevMode   doc.EditorMode
	pendingTabPaths []string
	pendingActive   string
	hydrated        bool
}

func displayNameForRoot(root string) string {
	trimmed := strings.TrimSpace(root)
	if trimmed == "" {
		return "Workspace"
	}
	base := filepath.Base(trimmed)
	if base == "" || base == "." || base == string(filepath.Separator) {
		return trimmed
	}
	return base
}

func isPathWithinSpaceRoot(fileNorm, rootNorm string) bool {
	if fileNorm == "" || rootNorm == "" {
		return false
	}
	cleanFile := filepath.Clean(fileNorm)
	cleanRoot := filepath.Clean(rootNorm)
	if cleanFile == cleanRoot {
		return false
	}
	rel, err := filepath.Rel(cleanRoot, cleanFile)
	if err != nil || rel == "" || rel == "." || rel == ".." {
		return false
	}
	return !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func buildExternalDirEntries(files []string) []spanfs.DirEntry {
	if len(files) == 0 {
		return nil
	}
	entries := make([]spanfs.DirEntry, 0, len(files))
	seen := make(map[string]bool, len(files))
	for _, p := range files {
		if p == "" || seen[p] {
			continue
		}
		seen[p] = true
		entries = append(entries, spanfs.DirEntry{
			Name:  filepath.Base(p),
			Path:  p,
			IsDir: false,
		})
	}
	return entries
}

func cloneSearchState(s doc.SearchState) doc.SearchState {
	out := s
	if len(s.Matches) > 0 {
		out.Matches = slices.Clone(s.Matches)
	}
	return out
}

func newDefaultSpaceTabBook() tabBook {
	sess := doc.NewDocumentSession(WelcomeFileName, WelcomeMarkdown, doc.ModeRead)
	return tabBook{
		order:    []string{WelcomeFileName},
		sessions: map[string]*doc.DocumentSession{WelcomeFileName: sess},
		active:   WelcomeFileName,
	}
}

func (m *WorkspaceModel) ActiveSpaceID() string {
	m.mu.Lock()
	id := m.activeSpaceID
	m.mu.Unlock()
	return id
}

func (m *WorkspaceModel) ActiveSpaceDisplayName() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.activeSpaceID == SpaceExternalID {
		return "External"
	}
	if sp := m.spaces[m.activeSpaceID]; sp != nil && sp.name != "" {
		return sp.name
	}
	if m.chrome.workspaceRoot != "" {
		return displayNameForRoot(m.chrome.workspaceRoot)
	}
	return "Workspace"
}

func (m *WorkspaceModel) Spaces() []SpaceSummary {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]SpaceSummary, 0, len(m.spacesOrder))
	for _, id := range m.spacesOrder {
		sp := m.spaces[id]
		if sp == nil {
			continue
		}
		tabCount := countRealTabs(sp.tabs.order)
		if id == m.activeSpaceID {
			tabCount = countRealTabs(m.tabs.order)
		} else if !sp.hydrated {
			tabCount = countRealTabs(sp.pendingTabPaths)
		}
		out = append(out, SpaceSummary{
			ID:       sp.id,
			Name:     sp.name,
			Root:     sp.root,
			Kind:     sp.kind,
			TabCount: tabCount,
			Active:   id == m.activeSpaceID,
			Hydrated: sp.hydrated,
		})
	}
	return out
}

func countRealTabs(order []string) int {
	n := 0
	for _, p := range order {
		if p != "" && p != WelcomeFileName {
			n++
		}
	}
	return n
}

func (m *WorkspaceModel) SetSpaceStorePath(rawPath string) {
	norm := strings.TrimSpace(rawPath)
	if norm != "" && m.fs != nil {
		if n := m.fs.NormalizePath(context.Background(), norm); n != "" {
			norm = n
		}
	}
	m.mu.Lock()
	m.spaceStorePath = norm
	m.mu.Unlock()
}

func (m *WorkspaceModel) saveActiveSpaceLocked() {
	if m.activeSpaceID == "" || m.spaces == nil {
		return
	}
	sp := m.spaces[m.activeSpaceID]
	if sp == nil {
		return
	}
	sp.tabs = m.tabs
	sp.root = m.chrome.workspaceRoot
	if sp.kind == SpaceExternal {
		sp.root = ""
	}
	sp.tree = m.chrome.tree
	sp.collapsedDirs = m.chrome.collapsedDirs
	sp.treeLoaded = true
	sp.wikiGraph = m.wikiGraph
	sp.wikiRoot = m.wikiRoot
	sp.search = cloneSearchState(m.chrome.search)
	sp.activeHeading = m.chrome.activeHeadingIdx
	sp.splitPrevMode = m.chrome.splitPrevMode
	sp.hydrated = true
}

func (m *WorkspaceModel) ensureInitialFolderSpaceLocked(root string, entries []spanfs.DirEntry) {
	if root == "" {
		return
	}
	if m.spaces == nil {
		m.spaces = make(map[string]*spaceSession)
	}
	for _, id := range m.spacesOrder {
		if sp := m.spaces[id]; sp != nil && sp.kind == SpaceFolder && sp.root == root {
			sp.tree = entries
			sp.treeLoaded = true
			if id == m.activeSpaceID {
				sp.hydrated = true
			}
			return
		}
	}
	if m.activeSpaceID == SpaceExternalID && len(m.spacesOrder) > 0 {
		// External active state should not silently register its parent dir as a folder space.
		return
	}
	if m.activeSpaceID == "" && len(m.spacesOrder) == 0 {
		m.spaceSeq++
		id := fmt.Sprintf("space-%d", m.spaceSeq)
		sp := &spaceSession{
			id:            id,
			name:          displayNameForRoot(root),
			kind:          SpaceFolder,
			root:          root,
			tree:          entries,
			collapsedDirs: make(map[string]bool),
			treeLoaded:    true,
			hydrated:      true,
			splitPrevMode: doc.ModeRead,
			activeHeading: -1,
		}
		m.spaces[id] = sp
		m.spacesOrder = append(m.spacesOrder, id)
		m.activeSpaceID = id
		m.spaceRev.Add(1)
	}
}

func (m *WorkspaceModel) hasFolderSpaces() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.hasFolderSpacesLocked()
}

func (m *WorkspaceModel) hasFolderSpacesLocked() bool {
	for _, id := range m.spacesOrder {
		if sp := m.spaces[id]; sp != nil && sp.kind == SpaceFolder && sp.root != "" {
			return true
		}
	}
	return false
}

func (m *WorkspaceModel) findFolderSpaceByRootLocked(rootNorm string) (string, bool) {
	for _, id := range m.spacesOrder {
		if sp := m.spaces[id]; sp != nil && sp.kind == SpaceFolder && sp.root == rootNorm {
			return id, true
		}
	}
	return "", false
}

func (m *WorkspaceModel) matchDeepestFolderSpace(fileNorm string) (matchedID string, hasFolder bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	bestLen := -1
	for _, id := range m.spacesOrder {
		sp := m.spaces[id]
		if sp == nil || sp.kind != SpaceFolder || sp.root == "" {
			continue
		}
		hasFolder = true
		if isPathWithinSpaceRoot(fileNorm, sp.root) && len(sp.root) > bestLen {
			bestLen = len(sp.root)
			matchedID = id
		}
	}
	return matchedID, hasFolder
}

func (m *WorkspaceModel) ensureExternalSpaceLocked() *spaceSession {
	if m.spaces == nil {
		m.spaces = make(map[string]*spaceSession)
	}
	if sp := m.spaces[SpaceExternalID]; sp != nil {
		return sp
	}
	sp := &spaceSession{
		id:            SpaceExternalID,
		name:          "External",
		kind:          SpaceExternal,
		collapsedDirs: make(map[string]bool),
		tabs:          newDefaultSpaceTabBook(),
		hydrated:      true,
		treeLoaded:    true,
		splitPrevMode: doc.ModeRead,
		activeHeading: -1,
	}
	m.spaces[SpaceExternalID] = sp
	m.spacesOrder = append(m.spacesOrder, SpaceExternalID)
	m.spaceRev.Add(1)
	return sp
}

func (m *WorkspaceModel) AddSpace(ctx context.Context, dirPath string) (SpaceSummary, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if m.fs == nil {
		return SpaceSummary{}, fmt.Errorf("workspace filesystem unavailable")
	}
	trimmed := strings.TrimSpace(dirPath)
	if trimmed == "" {
		return SpaceSummary{}, fmt.Errorf("space directory path is required")
	}
	norm := m.fs.NormalizePath(ctx, trimmed)
	isDir, _, err := m.fs.Metadata(ctx, norm)
	if err != nil {
		m.RecordError(err.Error())
		return SpaceSummary{}, err
	}
	if !isDir {
		return SpaceSummary{}, fmt.Errorf("%q is not a directory", norm)
	}

	m.mu.Lock()
	// Snapshot the pre-existing startup/implicit workspace into space-1 if this is the first explicit AddSpace
	// or if AddSpace matches the existing implicit workspace.
	if m.activeSpaceID == "" && m.chrome.workspaceRoot != "" {
		m.ensureInitialFolderSpaceLocked(m.chrome.workspaceRoot, m.chrome.tree)
	}
	if existingID, ok := m.findFolderSpaceByRootLocked(norm); ok {
		m.mu.Unlock()
		if err := m.SwitchSpace(ctx, existingID); err != nil {
			return SpaceSummary{}, err
		}
		return m.spaceSummaryByID(existingID), nil
	}

	if m.spaces == nil {
		m.spaces = make(map[string]*spaceSession)
	}
	m.spaceSeq++
	id := fmt.Sprintf("space-%d", m.spaceSeq)
	sp := &spaceSession{
		id:            id,
		name:          displayNameForRoot(norm),
		kind:          SpaceFolder,
		root:          norm,
		collapsedDirs: make(map[string]bool),
		hydrated:      false,
		treeLoaded:    false,
		splitPrevMode: doc.ModeRead,
		activeHeading: -1,
	}
	m.spaces[id] = sp
	m.spacesOrder = append(m.spacesOrder, id)
	m.spaceRev.Add(1)
	m.mu.Unlock()

	if err := m.SwitchSpace(ctx, id); err != nil {
		return SpaceSummary{}, err
	}
	return m.spaceSummaryByID(id), nil
}

func (m *WorkspaceModel) spaceSummaryByID(id string) SpaceSummary {
	for _, s := range m.Spaces() {
		if s.ID == id {
			return s
		}
	}
	return SpaceSummary{}
}

func (m *WorkspaceModel) SwitchSpace(ctx context.Context, spaceIDOrRoot string) error {
	return m.switchSpace(ctx, spaceIDOrRoot, true)
}

type hydratedSpacePayload struct {
	tabs   tabBook
	tree   []spanfs.DirEntry
	active string
}

func (m *WorkspaceModel) switchSpace(ctx context.Context, spaceIDOrRoot string, saveCurrent bool) error {
	if ctx == nil {
		ctx = context.Background()
	}
	query := strings.TrimSpace(spaceIDOrRoot)
	if query == "" {
		return fmt.Errorf("space identifier required")
	}
	normQuery := query
	if m.fs != nil && query != SpaceExternalID {
		if n := m.fs.NormalizePath(ctx, query); n != "" {
			normQuery = n
		}
	}

	m.mu.Lock()
	var target *spaceSession
	if sp := m.spaces[query]; sp != nil {
		target = sp
	} else if id, ok := m.findFolderSpaceByRootLocked(normQuery); ok {
		target = m.spaces[id]
	}
	if target == nil {
		m.mu.Unlock()
		return fmt.Errorf("space %q not found", spaceIDOrRoot)
	}
	targetID := target.id
	if targetID == m.activeSpaceID && target.hydrated && target.treeLoaded {
		m.mu.Unlock()
		return nil
	}
	needHydrate := !target.hydrated || !target.treeLoaded
	targetKind := target.kind
	targetRoot := target.root
	extFiles := slices.Clone(target.externalFiles)
	pendingTabs := slices.Clone(target.pendingTabPaths)
	pendingActive := target.pendingActive
	existingTabs := target.tabs
	m.mu.Unlock()

	var payload *hydratedSpacePayload
	if needHydrate {
		var err error
		payload, err = m.hydrateSpacePayload(ctx, targetKind, targetRoot, extFiles, pendingTabs, pendingActive, existingTabs)
		if err != nil {
			m.RecordError(err.Error())
			return err
		}
	}

	m.mu.Lock()
	target = m.spaces[targetID]
	if target == nil {
		m.mu.Unlock()
		return fmt.Errorf("space %q removed concurrently", targetID)
	}
	if saveCurrent {
		m.saveActiveSpaceLocked()
	}
	if payload != nil {
		if len(payload.tabs.sessions) > 0 {
			target.tabs = payload.tabs
		} else if len(target.tabs.sessions) == 0 {
			target.tabs = newDefaultSpaceTabBook()
		}
		target.tree = payload.tree
		target.treeLoaded = true
		target.hydrated = true
		target.pendingTabPaths = nil
		target.pendingActive = ""
		if target.kind == SpaceFolder && len(target.tabs.sessions) > 0 {
			if m.lastSavedDisk == nil {
				m.lastSavedDisk = make(map[string]savedDiskRecord)
			}
			for p, s := range target.tabs.sessions {
				if s != nil && p != WelcomeFileName && !s.Dirty {
					m.lastSavedDisk[p] = savedDiskRecord{content: s.SerializedString()}
				}
			}
		}
	}

	if len(target.tabs.sessions) == 0 {
		target.tabs = newDefaultSpaceTabBook()
	}
	if target.collapsedDirs == nil {
		target.collapsedDirs = make(map[string]bool)
	}
	m.tabs = target.tabs
	m.chrome.workspaceRoot = target.root
	if target.kind == SpaceExternal {
		m.chrome.workspaceRoot = ""
	}
	m.chrome.tree = target.tree
	m.chrome.collapsedDirs = target.collapsedDirs
	m.chrome.search = cloneSearchState(target.search)
	m.chrome.activeHeadingIdx = target.activeHeading
	m.chrome.splitPrevMode = target.splitPrevMode
	m.wikiGraph = target.wikiGraph
	m.wikiRoot = target.wikiRoot
	m.activeSpaceID = target.id

	m.cachedContentSess = nil
	m.cachedBlocksSess = nil
	m.searchSyncedSess = nil
	m.lastOutlineSess = nil
	m.hasOutlineSnap = false
	m.jumpPinnedBlock = -1
	m.lastError = ""
	m.imeMarkedText = nil
	m.nativeIMEComposing.Store(false)

	activeSess := m.activeSessionLocked()
	var statePtr *editor.State
	activePath := ""
	if activeSess != nil {
		activePath = activeSess.FilePath
		statePtr = activeSess.State
		m.resetCursorCacheLocked(activeSess)
		m.recomputeSearchLocked(activeSess)
		m.syncModeBlocksOnSwitchLocked(activeSess, activeSess.Mode)
	}
	_, _ = m.rebuildTreeRowsLocked()
	m.spaceRev.Add(1)
	sigSnap, title, titleCb := m.collectSignalsAndSnapshotLocked()
	needsWiki := m.wikiGraph == nil
	m.mu.Unlock()

	if statePtr != nil {
		m.Controller.Bind(statePtr)
	}
	m.Bridge.SetDocPath(activePath)
	m.applySignals(sigSnap)
	if titleCb != nil {
		titleCb(title)
	}
	m.syncWatchTarget()
	if needsWiki {
		m.RebuildWikiIndex(ctx)
	}
	m.syncSignalsOnly()
	_ = m.persistSpacesConfigIfEnabled(ctx)
	return nil
}

func (m *WorkspaceModel) hydrateSpacePayload(
	ctx context.Context,
	kind SpaceKind,
	root string,
	extFiles []string,
	pendingTabs []string,
	pendingActive string,
	existing tabBook,
) (*hydratedSpacePayload, error) {
	out := &hydratedSpacePayload{
		tabs: existing,
	}
	if m.fs == nil {
		out.tabs = newDefaultSpaceTabBook()
		return out, nil
	}

	if kind == SpaceExternal {
		out.tree = buildExternalDirEntries(extFiles)
	} else if root != "" {
		entries, err := m.fs.ListDir(ctx, root, spanfs.DefaultListDirOptions())
		if err != nil {
			return nil, err
		}
		out.tree = entries
	}

	if len(out.tabs.sessions) == 0 && len(pendingTabs) > 0 {
		book := tabBook{
			sessions: make(map[string]*doc.DocumentSession, len(pendingTabs)),
		}
		for _, p := range pendingTabs {
			if p == "" || p == WelcomeFileName {
				continue
			}
			raw, ending, finalPath, readErr := m.fs.ReadDocument(ctx, p)
			if readErr != nil {
				continue
			}
			if _, dup := book.sessions[finalPath]; dup {
				continue
			}
			sess := doc.NewDocumentSession(finalPath, raw, doc.ModeRead)
			if ending != "" {
				sess.LineEnding = docLineEndingFromFS(ending)
			}
			book.order = append(book.order, finalPath)
			book.sessions[finalPath] = sess
		}
		if len(book.order) > 0 {
			if pendingActive != "" && book.sessions[pendingActive] != nil {
				book.active = pendingActive
			} else {
				book.active = book.order[0]
			}
			out.tabs = book
		}
	}

	if len(out.tabs.sessions) == 0 && kind == SpaceFolder {
		if chosen, ok := pickInitialWorkspaceFile(out.tree); ok {
			if raw, ending, finalPath, readErr := m.fs.ReadDocument(ctx, chosen); readErr == nil {
				sess := doc.NewDocumentSession(finalPath, raw, doc.ModeRead)
				if ending != "" {
					sess.LineEnding = docLineEndingFromFS(ending)
				}
				out.tabs = tabBook{
					order:    []string{finalPath},
					sessions: map[string]*doc.DocumentSession{finalPath: sess},
					active:   finalPath,
				}
			}
		}
	}

	if len(out.tabs.sessions) == 0 {
		out.tabs = newDefaultSpaceTabBook()
	}
	return out, nil
}

func (m *WorkspaceModel) RemoveSpace(ctx context.Context, spaceIDOrRoot string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	query := strings.TrimSpace(spaceIDOrRoot)
	if query == "" {
		return fmt.Errorf("space identifier required")
	}
	normQuery := query
	if m.fs != nil && query != SpaceExternalID {
		if n := m.fs.NormalizePath(ctx, query); n != "" {
			normQuery = n
		}
	}

	m.mu.Lock()
	targetID := ""
	if m.spaces[query] != nil {
		targetID = query
	} else if id, ok := m.findFolderSpaceByRootLocked(normQuery); ok {
		targetID = id
	}
	if targetID == "" {
		m.mu.Unlock()
		return fmt.Errorf("space %q not found", spaceIDOrRoot)
	}
	if targetID == SpaceExternalID {
		m.mu.Unlock()
		return fmt.Errorf("cannot remove built-in external space")
	}

	removed := m.spaces[targetID]
	wasActive := targetID == m.activeSpaceID
	for _, s := range removed.tabs.sessions {
		m.clearSessionCachesLocked(s)
	}
	if wasActive {
		for _, s := range m.tabs.sessions {
			m.clearSessionCachesLocked(s)
		}
	}
	delete(m.spaces, targetID)
	nextOrder := make([]string, 0, len(m.spacesOrder))
	fallbackID := ""
	for _, id := range m.spacesOrder {
		if id == targetID {
			continue
		}
		nextOrder = append(nextOrder, id)
		if fallbackID == "" {
			fallbackID = id
		}
	}
	m.spacesOrder = nextOrder

	if wasActive && fallbackID != "" {
		m.activeSpaceID = ""
		m.mu.Unlock()
		return m.switchSpace(ctx, fallbackID, false)
	}

	if wasActive {
		// No spaces left: revert to clean startup Welcome state without deleting any disk files.
		m.activeSpaceID = ""
		m.tabs = newDefaultSpaceTabBook()
		m.chrome.workspaceRoot = ""
		m.chrome.tree = nil
		m.chrome.collapsedDirs = make(map[string]bool)
		m.chrome.search = doc.SearchState{Active: -1}
		m.chrome.activeHeadingIdx = -1
		m.wikiGraph = nil
		m.wikiRoot = ""
		m.lastError = ""
		m.jumpPinnedBlock = -1
		_, _ = m.rebuildTreeRowsLocked()
		m.spaceRev.Add(1)
		activeSess := m.activeSessionLocked()
		var st *editor.State
		if activeSess != nil {
			st = activeSess.State
			m.resetCursorCacheLocked(activeSess)
		}
		sigSnap, title, titleCb := m.collectSignalsAndSnapshotLocked()
		m.mu.Unlock()

		if st != nil {
			m.Controller.Bind(st)
		}
		m.Bridge.SetDocPath(WelcomeFileName)
		m.applySignals(sigSnap)
		if titleCb != nil {
			titleCb(title)
		}
		m.syncWatchTarget()
		m.syncSignalsOnly()
		_ = m.persistSpacesConfigIfEnabled(ctx)
		return nil
	}

	m.spaceRev.Add(1)
	sigSnap, title, titleCb := m.collectSignalsAndSnapshotLocked()
	m.mu.Unlock()

	m.applySignals(sigSnap)
	if titleCb != nil {
		titleCb(title)
	}
	_ = m.persistSpacesConfigIfEnabled(ctx)
	return nil
}

func (m *WorkspaceModel) openFileInExternalSpace(ctx context.Context, normFile string) error {
	if m.fs == nil {
		return fmt.Errorf("workspace filesystem unavailable")
	}
	m.mu.Lock()
	ext := m.ensureExternalSpaceLocked()
	if !slices.Contains(ext.externalFiles, normFile) {
		ext.externalFiles = append(ext.externalFiles, normFile)
	}
	extFiles := slices.Clone(ext.externalFiles)
	needSwitch := m.activeSpaceID != SpaceExternalID
	m.mu.Unlock()

	if needSwitch {
		if err := m.SwitchSpace(ctx, SpaceExternalID); err != nil {
			return err
		}
	}

	m.mu.Lock()
	if ext := m.spaces[SpaceExternalID]; ext != nil {
		ext.externalFiles = extFiles
		ext.tree = buildExternalDirEntries(extFiles)
		ext.treeLoaded = true
	}
	if m.activeSpaceID == SpaceExternalID {
		m.chrome.workspaceRoot = ""
		m.chrome.tree = buildExternalDirEntries(extFiles)
		_, _ = m.rebuildTreeRowsLocked()
	}
	if existing, ok := m.tabs.sessions[normFile]; ok && existing != nil {
		m.activateExistingTabLocked(normFile, existing)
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

	raw, ending, finalPath, err := m.fs.ReadDocument(ctx, normFile)
	if err != nil {
		m.RecordError(err.Error())
		return err
	}
	loaded := LoadedDocument{
		Path:       finalPath,
		RawContent: raw,
		Ending:     ending,
	}
	m.ApplyLoadedDocument(loaded)

	m.mu.Lock()
	if ext := m.spaces[SpaceExternalID]; ext != nil {
		ext.tree = buildExternalDirEntries(ext.externalFiles)
		m.chrome.workspaceRoot = ""
		m.chrome.tree = ext.tree
		_, _ = m.rebuildTreeRowsLocked()
	}
	m.spaceRev.Add(1)
	sigSnap, title, titleCb := m.collectSignalsAndSnapshotLocked()
	m.mu.Unlock()

	m.applySignals(sigSnap)
	if titleCb != nil {
		titleCb(title)
	}
	m.syncWatchTarget()
	m.syncSignalsOnly()
	_ = m.persistSpacesConfigIfEnabled(ctx)
	return nil
}

func (m *WorkspaceModel) SaveSpacesConfig(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if m.fs == nil {
		return fmt.Errorf("workspace filesystem unavailable")
	}
	m.mu.Lock()
	storePath := m.spaceStorePath
	if storePath == "" {
		m.mu.Unlock()
		return fmt.Errorf("space config path not configured")
	}
	cfg := m.snapshotSpaceConfigLocked()
	m.mu.Unlock()

	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	return m.fs.WriteBytes(ctx, storePath, data)
}

func (m *WorkspaceModel) persistSpacesConfigIfEnabled(ctx context.Context) error {
	m.mu.Lock()
	hasStore := m.spaceStorePath != ""
	m.mu.Unlock()
	if !hasStore {
		return nil
	}
	return m.SaveSpacesConfig(ctx)
}

func (m *WorkspaceModel) snapshotSpaceConfigLocked() SpaceConfig {
	m.saveActiveSpaceLocked()
	cfg := SpaceConfig{
		Version:       SpaceConfigVersion,
		ActiveSpaceID: m.activeSpaceID,
		Spaces:        make([]SpaceRecord, 0, len(m.spacesOrder)),
	}
	for _, id := range m.spacesOrder {
		sp := m.spaces[id]
		if sp == nil {
			continue
		}
		var openTabs []string
		activeTab := ""
		if sp.hydrated {
			for _, p := range sp.tabs.order {
				if p != "" && p != WelcomeFileName {
					openTabs = append(openTabs, p)
				}
			}
			if sp.tabs.active != "" && sp.tabs.active != WelcomeFileName {
				activeTab = sp.tabs.active
			}
		} else {
			openTabs = slices.Clone(sp.pendingTabPaths)
			activeTab = sp.pendingActive
		}
		rec := SpaceRecord{
			ID:            sp.id,
			Name:          sp.name,
			Kind:          sp.kind,
			Root:          sp.root,
			ExternalFiles: slices.Clone(sp.externalFiles),
			OpenTabs:      openTabs,
			ActiveTab:     activeTab,
		}
		cfg.Spaces = append(cfg.Spaces, rec)
	}
	return cfg
}

func (m *WorkspaceModel) LoadSpacesConfig(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if m.fs == nil {
		return fmt.Errorf("workspace filesystem unavailable")
	}
	m.mu.Lock()
	storePath := m.spaceStorePath
	m.mu.Unlock()
	if storePath == "" {
		return nil
	}

	raw, err := m.fs.ReadBytes(ctx, storePath)
	if err != nil {
		if errors.Is(err, spanfs.ErrNotFound) {
			return nil
		}
		return err
	}
	var cfg SpaceConfig
	if uerr := json.Unmarshal(raw, &cfg); uerr != nil {
		return fmt.Errorf("parse spaces config: %w", uerr)
	}
	if len(cfg.Spaces) == 0 {
		return nil
	}

	m.mu.Lock()
	m.spaces = make(map[string]*spaceSession, len(cfg.Spaces))
	m.spacesOrder = make([]string, 0, len(cfg.Spaces))
	maxSeq := m.spaceSeq
	for _, rec := range cfg.Spaces {
		if rec.ID == "" {
			continue
		}
		if m.spaces[rec.ID] != nil {
			continue
		}
		kind := rec.Kind
		if kind == "" {
			if rec.ID == SpaceExternalID {
				kind = SpaceExternal
			} else {
				kind = SpaceFolder
			}
		}
		root := strings.TrimSpace(rec.Root)
		if root != "" {
			root = m.fs.NormalizePath(ctx, root)
		}
		if kind == SpaceExternal {
			root = ""
		}
		var extFiles []string
		for _, ef := range rec.ExternalFiles {
			if n := m.fs.NormalizePath(ctx, ef); n != "" {
				extFiles = append(extFiles, n)
			}
		}
		var pendingTabs []string
		for _, pt := range rec.OpenTabs {
			if n := m.fs.NormalizePath(ctx, pt); n != "" {
				pendingTabs = append(pendingTabs, n)
			}
		}
		pendingActive := ""
		if rec.ActiveTab != "" {
			pendingActive = m.fs.NormalizePath(ctx, rec.ActiveTab)
		}
		name := strings.TrimSpace(rec.Name)
		if name == "" {
			if kind == SpaceExternal {
				name = "External"
			} else {
				name = displayNameForRoot(root)
			}
		}
		if strings.HasPrefix(rec.ID, "space-") {
			var n uint64
			if _, serr := fmt.Sscanf(rec.ID, "space-%d", &n); serr == nil && n > maxSeq {
				maxSeq = n
			}
		}
		m.spaces[rec.ID] = &spaceSession{
			id:              rec.ID,
			name:            name,
			kind:            kind,
			root:            root,
			externalFiles:   extFiles,
			collapsedDirs:   make(map[string]bool),
			pendingTabPaths: pendingTabs,
			pendingActive:   pendingActive,
			hydrated:        false,
			treeLoaded:      false,
			splitPrevMode:   doc.ModeRead,
			activeHeading:   -1,
		}
		m.spacesOrder = append(m.spacesOrder, rec.ID)
	}
	m.spaceSeq = maxSeq
	targetID := cfg.ActiveSpaceID
	if m.spaces[targetID] == nil && len(m.spacesOrder) > 0 {
		targetID = m.spacesOrder[0]
	}
	m.activeSpaceID = ""
	m.spaceRev.Add(1)
	m.mu.Unlock()

	if targetID == "" {
		return nil
	}
	return m.switchSpace(ctx, targetID, false)
}
