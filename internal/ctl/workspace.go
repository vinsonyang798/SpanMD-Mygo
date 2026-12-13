package ctl

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"spanmd/internal/automation"
	spanfs "spanmd/internal/fs"
)

const DefaultRequestTimeout = 10 * time.Second

type SpaceConfig struct {
	Root    string
	Sock    string
	FS      spanfs.WorkspaceFs
	Timeout time.Duration
}

type Space struct {
	root    string
	sock    string
	fs      spanfs.WorkspaceFs
	timeout time.Duration
}

func NewSpace(cfg SpaceConfig) *Space {
	fsys := cfg.FS
	if fsys == nil {
		fsys = spanfs.NewDefaultFs()
	}
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = DefaultRequestTimeout
	}
	return &Space{
		root:    strings.TrimSpace(cfg.Root),
		sock:    strings.TrimSpace(cfg.Sock),
		fs:      fsys,
		timeout: timeout,
	}
}

func (s *Space) withTimeout(ctx context.Context) (context.Context, context.CancelFunc) {
	if ctx == nil {
		ctx = context.Background()
	}
	if _, hasDeadline := ctx.Deadline(); hasDeadline {
		return ctx, func() {}
	}
	return context.WithTimeout(ctx, s.timeout)
}

// sendLive transmits an IPC request when a socket is configured. It returns
// connected=false ONLY on pre-connect DialError; once a connection succeeds,
// errors never fall back silently to disk I/O (anti-split-brain).
func (s *Space) sendLive(ctx context.Context, req automation.Request) (json.RawMessage, bool, error) {
	if s.sock == "" {
		return nil, false, nil
	}
	rctx, cancel := s.withTimeout(ctx)
	defer cancel()

	resp, err := automation.SendRequest(rctx, s.sock, req)
	if err != nil {
		if automation.IsDialError(err) {
			return nil, false, nil
		}
		return nil, true, err
	}
	if resp.Status != automation.StatusOK {
		msg := strings.TrimSpace(resp.Message)
		if msg == "" {
			msg = "GUI automation command failed"
		}
		return nil, true, errors.New(msg)
	}
	return resp.Data, true, nil
}

func (s *Space) dispatchLive(ctx context.Context, action string) (json.RawMessage, bool, error) {
	return s.sendLive(ctx, automation.Request{
		Cmd:    automation.CmdDispatchAction,
		Action: action,
	})
}

func (s *Space) effectiveRoot(ctx context.Context) (string, error) {
	if s.root != "" {
		norm := s.fs.NormalizePath(ctx, s.root)
		if norm != "" {
			return norm, nil
		}
		return filepath.Clean(s.root), nil
	}
	if data, connected, err := s.dispatchLive(ctx, "workspace.info"); connected {
		if err != nil {
			return "", err
		}
		var info struct {
			WorkspaceRoot string `json:"workspace_root"`
			ActiveFile    string `json:"active_file"`
		}
		if json.Unmarshal(data, &info) == nil {
			if strings.TrimSpace(info.WorkspaceRoot) != "" {
				return s.fs.NormalizePath(ctx, info.WorkspaceRoot), nil
			}
			if strings.TrimSpace(info.ActiveFile) != "" && info.ActiveFile != "Welcome.md" {
				return filepath.Dir(s.fs.NormalizePath(ctx, info.ActiveFile)), nil
			}
		}
	}
	cwd, err := os.Getwd()
	if err != nil {
		return "", fmt.Errorf("resolve working directory: %w", err)
	}
	return s.fs.NormalizePath(ctx, cwd), nil
}

// ResolveWithinRoot resolves target inside root and blocks traversal or symlink escape.
func (s *Space) ResolveWithinRoot(ctx context.Context, target string) (absPath, relPath, root string, err error) {
	root, err = s.effectiveRoot(ctx)
	if err != nil {
		return "", "", "", err
	}
	trimmed := strings.TrimSpace(target)
	if trimmed == "" {
		return "", "", root, errors.New("path must be non-empty")
	}
	candidate := trimmed
	if !filepath.IsAbs(candidate) {
		candidate = filepath.Join(root, candidate)
	}
	normCand := s.fs.NormalizePath(ctx, candidate)
	if normCand == "" {
		normCand = filepath.Clean(candidate)
	}
	rel, err := filepath.Rel(root, normCand)
	if err != nil || isEscapingRel(rel) {
		return "", "", root, fmt.Errorf("path %q escapes workspace root %q", target, root)
	}

	resolvedRoot := evalSymlinksOrAncestor(root)
	resolvedCand := evalSymlinksOrAncestor(normCand)
	if resolvedRoot != "" && resolvedCand != "" {
		realRel, relErr := filepath.Rel(resolvedRoot, resolvedCand)
		if relErr != nil || isEscapingRel(realRel) {
			return "", "", root, fmt.Errorf("path %q resolves outside workspace root %q", target, root)
		}
	}
	return normCand, filepath.ToSlash(rel), root, nil
}

func isEscapingRel(rel string) bool {
	return rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel)
}

func evalSymlinksOrAncestor(p string) string {
	clean := filepath.Clean(p)
	if resolved, err := filepath.EvalSymlinks(clean); err == nil {
		return resolved
	}
	cur := clean
	var tail []string
	for {
		parent := filepath.Dir(cur)
		if parent == cur {
			return ""
		}
		tail = append(tail, filepath.Base(cur))
		if resolvedParent, err := filepath.EvalSymlinks(parent); err == nil {
			parts := []string{resolvedParent}
			for i := len(tail) - 1; i >= 0; i-- {
				parts = append(parts, tail[i])
			}
			return filepath.Join(parts...)
		}
		cur = parent
	}
}

func (s *Space) Info(ctx context.Context) (map[string]any, error) {
	root, err := s.effectiveRoot(ctx)
	if err != nil {
		return nil, err
	}
	if data, connected, err := s.dispatchLive(ctx, "workspace.info"); connected {
		if err != nil {
			return nil, err
		}
		var out map[string]any
		if err := json.Unmarshal(data, &out); err != nil {
			return nil, fmt.Errorf("decode workspace.info: %w", err)
		}
		out["gui_connected"] = true
		if r, _ := out["workspace_root"].(string); strings.TrimSpace(r) == "" {
			out["workspace_root"] = root
		}
		return out, nil
	}
	return map[string]any{
		"workspace_root": root,
		"gui_connected":  false,
		"active_file":    "",
		"editor_mode":    "headless",
		"open_tabs":      []string{},
		"open_docs":      []any{},
	}, nil
}

type FileItem struct {
	Path    string `json:"path"`
	RelPath string `json:"rel_path"`
}

func (s *Space) ListFiles(ctx context.Context, prefix, glob string, limit int) (map[string]any, error) {
	root, err := s.effectiveRoot(ctx)
	if err != nil {
		return nil, err
	}
	if limit <= 0 {
		limit = 200
	}
	if limit > 1000 {
		limit = 1000
	}

	opts := spanfs.DefaultListDirOptions()
	opts.MaxEntries = 5000
	entries, err := s.fs.ListDir(ctx, root, opts)
	if err != nil {
		return nil, err
	}

	prefixSlash := filepath.ToSlash(strings.TrimPrefix(strings.TrimSpace(prefix), "./"))
	globTrim := strings.TrimSpace(glob)
	var files []FileItem
	var walk func(list []spanfs.DirEntry)
	walk = func(list []spanfs.DirEntry) {
		for _, e := range list {
			if e.IsDir {
				walk(e.Children)
				continue
			}
			rel, relErr := filepath.Rel(root, e.Path)
			if relErr != nil || isEscapingRel(rel) {
				continue
			}
			relSlash := filepath.ToSlash(rel)
			if prefixSlash != "" && !strings.HasPrefix(relSlash, prefixSlash) {
				continue
			}
			if globTrim != "" {
				okFull, _ := filepath.Match(globTrim, relSlash)
				okBase, _ := filepath.Match(globTrim, filepath.Base(relSlash))
				if !okFull && !okBase {
					continue
				}
			}
			files = append(files, FileItem{
				Path:    e.Path,
				RelPath: relSlash,
			})
		}
	}
	walk(entries)
	sort.Slice(files, func(i, j int) bool {
		return files[i].RelPath < files[j].RelPath
	})
	truncated := len(files) > limit
	if truncated {
		files = files[:limit]
	}
	return map[string]any{
		"workspace_root": root,
		"count":          len(files),
		"truncated":      truncated,
		"files":          files,
	}, nil
}

type liveDocPayload struct {
	Path          string        `json:"path"`
	WorkspaceRoot string        `json:"workspace_root"`
	IsOpen        bool          `json:"is_open"`
	Dirty         bool          `json:"dirty"`
	MissingOnDisk bool          `json:"missing_on_disk"`
	LineEnding    string        `json:"line_ending"`
	Content       string        `json:"content"`
	SHA256        string        `json:"sha256"`
	LineCount     int           `json:"line_count"`
	Outline       []OutlineItem `json:"outline"`
}

func (s *Space) fetchLiveDoc(ctx context.Context, absPath string) (*liveDocPayload, bool, error) {
	action := "doc.read"
	if strings.TrimSpace(absPath) != "" {
		action = "doc.read:" + absPath
	}
	data, connected, err := s.dispatchLive(ctx, action)
	if !connected || err != nil {
		return nil, connected, err
	}
	var payload liveDocPayload
	if err := json.Unmarshal(data, &payload); err != nil {
		return nil, true, fmt.Errorf("decode doc.read response: %w", err)
	}
	return &payload, true, nil
}

func (s *Space) readRawOrLive(ctx context.Context, rawPath string) (absPath, relPath, root, content string, dirty bool, ending spanfs.LineEnding, sha string, source string, err error) {
	trimmed := strings.TrimSpace(rawPath)
	if trimmed == "" {
		live, connected, liveErr := s.fetchLiveDoc(ctx, "")
		if liveErr != nil {
			return "", "", "", "", false, "", "", "", liveErr
		}
		if !connected || live == nil || !live.IsOpen || live.Path == "" {
			return "", "", "", "", false, "", "", "", errors.New("path is required when no live GUI document is open")
		}
		root = live.WorkspaceRoot
		if root == "" {
			root = filepath.Dir(live.Path)
		}
		rel := live.Path
		if r, rErr := filepath.Rel(root, live.Path); rErr == nil && !isEscapingRel(r) {
			rel = filepath.ToSlash(r)
		}
		return live.Path, rel, root, live.Content, live.Dirty, spanfs.LineEnding(live.LineEnding), live.SHA256, "gui", nil
	}

	absPath, relPath, root, err = s.ResolveWithinRoot(ctx, trimmed)
	if err != nil {
		return "", "", root, "", false, "", "", "", err
	}
	live, connected, liveErr := s.fetchLiveDoc(ctx, absPath)
	if liveErr != nil {
		return absPath, relPath, root, "", false, "", "", "", liveErr
	}
	if connected && live != nil && live.IsOpen {
		return absPath, relPath, root, live.Content, live.Dirty, spanfs.LineEnding(live.LineEnding), live.SHA256, "gui", nil
	}

	diskContent, diskEnding, normPath, readErr := s.fs.ReadDocument(ctx, absPath)
	if readErr != nil {
		return absPath, relPath, root, "", false, "", "", "", readErr
	}
	if normPath != "" {
		absPath = normPath
	}
	normContent := NormalizeLF(diskContent)
	return absPath, relPath, root, normContent, false, diskEnding, SHA256Hex(normContent), "disk", nil
}

func (s *Space) ReadDocument(ctx context.Context, path string, startLine, endLine, maxLines, maxChars int) (map[string]any, error) {
	absPath, relPath, _, content, dirty, ending, sha, source, err := s.readRawOrLive(ctx, path)
	if err != nil {
		return nil, err
	}
	if maxLines <= 0 {
		maxLines = 200
	}
	if maxChars <= 0 {
		maxChars = DefaultMaxReadChars
	}
	sliced, totalLines, actualStart, actualEnd, truncated := SliceLines(content, startLine, endLine, maxLines, maxChars)
	return map[string]any{
		"path":        absPath,
		"rel_path":    relPath,
		"source":      source,
		"dirty":       dirty,
		"line_ending": string(ending),
		"sha256":      sha,
		"total_lines": totalLines,
		"start_line":  actualStart,
		"end_line":    actualEnd,
		"truncated":   truncated,
		"content":     sliced,
		"outline":     ExtractOutline(content),
	}, nil
}

func (s *Space) GetOutline(ctx context.Context, path string) (map[string]any, error) {
	absPath, relPath, _, content, _, _, sha, source, err := s.readRawOrLive(ctx, path)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"path":     absPath,
		"rel_path": relPath,
		"source":   source,
		"sha256":   sha,
		"outline":  ExtractOutline(content),
	}, nil
}

func (s *Space) ReadSection(ctx context.Context, path, heading string, maxChars int) (map[string]any, error) {
	absPath, relPath, _, content, dirty, ending, sha, source, err := s.readRawOrLive(ctx, path)
	if err != nil {
		return nil, err
	}
	item, text, trunc, err := ExtractSection(content, heading, maxChars)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"path":        absPath,
		"rel_path":    relPath,
		"source":      source,
		"dirty":       dirty,
		"line_ending": string(ending),
		"sha256":      sha,
		"heading":     item,
		"truncated":   trunc,
		"content":     text,
	}, nil
}

func isSearchableDocExt(p string) bool {
	switch strings.ToLower(filepath.Ext(p)) {
	case ".md", ".markdown", ".mdx", ".txt":
		return true
	default:
		return false
	}
}

func (s *Space) Search(ctx context.Context, query string, limit int) (map[string]any, error) {
	trimmed := strings.TrimSpace(query)
	if trimmed == "" {
		return nil, errors.New("search query must be non-empty")
	}
	root, err := s.effectiveRoot(ctx)
	if err != nil {
		return nil, err
	}

	openOverlays := make(map[string]SearchDoc)
	if infoData, connected, infoErr := s.dispatchLive(ctx, "workspace.info"); connected {
		if infoErr != nil {
			return nil, infoErr
		}
		var info struct {
			OpenDocs []struct {
				Path  string `json:"path"`
				Dirty bool   `json:"dirty"`
			} `json:"open_docs"`
		}
		if json.Unmarshal(infoData, &info) == nil {
			for _, od := range info.OpenDocs {
				if od.Path == "" {
					continue
				}
				if live, _, liveErr := s.fetchLiveDoc(ctx, od.Path); liveErr == nil && live != nil && live.IsOpen {
					rel := od.Path
					if r, rErr := filepath.Rel(root, od.Path); rErr == nil && !isEscapingRel(r) {
						rel = filepath.ToSlash(r)
					}
					openOverlays[od.Path] = SearchDoc{
						Path:    rel,
						Content: live.Content,
						Dirty:   live.Dirty,
					}
				}
			}
		}
	}

	listRes, err := s.ListFiles(ctx, "", "", 1000)
	if err != nil {
		return nil, err
	}
	files, _ := listRes["files"].([]FileItem)
	docs := make([]SearchDoc, 0, len(files)+len(openOverlays))
	seen := make(map[string]bool, len(files)+len(openOverlays))
	for _, f := range files {
		if !isSearchableDocExt(f.Path) {
			continue
		}
		if overlay, ok := openOverlays[f.Path]; ok {
			docs = append(docs, overlay)
			seen[f.Path] = true
			continue
		}
		raw, _, _, readErr := s.fs.ReadDocument(ctx, f.Path)
		if readErr != nil {
			continue
		}
		docs = append(docs, SearchDoc{
			Path:    f.RelPath,
			Content: NormalizeLF(raw),
		})
		seen[f.Path] = true
	}
	for absP, overlay := range openOverlays {
		if !seen[absP] {
			docs = append(docs, overlay)
		}
	}

	hits := SearchWorkspace(docs, trimmed, limit)
	if hits == nil {
		hits = []SearchHit{}
	}
	return map[string]any{
		"workspace_root": root,
		"query":          trimmed,
		"searched_docs":  len(docs),
		"count":          len(hits),
		"hits":           hits,
	}, nil
}

func (s *Space) ReplaceText(ctx context.Context, path, expectedSHA, oldText, newText string, replaceAll bool) (map[string]any, error) {
	if oldText == "" {
		return nil, errors.New("old_text must be non-empty")
	}
	absPath, relPath, _, err := s.ResolveWithinRoot(ctx, path)
	if err != nil {
		return nil, err
	}

	live, connected, liveErr := s.fetchLiveDoc(ctx, absPath)
	if liveErr != nil {
		return nil, liveErr
	}
	if connected && live != nil && live.IsOpen {
		reqPayload, _ := json.Marshal(struct {
			Path           string `json:"path"`
			ExpectedSHA256 string `json:"expected_sha256,omitempty"`
			OldText        string `json:"old_text"`
			NewText        string `json:"new_text"`
			ReplaceAll     bool   `json:"replace_all,omitempty"`
		}{
			Path:           absPath,
			ExpectedSHA256: expectedSHA,
			OldText:        oldText,
			NewText:        newText,
			ReplaceAll:     replaceAll,
		})
		data, _, err := s.dispatchLive(ctx, "doc.apply_edit:"+string(reqPayload))
		if err != nil {
			return nil, err
		}
		var out map[string]any
		_ = json.Unmarshal(data, &out)
		if out == nil {
			out = map[string]any{}
		}
		out["rel_path"] = relPath
		out["target"] = "gui"
		return out, nil
	}

	diskRaw, diskEnding, _, readErr := s.fs.ReadDocument(ctx, absPath)
	if readErr != nil {
		return nil, readErr
	}
	normSrc := NormalizeLF(diskRaw)
	prevSHA := SHA256Hex(normSrc)
	if exp := strings.TrimSpace(expectedSHA); exp != "" && !strings.EqualFold(exp, prevSHA) {
		return nil, fmt.Errorf("expected_sha256 mismatch: expected %s, actual %s", exp, prevSHA)
	}

	updatedRaw, count, err := replacePreservingMixed(diskRaw, diskEnding, oldText, newText, replaceAll)
	if err != nil {
		return nil, err
	}
	if writeErr := s.fs.WriteDocument(ctx, absPath, updatedRaw, diskEnding); writeErr != nil {
		return nil, writeErr
	}
	afterNorm := NormalizeLF(updatedRaw)
	return map[string]any{
		"path":         absPath,
		"rel_path":     relPath,
		"target":       "disk",
		"prev_sha256":  prevSHA,
		"sha256":       SHA256Hex(afterNorm),
		"line_count":   CountLinesLF(afterNorm),
		"replacements": count,
		"dirty":        false,
		"line_ending":  string(diskEnding),
	}, nil
}

func (s *Space) ReplaceLines(ctx context.Context, path, expectedSHA string, startLine, endLine int, newText string) (map[string]any, error) {
	if startLine <= 0 {
		return nil, errors.New("start_line must be >= 1")
	}
	absPath, relPath, _, err := s.ResolveWithinRoot(ctx, path)
	if err != nil {
		return nil, err
	}

	live, connected, liveErr := s.fetchLiveDoc(ctx, absPath)
	if liveErr != nil {
		return nil, liveErr
	}
	if connected && live != nil && live.IsOpen {
		reqPayload, _ := json.Marshal(struct {
			Path           string `json:"path"`
			ExpectedSHA256 string `json:"expected_sha256,omitempty"`
			StartLine      int    `json:"start_line"`
			EndLine        int    `json:"end_line,omitempty"`
			NewText        string `json:"new_text"`
		}{
			Path:           absPath,
			ExpectedSHA256: expectedSHA,
			StartLine:      startLine,
			EndLine:        endLine,
			NewText:        newText,
		})
		data, _, err := s.dispatchLive(ctx, "doc.apply_edit:"+string(reqPayload))
		if err != nil {
			return nil, err
		}
		var out map[string]any
		_ = json.Unmarshal(data, &out)
		if out == nil {
			out = map[string]any{}
		}
		out["rel_path"] = relPath
		out["target"] = "gui"
		return out, nil
	}

	diskRaw, diskEnding, _, readErr := s.fs.ReadDocument(ctx, absPath)
	if readErr != nil {
		return nil, readErr
	}
	normSrc := NormalizeLF(diskRaw)
	prevSHA := SHA256Hex(normSrc)
	if exp := strings.TrimSpace(expectedSHA); exp != "" && !strings.EqualFold(exp, prevSHA) {
		return nil, fmt.Errorf("expected_sha256 mismatch: expected %s, actual %s", exp, prevSHA)
	}
	updatedRaw, err := replaceRawLines(diskRaw, diskEnding, startLine, endLine, newText)
	if err != nil {
		return nil, err
	}
	if writeErr := s.fs.WriteDocument(ctx, absPath, updatedRaw, diskEnding); writeErr != nil {
		return nil, writeErr
	}
	afterNorm := NormalizeLF(updatedRaw)
	return map[string]any{
		"path":         absPath,
		"rel_path":     relPath,
		"target":       "disk",
		"prev_sha256":  prevSHA,
		"sha256":       SHA256Hex(afterNorm),
		"line_count":   CountLinesLF(afterNorm),
		"replacements": 1,
		"dirty":        false,
		"line_ending":  string(diskEnding),
	}, nil
}

func (s *Space) CreateDocument(ctx context.Context, path, content string) (map[string]any, error) {
	absPath, relPath, _, err := s.ResolveWithinRoot(ctx, path)
	if err != nil {
		return nil, err
	}
	if _, _, metaErr := s.fs.Metadata(ctx, absPath); metaErr == nil {
		return nil, fmt.Errorf("document %q already exists (use replace_text or replace_lines)", relPath)
	}
	norm := NormalizeLF(content)
	if writeErr := s.fs.WriteDocument(ctx, absPath, norm, spanfs.LineEndingLF); writeErr != nil {
		return nil, writeErr
	}
	return map[string]any{
		"path":        absPath,
		"rel_path":    relPath,
		"sha256":      SHA256Hex(norm),
		"line_count":  CountLinesLF(norm),
		"line_ending": string(spanfs.LineEndingLF),
		"created":     true,
	}, nil
}

func replacePreservingMixed(raw string, ending spanfs.LineEnding, oldText, newText string, replaceAll bool) (string, int, error) {
	if ending != spanfs.LineEndingMixed {
		normSrc := NormalizeLF(raw)
		oldLF := NormalizeLF(oldText)
		newLF := NormalizeLF(newText)
		cnt := strings.Count(normSrc, oldLF)
		if cnt == 0 {
			return "", 0, errors.New("old_text not found in document")
		}
		if !replaceAll && cnt > 1 {
			return "", 0, fmt.Errorf("old_text matched %d times; set replace_all=true", cnt)
		}
		if replaceAll {
			return strings.ReplaceAll(normSrc, oldLF, newLF), cnt, nil
		}
		return strings.Replace(normSrc, oldLF, newLF, 1), 1, nil
	}

	// Mixed line endings: map LF offsets back to raw byte offsets so untouched CRLF/LF lines remain exact.
	normSrc := NormalizeLF(raw)
	oldLF := NormalizeLF(oldText)
	newLF := NormalizeLF(newText)
	offsets := findAllOccurrences(normSrc, oldLF)
	if len(offsets) == 0 {
		return "", 0, errors.New("old_text not found in document")
	}
	if !replaceAll && len(offsets) > 1 {
		return "", 0, fmt.Errorf("old_text matched %d times; set replace_all=true", len(offsets))
	}
	lfToRaw := buildLFToRawTable(raw)
	out := raw
	count := 0
	for i := len(offsets) - 1; i >= 0; i-- {
		sLF := offsets[i]
		eLF := sLF + len(oldLF)
		sRaw := lfToRaw[sLF]
		eRaw := lfToRaw[eLF]
		localRepl := applyLocalEndingHint(newLF, out[sRaw:eRaw], lineEndingAroundRaw(out, sRaw))
		out = out[:sRaw] + localRepl + out[eRaw:]
		count++
	}
	return out, count, nil
}

func replaceRawLines(raw string, ending spanfs.LineEnding, startLine, endLine int, newText string) (string, error) {
	type rawLine struct {
		start int
		end   int
		eol   string
	}
	var lines []rawLine
	pos := 0
	for pos <= len(raw) {
		nl := strings.IndexByte(raw[pos:], '\n')
		if nl < 0 {
			lines = append(lines, rawLine{start: pos, end: len(raw), eol: ""})
			break
		}
		end := pos + nl
		eol := "\n"
		if end > pos && raw[end-1] == '\r' {
			end--
			eol = "\r\n"
		}
		lines = append(lines, rawLine{start: pos, end: end, eol: eol})
		pos = pos + nl + 1
	}

	lc := len(lines)
	if endLine == 0 {
		endLine = startLine
	}
	if startLine < 1 || startLine > lc+1 || endLine < startLine-1 || endLine > lc || (startLine == lc+1 && endLine != lc) {
		return "", fmt.Errorf("line range %d..%d out of bounds (total lines %d)", startLine, endLine, lc)
	}
	normNew := NormalizeLF(newText)
	eolHint := "\n"
	if ending == spanfs.LineEndingCRLF {
		eolHint = "\r\n"
	} else if lc > 0 {
		idx := min(startLine-1, lc-1)
		if lines[idx].eol != "" {
			eolHint = lines[idx].eol
		} else if lc > 1 && lines[max(0, idx-1)].eol != "" {
			eolHint = lines[max(0, idx-1)].eol
		}
	}
	encodedNew := strings.ReplaceAll(normNew, "\n", eolHint)

	if startLine == lc+1 {
		if raw != "" && !strings.HasSuffix(raw, "\n") && encodedNew != "" && !strings.HasPrefix(encodedNew, "\n") && !strings.HasPrefix(encodedNew, "\r\n") {
			encodedNew = eolHint + encodedNew
		}
		return raw + encodedNew, nil
	}
	if endLine == startLine-1 {
		off := lines[startLine-1].start
		if encodedNew != "" && !strings.HasSuffix(encodedNew, "\n") {
			encodedNew += eolHint
		}
		return raw[:off] + encodedNew + raw[off:], nil
	}
	sOff := lines[startLine-1].start
	eOff := lines[endLine-1].end
	return raw[:sOff] + encodedNew + raw[eOff:], nil
}

func findAllOccurrences(haystack, needle string) []int {
	var out []int
	from := 0
	for from <= len(haystack) {
		idx := strings.Index(haystack[from:], needle)
		if idx < 0 {
			break
		}
		abs := from + idx
		out = append(out, abs)
		from = abs + len(needle)
	}
	return out
}

func buildLFToRawTable(raw string) []int {
	normLen := 0
	for i := 0; i < len(raw); i++ {
		if raw[i] == '\r' && i+1 < len(raw) && raw[i+1] == '\n' {
			i++
		}
		normLen++
	}
	tbl := make([]int, normLen+1)
	ni := 0
	for ri := 0; ri < len(raw); ri++ {
		tbl[ni] = ri
		ni++
		if raw[ri] == '\r' && ri+1 < len(raw) && raw[ri+1] == '\n' {
			ri++
		}
	}
	tbl[normLen] = len(raw)
	return tbl
}

func lineEndingAroundRaw(raw string, offset int) string {
	for i := offset; i < len(raw); i++ {
		if raw[i] == '\n' {
			if i > 0 && raw[i-1] == '\r' {
				return "\r\n"
			}
			return "\n"
		}
	}
	for i := min(offset, len(raw)-1); i >= 0; i-- {
		if raw[i] == '\n' {
			if i > 0 && raw[i-1] == '\r' {
				return "\r\n"
			}
			return "\n"
		}
	}
	return "\n"
}

func applyLocalEndingHint(normNew, origRaw, fallbackEOL string) string {
	if !strings.Contains(normNew, "\n") {
		return normNew
	}
	eol := fallbackEOL
	if strings.Contains(origRaw, "\r\n") {
		eol = "\r\n"
	} else if strings.Contains(origRaw, "\n") {
		eol = "\n"
	}
	return strings.ReplaceAll(normNew, "\n", eol)
}

func (s *Space) GetState(ctx context.Context) (automation.AppStateSnapshot, error) {
	if s.sock == "" {
		return automation.AppStateSnapshot{}, errors.New("GUI socket (--sock / SPANMD_SOCK) is not configured")
	}
	data, connected, err := s.sendLive(ctx, automation.Request{Cmd: automation.CmdGetState})
	if err != nil {
		return automation.AppStateSnapshot{}, err
	}
	if !connected {
		return automation.AppStateSnapshot{}, fmt.Errorf("SpanMD GUI is not running at %q", s.sock)
	}
	var snap automation.AppStateSnapshot
	if err := json.Unmarshal(data, &snap); err != nil {
		return automation.AppStateSnapshot{}, fmt.Errorf("decode get_state: %w", err)
	}
	return snap, nil
}

func (s *Space) ListBounds(ctx context.Context, semanticID string) (any, error) {
	if s.sock == "" {
		return nil, errors.New("GUI socket (--sock / SPANMD_SOCK) is not configured")
	}
	req := automation.Request{Cmd: automation.CmdListBounds}
	if trimmed := strings.TrimSpace(semanticID); trimmed != "" {
		req = automation.Request{Cmd: automation.CmdGetBounds, SemanticID: trimmed}
	}
	data, connected, err := s.sendLive(ctx, req)
	if err != nil {
		return nil, err
	}
	if !connected {
		return nil, fmt.Errorf("SpanMD GUI is not running at %q", s.sock)
	}
	var out any
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, fmt.Errorf("decode bounds: %w", err)
	}
	return out, nil
}

func (s *Space) requireLive(ctx context.Context, action string) (json.RawMessage, error) {
	if s.sock == "" {
		return nil, errors.New("GUI socket (--sock / SPANMD_SOCK) is not configured for live window control")
	}
	data, connected, err := s.dispatchLive(ctx, action)
	if err != nil {
		return nil, err
	}
	if !connected {
		return nil, fmt.Errorf("SpanMD GUI is not running at %q", s.sock)
	}
	return data, nil
}

func (s *Space) DispatchAction(ctx context.Context, action string) (any, error) {
	trimmed := strings.TrimSpace(action)
	if trimmed == "" {
		return nil, errors.New("action name must be non-empty")
	}
	data, err := s.requireLive(ctx, trimmed)
	if err != nil {
		return nil, err
	}
	var out any
	if json.Unmarshal(data, &out) == nil {
		return out, nil
	}
	return map[string]any{"dispatched": trimmed}, nil
}

func (s *Space) OpenDocument(ctx context.Context, path string) (any, error) {
	absPath, _, _, err := s.ResolveWithinRoot(ctx, path)
	if err != nil {
		return nil, err
	}
	return s.DispatchAction(ctx, "file.open:"+absPath)
}

func (s *Space) JumpHeading(ctx context.Context, heading string) (any, error) {
	trimmed := strings.TrimSpace(heading)
	if trimmed == "" {
		return nil, errors.New("heading selector must be non-empty")
	}
	idx, err := strconv.Atoi(strings.TrimPrefix(trimmed, "#"))
	if err != nil || idx < 0 {
		outData, err := s.requireLive(ctx, "doc.outline")
		if err != nil {
			return nil, err
		}
		var docOut struct {
			Outline []OutlineItem `json:"outline"`
		}
		if err := json.Unmarshal(outData, &docOut); err != nil {
			return nil, fmt.Errorf("decode doc.outline: %w", err)
		}
		low := strings.ToLower(trimmed)
		matched := -1
		for i, h := range docOut.Outline {
			if strings.EqualFold(h.AnchorID, trimmed) || strings.EqualFold(h.Title, trimmed) {
				matched = i
				break
			}
			if matched < 0 && (strings.Contains(strings.ToLower(h.Title), low) || strings.Contains(strings.ToLower(h.AnchorID), low)) {
				matched = i
			}
		}
		if matched < 0 {
			return nil, fmt.Errorf("heading %q not found in active GUI document", heading)
		}
		idx = matched
	}
	return s.DispatchAction(ctx, "outline.jump:"+strconv.Itoa(idx))
}

func (s *Space) SetMode(ctx context.Context, mode string) (any, error) {
	m := strings.ToLower(strings.TrimSpace(mode))
	switch m {
	case "read", "source", "split", "live_preview":
		return s.DispatchAction(ctx, "editor.mode."+m)
	default:
		return nil, fmt.Errorf("invalid mode %q (expected read|source|split|live_preview)", mode)
	}
}

func (s *Space) SaveDocument(ctx context.Context) (any, error) {
	return s.DispatchAction(ctx, "editor.save")
}
