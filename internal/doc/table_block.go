package doc

import (
	"slices"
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

// TableRowSnapshot holds an immutable copy of one GFM table row's plain-text cells.
type TableRowSnapshot struct {
	Header bool
	Cells  []string
}

// TableSnapshot holds an immutable, AST-independent copy of a GFM table's rows,
// column alignments, and precomputed fixed pixel column widths.
type TableSnapshot struct {
	Rows      []TableRowSnapshot
	Align     []parser.Align
	ColWidths []float32
	TotalW    float32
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

	var allRows []TableRowSnapshot
	for rowIdx := range doc.Children(tableIdx) {
		row := doc.Block(rowIdx)
		var cells []string
		for cellIdx := range doc.Children(rowIdx) {
			cells = append(cells, parser.PlainText(doc.Inlines(cellIdx)))
		}
		allRows = append(allRows, TableRowSnapshot{Header: row.Header, Cells: cells})
	}
	if len(allRows) == 0 {
		return TableSnapshot{}, false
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
		Rows:      allRows,
		Align:     slices.Clone(tableBlock.Align),
		ColWidths: colWidths,
		TotalW:    totalW,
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

// BuildFixedWidthTableSnapshot renders a pre-extracted TableSnapshot into e using fixed pixel column widths.
func BuildFixedWidthTableSnapshot(e ui.Element, snap TableSnapshot, dark bool) {
	if len(snap.Rows) == 0 || len(snap.ColWidths) == 0 {
		return
	}
	allRows := snap.Rows
	colWidths := snap.ColWidths
	totalW := snap.TotalW

	surfaceBg := style.Hex("#FFFFFF")
	headerBg := style.Hex("#F3F4F6")
	altRowBg := style.Hex("#F9FAFB")
	borderClr := style.Hex("#D0D7DE")
	fgClr := style.Hex("#1F2328")
	mutedClr := style.Hex("#57606A")
	if dark {
		surfaceBg = style.Hex("#161B22")
		headerBg = style.Hex("#1F2937")
		altRowBg = style.Hex("#131820")
		borderClr = style.Hex("#30363D")
		fgClr = style.Hex("#E6EDF3")
		mutedClr = style.Hex("#D0D7DE")
	}

	e.Style(style.Padding(4, 0)).Children(func() {
		ui.Column().Style(
			style.Width(totalW),
			style.Background(surfaceBg),
			style.BorderWidth(1),
			style.BorderColor(borderClr),
			style.Radius(6),
		).Children(func() {
			for rIdx, r := range allRows {
				rowBg := surfaceBg
				if r.Header {
					rowBg = headerBg
				} else if rIdx%2 == 0 {
					rowBg = altRowBg
				}

				bottomBorder := float32(1)
				if rIdx == len(allRows)-1 {
					bottomBorder = 0
				}

				ui.Row().Style(
					style.Width(totalW-2),
					style.Background(rowBg),
					style.BorderWidth(0, 0, bottomBorder, 0),
					style.BorderColor(borderClr),
				).Children(func() {
					for cIdx, colW := range colWidths {
						txt := ""
						if cIdx < len(r.Cells) {
							txt = r.Cells[cIdx]
						}
						colAlign := parser.AlignNone
						if cIdx < len(snap.Align) {
							colAlign = snap.Align[cIdx]
						}

						var textAlignAttr style.Attr
						var boxAlignAttr style.Attr
						switch colAlign {
						case parser.AlignCenter:
							textAlignAttr = style.TextAlign(style.Center)
							boxAlignAttr = style.Align(style.Center)
						case parser.AlignRight:
							textAlignAttr = style.TextAlign(style.End)
							boxAlignAttr = style.Align(style.End)
						default:
							textAlignAttr = style.TextAlign(style.Start)
							boxAlignAttr = style.Align(style.Start)
						}

						ui.Column().Style(
							style.Width(colW),
							style.Padding(5, 8),
							boxAlignAttr,
						).Children(func() {
							textClr := mutedClr
							weightAttr := style.FontWeight(400)
							if r.Header {
								textClr = fgClr
								weightAttr = style.FontWeight(700)
							}
							ui.Text(txt).Style(
								style.FontSize(13),
								style.TextColor(textClr),
								weightAttr,
								textAlignAttr,
							)
						})
					}
				})
			}
		})
	})
}
