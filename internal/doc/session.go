package doc

import (
	"bytes"
	"strings"
	"unicode/utf8"

	"github.com/egoist/mygo/ui/editor"
	"github.com/egoist/mygo/ui/markdown/parser"
)

// DefaultMarkdownExtensions configures CommonMark, GFM, dollar math, and YAML/TOML frontmatter.
const DefaultMarkdownExtensions = parser.Default | parser.ExtDollarMath | parser.ExtFrontmatter

// DocumentSession owns the canonical *editor.Buffer, *editor.State, incremental *parser.Document,
// heading outline, and monotonic block index for one open Markdown document.
type DocumentSession struct {
	FilePath   string
	LineEnding string // "LF" | "CRLF" | "MIXED"
	Dirty      bool
	Mode       EditorMode

	Buffer  *editor.Buffer
	State   *editor.State
	AST     *parser.Document
	LastVer uint64
	Outline []HeadingItem

	topBlocks []BlockSpan
	endingRev uint64
}

// EndingRev increments whenever ApplyExternalReload alters buffer line endings
// so UI caches refresh even if normalized AST/Buffer versions match.
func (s *DocumentSession) EndingRev() uint64 {
	if s == nil {
		return 0
	}
	return s.endingRev
}

// NewDocumentSession initializes a DocumentSession from raw on-disk text while preserving
// LF, CRLF, and mixed per-line endings verbatim inside editor.Buffer (Invariant I2).
func NewDocumentSession(filePath, rawContent string, mode EditorMode) *DocumentSession {
	buf := editor.NewBuffer(rawContent)
	if lang := editor.LanguageNamed("Markdown"); lang != nil {
		buf.SetLanguage(lang)
	}
	st := &editor.State{
		Buffer:     buf,
		LineHeight: 1.5,
		ReadOnly:   !mode.IsEditable(),
	}
	ast := parser.New(DefaultMarkdownExtensions)
	ast.Set(buf.String())

	s := &DocumentSession{
		FilePath:   filePath,
		LineEnding: BufferLineEnding(buf),
		Dirty:      buf.Modified(),
		Mode:       mode,
		Buffer:     buf,
		State:      st,
		AST:        ast,
		LastVer:    buf.Version(),
	}
	s.refreshDerived(true)
	return s
}

// BufferLineEnding classifies buf's line breaks into "LF", "CRLF", or "MIXED".
func BufferLineEnding(buf *editor.Buffer) string {
	if buf == nil {
		return "LF"
	}
	if buf.MixedLineEndings() {
		return "MIXED"
	}
	if buf.LineEnding() == "\r\n" {
		return "CRLF"
	}
	return "LF"
}

// SetMode switches the active mode and keeps State.ReadOnly synchronized.
func (s *DocumentSession) SetMode(mode EditorMode) {
	s.Mode = mode
	if s.State != nil {
		s.State.ReadOnly = !mode.IsEditable()
	}
}

// SerializedBytes writes the canonical buffer bytes with each line's preserved line ending (Invariant I2).
func (s *DocumentSession) SerializedBytes() ([]byte, error) {
	if s.Buffer == nil {
		return nil, nil
	}
	var out bytes.Buffer
	out.Grow(s.Buffer.Len() + s.Buffer.LineCount())
	if _, err := s.Buffer.WriteTo(&out); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

// SerializedString returns the serialized disk representation with preserved line endings.
func (s *DocumentSession) SerializedString() string {
	b, _ := s.SerializedBytes()
	return string(b)
}

// ClampByte clamps byteOffset to [0, len] and aligns to a UTF-8 rune start boundary without full-line scanning.
func (s *DocumentSession) ClampByte(byteOffset int) int {
	if s.Buffer == nil {
		return 0
	}
	return clampByteInSnap(s.Buffer.Snapshot(), byteOffset)
}

func clampByteInSnap(snap editor.Snapshot, off int) int {
	n := snap.Len()
	if off <= 0 {
		return 0
	}
	if off >= n {
		return n
	}
	start := max(0, off-3)
	var buf [4]byte
	k := 0
	want := off + 1 - start
	snap.Chunks(start, off+1, func(chunk string) bool {
		k += copy(buf[k:], chunk)
		return k < want
	})
	pos := off - start
	for pos > 0 && !utf8.RuneStart(buf[pos]) {
		pos--
	}
	return start + pos
}

// SyncASTIfNeeded incrementally refreshes AST, Outline, BlockSpans, Dirty, and LineEnding
// whenever Buffer.Version() advances beyond LastVer.
func (s *DocumentSession) SyncASTIfNeeded() bool {
	if s.Buffer == nil {
		return false
	}
	ver := s.Buffer.Version()
	if s.AST != nil && ver == s.LastVer {
		s.Dirty = s.Buffer.Modified()
		s.LineEnding = BufferLineEnding(s.Buffer)
		return false
	}
	if s.AST == nil {
		s.AST = parser.New(DefaultMarkdownExtensions)
	}
	s.AST.Set(s.Buffer.String())
	s.LastVer = ver
	s.Dirty = s.Buffer.Modified()
	s.LineEnding = BufferLineEnding(s.Buffer)
	s.refreshDerived(false)
	return true
}

// ApplyEdit applies a clamped local edit to Buffer and forwards an incremental Edit
// to AST without copying the full buffer string.
func (s *DocumentSession) ApplyEdit(start, end int, text string) bool {
	if s.Buffer == nil {
		return false
	}
	s.SyncASTIfNeeded()
	start = s.ClampByte(start)
	end = max(start, s.ClampByte(end))

	beforeVer := s.Buffer.Version()
	beforeLen := s.Buffer.Len()
	s.Buffer.Edit(editor.Edit{Start: start, End: end, Text: text})
	afterVer := s.Buffer.Version()
	if afterVer == beforeVer {
		return false
	}

	if s.AST == nil || len(s.AST.Source()) != beforeLen {
		if s.AST == nil {
			s.AST = parser.New(DefaultMarkdownExtensions)
		}
		s.AST.Set(s.Buffer.String())
	} else {
		astText := text
		if strings.IndexByte(text, '\r') >= 0 {
			astText = normalizeLF(text)
		}
		s.AST.Edit(start, end, astText)
	}
	s.LastVer = afterVer
	s.Dirty = s.Buffer.Modified()
	s.LineEnding = BufferLineEnding(s.Buffer)
	s.refreshDerived(false)
	return true
}

// Undo reverts the latest local edit transaction and refreshes session state.
func (s *DocumentSession) Undo() bool {
	if s.Buffer == nil || !s.Buffer.Undo() {
		return false
	}
	s.SyncASTIfNeeded()
	return true
}

// Redo reapplies the last undone local edit transaction and refreshes session state.
func (s *DocumentSession) Redo() bool {
	if s.Buffer == nil || !s.Buffer.Redo() {
		return false
	}
	s.SyncASTIfNeeded()
	return true
}

// CanUndo reports whether local undo steps are available.
func (s *DocumentSession) CanUndo() bool {
	return s.Buffer != nil && s.Buffer.CanUndo()
}

// CanRedo reports whether local redo steps are available.
func (s *DocumentSession) CanRedo() bool {
	return s.Buffer != nil && s.Buffer.CanRedo()
}

// MarkSaved marks the current buffer content and line endings as saved on disk.
func (s *DocumentSession) MarkSaved() {
	if s.Buffer == nil {
		return
	}
	s.Buffer.MarkSaved()
	s.Dirty = false
}

// ApplyExternalReload merges disk changes via Buffer.EditRemote so non-overlapping local undo
// history is rebased intact and untouched LF/CRLF/MIXED line endings remain unchanged.
func (s *DocumentSession) ApplyExternalReload(rawDiskContent string, markSaved bool) bool {
	if s.Buffer == nil {
		return false
	}
	if s.SerializedString() == rawDiskContent {
		if markSaved && s.Buffer.Modified() {
			s.Buffer.MarkSaved()
		}
		s.SyncASTIfNeeded()
		s.Dirty = s.Buffer.Modified()
		s.LineEnding = BufferLineEnding(s.Buffer)
		return false
	}

	snap := s.Buffer.Snapshot()
	oldLines := snapshotLines(snap)
	newLines := splitRawLines(rawDiskContent)
	edits := computeRemoteLineEdits(snap.Len(), oldLines, newLines)

	if len(edits) > 0 {
		s.Buffer.EditRemote(edits...)
	}
	// Preserve exact on-disk line-ending bytes when EditRemote inherited old breaks or when only endings changed.
	if s.SerializedString() != rawDiskContent {
		switch uniformDiskEnding(newLines) {
		case "\r\n":
			s.Buffer.SetLineEnding("\r\n")
		case "\r":
			s.Buffer.SetLineEnding("\r")
		case "\n":
			s.Buffer.SetLineEnding("\n")
		}
		if s.SerializedString() != rawDiskContent {
			s.Buffer.Reset(rawDiskContent)
		}
	}
	s.endingRev++

	if markSaved {
		s.Buffer.MarkSaved()
	}
	s.SyncASTIfNeeded()
	s.Dirty = s.Buffer.Modified()
	s.LineEnding = BufferLineEnding(s.Buffer)
	return true
}

func (s *DocumentSession) refreshDerived(forceOutlineRebuild bool) {
	if s.AST == nil {
		return
	}
	src := s.AST.Source()
	s.syncOutlineInPlace(src, forceOutlineRebuild)
	s.syncTopBlocksInPlace(src)
}

func normalizeLF(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		if s[i] == '\r' {
			if i+1 < len(s) && s[i+1] == '\n' {
				i++
			}
			b.WriteByte('\n')
			continue
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

type bufLine struct {
	norm  string
	start int
	end   int
}

type diskLine struct {
	raw    string
	norm   string
	ending string
}

func snapshotLines(snap editor.Snapshot) []bufLine {
	lc := snap.LineCount()
	out := make([]bufLine, 0, lc)
	for i := 0; i < lc; i++ {
		start := snap.LineStart(i)
		end := snap.LineEnd(i)
		ln := snap.Line(i)
		if i+1 < lc {
			out = append(out, bufLine{norm: ln + "\n", start: start, end: end + 1})
		} else if ln != "" {
			out = append(out, bufLine{norm: ln, start: start, end: end})
		}
	}
	return out
}

func splitRawLines(raw string) []diskLine {
	if raw == "" {
		return nil
	}
	var out []diskLine
	start := 0
	for i := 0; i < len(raw); i++ {
		if raw[i] == '\n' {
			chunk := raw[start : i+1]
			out = append(out, diskLine{raw: chunk, norm: chunk, ending: "\n"})
			start = i + 1
		} else if raw[i] == '\r' {
			if i+1 < len(raw) && raw[i+1] == '\n' {
				chunk := raw[start : i+2]
				out = append(out, diskLine{raw: chunk, norm: raw[start:i] + "\n", ending: "\r\n"})
				i++
			} else {
				chunk := raw[start : i+1]
				out = append(out, diskLine{raw: chunk, norm: raw[start:i] + "\n", ending: "\r"})
			}
			start = i + 1
		}
	}
	if start < len(raw) {
		rem := raw[start:]
		out = append(out, diskLine{raw: rem, norm: rem, ending: ""})
	}
	return out
}

func uniformDiskEnding(lines []diskLine) string {
	ending := ""
	for _, ln := range lines {
		if ln.ending == "" {
			continue
		}
		if ending == "" {
			ending = ln.ending
		} else if ending != ln.ending {
			return "MIXED"
		}
	}
	return ending
}

type lineHunk struct {
	a0, a1 int
	b0, b1 int
}

func computeRemoteLineEdits(totalOldBytes int, oldLines []bufLine, newLines []diskLine) []editor.Edit {
	pre := 0
	for pre < len(oldLines) && pre < len(newLines) && oldLines[pre].norm == newLines[pre].norm {
		pre++
	}
	suf := 0
	for suf < len(oldLines)-pre && suf < len(newLines)-pre &&
		oldLines[len(oldLines)-1-suf].norm == newLines[len(newLines)-1-suf].norm {
		suf++
	}
	if pre == len(oldLines) && pre == len(newLines) {
		return nil
	}

	aMid := oldLines[pre : len(oldLines)-suf]
	bMid := newLines[pre : len(newLines)-suf]
	hunks := myersDiffHunks(aMid, bMid, pre, pre)

	edits := make([]editor.Edit, 0, len(hunks))
	for _, h := range hunks {
		startOff := totalOldBytes
		if h.a0 < len(oldLines) {
			startOff = oldLines[h.a0].start
		}
		endOff := startOff
		if h.a1 > h.a0 {
			endOff = oldLines[h.a1-1].end
		}
		var rep strings.Builder
		for k := h.b0; k < h.b1; k++ {
			rep.WriteString(newLines[k].raw)
		}
		repStr := rep.String()
		if h.a1 > h.a0 && h.b1 > h.b0 && strings.HasSuffix(oldLines[h.a1-1].norm, "\n") && newLines[h.b1-1].ending != "" {
			endOff--
			repStr = repStr[:len(repStr)-len(newLines[h.b1-1].ending)]
		}
		if startOff == endOff && repStr == "" {
			continue
		}
		edits = append(edits, editor.Edit{Start: startOff, End: endOff, Text: repStr})
	}
	return edits
}

func myersDiffHunks(a []bufLine, b []diskLine, baseA, baseB int) []lineHunk {
	n, m := len(a), len(b)
	if n == 0 || m == 0 {
		return []lineHunk{{a0: baseA, a1: baseA + n, b0: baseB, b1: baseB + m}}
	}

	const maxD = 128
	maxSum := min(n+m, maxD)
	offset := maxSum
	vLen := 2*maxSum + 1
	v := make([]int, vLen)
	trace := make([][]int, 0, maxSum+1)

	foundD := -1
	for d := 0; d <= maxSum; d++ {
		snapV := make([]int, vLen)
		copy(snapV, v)
		trace = append(trace, snapV)

		for k := -d; k <= d; k += 2 {
			var x int
			if k == -d || (k != d && v[offset+k-1] < v[offset+k+1]) {
				x = v[offset+k+1]
			} else {
				x = v[offset+k-1] + 1
			}
			y := x - k
			for x < n && y < m && a[x].norm == b[y].norm {
				x++
				y++
			}
			v[offset+k] = x
			if x >= n && y >= m {
				foundD = d
				break
			}
		}
		if foundD >= 0 {
			break
		}
	}
	if foundD < 0 {
		return []lineHunk{{a0: baseA, a1: baseA + n, b0: baseB, b1: baseB + m}}
	}

	// Reconstruct operations in reverse from (n, m) back to (0, 0).
	type opKind uint8
	const (
		opEq opKind = iota
		opDel
		opIns
	)
	ops := make([]opKind, 0, n+m)
	x, y := n, m
	for d := foundD; d > 0; d-- {
		prevV := trace[d]
		k := x - y
		var prevK int
		if k == -d || (k != d && prevV[offset+k-1] < prevV[offset+k+1]) {
			prevK = k + 1
		} else {
			prevK = k - 1
		}
		prevX := prevV[offset+prevK]
		prevY := prevX - prevK
		for x > prevX && y > prevY {
			ops = append(ops, opEq)
			x--
			y--
		}
		if x == prevX {
			ops = append(ops, opIns)
		} else {
			ops = append(ops, opDel)
		}
		x, y = prevX, prevY
	}
	for x > 0 && y > 0 {
		ops = append(ops, opEq)
		x--
		y--
	}

	var hunks []lineHunk
	ai, bi := 0, 0
	for i := len(ops) - 1; i >= 0; {
		if ops[i] == opEq {
			ai++
			bi++
			i--
			continue
		}
		a0, b0 := baseA+ai, baseB+bi
		for i >= 0 && ops[i] != opEq {
			if ops[i] == opDel {
				ai++
			} else {
				bi++
			}
			i--
		}
		hunks = append(hunks, lineHunk{a0: a0, a1: baseA + ai, b0: b0, b1: baseB + bi})
	}
	return hunks
}
