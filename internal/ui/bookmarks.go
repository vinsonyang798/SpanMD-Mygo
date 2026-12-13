package ui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"unicode/utf8"

	spanfs "spanmd/internal/fs"
)

const (
	BookmarkStoreVersion     = 1
	maxBookmarkExcerptRunes  = 80
)

type BookmarkStore struct {
	Version   int        `json:"version"`
	Bookmarks []Bookmark `json:"bookmarks"`
}

type Bookmark struct {
	ID      string `json:"id"`
	DocPath string `json:"doc_path"`
	Line    int    `json:"line"` // 1-based line number
	Excerpt string `json:"excerpt"`
	Note    string `json:"note,omitempty"`
}

// NormalizeBookmarkExcerpt collapses whitespace on a line and caps length at 80 runes.
func NormalizeBookmarkExcerpt(line string) string {
	fields := strings.Fields(strings.TrimSpace(line))
	if len(fields) == 0 {
		return ""
	}
	collapsed := strings.Join(fields, " ")
	runes := 0
	for i := range collapsed {
		if runes == maxBookmarkExcerptRunes {
			return strings.Clone(collapsed[:i])
		}
		runes++
	}
	return strings.Clone(collapsed)
}

func lineTextAt1Based(src string, line1 int) string {
	if line1 <= 1 {
		if nl := strings.IndexByte(src, '\n'); nl >= 0 {
			return strings.TrimSuffix(src[:nl], "\r")
		}
		return strings.TrimSuffix(src, "\r")
	}
	cur := 1
	pos := 0
	for pos < len(src) && cur < line1 {
		nl := strings.IndexByte(src[pos:], '\n')
		if nl < 0 {
			return ""
		}
		pos += nl + 1
		cur++
	}
	if cur != line1 {
		return ""
	}
	nl := strings.IndexByte(src[pos:], '\n')
	if nl < 0 {
		return strings.TrimSuffix(src[pos:], "\r")
	}
	return strings.TrimSuffix(src[pos:pos+nl], "\r")
}

func (m *WorkspaceModel) normalizeBookmarkPath(ctx context.Context, raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed == WelcomeFileName {
		return trimmed
	}
	if m.fs != nil {
		if n := m.fs.NormalizePath(ctx, trimmed); n != "" {
			return n
		}
	}
	return trimmed
}

func (m *WorkspaceModel) SetBookmarkStorePath(rawPath string) {
	norm := strings.TrimSpace(rawPath)
	if norm != "" && m.fs != nil {
		if n := m.fs.NormalizePath(context.Background(), norm); n != "" {
			norm = n
		}
	}
	m.mu.Lock()
	m.bookmarkStorePath = norm
	m.mu.Unlock()
}

func (m *WorkspaceModel) SaveBookmarks(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if m.fs == nil {
		return fmt.Errorf("workspace filesystem unavailable")
	}
	m.mu.Lock()
	storePath := m.bookmarkStorePath
	if storePath == "" {
		m.mu.Unlock()
		return fmt.Errorf("bookmark store path not configured")
	}
	store := BookmarkStore{
		Version:   BookmarkStoreVersion,
		Bookmarks: append([]Bookmark(nil), m.bookmarks...),
	}
	m.mu.Unlock()

	data, err := json.MarshalIndent(store, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	return m.fs.WriteBytes(ctx, storePath, data)
}

func (m *WorkspaceModel) persistBookmarksIfEnabled(ctx context.Context) error {
	m.mu.Lock()
	hasStore := m.bookmarkStorePath != ""
	m.mu.Unlock()
	if !hasStore {
		return nil
	}
	return m.SaveBookmarks(ctx)
}

func (m *WorkspaceModel) LoadBookmarks(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if m.fs == nil {
		return fmt.Errorf("workspace filesystem unavailable")
	}
	m.mu.Lock()
	storePath := m.bookmarkStorePath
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
	var store BookmarkStore
	if uerr := json.Unmarshal(raw, &store); uerr != nil {
		return fmt.Errorf("parse bookmarks sidecar: %w", uerr)
	}

	normalized := make([]Bookmark, 0, len(store.Bookmarks))
	maxSeq := uint64(0)
	seenID := make(map[string]bool, len(store.Bookmarks))
	for _, b := range store.Bookmarks {
		b.DocPath = m.normalizeBookmarkPath(ctx, b.DocPath)
		if b.DocPath == "" || b.Line < 1 {
			continue
		}
		if b.ID == "" || seenID[b.ID] {
			maxSeq++
			b.ID = fmt.Sprintf("bm-%d", maxSeq)
		}
		seenID[b.ID] = true
		if strings.HasPrefix(b.ID, "bm-") {
			var n uint64
			if _, serr := fmt.Sscanf(b.ID, "bm-%d", &n); serr == nil && n > maxSeq {
				maxSeq = n
			}
		}
		b.Excerpt = NormalizeBookmarkExcerpt(b.Excerpt)
		normalized = append(normalized, b)
	}
	sortBookmarksDeterministic(normalized)

	m.mu.Lock()
	if maxSeq > m.bookmarkSeq {
		m.bookmarkSeq = maxSeq
	}
	m.bookmarks = normalized
	if sess := m.activeSessionLocked(); sess != nil {
		m.rebindBookmarksLocked(sess.FilePath, sess.EditSource())
	}
	m.bookmarkRev.Add(1)
	sigSnap, title, titleCb := m.collectSignalsAndSnapshotLocked()
	m.mu.Unlock()

	m.applySignals(sigSnap)
	if titleCb != nil {
		titleCb(title)
	}
	return nil
}

func sortBookmarksDeterministic(list []Bookmark) {
	sort.Slice(list, func(i, j int) bool {
		if list[i].DocPath != list[j].DocPath {
			return list[i].DocPath < list[j].DocPath
		}
		if list[i].Line != list[j].Line {
			return list[i].Line < list[j].Line
		}
		return list[i].ID < list[j].ID
	})
}

func (m *WorkspaceModel) rebindBookmarksLocked(docPath, text string) bool {
	if docPath == "" || len(m.bookmarks) == 0 {
		return false
	}
	hasForDoc := false
	for _, b := range m.bookmarks {
		if b.DocPath == docPath {
			hasForDoc = true
			break
		}
	}
	if !hasForDoc {
		return false
	}

	normalizedText := strings.ReplaceAll(text, "\r\n", "\n")
	lines := strings.Split(normalizedText, "\n")
	if len(lines) == 0 {
		return false
	}

	changed := false
	for i := range m.bookmarks {
		b := &m.bookmarks[i]
		if b.DocPath != docPath {
			continue
		}
		if b.Line >= 1 && b.Line <= len(lines) {
			curExcerpt := NormalizeBookmarkExcerpt(lines[b.Line-1])
			if b.Excerpt == "" || curExcerpt == b.Excerpt {
				continue
			}
		}
		if b.Excerpt == "" {
			clamped := max(1, min(b.Line, len(lines)))
			if clamped != b.Line {
				b.Line = clamped
				changed = true
			}
			continue
		}
		bestLine := 0
		bestDist := len(lines) + 1
		for idx, rawLine := range lines {
			if NormalizeBookmarkExcerpt(rawLine) != b.Excerpt {
				continue
			}
			candLine := idx + 1
			dist := candLine - b.Line
			if dist < 0 {
				dist = -dist
			}
			if dist < bestDist {
				bestDist = dist
				bestLine = candLine
			}
		}
		if bestLine > 0 && bestLine != b.Line {
			b.Line = bestLine
			changed = true
		}
	}
	if changed {
		sortBookmarksDeterministic(m.bookmarks)
		m.bookmarkRev.Add(1)
	}
	return changed
}

func (m *WorkspaceModel) RebindBookmarksForText(docPath, text string) bool {
	norm := m.normalizeBookmarkPath(context.Background(), docPath)
	m.mu.Lock()
	changed := m.rebindBookmarksLocked(norm, text)
	if !changed {
		m.mu.Unlock()
		return false
	}
	sigSnap, title, titleCb := m.collectSignalsAndSnapshotLocked()
	m.mu.Unlock()

	m.applySignals(sigSnap)
	if titleCb != nil {
		titleCb(title)
	}
	return true
}

func (m *WorkspaceModel) ToggleBookmarkAtCursor(ctx context.Context) (Bookmark, bool, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	_, _, sel, hasCursor := m.readActiveCursorOutsideLock()

	rawActive := m.activeDocPath()
	normDoc := m.normalizeBookmarkPath(ctx, rawActive)

	m.mu.Lock()
	sess := m.activeSessionLocked()
	if sess == nil {
		m.mu.Unlock()
		return Bookmark{}, false, fmt.Errorf("no active document")
	}
	if normDoc == "" {
		normDoc = sess.FilePath
	}
	src := sess.EditSource()
	head := 0
	if hasCursor {
		head = sess.ClampByte(sel.Head)
	}
	line1 := strings.Count(src[:head], "\n") + 1
	excerpt := NormalizeBookmarkExcerpt(lineTextAt1Based(src, line1))

	for i, existing := range m.bookmarks {
		if existing.DocPath == normDoc && existing.Line == line1 {
			m.bookmarks = append(m.bookmarks[:i], m.bookmarks[i+1:]...)
			m.bookmarkRev.Add(1)
			sigSnap, title, titleCb := m.collectSignalsAndSnapshotLocked()
			m.mu.Unlock()

			m.applySignals(sigSnap)
			if titleCb != nil {
				titleCb(title)
			}
			_ = m.persistBookmarksIfEnabled(ctx)
			return existing, false, nil
		}
	}

	m.bookmarkSeq++
	bm := Bookmark{
		ID:      fmt.Sprintf("bm-%d", m.bookmarkSeq),
		DocPath: normDoc,
		Line:    line1,
		Excerpt: excerpt,
	}
	m.bookmarks = append(m.bookmarks, bm)
	sortBookmarksDeterministic(m.bookmarks)
	m.bookmarkRev.Add(1)
	sigSnap, title, titleCb := m.collectSignalsAndSnapshotLocked()
	m.mu.Unlock()

	m.applySignals(sigSnap)
	if titleCb != nil {
		titleCb(title)
	}
	_ = m.persistBookmarksIfEnabled(ctx)
	return bm, true, nil
}

func (m *WorkspaceModel) RemoveBookmark(ctx context.Context, id string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	trimmed := strings.TrimSpace(id)
	if trimmed == "" {
		return fmt.Errorf("bookmark id required")
	}
	m.mu.Lock()
	foundIdx := -1
	for i, b := range m.bookmarks {
		if b.ID == trimmed {
			foundIdx = i
			break
		}
	}
	if foundIdx < 0 {
		m.mu.Unlock()
		return fmt.Errorf("bookmark %q not found", id)
	}
	m.bookmarks = append(m.bookmarks[:foundIdx], m.bookmarks[foundIdx+1:]...)
	m.bookmarkRev.Add(1)
	sigSnap, title, titleCb := m.collectSignalsAndSnapshotLocked()
	m.mu.Unlock()

	m.applySignals(sigSnap)
	if titleCb != nil {
		titleCb(title)
	}
	_ = m.persistBookmarksIfEnabled(ctx)
	return nil
}

func (m *WorkspaceModel) JumpToBookmark(ctx context.Context, id string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	trimmed := strings.TrimSpace(id)
	if trimmed == "" {
		return fmt.Errorf("bookmark id required")
	}
	m.mu.Lock()
	var target Bookmark
	found := false
	for _, b := range m.bookmarks {
		if b.ID == trimmed {
			target = b
			found = true
			break
		}
	}
	m.mu.Unlock()
	if !found {
		return fmt.Errorf("bookmark %q not found", id)
	}

	normTarget := m.normalizeBookmarkPath(ctx, target.DocPath)
	normActive := m.normalizeBookmarkPath(ctx, m.activeDocPath())
	if normTarget != "" && normTarget != WelcomeFileName && normTarget != normActive {
		if err := m.OpenPath(ctx, normTarget); err != nil {
			return err
		}
	}

	m.mu.Lock()
	sess := m.activeSessionLocked()
	rebound := false
	targetLine := target.Line
	if sess != nil {
		src := sess.EditSource()
		rebound = m.rebindBookmarksLocked(normTarget, src)
		lineCount := strings.Count(src, "\n") + 1
		for _, b := range m.bookmarks {
			if b.ID == target.ID {
				targetLine = b.Line
				break
			}
		}
		targetLine = max(1, min(targetLine, lineCount))
	}
	var sigSnap signalSnapshot
	var title string
	var titleCb func(string)
	if rebound {
		sigSnap, title, titleCb = m.collectSignalsAndSnapshotLocked()
	}
	m.mu.Unlock()

	if rebound {
		m.applySignals(sigSnap)
		if titleCb != nil {
			titleCb(title)
		}
		_ = m.persistBookmarksIfEnabled(ctx)
	}
	if targetLine < 1 {
		targetLine = 1
	}
	m.JumpToLine(targetLine - 1)
	return nil
}

func (m *WorkspaceModel) ActiveDocBookmarks() []Bookmark {
	normDoc := m.normalizeBookmarkPath(context.Background(), m.activeDocPath())
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.bookmarks) == 0 || normDoc == "" {
		return nil
	}
	var out []Bookmark
	for _, b := range m.bookmarks {
		if b.DocPath == normDoc {
			out = append(out, b)
		}
	}
	return out
}

func (m *WorkspaceModel) AllBookmarks() []Bookmark {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.bookmarks) == 0 {
		return nil
	}
	out := make([]Bookmark, len(m.bookmarks))
	copy(out, m.bookmarks)
	return out
}

func (m *WorkspaceModel) BookmarkListItems() []previewBlockItem {
	bms := m.ActiveDocBookmarks()
	if len(bms) == 0 {
		return nil
	}
	items := make([]previewBlockItem, len(bms))
	for i, b := range bms {
		label := fmt.Sprintf("★ L%d", b.Line)
		if b.Excerpt != "" {
			snippet := b.Excerpt
			if utf8.RuneCountInString(snippet) > 36 {
				runes := 0
				for pos := range snippet {
					if runes == 36 {
						snippet = snippet[:pos] + "…"
						break
					}
					runes++
				}
			}
			label = fmt.Sprintf("★ L%d · %s", b.Line, snippet)
		}
		items[i] = previewBlockItem{
			Index: i,
			Level: b.Line,
			Text:  label,
			Path:  b.ID,
		}
	}
	return items
}

func (m *WorkspaceModel) migrateBookmarksOnRename(ctx context.Context, oldNorm, newNorm string) {
	if oldNorm == "" || newNorm == "" || oldNorm == newNorm {
		return
	}
	m.mu.Lock()
	changed := false
	for i := range m.bookmarks {
		if m.bookmarks[i].DocPath == oldNorm {
			m.bookmarks[i].DocPath = newNorm
			changed = true
		}
	}
	if changed {
		sortBookmarksDeterministic(m.bookmarks)
		m.bookmarkRev.Add(1)
	}
	m.mu.Unlock()
	if changed {
		_ = m.persistBookmarksIfEnabled(ctx)
	}
}
