package doc

import (
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"unicode/utf8"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/egoist/mygo/ui/markdown/parser"
)

const (
	DefaultTableWidthPx float32 = 680
	MinTableColWidthPx  float32 = 72
	MinTableColResizePx float32 = 48
	TableResizeSnapPx   float32 = 6
	tableResizeGripPx   float32 = 6
	tableBorderPx       float32 = 1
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

type TableRowSnapshot struct {
	Header    bool
	Cells     []string
	RawCells  []string
	LineStart int
	LineEnd   int
}

type TableSnapshot struct {
	Rows        []TableRowSnapshot
	Align       []parser.Align
	ColWidths   []float32
	TotalW      float32
	TableStart  int
	TableEnd    int
	StartLine   int
	EndLineExcl int
}

// ExtractTableSnapshot captures an immutable value copy of tableIdx from doc so
// deferred editor.Block callbacks never read a mutated *parser.Document.
func ExtractTableSnapshot(doc *parser.Document, tableIdx int, tableWidthPx float32) (TableSnapshot, bool) {
	return extractTableSnapshotWithLines(doc, tableIdx, tableWidthPx, 0, 0, false)
}

func extractTableSnapshotWithLines(doc *parser.Document, tableIdx int, tableWidthPx float32, startLine, endLine int, haveLines bool) (TableSnapshot, bool) {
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
	if !haveLines {
		startLine = strings.Count(src[:tStart], "\n")
		endLine = strings.Count(src[:endProbe], "\n")
	}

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
		newEndProbe := max(tStart, lastLineEnd-1)
		if haveLines {
			if newEndProbe > endProbe {
				endLine += strings.Count(src[endProbe:newEndProbe], "\n")
			}
		} else {
			endLine = max(endLine, strings.Count(src[:newEndProbe], "\n"))
		}
		tEnd = lastLineEnd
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
	totalW += 2 * tableBorderPx

	return TableSnapshot{
		Rows:        allRows,
		Align:       slices.Clone(tableBlock.Align),
		ColWidths:   colWidths,
		TotalW:      totalW,
		TableStart:  tStart,
		TableEnd:    tEnd,
		StartLine:   startLine,
		EndLineExcl: endLine + 1,
	}, true
}

type tablePalette struct {
	surfaceBg, headerBg, altRowBg, activeCellBg, rangeCellBg, borderClr, resizeAccentClr, fgClr, mutedClr, toolbarBg style.Color
}

func makeTablePalette(dark bool) tablePalette {
	if dark {
		return tablePalette{
			surfaceBg:       style.Hex("#161B22"),
			headerBg:        style.Hex("#1F2937"),
			altRowBg:        style.Hex("#131820"),
			activeCellBg:    style.Hex("#1C2D42"),
			rangeCellBg:     style.Hex("#1B3654"),
			borderClr:       style.Hex("#30363D"),
			resizeAccentClr: style.Hex("#58A6FF"),
			fgClr:           style.Hex("#E6EDF3"),
			mutedClr:        style.Hex("#D0D7DE"),
			toolbarBg:       style.Hex("#0D1117"),
		}
	}
	return tablePalette{
		surfaceBg:       style.Hex("#FFFFFF"),
		headerBg:        style.Hex("#F3F4F6"),
		altRowBg:        style.Hex("#F9FAFB"),
		activeCellBg:    style.Hex("#EFF6FF"),
		rangeCellBg:     style.Hex("#DBEAFE"),
		borderClr:       style.Hex("#D0D7DE"),
		resizeAccentClr: style.Hex("#0969DA"),
		fgClr:           style.Hex("#1F2328"),
		mutedClr:        style.Hex("#57606A"),
		toolbarBg:       style.Hex("#F6F8FA"),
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

func UnescapeTableCellText(s string) string {
	return strings.ReplaceAll(s, `\|`, `|`)
}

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

// TableCellRange identifies a rectangular 2D cell selection inside one rendered GFM table.
type TableCellRange struct {
	TableLine int
	AnchorRow int
	AnchorCol int
	FocusRow  int
	FocusCol  int
}

var inactiveTableCellRange = TableCellRange{
	TableLine: -1,
	AnchorRow: -1,
	AnchorCol: -1,
	FocusRow:  -1,
	FocusCol:  -1,
}

// Valid reports whether the range targets a mounted table coordinate.
func (r TableCellRange) Valid() bool {
	return r.TableLine >= 0 && r.AnchorRow >= 0 && r.AnchorCol >= 0 && r.FocusRow >= 0 && r.FocusCol >= 0
}

// Bounds returns normalized inclusive row/column bounds (minR <= maxR, minC <= maxC).
func (r TableCellRange) Bounds() (minR, maxR, minC, maxC int) {
	minR, maxR = min(r.AnchorRow, r.FocusRow), max(r.AnchorRow, r.FocusRow)
	minC, maxC = min(r.AnchorCol, r.FocusCol), max(r.AnchorCol, r.FocusCol)
	return minR, maxR, minC, maxC
}

// Contains reports whether cell (rowIdx, colIdx) on tableLine falls inside the range.
func (r TableCellRange) Contains(tableLine, rowIdx, colIdx int) bool {
	if !r.Valid() || r.TableLine != tableLine {
		return false
	}
	minR, maxR, minC, maxC := r.Bounds()
	return rowIdx >= minR && rowIdx <= maxR && colIdx >= minC && colIdx <= maxC
}

// CellCount returns the number of cells in the normalized rectangle.
func (r TableCellRange) CellCount() int {
	if !r.Valid() {
		return 0
	}
	minR, maxR, minC, maxC := r.Bounds()
	return (maxR - minR + 1) * (maxC - minC + 1)
}

// IsMultiCell reports whether the range covers two or more distinct cells.
func (r TableCellRange) IsMultiCell() bool {
	return r.CellCount() > 1
}

// EqualTableColRatios returns uniform column width proportions summing to 1.0.
func EqualTableColRatios(cols int) []float32 {
	if cols <= 0 {
		return nil
	}
	ratios := make([]float32, cols)
	each := float32(1) / float32(cols)
	for i := range ratios {
		ratios[i] = each
	}
	return ratios
}

// ResolveTableColWidths maps normalized view-only column ratios onto the table's fixed total width,
// guaranteeing positive column widths without mutating Markdown source (Invariant I2 / Pitfall 4).
func ResolveTableColWidths(baseWidths, ratios []float32) []float32 {
	n := len(baseWidths)
	if n == 0 {
		return nil
	}
	if len(ratios) != n {
		return slices.Clone(baseWidths)
	}
	var totalBase float32
	for _, w := range baseWidths {
		if w > 0 {
			totalBase += w
		}
	}
	if totalBase <= 0 {
		totalBase = float32(n) * MinTableColResizePx
	}

	var ratioSum float32
	out := make([]float32, n)
	for i, r := range ratios {
		if r > 0 {
			ratioSum += r
			out[i] = r
		}
	}
	if ratioSum <= 0 {
		return slices.Clone(baseWidths)
	}

	minCol := min(MinTableColResizePx, totalBase/float32(n))
	var sum float32
	for i := range out {
		w := totalBase * (out[i] / ratioSum)
		if w < minCol {
			w = minCol
		}
		out[i] = w
		sum += w
	}
	for sum > totalBase+0.25 {
		excess := sum - totalBase
		var flex float32
		for _, w := range out {
			if w > minCol+0.25 {
				flex += w - minCol
			}
		}
		if flex <= 0.25 {
			break
		}
		nextSum := float32(0)
		for i, w := range out {
			if w > minCol+0.25 {
				w = max(minCol, w-excess*(w-minCol)/flex)
				out[i] = w
			}
			nextSum += w
		}
		sum = nextSum
	}
	return out
}

// ResizeAdjacentTableCols resizes columns seamIdx and seamIdx+1 while keeping their combined width
// constant, clamping each column to MinTableColResizePx and snapping within TableResizeSnapPx to 50/50.
func ResizeAdjacentTableCols(startWidths []float32, seamIdx int, deltaPx float32) (nextWidths, nextRatios []float32) {
	n := len(startWidths)
	if n < 2 || seamIdx < 0 || seamIdx >= n-1 {
		return slices.Clone(startWidths), EqualTableColRatios(n)
	}
	out := slices.Clone(startWidths)
	pairSum := out[seamIdx] + out[seamIdx+1]
	minW := min(MinTableColResizePx, pairSum*0.5)
	leftW := out[seamIdx] + deltaPx
	if leftW < minW {
		leftW = minW
	}
	if leftW > pairSum-minW {
		leftW = pairSum - minW
	}
	half := pairSum * 0.5
	diff := leftW - half
	if diff < 0 {
		diff = -diff
	}
	if diff <= TableResizeSnapPx && half >= minW {
		leftW = half
	}
	out[seamIdx] = leftW
	out[seamIdx+1] = pairSum - leftW

	var total float32
	for _, w := range out {
		total += w
	}
	ratios := make([]float32, n)
	if total > 0 {
		for i, w := range out {
			ratios[i] = w / total
		}
	}
	return out, ratios
}

type TableEditCallbacks struct {
	ApplyCellEdit            func(tableLine, rowIdx, colIdx int, newRaw string) (uint64, int, bool)
	ClearCellRangeAt         func(tableLine int, rng TableCellRange) (uint64, bool)
	CopyText                 func(text string) error
	AppendRowAt              func(tableLine int) (uint64, int, bool)
	InsertRowAt              func(tableLine, afterRowIdx int) (uint64, int, bool)
	DeleteRowAt              func(tableLine, rowIdx int) (uint64, int, bool)
	InsertColAt              func(tableLine, afterColIdx int) (uint64, int, bool)
	DeleteColAt              func(tableLine, colIdx int) (uint64, int, bool)
	DeleteTrailingEmptyRowAt func(tableLine int) (uint64, int, bool)
	ExitBelowTable           func(tableLine int) (int, bool)
	MoveRowAt                func(tableLine, rowIdx, dir int) (uint64, int, bool)
	SyncCaretByte            func(off int)
	FocusEditorAt            func(off int)
	RefreshView              func()
	ToggleSourceAt           func(tableLine int)
	Undo                     func() bool
	Redo                     func() bool
}

type mountedTableState struct {
	snap              TableSnapshot
	snapVer           *ui.Signal[uint64]
	widthVer          *ui.Signal[uint64]
	draftSig          *ui.Signal[string]
	activeArea        *ui.TextAreaElement
	tableBox          ui.Element
	rowEls            []ui.Element
	customColRatios   []float32
	effWidths         []float32
	pendingCaret      int
	pendingFocusSeq   uint64
	pendingGridFocus  uint64
	lastSyncPreserved bool

	resizing          bool
	resizeSeam        int
	resizeStartX      float32
	resizeStartWidths []float32

	dragSelecting    bool
	dragAnchorRow    int
	dragAnchorCol    int
	dragStartedMulti bool
}

type TableEditController struct {
	ActiveSig      *ui.Signal[TableCellRef]
	RangeSig       *ui.Signal[TableCellRange]
	LastOwnEditVer uint64

	cb                TableEditCallbacks
	mounted           map[int]*mountedTableState
	suppressOnChange  bool
	lastSyncPreserved bool
	lastResizedLine   int
	focusSeq          atomic.Uint64
}

func NewTableEditController(cb TableEditCallbacks) *TableEditController {
	return &TableEditController{
		ActiveSig:       ui.NewSignal(inactiveTableCell),
		RangeSig:        ui.NewSignal(inactiveTableCellRange),
		cb:              cb,
		mounted:         make(map[int]*mountedTableState),
		lastResizedLine: -1,
	}
}

func (c *TableEditController) Callbacks() TableEditCallbacks { return c.cb }

// ActiveTableLine returns the start line of the currently active table, or -1 if none.
func (c *TableEditController) ActiveTableLine() int {
	if c == nil || c.ActiveSig == nil {
		return -1
	}
	return c.ActiveSig.Peek().TableLine
}

// ActiveRange returns the current 2D cell-range selection snapshot.
func (c *TableEditController) ActiveRange() TableCellRange {
	if c == nil || c.RangeSig == nil {
		return inactiveTableCellRange
	}
	return c.RangeSig.Peek()
}

// LastResizedTableLine returns the start line of the most recently resized mounted table, or -1.
func (c *TableEditController) LastResizedTableLine() int {
	if c == nil || c.lastResizedLine < 0 {
		return -1
	}
	if _, ok := c.mounted[c.lastResizedLine]; ok {
		return c.lastResizedLine
	}
	return -1
}

// EngagedTableLine returns the active cell's table line, or the active 2D range's table line, or -1.
func (c *TableEditController) EngagedTableLine() int {
	if line := c.ActiveTableLine(); line >= 0 {
		return line
	}
	if rng := c.ActiveRange(); rng.Valid() {
		return rng.TableLine
	}
	return -1
}

func (mt *mountedTableState) recomputeEffectiveWidths() {
	if mt == nil {
		return
	}
	mt.effWidths = ResolveTableColWidths(mt.snap.ColWidths, mt.customColRatios)
}

func (mt *mountedTableState) effectiveColWidths() []float32 {
	if mt == nil {
		return nil
	}
	if len(mt.effWidths) == len(mt.snap.ColWidths) && len(mt.effWidths) > 0 {
		return mt.effWidths
	}
	mt.recomputeEffectiveWidths()
	return mt.effWidths
}

func (mt *mountedTableState) colWidthAt(cIdx int) float32 {
	widths := mt.effectiveColWidths()
	if cIdx >= 0 && cIdx < len(widths) {
		return widths[cIdx]
	}
	if cIdx >= 0 && cIdx < len(mt.snap.ColWidths) {
		return mt.snap.ColWidths[cIdx]
	}
	return MinTableColWidthPx
}

func (mt *mountedTableState) cellAtWindowPoint(p ui.Point) (rowIdx, colIdx int, ok bool) {
	if mt == nil || !mt.tableBox.Valid() || len(mt.rowEls) == 0 {
		return 0, 0, false
	}
	tb := mt.tableBox.Bounds()
	widths := mt.effectiveColWidths()
	if tb.W <= 0 || len(widths) == 0 {
		return 0, 0, false
	}

	rMatch := len(mt.rowEls) - 1
	foundRow := false
	for r, rel := range mt.rowEls {
		if !rel.Valid() {
			continue
		}
		rb := rel.Bounds()
		if rb.H <= 0 {
			continue
		}
		foundRow = true
		if p.Y <= rb.Y+rb.H {
			rMatch = r
			break
		}
	}
	if !foundRow {
		return 0, 0, false
	}

	x := tb.X + tableBorderPx
	cMatch := len(widths) - 1
	for c, w := range widths {
		if p.X < x+w {
			cMatch = c
			break
		}
		x += w
	}
	return rMatch, cMatch, true
}

// ColumnWidths returns the effective view-only widths currently used for tableLine.
func (c *TableEditController) ColumnWidths(tableLine int) []float32 {
	if c == nil {
		return nil
	}
	mt, ok := c.mounted[tableLine]
	if !ok {
		return nil
	}
	return slices.Clone(mt.effectiveColWidths())
}

// SetColumnRatios applies view-only column proportions to tableLine without mutating document text.
func (c *TableEditController) SetColumnRatios(tableLine int, ratios []float32) bool {
	if c == nil {
		return false
	}
	mt, ok := c.mounted[tableLine]
	if !ok || len(mt.snap.ColWidths) == 0 || len(ratios) != len(mt.snap.ColWidths) {
		return false
	}
	c.lastResizedLine = tableLine
	mt.customColRatios = slices.Clone(ratios)
	mt.recomputeEffectiveWidths()
	mt.widthVer.Set(mt.widthVer.Peek() + 1)
	if c.cb.RefreshView != nil {
		c.cb.RefreshView()
	}
	return true
}

// ResetColumnWidthsEqual restores equal column proportions for tableLine in view state only.
func (c *TableEditController) ResetColumnWidthsEqual(tableLine int) bool {
	if c == nil {
		return false
	}
	mt, ok := c.mounted[tableLine]
	if !ok || len(mt.snap.ColWidths) == 0 {
		return false
	}
	return c.SetColumnRatios(tableLine, EqualTableColRatios(len(mt.snap.ColWidths)))
}

// ResetColumnWidthsDefault clears custom proportions back to auto CJK display-weighted column widths.
func (c *TableEditController) ResetColumnWidthsDefault(tableLine int) bool {
	if c == nil {
		return false
	}
	mt, ok := c.mounted[tableLine]
	if !ok || len(mt.snap.ColWidths) == 0 {
		return false
	}
	mt.customColRatios = nil
	mt.recomputeEffectiveWidths()
	mt.widthVer.Set(mt.widthVer.Peek() + 1)
	if c.cb.RefreshView != nil {
		c.cb.RefreshView()
	}
	return true
}

// SelectCellRange updates the explicit 2D cell selection clamped to the mounted table dimensions.
func (c *TableEditController) SelectCellRange(tableLine, r0, c0, r1, c1 int) bool {
	if c == nil || c.RangeSig == nil {
		return false
	}
	mt, ok := c.mounted[tableLine]
	if !ok || len(mt.snap.Rows) == 0 || len(mt.snap.ColWidths) == 0 {
		return false
	}
	maxR := len(mt.snap.Rows) - 1
	maxC := len(mt.snap.ColWidths) - 1
	next := TableCellRange{
		TableLine: tableLine,
		AnchorRow: max(0, min(r0, maxR)),
		AnchorCol: max(0, min(c0, maxC)),
		FocusRow:  max(0, min(r1, maxR)),
		FocusCol:  max(0, min(c1, maxC)),
	}
	if c.RangeSig.Peek() != next {
		c.RangeSig.Set(next)
		if c.cb.RefreshView != nil {
			c.cb.RefreshView()
		}
	}
	return true
}

// ClearCellRange clears the active 2D cell selection.
func (c *TableEditController) ClearCellRange() {
	if c == nil || c.RangeSig == nil {
		return
	}
	if c.RangeSig.Peek() != inactiveTableCellRange {
		c.RangeSig.Set(inactiveTableCellRange)
		if c.cb.RefreshView != nil {
			c.cb.RefreshView()
		}
	}
}

// ClearAllEngagement clears both single-cell edit activation and 2D cell-range selection.
func (c *TableEditController) ClearAllEngagement() {
	c.ClearActiveCell()
	c.ClearCellRange()
}

// ActivateCellAt forces focus into rendered cell (rowIdx, colIdx) on tableLine when mounted.
func (c *TableEditController) ActivateCellAt(tableLine, rowIdx, colIdx, caretRune int) bool {
	if c == nil {
		return false
	}
	mt, ok := c.mounted[tableLine]
	if !ok {
		return false
	}
	c.ClearCellRange()
	c.activateCell(mt, tableLine, rowIdx, colIdx, caretRune)
	return true
}

// FocusTableGrid schedules focus onto the mounted table grid element so range key shortcuts apply.
func (c *TableEditController) FocusTableGrid(tableLine int, ctx *ui.Context) {
	if c == nil {
		return
	}
	mt, ok := c.mounted[tableLine]
	if !ok {
		return
	}
	seq := c.focusSeq.Add(1)
	mt.pendingGridFocus = seq
	post := func() {
		if seq != mt.pendingGridFocus || c.ActiveSig.Peek().TableLine >= 0 || c.RangeSig.Peek().TableLine != tableLine {
			return
		}
		if mt.tableBox.Valid() {
			mt.tableBox.Focus()
		}
	}
	if ctx != nil {
		ctx.Post(post)
	} else {
		post()
	}
}

// ExportTableCellRangeTSV formats cells inside rng as tab-separated rows joined by LF.
func ExportTableCellRangeTSV(snap TableSnapshot, rng TableCellRange) string {
	if !rng.Valid() || len(snap.Rows) == 0 || len(snap.ColWidths) == 0 {
		return ""
	}
	minR, maxR, minC, maxC := rng.Bounds()
	minR = max(0, minR)
	maxR = min(len(snap.Rows)-1, maxR)
	minC = max(0, minC)
	maxC = min(len(snap.ColWidths)-1, maxC)
	if minR > maxR || minC > maxC {
		return ""
	}
	var b strings.Builder
	for r := minR; r <= maxR; r++ {
		if r > minR {
			b.WriteByte('\n')
		}
		for c := minC; c <= maxC; c++ {
			if c > minC {
				b.WriteByte('\t')
			}
			val := strings.ReplaceAll(tableCellPlain(snap, r, c), "\t", " ")
			val = flattenCellPaste(val)
			b.WriteString(val)
		}
	}
	return b.String()
}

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
		widthVer:     ui.NewSignal[uint64](0),
		draftSig:     ui.NewSignal(""),
		pendingCaret: -1,
	}
	mt.recomputeEffectiveWidths()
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
		colsChanged := len(old.ColWidths) != len(snap.ColWidths)
		mt.lastSyncPreserved = len(old.Rows) == len(snap.Rows) && !colsChanged
		mt.snap = snap
		if colsChanged {
			mt.customColRatios = nil
			mt.recomputeEffectiveWidths()
			mt.widthVer.Set(mt.widthVer.Peek() + 1)
		} else {
			mt.recomputeEffectiveWidths()
		}
		mt.snapVer.Set(mt.snapVer.Peek() + 1)
	}
	c.lastSyncPreserved = mt.lastSyncPreserved

	if rng := c.RangeSig.Peek(); rng.TableLine == snap.StartLine {
		if len(snap.Rows) == 0 || len(snap.ColWidths) == 0 {
			c.ClearCellRange()
		} else {
			maxR := len(snap.Rows) - 1
			maxC := len(snap.ColWidths) - 1
			clamped := TableCellRange{
				TableLine: snap.StartLine,
				AnchorRow: max(0, min(rng.AnchorRow, maxR)),
				AnchorCol: max(0, min(rng.AnchorCol, maxC)),
				FocusRow:  max(0, min(rng.FocusRow, maxR)),
				FocusCol:  max(0, min(rng.FocusCol, maxC)),
			}
			if clamped != rng {
				c.RangeSig.Set(clamped)
			}
		}
	}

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

	c.ClearCellRange()
	mt.pendingCaret = caretRune
	mt.pendingFocusSeq = c.focusSeq.Add(1)
	c.suppressOnChange = true
	mt.draftSig.Set(draft)
	c.suppressOnChange = false
	c.ActiveSig.Set(TableCellRef{TableLine: tableLine, Row: rowIdx, Col: colIdx})

	if c.cb.SyncCaretByte != nil && rowIdx < len(snap.Rows) {
		c.cb.SyncCaretByte(snap.Rows[rowIdx].LineStart)
	}
	if c.cb.RefreshView != nil {
		c.cb.RefreshView()
	}
}

// ActivateRowAtLine mounts/focuses cell (rowIdx, 0) for bufferLine inside tableLine without
// synchronously triggering WorkspaceModel callbacks during ui.Watch layout evaluation.
func (c *TableEditController) ActivateRowAtLine(tableLine, bufferLine int) bool {
	if c == nil {
		return false
	}
	mt, ok := c.mounted[tableLine]
	if !ok || len(mt.snap.Rows) == 0 || len(mt.snap.ColWidths) == 0 {
		return false
	}
	rowIdx := 0
	if bufferLine >= tableLine+2 {
		rowIdx = min(len(mt.snap.Rows)-1, bufferLine-tableLine-1)
	}
	draft := tableCellRawOrPlain(mt.snap, rowIdx, 0)
	mt.pendingCaret = 0
	mt.pendingFocusSeq = c.focusSeq.Add(1)
	c.suppressOnChange = true
	mt.draftSig.Set(draft)
	c.suppressOnChange = false
	c.ActiveSig.Set(TableCellRef{TableLine: tableLine, Row: rowIdx, Col: 0})
	return true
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

func (c *TableEditController) handleCellTextKey(ctx *ui.Context, k ui.TextKey, mt *mountedTableState, tableLine, rowIdx, colIdx int, canMoveRowUp, canMoveRowDown bool) bool {
	switch {
	case k.Key == ui.KeyTab && k.Mods == 0:
		c.moveCell(mt, tableLine, rowIdx, colIdx, 0, 1, true)
		return true
	case k.Key == ui.KeyTab && k.Mods == ui.Shift:
		c.moveCell(mt, tableLine, rowIdx, colIdx, 0, -1, true)
		return true
	case k.Mods == ui.Shift && (k.Key == ui.KeyUp || k.Key == ui.KeyDown):
		if (k.Key == ui.KeyUp && !canMoveRowUp) || (k.Key == ui.KeyDown && !canMoveRowDown) {
			return false
		}
		if (k.Key == ui.KeyUp && rowIdx <= 0) || (k.Key == ui.KeyDown && rowIdx >= len(mt.snap.Rows)-1) {
			return true
		}
		nextR := rowIdx + 1
		if k.Key == ui.KeyUp {
			nextR = rowIdx - 1
		}
		if c.SelectCellRange(tableLine, rowIdx, colIdx, nextR, colIdx) {
			c.ClearActiveCell()
			c.FocusTableGrid(tableLine, ctx)
			return true
		}
		return false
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
	case k.Mods == ui.Alt && (k.Key == ui.KeyUp || k.Key == ui.KeyDown):
		if mt.activeArea != nil && mt.activeArea.Valid() && mt.activeArea.Composing() {
			return true
		}
		dir := 1
		if k.Key == ui.KeyUp {
			dir = -1
		}
		// Protect header row (0) and separator boundary (rowIdx 1 cannot move up).
		if rowIdx == 0 || (rowIdx == 1 && dir < 0) || (rowIdx >= len(mt.snap.Rows)-1 && dir > 0) {
			return true
		}
		if c.cb.MoveRowAt != nil {
			if ver, newRow, ok := c.cb.MoveRowAt(tableLine, rowIdx, dir); ok {
				c.LastOwnEditVer = ver
				nextDraft := tableCellRawOrPlain(mt.snap, rowIdx, colIdx)
				if newRow >= 0 && newRow < len(mt.snap.Rows) {
					c.suppressOnChange = true
					mt.draftSig.Set(nextDraft)
					c.suppressOnChange = false
				}
				mt.pendingCaret = -1
				mt.pendingFocusSeq = c.focusSeq.Add(1)
				c.ActiveSig.Set(TableCellRef{TableLine: tableLine, Row: newRow, Col: colIdx})
			}
		}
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

func (c *TableEditController) handleGridKey(ctx *ui.Context, k ui.KeyEvent, mt *mountedTableState, tableLine int) bool {
	if c.ActiveSig.Peek().TableLine >= 0 {
		return false
	}
	rng := c.RangeSig.Peek()
	if rng.TableLine != tableLine || !rng.Valid() {
		return false
	}
	numRows := len(mt.snap.Rows)
	numCols := len(mt.snap.ColWidths)
	if numRows == 0 || numCols == 0 {
		return false
	}
	switch {
	case k.Mods == ui.Cmd && k.Key == ui.KeyC:
		if c.cb.CopyText != nil {
			_ = c.cb.CopyText(ExportTableCellRangeTSV(mt.snap, rng))
		}
		return true
	case k.Mods == 0 && (k.Key == ui.KeyBackspace || k.Key == ui.KeyDelete):
		if c.cb.ClearCellRangeAt != nil {
			if ver, ok := c.cb.ClearCellRangeAt(tableLine, rng); ok {
				c.LastOwnEditVer = ver
			}
		}
		return true
	case k.Mods == ui.Shift && (k.Key == ui.KeyUp || k.Key == ui.KeyDown || k.Key == ui.KeyLeft || k.Key == ui.KeyRight):
		fr, fc := rng.FocusRow, rng.FocusCol
		switch k.Key {
		case ui.KeyUp:
			fr = max(0, fr-1)
		case ui.KeyDown:
			fr = min(numRows-1, fr+1)
		case ui.KeyLeft:
			fc = max(0, fc-1)
		case ui.KeyRight:
			fc = min(numCols-1, fc+1)
		}
		c.SelectCellRange(tableLine, rng.AnchorRow, rng.AnchorCol, fr, fc)
		return true
	case k.Mods == 0 && (k.Key == ui.KeyUp || k.Key == ui.KeyDown || k.Key == ui.KeyLeft || k.Key == ui.KeyRight):
		dRow, dCol := 0, 0
		switch k.Key {
		case ui.KeyUp:
			dRow = -1
		case ui.KeyDown:
			dRow = 1
		case ui.KeyLeft:
			dCol = -1
		case ui.KeyRight:
			dCol = 1
		}
		c.ClearCellRange()
		c.moveCell(mt, tableLine, rng.FocusRow, rng.FocusCol, dRow, dCol, false)
		return true
	case k.Mods == 0 && (k.Key == ui.KeyEnter || k.Key == ui.KeyTab):
		minR, _, minC, _ := rng.Bounds()
		c.ClearCellRange()
		c.activateCell(mt, tableLine, minR, minC, -1)
		return true
	case k.Mods == 0 && k.Key == ui.KeyEscape:
		off := mt.snap.TableStart
		if rng.FocusRow >= 0 && rng.FocusRow < numRows {
			off = mt.snap.Rows[rng.FocusRow].LineStart
		}
		c.ClearCellRange()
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
		_ = ctx
		return false
	}
}

func (c *TableEditController) engagedCellCoord(tableLine int) (rowIdx, colIdx int) {
	if act := c.ActiveSig.Peek(); act.TableLine == tableLine && act.Row >= 0 && act.Col >= 0 {
		return act.Row, act.Col
	}
	if rng := c.RangeSig.Peek(); rng.TableLine == tableLine && rng.Valid() {
		return rng.FocusRow, rng.FocusCol
	}
	return 0, 0
}

// PerformStructureOp applies an interactive table row/column/reset action on tableLine.
func (c *TableEditController) PerformStructureOp(ctx *ui.Context, tableLine int, op string) bool {
	if c == nil {
		return false
	}
	mt, ok := c.mounted[tableLine]
	if !ok || len(mt.snap.Rows) == 0 || len(mt.snap.ColWidths) == 0 {
		return false
	}
	refRow, refCol := c.engagedCellCoord(tableLine)
	switch op {
	case "reset_col_widths":
		return c.ResetColumnWidthsEqual(tableLine)
	case "insert_row_below":
		if c.cb.InsertRowAt == nil {
			return false
		}
		if ver, newRow, applied := c.cb.InsertRowAt(tableLine, refRow); applied {
			c.LastOwnEditVer = ver
			c.ClearCellRange()
			mt.pendingCaret = 0
			mt.pendingFocusSeq = c.focusSeq.Add(1)
			c.suppressOnChange = true
			mt.draftSig.Set("")
			c.suppressOnChange = false
			c.ActiveSig.Set(TableCellRef{TableLine: tableLine, Row: newRow, Col: refCol})
			return true
		}
		return false
	case "delete_row":
		if c.cb.DeleteRowAt == nil {
			return false
		}
		if _, nextRow, applied := c.cb.DeleteRowAt(tableLine, refRow); applied {
			c.ClearCellRange()
			if nextRow > 0 {
				mt.pendingCaret = 0
				mt.pendingFocusSeq = c.focusSeq.Add(1)
				c.ActiveSig.Set(TableCellRef{TableLine: tableLine, Row: nextRow, Col: refCol})
			} else {
				c.ClearActiveCell()
				if c.cb.FocusEditorAt != nil {
					c.cb.FocusEditorAt(mt.snap.TableStart)
				}
			}
			return true
		}
		return false
	case "insert_col_right":
		if c.cb.InsertColAt == nil {
			return false
		}
		if ver, newCol, applied := c.cb.InsertColAt(tableLine, refCol); applied {
			c.LastOwnEditVer = ver
			c.ClearCellRange()
			mt.pendingCaret = 0
			mt.pendingFocusSeq = c.focusSeq.Add(1)
			c.suppressOnChange = true
			mt.draftSig.Set("")
			c.suppressOnChange = false
			c.ActiveSig.Set(TableCellRef{TableLine: tableLine, Row: refRow, Col: newCol})
			return true
		}
		return false
	case "delete_col":
		if c.cb.DeleteColAt == nil {
			return false
		}
		if _, nextCol, applied := c.cb.DeleteColAt(tableLine, refCol); applied {
			c.ClearCellRange()
			mt.pendingCaret = 0
			mt.pendingFocusSeq = c.focusSeq.Add(1)
			c.ActiveSig.Set(TableCellRef{TableLine: tableLine, Row: refRow, Col: nextCol})
			_ = ctx
			return true
		}
		return false
	default:
		return false
	}
}

func buildTableToolbar(ctx *ui.Context, ctrl *TableEditController, tableLine int, totalW float32, pal tablePalette) {
	ui.Show(func() bool {
		return ctrl.ActiveSig.Get().TableLine == tableLine || ctrl.RangeSig.Get().TableLine == tableLine
	}, func() {
		ui.Row().Key("editor.table.toolbar."+strconv.Itoa(tableLine)).Style(
			style.Width(totalW-2*tableBorderPx),
			style.Height(26),
			style.Padding(3, 6),
			style.Gap(6),
			style.Align(style.Center),
			style.Background(pal.toolbarBg),
			style.BorderWidth(1, 0, 0, 0),
			style.BorderColor(pal.borderClr),
		).Children(func() {
			makeBtn := func(key, label, op string) {
				btn := ui.Box().
					Key(key).
					KeepFocus().
					Style(
						style.Padding(2, 6),
						style.Radius(4),
						style.Background(pal.headerBg),
						style.BorderWidth(1),
						style.BorderColor(pal.borderClr),
						style.Cursor(style.CursorPointer),
						style.Hover(style.BorderColor(pal.resizeAccentClr)),
					)
				btn.OnPointer(func(ev ui.PointerEvent) {
					if ev.Kind == ui.PointerPress && ev.Button == 0 {
						ctrl.PerformStructureOp(ctx, tableLine, op)
					}
				})
				btn.Children(func() {
					ui.Text(label).Style(
						style.FontSize(11),
						style.TextColor(pal.fgClr),
					)
				})
			}
			makeBtn("editor.table.btn.insert_row", "+Row", "insert_row_below")
			makeBtn("editor.table.btn.delete_row", "-Row", "delete_row")
			makeBtn("editor.table.btn.insert_col", "+Col", "insert_col_right")
			makeBtn("editor.table.btn.delete_col", "-Col", "delete_col")
			makeBtn("editor.table.btn.reset_widths", "Reset W", "reset_col_widths")
		})
	})
}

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
		mt.rowEls = make([]ui.Element, len(snap.Rows))
	}
	pal := makeTablePalette(dark)
	colWidths := snap.ColWidths
	totalW := snap.TotalW
	tableLine := snap.StartLine

	e.Style(style.Padding(4, 0)).Children(func() {
		tableCol := ui.Column().Style(
			style.Width(totalW),
			style.Background(pal.surfaceBg),
			style.BorderWidth(tableBorderPx),
			style.BorderColor(pal.borderClr),
			style.Radius(6),
		)
		if ctrl != nil {
			mt.tableBox = tableCol
			tableCol.Key("editor.table.grid." + strconv.Itoa(tableLine)).
				Focusable().
				OnKey(func(k ui.KeyEvent) bool {
					return ctrl.handleGridKey(ctx, k, mt, tableLine)
				}).
				OnFocus(func(focused bool) {
					if focused || ctx == nil {
						return
					}
					ctx.Post(func() {
						if mt.dragSelecting || ctrl.ActiveSig.Peek().TableLine == tableLine {
							return
						}
						if tableCol.Valid() && (tableCol.Focused() || tableCol.FocusWithin()) {
							return
						}
						if ctrl.RangeSig.Peek().TableLine == tableLine {
							ctrl.ClearCellRange()
						}
					})
				})
		}
		tableCol.Children(func() {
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

				rowEl := ui.Row().Style(
					style.Width(totalW-2*tableBorderPx),
					style.Background(rowBg),
					style.BorderWidth(0, 0, bottomBorder, 0),
					style.BorderColor(pal.borderClr),
				)
				if mt != nil {
					mt.rowEls[rIdx] = rowEl
				}
				rowEl.Children(func() {
					for cIdx, colW := range colWidths {
						textAlignAttr, boxAlignAttr := tableAlignAttrs(snap, cIdx)
						rightBorder := float32(0)
						if cIdx < len(colWidths)-1 {
							rightBorder = 1
						}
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
								style.Position(style.Relative),
								style.Width(func() float32 {
									_ = mt.widthVer.Get()
									return mt.colWidthAt(cIdx)
								}),
								style.Padding(5, 8),
								style.BorderWidth(0, rightBorder, 0, 0),
								style.BorderColor(pal.borderClr),
								boxAlignAttr,
								style.When(func() bool {
									return ctrl.ActiveSig.Get() == thisRef
								}, style.Background(pal.activeCellBg)),
								style.When(func() bool {
									return ctrl.RangeSig.Get().Contains(tableLine, rIdx, cIdx)
								}, style.Background(pal.rangeCellBg)),
							)
							cellBox.OnPointer(func(ev ui.PointerEvent) {
								if ev.Button != 0 {
									return
								}
								switch ev.Kind {
								case ui.PointerPress:
									if r.Header && ev.Clicks >= 2 && ev.Mods&ui.Shift == 0 && ctrl.cb.ToggleSourceAt != nil {
										ctrl.cb.ToggleSourceAt(tableLine)
										return
									}
									if ev.Mods&ui.Shift != 0 {
										ar, ac := rIdx, cIdx
										if prevRng := ctrl.RangeSig.Peek(); prevRng.TableLine == tableLine && prevRng.Valid() {
											ar, ac = prevRng.AnchorRow, prevRng.AnchorCol
										} else if act := ctrl.ActiveSig.Peek(); act.TableLine == tableLine && act.Row >= 0 && act.Col >= 0 {
											ar, ac = act.Row, act.Col
										}
										ctrl.SelectCellRange(tableLine, ar, ac, rIdx, cIdx)
										if ar != rIdx || ac != cIdx {
											ctrl.ClearActiveCell()
											ctrl.FocusTableGrid(tableLine, ctx)
										}
										return
									}
									mt.dragSelecting = true
									mt.dragAnchorRow = rIdx
									mt.dragAnchorCol = cIdx
									mt.dragStartedMulti = false
									if ctrl.ActiveSig.Peek() == thisRef {
										ctrl.ClearCellRange()
										if mt.activeArea != nil && mt.activeArea.Valid() {
											mt.activeArea.Focus()
										}
										return
									}
									curPlain := tableCellPlain(mt.snap, rIdx, cIdx)
									curRaw := tableCellRawOrPlain(mt.snap, rIdx, cIdx)
									effInnerW := max(float32(1), mt.colWidthAt(cIdx)-16-rightBorder)
									lx := max(float32(0), ev.X-8)
									ly := max(float32(0), ev.Y-5)
									plainIdx := 0
									if curPlain != "" {
										plainIdx = ctx.ShapeText(curPlain, cellStyle, effInnerW).IndexAt(lx, ly)
									}
									rawIdx := mapPlainRuneToRawRune(curPlain, curRaw, plainIdx)
									ctrl.activateCell(mt, tableLine, rIdx, cIdx, rawIdx)
								case ui.PointerMove:
									if !mt.dragSelecting {
										return
									}
									hr, hc, ok := mt.cellAtWindowPoint(ev.Window)
									if !ok {
										return
									}
									if hr != mt.dragAnchorRow || hc != mt.dragAnchorCol {
										mt.dragStartedMulti = true
										ctrl.SelectCellRange(tableLine, mt.dragAnchorRow, mt.dragAnchorCol, hr, hc)
										ctrl.ClearActiveCell()
									} else if mt.dragStartedMulti {
										ctrl.SelectCellRange(tableLine, mt.dragAnchorRow, mt.dragAnchorCol, hr, hc)
									}
								case ui.PointerRelease, ui.PointerCancel:
									if !mt.dragSelecting {
										return
									}
									wasMulti := mt.dragStartedMulti
									ar, ac := mt.dragAnchorRow, mt.dragAnchorCol
									mt.dragSelecting = false
									mt.dragStartedMulti = false
									if wasMulti {
										if ctrl.RangeSig.Peek().IsMultiCell() {
											ctrl.FocusTableGrid(tableLine, ctx)
										} else {
											ctrl.ClearCellRange()
											ctrl.activateCell(mt, tableLine, ar, ac, -1)
										}
									}
								}
							})
						} else {
							cellBox = ui.Column().Style(
								style.Width(colW),
								style.Padding(5, 8),
								style.BorderWidth(0, rightBorder, 0, 0),
								style.BorderColor(pal.borderClr),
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
								area.Key("editor.table.cell."+strconv.Itoa(rIdx)+"."+strconv.Itoa(cIdx)).
									Style(
										style.Width(func() float32 {
											_ = mt.widthVer.Get()
											return max(float32(1), mt.colWidthAt(cIdx)-16-rightBorder)
										}),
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
									effInnerW := max(float32(1), mt.colWidthAt(cIdx)-16-rightBorder)
									if (k.Key == ui.KeyUp || k.Key == ui.KeyDown) && (k.Mods == 0 || k.Mods == ui.Shift) && ctx != nil {
										txt := k.Text()
										if layout := ctx.ShapeText(txt, cellStyle, effInnerW); layout != nil && len(layout.Lines) > 1 {
											s, e := area.TextSelection()
											if k.Key == ui.KeyUp && layout.LineAt(min(s, e)) > 0 {
												canUp = false
											}
											if k.Key == ui.KeyDown && layout.LineAt(max(s, e)) < len(layout.Lines)-1 {
												canDown = false
											}
										}
									}
									return ctrl.handleCellTextKey(ctx, k, mt, tableLine, rIdx, cIdx, canUp, canDown)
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
									style.Width(func() float32 {
										_ = mt.widthVer.Get()
										return max(float32(1), mt.colWidthAt(cIdx)-16-rightBorder)
									}),
									style.FontSize(13),
									style.TextColor(textClr),
									weightAttr,
									textAlignAttr,
								)
							})

							if cIdx < len(colWidths)-1 {
								seam := cIdx
								grip := ui.Box().
									Key("editor.table.col_grip."+strconv.Itoa(rIdx)+"."+strconv.Itoa(cIdx)).
									KeepFocus().
									Style(
										style.Position(style.Absolute),
										style.Top(0),
										style.Bottom(0),
										style.Right(0),
										style.Width(tableResizeGripPx),
										style.ZIndex(3),
										style.Cursor(style.CursorResizeColumn),
										style.Hover(style.BorderWidth(0, 2, 0, 0), style.BorderColor(pal.resizeAccentClr)),
										style.Pressed(style.BorderWidth(0, 2, 0, 0), style.BorderColor(pal.resizeAccentClr)),
									)
								grip.OnPointer(func(ev ui.PointerEvent) {
									if ev.Button != 0 {
										return
									}
									switch ev.Kind {
									case ui.PointerPress:
										if ev.Clicks >= 2 {
											mt.resizing = false
											ctrl.ResetColumnWidthsEqual(tableLine)
											return
										}
										mt.resizing = true
										mt.resizeSeam = seam
										mt.resizeStartX = ev.Window.X
										mt.resizeStartWidths = slices.Clone(mt.effectiveColWidths())
									case ui.PointerMove:
										if !mt.resizing {
											return
										}
										_, ratios := ResizeAdjacentTableCols(mt.resizeStartWidths, mt.resizeSeam, ev.Window.X-mt.resizeStartX)
										ctrl.SetColumnRatios(tableLine, ratios)
									case ui.PointerRelease, ui.PointerCancel:
										mt.resizing = false
									}
								})
							}
						})
					}
				})

				if ctrl != nil && rIdx == 0 && len(snap.Rows) > 1 {
					divider := ui.Box().Style(
						style.Width(totalW-2*tableBorderPx),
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
			if ctrl != nil {
				buildTableToolbar(ctx, ctrl, tableLine, totalW, pal)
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

func TableLineRangeAt(sess *DocumentSession, line int) (startLine, endLineExcl int, ok bool) {
	if sess == nil || sess.Buffer == nil {
		return 0, 0, false
	}
	sess.SyncASTIfNeeded()
	if sess.AST == nil {
		return 0, 0, false
	}
	spans := sess.BlockSpans()
	if len(spans) == 0 {
		return 0, 0, false
	}
	idx := sort.Search(len(spans), func(i int) bool {
		return spans[i].StartLine > line
	}) - 1
	if idx < 0 {
		return 0, 0, false
	}
	src := sess.NormalizedSource()
	srcLen := len(src)
	for j := idx; j >= 0 && spans[j].EndLineExcl > line; j-- {
		sp := spans[j]
		if sp.Kind != parser.Table {
			continue
		}
		tStart := max(0, min(sp.Start, srcLen))
		tEnd := tableEndInSource(src, tStart, sp.End)
		endProbe := tStart
		if tEnd > tStart {
			endProbe = tEnd - 1
		}
		l0 := sp.StartLine
		l1 := l0 + strings.Count(src[tStart:endProbe], "\n")
		if line >= l0 && line <= l1 {
			return l0, l1 + 1, true
		}
	}
	return 0, 0, false
}

func SessionLineStartByte(sess *DocumentSession, line int) int {
	if sess == nil || sess.Buffer == nil {
		return 0
	}
	snap := sess.Buffer.Snapshot()
	lc := max(1, snap.LineCount())
	return snap.LineStart(max(0, min(line, lc-1)))
}

func findTableSnapshotAtLine(sess *DocumentSession, tableLine int) (TableSnapshot, string, bool) {
	return FindTableSnapshotAtLine(sess, tableLine)
}

// FindTableSnapshotAtLine locates and returns a snapshot of the GFM table starting at tableLine.
func FindTableSnapshotAtLine(sess *DocumentSession, tableLine int) (TableSnapshot, string, bool) {
	if sess == nil || sess.Buffer == nil {
		return TableSnapshot{}, "", false
	}
	sess.SyncASTIfNeeded()
	if sess.AST == nil {
		return TableSnapshot{}, "", false
	}
	spans := sess.BlockSpans()
	if len(spans) == 0 {
		return TableSnapshot{}, "", false
	}
	idx := sort.Search(len(spans), func(i int) bool {
		return spans[i].StartLine >= tableLine
	})
	src := sess.NormalizedSource()
	for j := idx; j < len(spans) && spans[j].StartLine == tableLine; j++ {
		sp := spans[j]
		if sp.Kind != parser.Table {
			continue
		}
		endLine := max(sp.StartLine, sp.EndLineExcl-1)
		snap, ok := extractTableSnapshotWithLines(sess.AST, sp.ASTBlock, DefaultTableWidthPx, sp.StartLine, endLine, true)
		if !ok {
			return TableSnapshot{}, "", false
		}
		return snap, src, true
	}
	return TableSnapshot{}, "", false
}

func ApplyTableCellEdit(sess *DocumentSession, tableLine, rowIdx, colIdx int, newRaw string) (bufVer uint64, caretByte int, ok bool) {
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

func AppendTableRow(sess *DocumentSession, tableLine int) (bufVer uint64, newRowIdx int, ok bool) {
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

func DeleteTrailingEmptyTableRow(sess *DocumentSession, tableLine int) (bufVer uint64, focusByte int, ok bool) {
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
func ExitBelowTable(sess *DocumentSession, tableLine int) (focusByte int, ok bool) {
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

func findTableSeparatorLine(src string, snap TableSnapshot) (lineStart, lineEnd int, ok bool) {
	if len(snap.Rows) == 0 {
		return 0, 0, false
	}
	pos := snap.Rows[0].LineEnd
	if pos < 0 || pos >= len(src) {
		return 0, 0, false
	}
	if src[pos] == '\r' {
		pos++
	}
	if pos >= len(src) || src[pos] != '\n' {
		return 0, 0, false
	}
	pos++
	if pos > len(src) {
		return 0, 0, false
	}
	end := lineEndInSource(src, pos)
	if end > pos && src[end-1] == '\r' {
		end--
	}
	if len(snap.Rows) > 1 && end > snap.Rows[1].LineStart {
		return 0, 0, false
	}
	return pos, end, true
}

func rewriteTableRowWithClear(line string, minCol, maxCol int) (string, bool) {
	spans, hasLeadingPipe, hasTrailingPipe := parseTableRowSpans(line)
	if len(spans) == 0 || minCol >= len(spans) {
		return line, false
	}
	trimmedL := 0
	for trimmedL < len(line) && (line[trimmedL] == ' ' || line[trimmedL] == '\t') {
		trimmedL++
	}
	var b strings.Builder
	b.Grow(len(line))
	b.WriteString(line[:trimmedL])
	if hasLeadingPipe {
		b.WriteByte('|')
	}
	changed := false
	for i, sp := range spans {
		if i > 0 {
			b.WriteByte('|')
		}
		seg := line[sp.start:sp.end]
		if i >= minCol && i <= maxCol {
			if strings.TrimSpace(seg) != "" {
				changed = true
				b.WriteByte(' ')
				continue
			}
		}
		b.WriteString(seg)
	}
	if hasTrailingPipe {
		b.WriteByte('|')
	}
	if !changed {
		return line, false
	}
	return b.String(), true
}

func spliceTableRowSegment(line string, colCount int, isSep bool, insertAfter int, deleteCol int) string {
	spans, hasLeadingPipe, hasTrailingPipe := parseTableRowSpans(line)
	trimmedL := 0
	for trimmedL < len(line) && (line[trimmedL] == ' ' || line[trimmedL] == '\t') {
		trimmedL++
	}
	segs := make([]string, len(spans))
	for i, sp := range spans {
		segs[i] = line[sp.start:sp.end]
	}
	padSeg := "  "
	if isSep {
		padSeg = " --- "
	}
	for len(segs) < colCount {
		segs = append(segs, padSeg)
	}
	if insertAfter >= -1 && deleteCol < 0 {
		idx := max(0, min(insertAfter+1, len(segs)))
		segs = slices.Insert(segs, idx, padSeg)
	} else if deleteCol >= 0 && deleteCol < len(segs) && len(segs) > 1 {
		segs = slices.Delete(segs, deleteCol, deleteCol+1)
	}

	var b strings.Builder
	b.Grow(len(line) + 8)
	b.WriteString(line[:trimmedL])
	if hasLeadingPipe {
		b.WriteByte('|')
	}
	for i, seg := range segs {
		if i > 0 {
			b.WriteByte('|')
		}
		b.WriteString(seg)
	}
	if hasTrailingPipe {
		b.WriteByte('|')
	}
	return b.String()
}

// ClearTableCellRange empties all selected cells within rng using one atomic Undo step while
// preserving GFM structure and untouched LF/CRLF/MIXED line terminators (Invariant I2).
func ClearTableCellRange(sess *DocumentSession, tableLine int, rng TableCellRange) (bufVer uint64, ok bool) {
	if sess == nil || sess.Buffer == nil || !rng.Valid() {
		return 0, false
	}
	snap, src, found := findTableSnapshotAtLine(sess, tableLine)
	if !found || len(snap.Rows) == 0 || len(snap.ColWidths) == 0 {
		return 0, false
	}
	minR, maxR, minC, maxC := rng.Bounds()
	minR = max(0, minR)
	maxR = min(len(snap.Rows)-1, maxR)
	minC = max(0, minC)
	maxC = min(len(snap.ColWidths)-1, maxC)
	if minR > maxR || minC > maxC {
		return 0, false
	}

	var edits []editor.Edit
	for rIdx := minR; rIdx <= maxR; rIdx++ {
		row := snap.Rows[rIdx]
		if row.LineStart < 0 || row.LineEnd < row.LineStart || row.LineEnd > len(src) {
			continue
		}
		repl, changed := rewriteTableRowWithClear(src[row.LineStart:row.LineEnd], minC, maxC)
		if changed {
			edits = append(edits, editor.Edit{Start: row.LineStart, End: row.LineEnd, Text: repl})
		}
	}
	if len(edits) == 0 {
		return sess.Buffer.Version(), true
	}
	if !sess.ApplyEdits(edits) {
		return sess.Buffer.Version(), false
	}
	return sess.Buffer.Version(), true
}

// InsertTableRow inserts a pure-GFM blank row after afterRowIdx (inserting below the delimiter row
// when afterRowIdx == 0) using a single atomic edit.
func InsertTableRow(sess *DocumentSession, tableLine, afterRowIdx int) (bufVer uint64, newRowIdx int, ok bool) {
	snap, src, found := findTableSnapshotAtLine(sess, tableLine)
	if !found || len(snap.Rows) == 0 || len(snap.ColWidths) == 0 {
		return 0, 0, false
	}
	afterRowIdx = max(0, min(afterRowIdx, len(snap.Rows)-1))
	anchor := snap.Rows[afterRowIdx].LineEnd
	newIdx := afterRowIdx + 1
	if afterRowIdx == 0 {
		sepStart, sepEnd, hasSep := findTableSeparatorLine(src, snap)
		if !hasSep || sepEnd < sepStart {
			return 0, 0, false
		}
		anchor = sepEnd
		newIdx = 1
	}
	var b strings.Builder
	b.WriteString("\n|")
	for c := 0; c < len(snap.ColWidths); c++ {
		b.WriteString("  |")
	}
	if !sess.ApplyEdit(anchor, anchor, b.String()) {
		return 0, 0, false
	}
	return sess.Buffer.Version(), newIdx, true
}

// DeleteTableRow removes body row rowIdx while protecting the header row (rowIdx == 0).
func DeleteTableRow(sess *DocumentSession, tableLine, rowIdx int) (bufVer uint64, nextRowIdx int, ok bool) {
	snap, src, found := findTableSnapshotAtLine(sess, tableLine)
	if !found || rowIdx <= 0 || rowIdx >= len(snap.Rows) {
		return 0, rowIdx, false
	}
	target := snap.Rows[rowIdx]
	delStart := target.LineStart
	if delStart >= 1 && src[delStart-1] == '\n' {
		delStart--
	}
	delEnd := target.LineEnd
	repl := ""
	if target.LineStart == 0 && delEnd < len(src) && src[delEnd] == '\n' {
		delEnd++
	}
	if !sess.ApplyEdit(delStart, delEnd, repl) {
		return 0, rowIdx, false
	}
	nextIdx := min(rowIdx, len(snap.Rows)-2)
	return sess.Buffer.Version(), max(0, nextIdx), true
}

func mutateTableColumns(sess *DocumentSession, tableLine, insertAfter, deleteCol, resultColIdx int) (bufVer uint64, outColIdx int, ok bool) {
	snap, src, found := findTableSnapshotAtLine(sess, tableLine)
	if !found || len(snap.Rows) == 0 || len(snap.ColWidths) == 0 {
		return 0, 0, false
	}
	sepStart, sepEnd, hasSep := findTableSeparatorLine(src, snap)
	if !hasSep {
		return 0, 0, false
	}
	cols := len(snap.ColWidths)
	edits := make([]editor.Edit, 0, len(snap.Rows)+1)
	header := snap.Rows[0]
	edits = append(edits, editor.Edit{
		Start: header.LineStart,
		End:   header.LineEnd,
		Text:  spliceTableRowSegment(src[header.LineStart:header.LineEnd], cols, false, insertAfter, deleteCol),
	})
	edits = append(edits, editor.Edit{
		Start: sepStart,
		End:   sepEnd,
		Text:  spliceTableRowSegment(src[sepStart:sepEnd], cols, true, insertAfter, deleteCol),
	})
	for _, r := range snap.Rows[1:] {
		edits = append(edits, editor.Edit{
			Start: r.LineStart,
			End:   r.LineEnd,
			Text:  spliceTableRowSegment(src[r.LineStart:r.LineEnd], cols, false, insertAfter, deleteCol),
		})
	}
	if !sess.ApplyEdits(edits) {
		return 0, 0, false
	}
	return sess.Buffer.Version(), resultColIdx, true
}

// InsertTableColumn inserts an empty GFM column after afterColIdx across header, delimiter,
// and all body rows in one atomic Undo step while preserving column alignments and line endings.
func InsertTableColumn(sess *DocumentSession, tableLine, afterColIdx int) (bufVer uint64, newColIdx int, ok bool) {
	snap, _, found := findTableSnapshotAtLine(sess, tableLine)
	if !found || len(snap.ColWidths) == 0 {
		return 0, 0, false
	}
	cols := len(snap.ColWidths)
	afterColIdx = max(-1, min(afterColIdx, cols-1))
	return mutateTableColumns(sess, tableLine, afterColIdx, -1, afterColIdx+1)
}

// DeleteTableColumn removes colIdx across header, delimiter, and all body rows in one atomic Undo step,
// refusing to delete the sole remaining column and preserving remaining column alignments.
func DeleteTableColumn(sess *DocumentSession, tableLine, colIdx int) (bufVer uint64, nextColIdx int, ok bool) {
	snap, _, found := findTableSnapshotAtLine(sess, tableLine)
	if !found || len(snap.ColWidths) <= 1 || colIdx < 0 || colIdx >= len(snap.ColWidths) {
		return 0, 0, false
	}
	nextCol := max(0, min(colIdx, len(snap.ColWidths)-2))
	return mutateTableColumns(sess, tableLine, -2, colIdx, nextCol)
}
