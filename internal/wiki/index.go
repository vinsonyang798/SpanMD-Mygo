package wiki

import (
	"net/url"
	"path"
	"sort"
	"strings"
)

type DocSource struct {
	Path    string
	Title   string
	Content string
}

type DocInfo struct {
	Path     string
	Slash    string
	RelPath  string
	DirSlash string
	Stem     string
	Title    string
}

type BacklinkEntry struct {
	FromPath  string
	FromRel   string
	FromTitle string
	Line      int
	Heading   string
	Excerpt   string
	Kind      LinkKind
}

type RenameFileEdit struct {
	Path  string
	Edits []ByteEdit
}

type Graph struct {
	rootSlash string
	docs      []DocInfo
	byKey     map[string]DocInfo
	links     map[string][]Link
}

// BuildGraph indexes all workspace markdown documents and their links without keeping
// full raw document contents pinned in memory.
func BuildGraph(root string, sources []DocSource) *Graph {
	rootSlash := slashClean(root)
	docs := make([]DocInfo, 0, len(sources))
	byKey := make(map[string]DocInfo, len(sources))
	links := make(map[string][]Link, len(sources))

	for _, src := range sources {
		info := makeDocInfo(rootSlash, src.Path, src.Title, src.Content)
		key := canonicalDocKey(info.Slash)
		if _, dup := byKey[key]; dup {
			continue
		}
		docs = append(docs, info)
		byKey[key] = info
		if scanned := ScanLinks(src.Content); len(scanned) > 0 {
			links[key] = scanned
		}
	}

	sort.Slice(docs, func(i, j int) bool {
		return docs[i].RelPath < docs[j].RelPath
	})

	return &Graph{
		rootSlash: rootSlash,
		docs:      docs,
		byKey:     byKey,
		links:     links,
	}
}

// WithLive returns a shallow-updated Graph reflecting unsaved content for docPath,
// rescanning only that document in O(len(content)) while sharing untouched entries.
func (g *Graph) WithLive(docPath string, content string) *Graph {
	if g == nil {
		return BuildGraph("", []DocSource{{Path: docPath, Content: content}})
	}
	slash := slashClean(docPath)
	key := canonicalDocKey(slash)

	newByKey := make(map[string]DocInfo, len(g.byKey)+1)
	for k, v := range g.byKey {
		newByKey[k] = v
	}
	newLinks := make(map[string][]Link, len(g.links)+1)
	for k, v := range g.links {
		newLinks[k] = v
	}

	info := makeDocInfo(g.rootSlash, docPath, "", content)
	if old, ok := g.byKey[key]; ok && info.Title == old.Stem && old.Title != "" && ExtractTitle(content) == "" {
		info.Title = old.Title
	}
	_, existed := g.byKey[key]
	newByKey[key] = info

	if scanned := ScanLinks(content); len(scanned) > 0 {
		newLinks[key] = scanned
	} else {
		delete(newLinks, key)
	}

	var docs []DocInfo
	if !existed {
		docs = make([]DocInfo, 0, len(g.docs)+1)
		docs = append(docs, g.docs...)
		docs = append(docs, info)
		sort.Slice(docs, func(i, j int) bool {
			return docs[i].RelPath < docs[j].RelPath
		})
	} else {
		docs = make([]DocInfo, len(g.docs))
		copy(docs, g.docs)
		for i := range docs {
			if canonicalDocKey(docs[i].Slash) == key {
				docs[i] = info
				break
			}
		}
	}

	return &Graph{
		rootSlash: g.rootSlash,
		docs:      docs,
		byKey:     newByKey,
		links:     newLinks,
	}
}

// Docs returns indexed workspace documents sorted deterministically by relative path.
func (g *Graph) Docs() []DocInfo {
	if g == nil || len(g.docs) == 0 {
		return nil
	}
	out := make([]DocInfo, len(g.docs))
	copy(out, g.docs)
	return out
}

// ResolveTarget resolves a wikilink or relative markdown link target against indexed workspace notes.
func (g *Graph) ResolveTarget(fromPath string, rawTarget string) (DocInfo, bool) {
	if g == nil {
		return DocInfo{}, false
	}
	cleaned := cleanQueryTarget(rawTarget)
	if cleaned == "" {
		return DocInfo{}, false
	}

	fromInfo, hasFrom := g.byKey[canonicalDocKey(slashClean(fromPath))]
	fromDir := slashClean(path.Dir(slashClean(fromPath)))
	if hasFrom {
		fromDir = fromInfo.DirSlash
	}

	// 1. Relative path anchored at caller directory.
	if strings.HasPrefix(cleaned, "./") || strings.HasPrefix(cleaned, "../") || strings.Contains(cleaned, "/") {
		if fromDir != "" {
			if info, ok := g.matchCandidatePath(slashClean(fromDir + "/" + cleaned)); ok {
				return info, true
			}
		}
		if g.rootSlash != "" {
			if info, ok := g.matchCandidatePath(slashClean(g.rootSlash + "/" + strings.TrimPrefix(cleaned, "/"))); ok {
				return info, true
			}
		}
	}

	// 2. Exact workspace relative path match (e.g. notes/guide or notes/guide.md).
	stripped := strings.TrimPrefix(cleaned, "./")
	strippedLower := strings.ToLower(stripMarkdownExt(stripped))
	for _, doc := range g.docs {
		relLower := strings.ToLower(stripMarkdownExt(doc.RelPath))
		if strings.EqualFold(doc.RelPath, stripped) || relLower == strippedLower {
			return doc, true
		}
	}

	// 3. Same-directory basename match before global workspace match.
	targetStemLower := strings.ToLower(stripMarkdownExt(path.Base(stripped)))
	if fromDir != "" {
		for _, doc := range g.docs {
			if strings.EqualFold(doc.DirSlash, fromDir) && strings.ToLower(doc.Stem) == targetStemLower {
				return doc, true
			}
		}
	}

	// 4. Shortest workspace-relative basename match (docs already sorted deterministically).
	var bestDoc DocInfo
	found := false
	for _, doc := range g.docs {
		if strings.ToLower(doc.Stem) == targetStemLower {
			if !found || len(doc.RelPath) < len(bestDoc.RelPath) {
				bestDoc = doc
				found = true
			}
		}
	}
	if found {
		return bestDoc, true
	}

	// 5. Fallback to unique H1 document title.
	for _, doc := range g.docs {
		if doc.Title != "" && strings.EqualFold(doc.Title, cleaned) {
			return doc, true
		}
	}
	return DocInfo{}, false
}

// Backlinks returns all deterministic incoming links pointing to targetPath.
func (g *Graph) Backlinks(targetPath string) []BacklinkEntry {
	if g == nil || targetPath == "" {
		return nil
	}
	targetKey := canonicalDocKey(slashClean(targetPath))
	var out []BacklinkEntry

	for _, doc := range g.docs {
		docKey := canonicalDocKey(doc.Slash)
		for _, l := range g.links[docKey] {
			if l.RawTarget == "" {
				continue
			}
			resolved, ok := g.ResolveTarget(doc.Path, l.RawTarget)
			if !ok || canonicalDocKey(resolved.Slash) != targetKey {
				continue
			}
			out = append(out, BacklinkEntry{
				FromPath:  doc.Path,
				FromRel:   doc.RelPath,
				FromTitle: doc.Title,
				Line:      l.Line,
				Heading:   l.Heading,
				Excerpt:   l.Excerpt,
				Kind:      l.Kind,
			})
		}
	}

	sort.Slice(out, func(i, j int) bool {
		if out[i].FromRel != out[j].FromRel {
			return out[i].FromRel < out[j].FromRel
		}
		if out[i].Line != out[j].Line {
			return out[i].Line < out[j].Line
		}
		return out[i].Heading < out[j].Heading
	})
	return out
}

// ReferrerPaths returns sorted workspace document paths that currently link to targetPath
// (plus targetPath itself if it moves across directories with relative links).
func (g *Graph) ReferrerPaths(targetPath string) []string {
	if g == nil || targetPath == "" {
		return nil
	}
	seen := make(map[string]bool)
	for _, bl := range g.Backlinks(targetPath) {
		seen[bl.FromPath] = true
	}
	out := make([]string, 0, len(seen))
	for p := range seen {
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

// PlanRenameFileEdits computes lossless byte-range edits on a document's latest text
// to preserve links when oldPath is moved/renamed to newPath.
func (g *Graph) PlanRenameFileEdits(docPath string, docContent string, oldPath string, newPath string) []ByteEdit {
	oldSlash := slashClean(oldPath)
	newSlash := slashClean(newPath)
	docSlash := slashClean(docPath)
	if oldSlash == "" || newSlash == "" || strings.EqualFold(oldSlash, newSlash) {
		return nil
	}

	oldKey := canonicalDocKey(oldSlash)
	isMovedDoc := canonicalDocKey(docSlash) == oldKey
	oldDir := slashClean(path.Dir(oldSlash))
	newDir := slashClean(path.Dir(newSlash))
	docDirMoved := isMovedDoc && !strings.EqualFold(oldDir, newDir)

	fromForResolve := docPath
	fromForFormat := docPath
	if isMovedDoc {
		fromForResolve = oldPath
		fromForFormat = newPath
	}

	newInfo := makeDocInfo(g.rootSlash, newPath, "", "")
	links := ScanLinks(docContent)
	var edits []ByteEdit
	for _, l := range links {
		if l.RawTarget == "" || l.TargetEnd <= l.TargetStart {
			continue
		}
		resolved, ok := g.ResolveTarget(fromForResolve, l.RawTarget)
		if !ok {
			continue
		}
		resolvedKey := canonicalDocKey(resolved.Slash)
		var replacement string
		switch {
		case resolvedKey == oldKey:
			replacement = g.formatRenamedTarget(fromForFormat, newInfo, l)
		case docDirMoved:
			// Update outgoing relative/markdown links inside the moved file itself.
			replacement = g.formatRenamedTarget(newPath, resolved, l)
		default:
			continue
		}
		if replacement == "" || replacement == docContent[l.TargetStart:l.TargetEnd] {
			continue
		}
		edits = append(edits, ByteEdit{
			Start:       l.TargetStart,
			End:         l.TargetEnd,
			Replacement: replacement,
		})
	}

	sort.Slice(edits, func(i, j int) bool {
		if edits[i].Start != edits[j].Start {
			return edits[i].Start > edits[j].Start
		}
		return edits[i].End > edits[j].End
	})
	return edits
}

// ApplyByteEdits applies non-overlapping descending byte-range replacements verbatim,
// preserving untouched bytes and line endings.
func ApplyByteEdits(src string, edits []ByteEdit) string {
	if len(edits) == 0 {
		return src
	}
	sorted := make([]ByteEdit, len(edits))
	copy(sorted, edits)
	sort.Slice(sorted, func(i, j int) bool {
		if sorted[i].Start != sorted[j].Start {
			return sorted[i].Start < sorted[j].Start
		}
		return sorted[i].End < sorted[j].End
	})
	var b strings.Builder
	b.Grow(len(src))
	cursor := 0
	for _, ed := range sorted {
		if ed.Start < cursor || ed.End > len(src) || ed.Start > ed.End {
			continue
		}
		b.WriteString(src[cursor:ed.Start])
		b.WriteString(ed.Replacement)
		cursor = ed.End
	}
	b.WriteString(src[cursor:])
	return b.String()
}

func (g *Graph) formatRenamedTarget(fromPath string, dst DocInfo, l Link) string {
	fromInfo := makeDocInfo(g.rootSlash, fromPath, "", "")
	if l.Kind == LinkMarkdown {
		rel := slashRelBetweenDirs(fromInfo.DirSlash, dst.Slash)
		if hasMarkdownExt(l.RawTarget) == "" {
			rel = stripMarkdownExt(rel)
		}
		if strings.HasPrefix(l.RawTarget, "./") && !strings.HasPrefix(rel, "./") && !strings.HasPrefix(rel, "../") {
			rel = "./" + rel
		}
		if !strings.Contains(l.RawTarget, " ") && strings.Contains(rel, " ") {
			rel = strings.ReplaceAll(rel, " ", "%20")
		}
		return rel
	}

	ext := hasMarkdownExt(l.RawTarget)
	rawClean := cleanQueryTarget(l.RawTarget)
	if strings.HasPrefix(rawClean, "./") || strings.HasPrefix(rawClean, "../") {
		rel := slashRelBetweenDirs(fromInfo.DirSlash, dst.Slash)
		if ext == "" {
			rel = stripMarkdownExt(rel)
		}
		if strings.HasPrefix(rawClean, "./") && !strings.HasPrefix(rel, "./") && !strings.HasPrefix(rel, "../") {
			rel = "./" + rel
		}
		return rel
	}

	if strings.Contains(rawClean, "/") {
		rel := dst.RelPath
		if ext == "" {
			rel = stripMarkdownExt(rel)
		}
		return rel
	}

	// Plain [[Stem]] link: keep basename when unique/same-dir, else disambiguate with RelPath.
	if g.isStemUniqueForRename(fromInfo.DirSlash, dst) {
		return dst.Stem + ext
	}
	rel := dst.RelPath
	if ext == "" {
		rel = stripMarkdownExt(rel)
	}
	return rel
}

func (g *Graph) isStemUniqueForRename(fromDirSlash string, dst DocInfo) bool {
	if g == nil {
		return true
	}
	sameDirConflict := false
	totalOtherStem := 0
	for _, doc := range g.docs {
		if canonicalDocKey(doc.Slash) == canonicalDocKey(dst.Slash) {
			continue
		}
		if strings.EqualFold(doc.Stem, dst.Stem) {
			totalOtherStem++
			if strings.EqualFold(doc.DirSlash, fromDirSlash) {
				sameDirConflict = true
			}
		}
	}
	if totalOtherStem == 0 {
		return true
	}
	return !sameDirConflict && strings.EqualFold(dst.DirSlash, fromDirSlash)
}

func (g *Graph) matchCandidatePath(candidateSlash string) (DocInfo, bool) {
	if info, ok := g.byKey[canonicalDocKey(candidateSlash)]; ok {
		return info, true
	}
	if hasMarkdownExt(candidateSlash) == "" {
		if info, ok := g.byKey[canonicalDocKey(candidateSlash+".md")]; ok {
			return info, true
		}
		if info, ok := g.byKey[canonicalDocKey(candidateSlash+".markdown")]; ok {
			return info, true
		}
	}
	return DocInfo{}, false
}

func makeDocInfo(rootSlash, docPath, explicitTitle, content string) DocInfo {
	slashed := slashClean(docPath)
	rel := slashRelFromRoot(rootSlash, slashed)
	if rel == "" {
		rel = path.Base(slashed)
	}
	base := path.Base(slashed)
	stem := stripMarkdownExt(base)
	title := strings.TrimSpace(explicitTitle)
	if title == "" && content != "" {
		title = ExtractTitle(content)
	}
	if title == "" {
		title = stem
	}
	dir := path.Dir(slashed)
	if dir == "." {
		dir = ""
	}
	return DocInfo{
		Path:     docPath,
		Slash:    slashed,
		RelPath:  rel,
		DirSlash: dir,
		Stem:     stem,
		Title:    title,
	}
}

func canonicalDocKey(slashed string) string {
	return strings.ToLower(slashClean(slashed))
}

func cleanQueryTarget(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if decoded, err := url.PathUnescape(trimmed); err == nil {
		trimmed = decoded
	}
	return strings.ReplaceAll(trimmed, "\\", "/")
}
