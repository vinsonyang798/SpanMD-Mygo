package ui

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"spanmd/internal/doc"
	spanfs "spanmd/internal/fs"
	"spanmd/internal/wiki"
)

const maxWikiIndexDocs = 2000

type WikiRenameRequest struct {
	OldPath string `json:"old_path,omitempty"`
	NewPath string `json:"new_path"`
}

type RenameResult struct {
	OldPath      string
	NewPath      string
	UpdatedFiles []string
	EditsApplied int
}

func (m *WorkspaceModel) activeDocPath() string {
	m.mu.Lock()
	p := m.tabs.active
	m.mu.Unlock()
	return p
}

func (m *WorkspaceModel) syncWikiAfterLoadLockedCheck(loadedRoot string) {
	m.mu.Lock()
	root := m.chrome.workspaceRoot
	if root == "" {
		root = loadedRoot
	}
	hasGraph := m.wikiGraph != nil
	graphRoot := m.wikiRoot
	m.mu.Unlock()

	if !hasGraph || (root != "" && graphRoot != root) {
		m.RebuildWikiIndex(context.Background())
	}
}

func (m *WorkspaceModel) syncWikiPreviewSignals(docPath, content string, contentChanged bool) {
	if contentChanged {
		m.UpdateWikiLiveOverlay(docPath, content)
	}

	curWikiRev := m.wikiRev.Load()
	needExpand := contentChanged || docPath != m.lastPreviewDoc || curWikiRev != m.appliedWikiRev.Load()
	if needExpand {
		expanded := m.ExpandMarkdownForPreview(docPath, content)
		m.lastPreviewDoc = docPath
		m.appliedWikiRev.Store(curWikiRev)
		if expanded != m.lastPreviewExpanded || (m.PreviewContentSig != nil && m.PreviewContentSig.Peek() != expanded) {
			m.lastPreviewExpanded = expanded
			if m.PreviewContentSig != nil {
				m.PreviewContentSig.Set(expanded)
			}
		}
	}

	if m.BacklinksRevSig != nil && (curWikiRev != m.appliedBacklinksWikiRev || docPath != m.lastBacklinksDoc) {
		m.appliedBacklinksWikiRev = curWikiRev
		m.lastBacklinksDoc = docPath
		m.BacklinksRevSig.Set(curWikiRev)
	}
}

func (m *WorkspaceModel) RebuildWikiIndex(ctx context.Context) {
	if ctx == nil {
		ctx = context.Background()
	}
	m.mu.Lock()
	root := m.chrome.workspaceRoot
	liveOverlays := make(map[string]string, len(m.tabs.sessions))
	livePaths := make([]string, 0, len(m.tabs.sessions))
	for p, s := range m.tabs.sessions {
		if s == nil {
			continue
		}
		liveOverlays[p] = s.SerializedString()
		livePaths = append(livePaths, p)
	}
	activePath := m.tabs.active
	activeContent := liveOverlays[activePath]
	m.mu.Unlock()

	var sources []wiki.DocSource
	seen := make(map[string]bool)

	if root != "" && m.fs != nil {
		if entries, err := m.fs.ListDir(ctx, root, spanfs.DefaultListDirOptions()); err == nil {
			var filePaths []string
			collectMarkdownPaths(entries, &filePaths, maxWikiIndexDocs)
			for _, fp := range filePaths {
				norm := m.fs.NormalizePath(ctx, fp)
				if norm == "" {
					norm = fp
				}
				if seen[norm] {
					continue
				}
				seen[norm] = true
				if live, ok := liveOverlays[norm]; ok {
					sources = append(sources, wiki.DocSource{Path: norm, Content: live})
					continue
				}
				if raw, _, finalPath, readErr := m.fs.ReadDocument(ctx, norm); readErr == nil {
					if finalPath == "" {
						finalPath = norm
					}
					seen[finalPath] = true
					sources = append(sources, wiki.DocSource{Path: finalPath, Content: raw})
				}
			}
		}
	}

	for _, p := range livePaths {
		if seen[p] {
			continue
		}
		seen[p] = true
		sources = append(sources, wiki.DocSource{Path: p, Content: liveOverlays[p]})
	}

	g := wiki.BuildGraph(root, sources)

	m.mu.Lock()
	m.wikiGraph = g
	m.wikiRoot = root
	rev := m.wikiRev.Add(1)
	m.mu.Unlock()

	if activePath != "" {
		expanded := m.ExpandMarkdownForPreview(activePath, activeContent)
		m.lastPreviewDoc = activePath
		m.appliedWikiRev.Store(rev)
		m.lastPreviewExpanded = expanded
		if m.PreviewContentSig != nil && m.PreviewContentSig.Peek() != expanded {
			m.PreviewContentSig.Set(expanded)
		}
	}
	if m.BacklinksRevSig != nil {
		m.appliedBacklinksWikiRev = rev
		m.lastBacklinksDoc = activePath
		m.BacklinksRevSig.Set(rev)
	}
}

func (m *WorkspaceModel) UpdateWikiLiveOverlay(docPath, content string) {
	if docPath == "" {
		return
	}
	m.mu.Lock()
	prev := m.wikiGraph
	m.mu.Unlock()

	next := prev.WithLive(docPath, content)

	m.mu.Lock()
	m.wikiGraph = next
	m.wikiRev.Add(1)
	m.mu.Unlock()
}

func (m *WorkspaceModel) ExpandMarkdownForPreview(docPath, raw string) string {
	if !strings.Contains(raw, "[[") {
		return raw
	}
	m.mu.Lock()
	g := m.wikiGraph
	m.mu.Unlock()
	if g == nil {
		m.RebuildWikiIndex(context.Background())
		m.mu.Lock()
		g = m.wikiGraph
		m.mu.Unlock()
	}

	resolveFn := func(from, target string) (string, bool) {
		if g == nil {
			return "", false
		}
		info, ok := g.ResolveTarget(from, target)
		if !ok {
			return "", false
		}
		return info.Path, true
	}
	readFn := func(resolvedPath string) (string, bool) {
		if resolvedPath == "" {
			return "", false
		}
		if live, ok := m.liveSerializedTab(resolvedPath); ok {
			return live, true
		}
		if m.fs == nil {
			return "", false
		}
		rawDoc, _, _, err := m.fs.ReadDocument(context.Background(), resolvedPath)
		if err != nil {
			return "", false
		}
		return rawDoc, true
	}

	return wiki.ExpandForPreview(raw, docPath, resolveFn, readFn)
}

func (m *WorkspaceModel) liveSerializedTab(targetPath string) (string, bool) {
	norm := targetPath
	if m.fs != nil && norm != "" {
		if n := m.fs.NormalizePath(context.Background(), norm); n != "" {
			norm = n
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if sess := m.tabs.sessions[norm]; sess != nil {
		return sess.SerializedString(), true
	}
	if sess := m.tabs.sessions[targetPath]; sess != nil {
		return sess.SerializedString(), true
	}
	return "", false
}

func (m *WorkspaceModel) ActiveBacklinks() []wiki.BacklinkEntry {
	m.mu.Lock()
	g := m.wikiGraph
	active := m.tabs.active
	m.mu.Unlock()
	if g == nil || active == "" {
		return nil
	}
	return g.Backlinks(active)
}

func (m *WorkspaceModel) BacklinkListItems() []previewBlockItem {
	bl := m.ActiveBacklinks()
	if len(bl) == 0 {
		return nil
	}
	items := make([]previewBlockItem, len(bl))
	for i, b := range bl {
		label := b.FromTitle
		if label == "" {
			label = b.FromRel
		}
		items[i] = previewBlockItem{
			Index: i,
			Level: b.Line,
			Text:  fmt.Sprintf("%s · L%d", label, b.Line),
			Path:  b.FromPath,
			IsDir: b.Kind == wiki.LinkEmbed,
		}
	}
	return items
}

func (m *WorkspaceModel) JumpToHeadingAnchor(anchor string) bool {
	m.mu.Lock()
	sess := m.activeSessionLocked()
	if sess == nil {
		m.mu.Unlock()
		return false
	}
	sess.SyncASTIfNeeded()
	idx := doc.FindHeadingByAnchor(sess.Outline, anchor)
	m.mu.Unlock()
	if idx < 0 {
		return false
	}
	return m.OutlineJump(idx) == nil
}

func (m *WorkspaceModel) JumpToLine(line0 int) bool {
	if line0 < 0 {
		line0 = 0
	}
	m.mu.Lock()
	sess := m.activeSessionLocked()
	if sess == nil {
		m.mu.Unlock()
		return false
	}
	src := sess.EditSource()
	off := lfLineStartByte(src, line0)
	off = sess.ClampByte(off)
	mv := m.markdownView.Load()
	m.mu.Unlock()

	m.Controller.MoveCaretAndRefresh(off)
	m.Controller.ScrollToLine(line0)
	m.SyncFromEditor()
	if mv != nil {
		mv.ScrollToAnchor(searchLineAnchorPrefix + fmt.Sprintf("%d", line0))
	}
	return true
}

func (m *WorkspaceModel) OpenLink(ctx context.Context, rawDest string, openExternal func(string)) error {
	if ctx == nil {
		ctx = context.Background()
	}
	dest := strings.TrimSpace(rawDest)
	if dest == "" {
		return nil
	}

	if action, isWiki := wiki.ParseWikiURI(dest); isWiki {
		return m.openWikiAction(ctx, action)
	}
	if strings.HasPrefix(dest, "#") {
		if !m.JumpToHeadingAnchor(dest) {
			msg := fmt.Sprintf("heading %q not found", dest)
			m.RecordError(msg)
			return fmt.Errorf("%s", msg)
		}
		return nil
	}
	if ui.SafeToOpen(dest) {
		if openExternal != nil {
			openExternal(dest)
		}
		return nil
	}

	pathPart := dest
	heading := ""
	if hash := strings.IndexByte(dest, '#'); hash >= 0 {
		pathPart = dest[:hash]
		heading = dest[hash+1:]
	}
	activeDoc := m.activeDocPath()

	if targetPath, ok := m.resolveWikiTargetWithRefresh(ctx, activeDoc, pathPart); ok {
		return m.openTargetAndFragment(ctx, activeDoc, targetPath, heading, 0)
	}
	if m.fs != nil && pathPart != "" {
		if resolved, err := m.fs.ResolveAsset(ctx, activeDoc, pathPart); err == nil && resolved.Kind == spanfs.AssetLocal && resolved.LocalPath != "" {
			return m.openTargetAndFragment(ctx, activeDoc, resolved.LocalPath, heading, 0)
		}
	}

	msg := fmt.Sprintf("linked document %q not found", dest)
	m.RecordError(msg)
	return fmt.Errorf("%s", msg)
}

func (m *WorkspaceModel) openWikiAction(ctx context.Context, action wiki.WikiAction) error {
	activeDoc := m.activeDocPath()
	fromDoc := action.From
	if fromDoc == "" {
		fromDoc = activeDoc
	}

	if action.Target == "" {
		if action.Heading != "" {
			if !m.JumpToHeadingAnchor(action.Heading) {
				msg := fmt.Sprintf("heading %q not found", action.Heading)
				m.RecordError(msg)
				return fmt.Errorf("%s", msg)
			}
			return nil
		}
		if action.Line > 0 {
			m.JumpToLine(action.Line - 1)
			return nil
		}
		return nil
	}

	targetPath, ok := m.resolveWikiTargetWithRefresh(ctx, fromDoc, action.Target)
	if !ok && m.fs != nil {
		if resolved, err := m.fs.ResolveAsset(ctx, fromDoc, action.Target); err == nil && resolved.Kind == spanfs.AssetLocal && resolved.LocalPath != "" {
			if isDir, _, statErr := m.fs.Metadata(ctx, resolved.LocalPath); statErr == nil && !isDir {
				targetPath = resolved.LocalPath
				ok = true
			}
		}
	}
	if !ok {
		msg := fmt.Sprintf("wikilink target %q not found", action.Target)
		m.RecordError(msg)
		return fmt.Errorf("%s", msg)
	}
	return m.openTargetAndFragment(ctx, activeDoc, targetPath, action.Heading, action.Line)
}

func (m *WorkspaceModel) openTargetAndFragment(ctx context.Context, activeDoc, targetPath, heading string, line int) error {
	normActive := activeDoc
	normTarget := targetPath
	if m.fs != nil {
		if n := m.fs.NormalizePath(ctx, activeDoc); n != "" {
			normActive = n
		}
		if n := m.fs.NormalizePath(ctx, targetPath); n != "" {
			normTarget = n
		}
	}
	if normTarget != normActive {
		if err := m.OpenPath(ctx, normTarget); err != nil {
			m.RecordError(err.Error())
			return err
		}
	}
	if heading != "" {
		if !m.JumpToHeadingAnchor(heading) {
			msg := fmt.Sprintf("heading %q not found in %s", heading, filepath.Base(normTarget))
			m.RecordError(msg)
			return fmt.Errorf("%s", msg)
		}
		return nil
	}
	if line > 0 {
		m.JumpToLine(line - 1)
	}
	return nil
}

func (m *WorkspaceModel) resolveWikiTargetWithRefresh(ctx context.Context, fromDoc, rawTarget string) (string, bool) {
	if rawTarget == "" {
		return "", false
	}
	m.mu.Lock()
	g := m.wikiGraph
	m.mu.Unlock()
	if g != nil {
		if info, ok := g.ResolveTarget(fromDoc, rawTarget); ok {
			return info.Path, true
		}
	}
	m.RebuildWikiIndex(ctx)
	m.mu.Lock()
	g = m.wikiGraph
	m.mu.Unlock()
	if g == nil {
		return "", false
	}
	info, ok := g.ResolveTarget(fromDoc, rawTarget)
	if !ok {
		return "", false
	}
	return info.Path, true
}

func (m *WorkspaceModel) HandleFileDrop(ctx context.Context, paths []string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if len(paths) == 0 {
		return nil
	}
	var firstErr error
	for _, raw := range paths {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		if m.fs != nil {
			if norm := m.fs.NormalizePath(ctx, trimmed); norm != "" {
				trimmed = norm
			}
			if _, _, err := m.fs.Metadata(ctx, trimmed); err != nil {
				m.RecordError(err.Error())
				if firstErr == nil {
					firstErr = err
				}
				continue
			}
		}
		if err := m.OpenPath(ctx, trimmed); err != nil {
			if firstErr == nil {
				firstErr = err
			}
		}
	}
	return firstErr
}

func (m *WorkspaceModel) RenameDocument(ctx context.Context, oldPath, newPath string) (RenameResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if m.fs == nil {
		return RenameResult{}, fmt.Errorf("filesystem not configured")
	}

	if strings.TrimSpace(oldPath) == "" {
		oldPath = m.activeDocPath()
	}
	oldTrim := strings.TrimSpace(oldPath)
	newTrim := strings.TrimSpace(newPath)
	if oldTrim == "" || newTrim == "" {
		return RenameResult{}, fmt.Errorf("source and target paths are required")
	}
	if oldTrim == WelcomeFileName {
		return RenameResult{}, fmt.Errorf("cannot rename unsaved Welcome document")
	}

	oldNorm := m.fs.NormalizePath(ctx, oldTrim)
	if !filepath.IsAbs(newTrim) {
		newTrim = filepath.Join(filepath.Dir(oldNorm), newTrim)
	}
	newNorm := m.fs.NormalizePath(ctx, newTrim)
	if oldNorm == newNorm {
		return RenameResult{OldPath: oldNorm, NewPath: newNorm}, nil
	}

	m.RebuildWikiIndex(ctx)
	m.mu.Lock()
	g := m.wikiGraph
	m.mu.Unlock()

	var candidates []string
	if g != nil {
		candidates = g.ReferrerPaths(oldNorm)
	}
	if !slices.Contains(candidates, oldNorm) {
		candidates = append(candidates, oldNorm)
	}

	if err := m.fs.Rename(ctx, oldNorm, newNorm); err != nil {
		m.RecordError(err.Error())
		return RenameResult{}, err
	}

	// Remap open tab session state from oldNorm to newNorm before rewriting links.
	m.mu.Lock()
	if sess, ok := m.tabs.sessions[oldNorm]; ok && sess != nil {
		delete(m.tabs.sessions, oldNorm)
		sess.FilePath = newNorm
		m.tabs.sessions[newNorm] = sess
		for i, tp := range m.tabs.order {
			if tp == oldNorm {
				m.tabs.order[i] = newNorm
			}
		}
		if m.tabs.active == oldNorm {
			m.tabs.active = newNorm
		}
		m.cachedContentSess = nil
	}
	if m.lastSavedDisk != nil {
		if rec, ok := m.lastSavedDisk[oldNorm]; ok {
			delete(m.lastSavedDisk, oldNorm)
			m.lastSavedDisk[newNorm] = rec
		}
	}
	isNewActive := m.tabs.active == newNorm
	m.mu.Unlock()
	if isNewActive {
		m.Bridge.SetDocPath(newNorm)
	}

	result := RenameResult{
		OldPath: oldNorm,
		NewPath: newNorm,
	}
	activeModified := false
	for _, origPath := range candidates {
		currentPath := origPath
		if origPath == oldNorm {
			currentPath = newNorm
		}
		applied, modifiedActive := m.applyRenameEditsToFile(ctx, g, origPath, currentPath, oldNorm, newNorm)
		if applied > 0 {
			result.UpdatedFiles = append(result.UpdatedFiles, currentPath)
			result.EditsApplied += applied
			if modifiedActive {
				activeModified = true
			}
		}
	}

	if activeModified {
		m.Controller.Refresh()
	}

	m.mu.Lock()
	wsRoot := m.chrome.workspaceRoot
	isExt := m.activeSpaceID == SpaceExternalID
	var updatedExtFiles []string
	if ext := m.spaces[SpaceExternalID]; ext != nil {
		for i, ef := range ext.externalFiles {
			if ef == oldNorm {
				ext.externalFiles[i] = newNorm
			}
		}
		if isExt {
			updatedExtFiles = slices.Clone(ext.externalFiles)
		}
	}
	m.mu.Unlock()
	if wsRoot != "" {
		if entries, listErr := m.fs.ListDir(ctx, wsRoot, spanfs.DefaultListDirOptions()); listErr == nil {
			m.mu.Lock()
			m.chrome.tree = entries
			_, _ = m.rebuildTreeRowsLocked()
			m.mu.Unlock()
		}
	} else if isExt {
		entries := buildExternalDirEntries(updatedExtFiles)
		m.mu.Lock()
		if ext := m.spaces[SpaceExternalID]; ext != nil {
			ext.tree = entries
		}
		m.chrome.tree = entries
		_, _ = m.rebuildTreeRowsLocked()
		m.mu.Unlock()
	}

	m.migrateBookmarksOnRename(ctx, oldNorm, newNorm)
	m.RebuildWikiIndex(ctx)
	m.syncWatchTarget()
	m.syncSignalsOnly()
	return result, nil
}

func (m *WorkspaceModel) applyRenameEditsToFile(
	ctx context.Context,
	g *wiki.Graph,
	origDocPath string,
	currentPath string,
	oldNorm string,
	newNorm string,
) (int, bool) {
	m.mu.Lock()
	sess := m.tabs.sessions[currentPath]
	isActive := sess != nil && m.tabs.active == currentPath
	m.mu.Unlock()

	if sess != nil {
		src := sess.EditSource()
		byteEdits := g.PlanRenameFileEdits(origDocPath, src, oldNorm, newNorm)
		if len(byteEdits) == 0 {
			return 0, false
		}
		edEdits := make([]editor.Edit, len(byteEdits))
		for i, be := range byteEdits {
			edEdits[i] = editor.Edit{Start: be.Start, End: be.End, Text: be.Replacement}
		}
		if !sess.ApplyEdits(edEdits) {
			return 0, false
		}
		return len(edEdits), isActive
	}

	raw, ending, normPath, err := m.fs.ReadDocument(ctx, currentPath)
	if err != nil {
		return 0, false
	}
	byteEdits := g.PlanRenameFileEdits(origDocPath, raw, oldNorm, newNorm)
	if len(byteEdits) == 0 {
		return 0, false
	}
	updated := wiki.ApplyByteEdits(raw, byteEdits)
	if err := m.fs.WriteDocument(ctx, normPath, updated, ending); err != nil {
		m.RecordError(err.Error())
		return 0, false
	}
	m.mu.Lock()
	if m.lastSavedDisk == nil {
		m.lastSavedDisk = make(map[string]savedDiskRecord)
	}
	m.lastSavedDisk[normPath] = savedDiskRecord{content: updated, savedAt: time.Now()}
	m.mu.Unlock()
	return len(byteEdits), false
}

func collectMarkdownPaths(entries []spanfs.DirEntry, out *[]string, limit int) {
	for _, entry := range entries {
		if len(*out) >= limit {
			return
		}
		if entry.IsDir {
			collectMarkdownPaths(entry.Children, out, limit)
			continue
		}
		lower := strings.ToLower(entry.Name)
		if strings.HasSuffix(lower, ".md") || strings.HasSuffix(lower, ".markdown") {
			*out = append(*out, entry.Path)
		}
	}
}
