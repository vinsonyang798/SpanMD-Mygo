package doc

import (
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"unicode/utf8"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown/parser"
)

const (
	// DefaultTableWidthPx is the fallback table container width when RenderHooks.TableWidthPx <= 0.
	DefaultTableWidthPx float32 = 680
	// MinTableColWidthPx prevents narrow columns from collapsing into single-character vertical wraps (Pitfall 4).
	MinTableColWidthPx float32 = 72
)

// TableColumnWidths distributes positive explicit pixel widths across table columns using
// CJK-aware display weights. Zero width or Grow(1) is never used inside editor.Block tables (Pitfall 4).
func TableColumnWidths(headers []string, rows [][]string, availablePx float32) []float32 {
	cols := len(headers)
	for _, r := range rows {
		if len(r) > cols {
			cols = len(r)
		}
	}
	if cols == 0 {
		return nil
	}

	usable := availablePx - 4
	minTotal := float32(cols) * MinTableColWidthPx
	if usable < minTotal {
		usable = minTotal
	}

	weights := make([]int, cols)
	totalWeight := 0
	for c := 0; c < cols; c++ {
		w := 6
		if c < len(headers) {
			w = max(w, cellDisplayWeight(headers[c]))
		}
		for _, r := range rows {
			if c < len(r) {
				w = max(w, cellDisplayWeight(r[c]))
			}
		}
		if w > 36 {
			w = 36
		}
		weights[c] = w
		totalWeight += w
	}

	widths := make([]float32, cols)
	var sum float32
	for c, w := range weights {
		colW := usable * float32(w) / float32(totalWeight)
		if colW < MinTableColWidthPx {
			colW = MinTableColWidthPx
		}
		widths[c] = colW
		sum += colW
	}

	// Normalize any floor-clamped excess proportionally across flexible columns above MinTableColWidthPx.
	for sum > usable+0.5 {
		excess := sum - usable
		var flex float32
		for _, w := range widths {
			if w > MinTableColWidthPx+0.5 {
				flex += w - MinTableColWidthPx
			}
		}
		if flex <= 0.5 {
			break
		}
		nextSum := float32(0)
		for i, w := range widths {
			if w > MinTableColWidthPx+0.5 {
				cut := excess * (w - MinTableColWidthPx) / flex
				w = max(MinTableColWidthPx, w-cut)
				widths[i] = w
			}
			nextSum += w
		}
		sum = nextSum
	}
	return widths
}

func cellDisplayWeight(s string) int {
	w := 0
	for len(s) > 0 {
		r, sz := utf8.DecodeRuneInString(s)
		s = s[sz:]
		if r > 0x7F {
			w += 2
		} else {
			w++
		}
	}
	return w
}

// TableRowSnapshot holds an immutable copy of one GFM table row's plain-text cells,
// trimmed raw Markdown cell texts, and source line bounds (excluding trailing CR/LF).
type TableRowSnapshot struct {
	Header    bool
	Cells     []string
	RawCells  []string
	LineStart int
	LineEnd   int
}

// TableSnapshot holds an immutable, AST-independent copy of a GFM table's rows,
// column alignments, precomputed fixed pixel column widths, and source bounds.
type TableSnapshot struct {
	Rows       []TableRowSnapshot
	Align      []parser.Align
	ColWidths  []float32
	TotalW     float32
	TableStart int
	TableEnd   int
	StartLine  int
	EndLine    int
}

// ExtractTableSnapshot captures an immutable value copy of tableIdx from doc so
// deferred editor.Block callbacks never read a mutated *parser.Document.
func ExtractTableSnapshot(doc *parser.Document, tableIdx int, tableWidthPx float32) (TableSnapshot, bool) {
	if doc == nil || tableIdx <= 0 || tableIdx >= doc.Len() {
		return TableSnapshot{}, false
	}
	if tableWidthPx <= 0 {
		tableWidthPx = DefaultTableWidthPx
	}

	tableBlock := doc.Block(tableIdx)
	if tableBlock.Kind != parser.Table {
		return TableSnapshot{}, false
	}

	src := doc.Source()
	srcLen := len(src)
	tStart := max(0, min(tableBlock.Start, srcLen))
	tEnd := tableEndInSource(src, tStart, tableBlock.End)
	endProbe := tStart
	if tEnd > tStart {
		endProbe = tEnd - 1
	}
	startLine := strings.Count(src[:tStart], "\n")
	endLine := strings.Count(src[:endProbe], "\n")

	var allRows []TableRowSnapshot
	for rowIdx := range doc.Children(tableIdx) {
		row := doc.Block(rowIdx)
		var cells []string
		for cellIdx := range doc.Children(rowIdx) {
			cells = append(cells, parser.PlainText(doc.Inlines(cellIdx)))
		}
		ls, le := 0, 0
		var rawCells []string
		if srcLen > 0 {
			ls = lineStartInSource(src, max(0, min(row.Start, srcLen)))
			le = lineEndInSource(src, ls)
			if le > ls && src[le-1] == '\r' {
				le--
			}
			spans, _, _ := parseTableRowSpans(src[ls:le])
			rawCells = make([]string, len(spans))
			for i, sp := range spans {
				rawCells[i] = strings.TrimSpace(src[ls+sp.start : ls+sp.end])
			}
		}
		allRows = append(allRows, TableRowSnapshot{
			Header:    row.Header,
			Cells:     cells,
			RawCells:  rawCells,
			LineStart: ls,
			LineEnd:   le,
		})
	}
	if len(allRows) == 0 {
		return TableSnapshot{}, false
	}
	if lastLineEnd := allRows[len(allRows)-1].LineEnd; lastLineEnd > tEnd {
		tEnd = lastLineEnd
		endLine = max(endLine, strings.Count(src[:max(tStart, tEnd-1)], "\n"))
	}

	var headers []string
	var bodyRows [][]string
	if allRows[0].Header {
		headers = allRows[0].Cells
	}
	for idx, r := range allRows {
		if idx == 0 && r.Header {
			continue
		}
		bodyRows = append(bodyRows, r.Cells)
	}
	colWidths := TableColumnWidths(headers, bodyRows, tableWidthPx)
	if len(colWidths) == 0 {
		return TableSnapshot{}, false
	}

	var totalW float32
	for _, cw := range colWidths {
		totalW += cw
	}
	totalW += 2 // 1px left + 1px right container border

	return TableSnapshot{
		Rows:       allRows,
		Align:      slices.Clone(tableBlock.Align),
		ColWidths:  colWidths,
		TotalW:     totalW,
		TableStart: tStart,
		TableEnd:   tEnd,
		StartLine:  startLine,
		EndLine:    endLine,
	}, true
}

// BuildFixedWidthTableBlock renders a GFM table into e using fixed explicit pixel column widths
// so MyGo editor.Block MeasureWithin(p.rect.W, 1e30) computes compact natural heights (~100-130 px).
func BuildFixedWidthTableBlock(e ui.Element, doc *parser.Document, tableIdx int, tableWidthPx float32, dark bool) {
	snap, ok := ExtractTableSnapshot(doc, tableIdx, tableWidthPx)
	if !ok {
		return
	}
	BuildFixedWidthTableSnapshot(e, snap, dark)
}

type tablePalette struct {
	surfaceBg, headerBg, altRowBg, activeCellBg, borderClr, fgClr, mutedClr style.Color
}

func makeTablePalette(dark bool) tablePalette {
	if dark {
		return tablePalette{
			surfaceBg:    style.Hex("#161B22"),
			headerBg:     style.Hex("#1F2937"),
			altRowBg:     style.Hex("#131820"),
			activeCellBg: style.Hex("#1C2D42"),
			borderClr:    style.Hex("#30363D"),
			fgClr:        style.Hex("#E6EDF3"),
			mutedClr:     style.Hex("#D0D7DE"),
		}
	}
	return tablePalette{
		surfaceBg:    style.Hex("#FFFFFF"),
		headerBg:     style.Hex("#F3F4F6"),
		altRowBg:     style.Hex("#F9FAFB"),
		activeCellBg: style.Hex("#EFF6FF"),
		borderClr:    style.Hex("#D0D7DE"),
		fgClr:        style.Hex("#1F2328"),
		mutedClr:     style.Hex("#57606A"),
	}
}

func tableAlignAttrs(snap TableSnapshot, cIdx int) (style.Attr, style.Attr) {
	colAlign := parser.AlignNone
	if cIdx < len(snap.Align) {
		colAlign = snap.Align[cIdx]
	}
	switch colAlign {
	case parser.AlignCenter:
		return style.TextAlign(style.Center), style.Align(style.Center)
	case parser.AlignRight:
		return style.TextAlign(style.End), style.Align(style.End)
	default:
		return style.TextAlign(style.Start), style.Align(style.Start)
	}
}

// BuildFixedWidthTableSnapshot renders a pre-extracted TableSnapshot into e using fixed pixel column widths.
func BuildFixedWidthTableSnapshot(e ui.Element, snap TableSnapshot, dark bool) {
	buildTableBlock(e, nil, snap, dark)
}

type tableCellSpan struct {
	start int
	end   int
}

func isUnescapedPipe(s string, idx int) bool {
	if idx < 0 || idx >= len(s) || s[idx] != '|' {
		return false
	}
	bs := 0
	for i := idx - 1; i >= 0 && s[i] == '\\'; i-- {
		bs++
	}
	return bs%2 == 0
}

func parseTableRowSpans(line string) (spans []tableCellSpan, hasLeadingPipe, hasTrailingPipe bool) {
	trimmedL := 0
	for trimmedL < len(line) && (line[trimmedL] == ' ' || line[trimmedL] == '\t') {
		trimmedL++
	}
	trimmedR := len(line)
	for trimmedR > trimmedL && (line[trimmedR-1] == ' ' || line[trimmedR-1] == '\t') {
		trimmedR--
	}

	pos := trimmedL
	if pos < trimmedR && isUnescapedPipe(line, pos) {
		hasLeadingPipe = true
		pos++
	}

	lastPipe := -1
	start := pos
	for i := pos; i < trimmedR; i++ {
		if isUnescapedPipe(line, i) {
			spans = append(spans, tableCellSpan{start: start, end: i})
			lastPipe = i
			start = i + 1
		}
	}
	if lastPipe >= 0 && start == trimmedR {
		hasTrailingPipe = true
		return spans, hasLeadingPipe, hasTrailingPipe
	}
	spans = append(spans, tableCellSpan{start: start, end: len(line)})
	return spans, hasLeadingPipe, hasTrailingPipe
}

// EscapeTableCellText flattens line breaks to spaces and escapes unescaped pipes for single-line GFM table cells.
func EscapeTableCellText(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == '\r' {
			if i+1 < len(s) && s[i+1] == '\n' {
				i++
			}
			b.WriteByte(' ')
			continue
		}
		if c == '\n' {
			b.WriteByte(' ')
			continue
		}
		if c == '|' {
			bs := 0
			for j := i - 1; j >= 0 && s[j] == '\\'; j-- {
				bs++
			}
			if bs%2 == 0 {
				b.WriteString(`\|`)
				continue
			}
		}
		b.WriteByte(c)
	}
	return b.String()
}

// UnescapeTableCellText reverses GFM table pipe escapes for user-facing cell editing.
func UnescapeTableCellText(s string) string {
	return strings.ReplaceAll(s, `\|`, `|`)
}

// ComputeTableCellEdit computes a minimal surgical byte replacement on one GFM table line
// without altering alignment delimiter rows, unrelated cells, or line endings (LF/CRLF).
func ComputeTableCellEdit(src string, lineStart, lineEnd, colCount, colIdx int, escapedNewText string) (editStart, editEnd int, replacement string, cellTextOffsetInRepl int, ok bool) {
	if lineStart < 0 || lineEnd < lineStart || lineEnd > len(src) || colIdx < 0 {
		return 0, 0, "", 0, false
	}
	if colCount < colIdx+1 {
		colCount = colIdx + 1
	}
	line := src[lineStart:lineEnd]
	spans, hasLeadingPipe, hasTrailingPipe := parseTableRowSpans(line)

	cellContent := " "
	cellOff := 1
	if escapedNewText != "" {
		cellContent = " " + escapedNewText + " "
		cellOff = 1
	}

	if colIdx < len(spans) {
		sp := spans[colIdx]
		if colIdx == len(spans)-1 && !hasTrailingPipe && hasLeadingPipe {
			return lineStart + sp.start, lineEnd, cellContent + "|", cellOff, true
		}
		return lineStart + sp.start, lineStart + sp.end, cellContent, cellOff, true
	}

	var b strings.Builder
	es := lineEnd
	if hasTrailingPipe {
		trimmedR := len(line)
		for trimmedR > 0 && (line[trimmedR-1] == ' ' || line[trimmedR-1] == '\t') {
			trimmedR--
		}
		es = lineStart + trimmedR
		for c := len(spans); c < colIdx; c++ {
			b.WriteString(" |")
		}
	} else {
		for c := len(spans); c <= colIdx; c++ {
			b.WriteString(" |")
		}
	}
	cellOff = b.Len() + 1
	b.WriteString(cellContent)
	b.WriteByte('|')
	return es, lineEnd, b.String(), cellOff, true
}

func mapPlainRuneToRawRune(plain, raw string, plainRuneIdx int) int {
	plainN := utf8.RuneCountInString(plain)
	rawN := utf8.RuneCountInString(raw)
	if plainRuneIdx <= 0 || rawN == 0 {
		return 0
	}
	if plain == raw || plainN == rawN {
		return min(plainRuneIdx, rawN)
	}
	if plainRuneIdx >= plainN {
		return rawN
	}
	if plainN <= 0 {
		return 0
	}
	mapped := (plainRuneIdx*rawN + plainN/2) / plainN
	return max(0, min(mapped, rawN))
}

// TableCellRef identifies one active cell inside a rendered GFM table, or TableLine == -1 when inactive.
type TableCellRef struct {
	TableLine int
	Row       int
	Col       int
}

var inactiveTableCell = TableCellRef{TableLine: -1, Row: -1, Col: -1}

// TableEditCallbacks wires doc-layer interactive table widgets to editor state and workspace actions.
type TableEditCallbacks struct {
	ApplyCellEdit            func(tableLine, rowIdx, colIdx int, newRaw string) (uint64, int, bool)
	AppendRowAt              func(tableLine int) (uint64, int, bool)
	DeleteTrailingEmptyRowAt func(tableLine int) (uint64, int, bool)
	ExitBelowTable           func(tableLine int) (int, bool)
	SyncCaretByte            func(off int)
	FocusEditorAt            func(off int)
	ToggleSourceAt           func(tableLine int)
	Undo                     func() bool
	Redo                     func() bool
}

type mountedTableState struct {
	snap              TableSnapshot
	snapVer           *ui.Signal[uint64]
	draftSig          *ui.Signal[string]
	activeArea        *ui.TextAreaElement
	pendingCaret      int
	pendingFocusSeq   uint64
	lastSyncPreserved bool
}

// TableEditController coordinates mounted interactive table state and draft synchronization
// across LivePreview renders without dropping focus on every cell keystroke.
type TableEditController struct {
	ActiveSig      *ui.Signal[TableCellRef]
	LastOwnEditVer uint64

	cb                TableEditCallbacks
	mounted           map[int]*mountedTableState
	suppressOnChange  bool
	lastSyncPreserved bool
	focusSeq          atomic.Uint64
}

// NewTableEditController allocates a TableEditController bound to cb.
func NewTableEditController(cb TableEditCallbacks) *TableEditController {
	return &TableEditController{
		ActiveSig: ui.NewSignal(inactiveTableCell),
		cb:        cb,
		mounted:   make(map[int]*mountedTableState),
	}
}

// Callbacks returns a value copy of the controller's wired callbacks.
func (c *TableEditController) Callbacks() TableEditCallbacks { return c.cb }

// ActiveTableLine returns the start line of the currently active table, or -1 if none.
func (c *TableEditController) ActiveTableLine() int {
	if c == nil || c.ActiveSig == nil {
		return -1
	}
	return c.ActiveSig.Peek().TableLine
}

// ActiveCellDraft returns the current raw text of the active cell draft signal.
func (c *TableEditController) ActiveCellDraft() string {
	if c == nil {
		return ""
	}
	act := c.ActiveSig.Peek()
	if act.TableLine < 0 {
		return ""
	}
	mt := c.mounted[act.TableLine]
	if mt == nil {
		return ""
	}
	return mt.draftSig.Peek()
}

// LastSyncPreservedStructure reports whether the latest SyncSnapshot preserved row/column counts
// for the active table (or the latest synced table when inactive).
func (c *TableEditController) LastSyncPreservedStructure() bool {
	if c == nil {
		return false
	}
	if act := c.ActiveSig.Peek(); act.TableLine >= 0 {
		if mt, ok := c.mounted[act.TableLine]; ok {
			return mt.lastSyncPreserved
		}
	}
	return c.lastSyncPreserved
}

// ClearActiveCell deactivates any focused table cell without modifying document content.
func (c *TableEditController) ClearActiveCell() {
	if c == nil || c.ActiveSig == nil {
		return
	}
	if c.ActiveSig.Peek() != inactiveTableCell {
		c.ActiveSig.Set(inactiveTableCell)
	}
}

func (c *TableEditController) ensureMounted(snap TableSnapshot) *mountedTableState {
	if mt, ok := c.mounted[snap.StartLine]; ok {
		return mt
	}
	mt := &mountedTableState{
		snap:         snap,
		snapVer:      ui.NewSignal[uint64](0),
		draftSig:     ui.NewSignal(""),
		pendingCaret: -1,
	}
	c.mounted[snap.StartLine] = mt
	return mt
}

func tableCellRawOrPlain(snap TableSnapshot, rowIdx, colIdx int) string {
	if rowIdx < 0 || rowIdx >= len(snap.Rows) || colIdx < 0 {
		return ""
	}
	r := snap.Rows[rowIdx]
	if colIdx < len(r.RawCells) {
		return UnescapeTableCellText(r.RawCells[colIdx])
	}
	if colIdx < len(r.Cells) {
		return r.Cells[colIdx]
	}
	return ""
}

func tableCellPlain(snap TableSnapshot, rowIdx, colIdx int) string {
	if rowIdx < 0 || rowIdx >= len(snap.Rows) || colIdx < 0 {
		return ""
	}
	r := snap.Rows[rowIdx]
	if colIdx < len(r.Cells) {
		return r.Cells[colIdx]
	}
	return ""
}

// SyncSnapshot updates reactive snapshot signals outside Build (in Watch apply / Project)
// and refreshes the active cell draft when an external edit or Undo/Redo changes bufVer.
func (c *TableEditController) SyncSnapshot(snap TableSnapshot, bufVer uint64) {
	if c == nil {
		return
	}
	mt, existed := c.mounted[snap.StartLine]
	if !existed {
		mt = c.ensureMounted(snap)
		mt.lastSyncPreserved = true
	} else {
		old := mt.snap
		mt.lastSyncPreserved = len(old.Rows) == len(snap.Rows) && len(old.ColWidths) == len(snap.ColWidths)
		mt.snap = snap
		mt.snapVer.Set(mt.snapVer.Peek() + 1)
	}
	c.lastSyncPreserved = mt.lastSyncPreserved

	act := c.ActiveSig.Peek()
	if act.TableLine == snap.StartLine && bufVer != c.LastOwnEditVer {
		if act.Row < 0 || act.Row >= len(snap.Rows) || act.Col < 0 || act.Col >= len(snap.ColWidths) {
			c.ClearActiveCell()
			return
		}
		if mt.activeArea != nil && mt.activeArea.Valid() && mt.activeArea.Composing() {
			return
		}
		nextDraft := tableCellRawOrPlain(snap, act.Row, act.Col)
		if mt.draftSig.Peek() != nextDraft {
			c.suppressOnChange = true
			mt.draftSig.Set(nextDraft)
			c.suppressOnChange = false
		}
	}
}

func (c *TableEditController) activateCell(mt *mountedTableState, tableLine, rowIdx, colIdx, caretRune int) {
	snap := mt.snap
	if len(snap.Rows) == 0 || len(snap.ColWidths) == 0 {
		return
	}
	rowIdx = max(0, min(rowIdx, len(snap.Rows)-1))
	colIdx = max(0, min(colIdx, len(snap.ColWidths)-1))
	draft := tableCellRawOrPlain(snap, rowIdx, colIdx)
	if caretRune < 0 {
		caretRune = utf8.RuneCountInString(draft)
	} else {
		caretRune = max(0, min(caretRune, utf8.RuneCountInString(draft)))
	}

	mt.pendingCaret = caretRune
	mt.pendingFocusSeq = c.focusSeq.Add(1)
	c.suppressOnChange = true
	mt.draftSig.Set(draft)
	c.suppressOnChange = false
	c.ActiveSig.Set(TableCellRef{TableLine: tableLine, Row: rowIdx, Col: colIdx})

	if c.cb.SyncCaretByte != nil && rowIdx < len(snap.Rows) {
		c.cb.SyncCaretByte(snap.Rows[rowIdx].LineStart)
	}
}

func (c *TableEditController) moveCell(mt *mountedTableState, tableLine, rowIdx, colIdx, dRow, dCol int, wrapCols bool) {
	snap := mt.snap
	numRows := len(snap.Rows)
	numCols := len(snap.ColWidths)
	if numRows == 0 || numCols == 0 {
		return
	}
	nr, nc := rowIdx+dRow, colIdx+dCol
	if wrapCols {
		flat := rowIdx*numCols + colIdx + dCol
		total := numRows * numCols
		flat = ((flat % total) + total) % total
		nr, nc = flat/numCols, flat%numCols
	} else {
		if nr < 0 {
			c.ClearActiveCell()
			if c.cb.FocusEditorAt != nil {
				c.cb.FocusEditorAt(max(0, snap.TableStart-1))
			}
			return
		}
		if nr >= numRows {
			c.ClearActiveCell()
			if c.cb.FocusEditorAt != nil {
				c.cb.FocusEditorAt(snap.TableEnd)
			}
			return
		}
		nc = max(0, min(nc, numCols-1))
	}
	c.activateCell(mt, tableLine, nr, nc, -1)
}

func isTableRowEmpty(r TableRowSnapshot) bool {
	cells := r.RawCells
	if len(cells) == 0 {
		cells = r.Cells
	}
	for _, c := range cells {
		if strings.TrimSpace(c) != "" {
			return false
		}
	}
	return true
}

func flattenCellPaste(s string) string {
	s = strings.ReplaceAll(s, "\r\n", " ")
	s = strings.ReplaceAll(s, "\r", " ")
	return strings.ReplaceAll(s, "\n", " ")
}

func (c *TableEditController) handleCellTextKey(k ui.TextKey, mt *mountedTableState, tableLine, rowIdx, colIdx int, canMoveRowUp, canMoveRowDown bool) bool {
	switch {
	case k.Key == ui.KeyTab && k.Mods == 0:
		c.moveCell(mt, tableLine, rowIdx, colIdx, 0, 1, true)
		return true
	case k.Key == ui.KeyTab && k.Mods == ui.Shift:
		c.moveCell(mt, tableLine, rowIdx, colIdx, 0, -1, true)
		return true
	case k.Key == ui.KeyEnter && k.Mods == 0:
		snap := mt.snap
		if rowIdx == len(snap.Rows)-1 && len(snap.Rows) > 0 {
			last := snap.Rows[rowIdx]
			if !last.Header && isTableRowEmpty(last) && strings.TrimSpace(mt.draftSig.Peek()) == "" && c.cb.DeleteTrailingEmptyRowAt != nil {
				if ver, focusByte, ok := c.cb.DeleteTrailingEmptyRowAt(tableLine); ok {
					c.LastOwnEditVer = ver
					c.ClearActiveCell()
					if c.cb.FocusEditorAt != nil {
						c.cb.FocusEditorAt(focusByte)
					}
					return true
				}
			}
			if c.cb.AppendRowAt != nil {
				if ver, newRow, ok := c.cb.AppendRowAt(tableLine); ok {
					c.LastOwnEditVer = ver
					mt.pendingCaret = 0
					mt.pendingFocusSeq = c.focusSeq.Add(1)
					c.suppressOnChange = true
					mt.draftSig.Set("")
					c.suppressOnChange = false
					c.ActiveSig.Set(TableCellRef{TableLine: tableLine, Row: newRow, Col: 0})
					return true
				}
			}
		}
		c.moveCell(mt, tableLine, rowIdx, colIdx, 1, 0, false)
		return true
	case k.Key == ui.KeyEnter && k.Mods == ui.Shift:
		c.moveCell(mt, tableLine, rowIdx, colIdx, -1, 0, false)
		return true
	case k.Key == ui.KeyDown && k.Mods == 0:
		if !canMoveRowDown {
			return false
		}
		if rowIdx >= len(mt.snap.Rows)-1 && c.cb.ExitBelowTable != nil {
			if focusByte, ok := c.cb.ExitBelowTable(tableLine); ok {
				c.ClearActiveCell()
				if c.cb.FocusEditorAt != nil {
					c.cb.FocusEditorAt(focusByte)
				}
				return true
			}
		}
		c.moveCell(mt, tableLine, rowIdx, colIdx, 1, 0, false)
		return true
	case k.Key == ui.KeyUp && k.Mods == 0:
		if !canMoveRowUp {
			return false
		}
		c.moveCell(mt, tableLine, rowIdx, colIdx, -1, 0, false)
		return true
	case k.Key == ui.KeyEscape && k.Mods == 0:
		snap := mt.snap
		off := snap.TableStart
		if rowIdx >= 0 && rowIdx < len(snap.Rows) {
			off = snap.Rows[rowIdx].LineStart
		}
		c.ClearActiveCell()
		if c.cb.FocusEditorAt != nil {
			c.cb.FocusEditorAt(off)
		}
		return true
	case k.Mods == ui.Cmd && k.Key == ui.KeyZ:
		if c.cb.Undo != nil {
			c.cb.Undo()
		}
		return true
	case (k.Mods == ui.Cmd|ui.Shift && k.Key == ui.KeyZ) || (k.Mods == ui.Cmd && k.Key == ui.KeyY):
		if c.cb.Redo != nil {
			c.cb.Redo()
		}
		return true
	case k.Mods == ui.Cmd|ui.Shift && k.Key == ui.KeyT:
		if c.cb.ToggleSourceAt != nil {
			c.cb.ToggleSourceAt(tableLine)
		}
		return true
	default:
		return false
	}
}

// BuildInteractiveTableBlock renders a GFM table with click-to-edit cells, single-line Markdown safety,
// click-offset mapping via ShapeText, and header-delimiter double-click raw-source toggle.
func BuildInteractiveTableBlock(e ui.Element, ctrl *TableEditController, snap TableSnapshot, dark bool) {
	buildTableBlock(e, ctrl, snap, dark)
}

func buildTableBlock(e ui.Element, ctrl *TableEditController, snap TableSnapshot, dark bool) {
	if len(snap.Rows) == 0 || len(snap.ColWidths) == 0 {
		return
	}

	var ctx *ui.Context
	var mt *mountedTableState
	if ctrl != nil {
		ctx = ui.Current()
		mt = ctrl.ensureMounted(snap)
	}
	pal := makeTablePalette(dark)
	colWidths := snap.ColWidths
	totalW := snap.TotalW
	tableLine := snap.StartLine

	e.Style(style.Padding(4, 0)).Children(func() {
		ui.Column().Style(
			style.Width(totalW),
			style.Background(pal.surfaceBg),
			style.BorderWidth(1),
			style.BorderColor(pal.borderClr),
			style.Radius(6),
		).Children(func() {
			for rIdx, r := range snap.Rows {
				rowBg := pal.surfaceBg
				if r.Header {
					rowBg = pal.headerBg
				} else if rIdx%2 == 0 {
					rowBg = pal.altRowBg
				}
				bottomBorder := float32(1)
				if rIdx == len(snap.Rows)-1 {
					bottomBorder = 0
				}

				ui.Row().Style(
					style.Width(totalW-2),
					style.Background(rowBg),
					style.BorderWidth(0, 0, bottomBorder, 0),
					style.BorderColor(pal.borderClr),
				).Children(func() {
					for cIdx, colW := range colWidths {
						textAlignAttr, boxAlignAttr := tableAlignAttrs(snap, cIdx)
						innerW := max(float32(1), colW-16)
						textClr := pal.mutedClr
						weightAttr := style.FontWeight(400)
						if r.Header {
							textClr = pal.fgClr
							weightAttr = style.FontWeight(700)
						}
						cellStyle := style.Of(style.FontSize(13), weightAttr, textAlignAttr)
						thisRef := TableCellRef{TableLine: tableLine, Row: rIdx, Col: cIdx}

						var cellBox ui.Element
						if ctrl != nil {
							cellBox = ui.Column().Style(
								style.Width(colW),
								style.Padding(5, 8),
								boxAlignAttr,
								style.When(func() bool {
									return ctrl.ActiveSig.Get() == thisRef
								}, style.Background(pal.activeCellBg)),
							)
							cellBox.OnPointer(func(ev ui.PointerEvent) {
								if ev.Kind != ui.PointerPress || ev.Button != 0 {
									return
								}
								if r.Header && ev.Clicks >= 2 && ctrl.cb.ToggleSourceAt != nil {
									ctrl.cb.ToggleSourceAt(tableLine)
									return
								}
								if ctrl.ActiveSig.Peek() == thisRef {
									if mt.activeArea != nil && mt.activeArea.Valid() {
										mt.activeArea.Focus()
									}
									return
								}
								curPlain := tableCellPlain(mt.snap, rIdx, cIdx)
								curRaw := tableCellRawOrPlain(mt.snap, rIdx, cIdx)
								lx := max(float32(0), ev.X-8)
								ly := max(float32(0), ev.Y-5)
								plainIdx := 0
								if curPlain != "" {
									plainIdx = ctx.ShapeText(curPlain, cellStyle, innerW).IndexAt(lx, ly)
								}
								rawIdx := mapPlainRuneToRawRune(curPlain, curRaw, plainIdx)
								ctrl.activateCell(mt, tableLine, rIdx, cIdx, rawIdx)
							})
						} else {
							cellBox = ui.Column().Style(
								style.Width(colW),
								style.Padding(5, 8),
								boxAlignAttr,
							)
						}

						cellBox.Children(func() {
							if ctrl == nil {
								ui.Text(tableCellPlain(snap, rIdx, cIdx)).Style(
									style.FontSize(13),
									style.TextColor(textClr),
									weightAttr,
									textAlignAttr,
								)
								return
							}
							ui.Show(func() bool {
								return ctrl.ActiveSig.Get() == thisRef
							}, func() {
								area := ui.TextAreaBase(mt.draftSig).
									Lines(1, 16)
								area.Key("editor.table.cell." + strconv.Itoa(rIdx) + "." + strconv.Itoa(cIdx)).
									Style(
										style.Width(innerW),
										style.Padding(0),
										style.FontSize(13),
										style.TextColor(textClr),
										weightAttr,
										textAlignAttr,
									).
									AutoFocus()

								mt.activeArea = area
								wantCaret := mt.pendingCaret
								mt.pendingCaret = -1
								seqAtBuild := mt.pendingFocusSeq

								ctx.Post(func() {
									if seqAtBuild != mt.pendingFocusSeq || ctrl.ActiveSig.Peek() != thisRef || !area.Valid() {
										return
									}
									if wantCaret >= 0 {
										n := utf8.RuneCountInString(mt.draftSig.Peek())
										c := max(0, min(wantCaret, n))
										area.SetTextSelection(c, c)
									}
									area.Focus()
								})

								area.OnChange(func() {
									if ctrl.suppressOnChange || area.Composing() || ctrl.cb.ApplyCellEdit == nil {
										return
									}
									ver, caretByte, ok := ctrl.cb.ApplyCellEdit(tableLine, rIdx, cIdx, mt.draftSig.Peek())
									if ok {
										ctrl.LastOwnEditVer = ver
										if ctrl.cb.SyncCaretByte != nil {
											ctrl.cb.SyncCaretByte(caretByte)
										}
									}
								})

								area.OnPaste(func(text string) bool {
									if !strings.ContainsAny(text, "\r\n") {
										return false
									}
									flat := flattenCellPaste(text)
									s, e := area.TextSelection()
									area.ReplaceText(s, e, flat)
									return true
								})

								area.OnTextKey(func(k ui.TextKey) bool {
									canUp, canDown := true, true
									if (k.Key == ui.KeyUp || k.Key == ui.KeyDown) && k.Mods == 0 && ctx != nil {
										txt := k.Text()
										if layout := ctx.ShapeText(txt, cellStyle, innerW); layout != nil && len(layout.Lines) > 1 {
											s, e := area.TextSelection()
											if k.Key == ui.KeyUp && layout.LineAt(min(s, e)) > 0 {
												canUp = false
											}
											if k.Key == ui.KeyDown && layout.LineAt(max(s, e)) < len(layout.Lines)-1 {
												canDown = false
											}
										}
									}
									return ctrl.handleCellTextKey(k, mt, tableLine, rIdx, cIdx, canUp, canDown)
								})

								area.OnFocus(func(focused bool) {
									if focused {
										return
									}
									ctx.Post(func() {
										if ctrl.ActiveSig.Peek() != thisRef {
											return
										}
										if area.Valid() && (area.Focused() || area.Composing()) {
											return
										}
										ctrl.ClearActiveCell()
									})
								})
							}, func() {
								ui.Text(func() string {
									_ = mt.snapVer.Get()
									return tableCellPlain(mt.snap, rIdx, cIdx)
								}).Style(
									style.Width(innerW),
									style.FontSize(13),
									style.TextColor(textClr),
									weightAttr,
									textAlignAttr,
								)
							})
						})
					}
				})

				if ctrl != nil && rIdx == 0 && len(snap.Rows) > 1 {
					divider := ui.Box().Style(
						style.Width(totalW-2),
						style.Height(3),
						style.Background(pal.borderClr),
						style.Cursor(style.CursorPointer),
					)
					divider.OnPointer(func(ev ui.PointerEvent) {
						if ev.Kind == ui.PointerPress && ev.Button == 0 && ev.Clicks >= 2 && ctrl.cb.ToggleSourceAt != nil {
							ctrl.cb.ToggleSourceAt(tableLine)
						}
					})
				}
			}
		})
	})
}

// tableEndInSource clamps rawEnd to [tStart, len(src)] and extends an incomplete final line
// (because MyGo parser.Table.End can stop before trailing " |" on the last row).
func tableEndInSource(src string, tStart, rawEnd int) int {
	srcLen := len(src)
	if tStart < 0 {
		tStart = 0
	} else if tStart > srcLen {
		tStart = srcLen
	}
	if rawEnd < tStart {
		rawEnd = tStart
	} else if rawEnd > srcLen {
		rawEnd = srcLen
	}
	if rawEnd > tStart && rawEnd < srcLen && src[rawEnd-1] != '\n' {
		end := lineEndInSource(src, rawEnd)
		if end > rawEnd && src[end-1] == '\r' {
			end--
		}
		rawEnd = end
	}
	return rawEnd
}

// TableLineRangeAt returns the 0-based inclusive [startLine, endLine] of the GFM table
// covering line, if any exists in sess.
func TableLineRangeAt(sess *DocumentSession, line int) (startLine, endLine int, ok bool) {
	if sess == nil || sess.Buffer == nil {
		return 0, 0, false
	}
	sess.SyncASTIfNeeded()
	if sess.AST == nil {
		return 0, 0, false
	}
	src := sess.AST.Source()
	srcLen := len(src)
	for i := range sess.AST.Children(0) {
		b := sess.AST.Block(i)
		if b.Kind != parser.Table {
			continue
		}
		tStart := max(0, min(b.Start, srcLen))
		tEnd := tableEndInSource(src, tStart, b.End)
		endProbe := tStart
		if tEnd > tStart {
			endProbe = tEnd - 1
		}
		l0 := strings.Count(src[:tStart], "\n")
		l1 := strings.Count(src[:endProbe], "\n")
		if line >= l0 && line <= l1 {
			return l0, l1, true
		}
	}
	return 0, 0, false
}

// SessionLineStartByte returns the byte offset of the start of 0-based line in sess.Buffer.
func SessionLineStartByte(sess *DocumentSession, line int) int {
	if sess == nil || sess.Buffer == nil {
		return 0
	}
	snap := sess.Buffer.Snapshot()
	lc := max(1, snap.LineCount())
	return snap.LineStart(max(0, min(line, lc-1)))
}

func findTableSnapshotAtLine(sess *DocumentSession, tableLine int) (TableSnapshot, string, bool) {
	if sess == nil || sess.Buffer == nil {
		return TableSnapshot{}, "", false
	}
	sess.SyncASTIfNeeded()
	if sess.AST == nil {
		return TableSnapshot{}, "", false
	}
	src := sess.Buffer.String()
	srcLen := len(src)
	for i := range sess.AST.Children(0) {
		b := sess.AST.Block(i)
		if b.Kind != parser.Table {
			continue
		}
		if strings.Count(src[:min(b.Start, srcLen)], "\n") != tableLine {
			continue
		}
		snap, ok := ExtractTableSnapshot(sess.AST, i, DefaultTableWidthPx)
		if !ok {
			return TableSnapshot{}, "", false
		}
		return snap, src, true
	}
	return TableSnapshot{}, "", false
}

// ApplyTableCellEdit performs a surgical in-place replacement of one cell in the GFM table
// starting at tableLine inside sess, returning the new buffer version and caret byte offset.
func ApplyTableCellEdit(sess *DocumentSession, tableLine, rowIdx, colIdx int, newRaw string) (uint64, int, bool) {
	snap, src, ok := findTableSnapshotAtLine(sess, tableLine)
	if !ok || rowIdx < 0 || rowIdx >= len(snap.Rows) {
		return 0, 0, false
	}
	r := snap.Rows[rowIdx]
	es, ee, repl, offInRepl, ok := ComputeTableCellEdit(src, r.LineStart, r.LineEnd, len(snap.ColWidths), colIdx, EscapeTableCellText(newRaw))
	if !ok {
		return 0, 0, false
	}
	if !sess.ApplyEdit(es, ee, repl) {
		return sess.Buffer.Version(), es + offInRepl, false
	}
	return sess.Buffer.Version(), es + offInRepl, true
}

// AppendTableRow appends a blank GFM body row preserving column count and buffer line endings (Invariant I2).
func AppendTableRow(sess *DocumentSession, tableLine int) (uint64, int, bool) {
	snap, _, ok := findTableSnapshotAtLine(sess, tableLine)
	if !ok || len(snap.Rows) == 0 || len(snap.ColWidths) == 0 {
		return 0, 0, false
	}
	lastRow := snap.Rows[len(snap.Rows)-1]
	var b strings.Builder
	b.WriteString("\n|")
	for c := 0; c < len(snap.ColWidths); c++ {
		b.WriteString("  |")
	}
	if !sess.ApplyEdit(lastRow.LineEnd, lastRow.LineEnd, b.String()) {
		return 0, 0, false
	}
	return sess.Buffer.Version(), len(snap.Rows), true
}

// DeleteTrailingEmptyTableRow removes the final non-header row if all cells are empty
// and returns a clean byte offset right below the table for exiting edit mode.
func DeleteTrailingEmptyTableRow(sess *DocumentSession, tableLine int) (uint64, int, bool) {
	snap, src, ok := findTableSnapshotAtLine(sess, tableLine)
	if !ok || len(snap.Rows) < 2 {
		return 0, 0, false
	}
	lastRow := snap.Rows[len(snap.Rows)-1]
	if lastRow.Header || !isTableRowEmpty(lastRow) {
		return 0, 0, false
	}
	delStart := lastRow.LineStart
	if delStart >= 1 && src[delStart-1] == '\n' {
		delStart--
	}
	delEnd := lastRow.LineEnd
	repl := ""
	focusOff := delStart
	if delEnd >= len(src) {
		repl = "\n"
		focusOff = delStart + 1
	} else if src[delEnd] == '\n' {
		focusOff = delStart + 1
	}
	if !sess.ApplyEdit(delStart, delEnd, repl) {
		return 0, 0, false
	}
	return sess.Buffer.Version(), focusOff, true
}

// ExitBelowTable returns the byte offset of the line immediately after the table,
// appending a trailing line break at EOF when the table ends at EOF without one.
func ExitBelowTable(sess *DocumentSession, tableLine int) (int, bool) {
	snap, src, ok := findTableSnapshotAtLine(sess, tableLine)
	if !ok || len(snap.Rows) == 0 {
		return 0, false
	}
	lastRow := snap.Rows[len(snap.Rows)-1]
	after := lastRow.LineEnd
	if after < len(src) {
		if src[after] == '\n' {
			return after + 1, true
		}
		return after, true
	}
	if !sess.ApplyEdit(after, after, "\n") {
		return after, true
	}
	return after + 1, true
}
