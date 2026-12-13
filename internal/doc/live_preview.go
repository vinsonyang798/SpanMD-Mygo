package doc

import (
	"fmt"
	"sort"
	"strings"

	"spanmd/internal/wiki"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/egoist/mygo/ui/markdown/parser"
)

type RenderHooks struct {
	BaseFontSize      float32
	CodeFontFamily    string
	TableWidthPx      float32
	Dark              bool
	WindowEnabled     bool
	WindowStartLine   int
	WindowEndLine     int
	TableSourceActive bool
	TableSourceLine   int
	TableEditor       *TableEditController
	OnToggleTask      func(start, end int, nextText string)
	OnOpenWikiLink    func(target, heading string)
	RenderTable       func(doc *parser.Document, tableIdx int) ui.Element
	RenderMath        func(tex string)
	RenderMermaid     func(src string)
	RenderImage       func(dest, alt string)
	RenderInlineMath  func(tex string, size float32) (width float32, draw func(e ui.Element, r editor.Replacement))
}

type ProjectionResult struct {
	LineStyles           []editor.LineStyle
	LineBackgrounds      []editor.LineBackground
	Replacements         []editor.Replacement
	Blocks               []editor.Block
	BlockCount           int
	ActiveByte           int
	ActiveLine           int
	ActiveBlockIndex     int // -1 when document has no blocks
	ActiveBlockStartLine int
	ActiveBlockEndLine   int // Half-open [StartLine, EndLine), guaranteed to include ActiveLine.
}

type LivePreviewProjector interface {
	SyncASTIfNeeded(s *DocumentSession) bool
	Project(s *DocumentSession, sels []editor.Selection, hooks RenderHooks) ProjectionResult
}

type DefaultLivePreviewProjector struct{}

var _ LivePreviewProjector = (*DefaultLivePreviewProjector)(nil)

func NewLivePreviewProjector() *DefaultLivePreviewProjector {
	return &DefaultLivePreviewProjector{}
}

func (p *DefaultLivePreviewProjector) SyncASTIfNeeded(s *DocumentSession) bool {
	if s == nil {
		return false
	}
	return s.SyncASTIfNeeded()
}

type lineInterval struct {
	start int
	end   int
}

func isLineTouched(intervals []lineInterval, line int) bool {
	for _, iv := range intervals {
		if line >= iv.start && line <= iv.end {
			return true
		}
	}
	return false
}

func inLineWindow(enabled bool, winStart, winEnd, l0, l1 int) bool {
	return !enabled || (l1 >= winStart && l0 <= winEnd)
}

func isRangeTouched(intervals []lineInterval, startLine, endLine int) bool {
	for _, iv := range intervals {
		if iv.start <= endLine && iv.end >= startLine {
			return true
		}
	}
	return false
}

func (p *DefaultLivePreviewProjector) Project(s *DocumentSession, sels []editor.Selection, hooks RenderHooks) ProjectionResult {
	res := ProjectionResult{ActiveBlockIndex: -1}
	if s == nil || s.Buffer == nil {
		return res
	}
	s.SyncASTIfNeeded()
	if s.AST == nil {
		return res
	}

	baseSize := hooks.BaseFontSize
	if baseSize <= 0 {
		baseSize = 14
	}
	codeFont := hooks.CodeFontFamily
	if codeFont == "" {
		codeFont = "monospace"
	}
	tableWidth := hooks.TableWidthPx
	if tableWidth <= 0 {
		tableWidth = DefaultTableWidthPx
	}

	bulletColor := style.RGB(59, 130, 246)
	codeBg := style.RGB(243, 244, 246)
	if hooks.Dark {
		bulletColor = style.RGB(121, 192, 255)
		codeBg = style.RGB(22, 27, 34)
	}

	snap := s.Buffer.Snapshot()
	var touchedBuf [4]lineInterval
	touched := touchedBuf[:0]
	for _, sel := range sels {
		l0 := snap.LineOf(sel.Start())
		l1 := snap.LineOf(sel.End())
		if l1 < l0 {
			l0, l1 = l1, l0
		}
		touched = append(touched, lineInterval{start: l0, end: l1})
	}

	head := 0
	if len(sels) > 0 {
		head = sels[len(sels)-1].Head
	}
	res.ActiveByte = clampByteInSnap(snap, head)
	res.ActiveLine = snap.LineOf(res.ActiveByte)
	if bi, ok := s.BlockIndexForByte(res.ActiveByte); ok {
		res.ActiveBlockIndex = bi
		bStart, bEnd, hasRange := s.BlockLineRange(bi)
		if hasRange {
			res.ActiveBlockStartLine = min(bStart, res.ActiveLine)
			res.ActiveBlockEndLine = max(bEnd, res.ActiveLine+1)
		} else {
			res.ActiveBlockStartLine = res.ActiveLine
			res.ActiveBlockEndLine = res.ActiveLine + 1
		}
	} else {
		res.ActiveBlockStartLine = res.ActiveLine
		res.ActiveBlockEndLine = res.ActiveLine + 1
	}

	src := s.AST.Source()
	if bc := s.BlockCount(); bc > 0 {
		if hooks.WindowEnabled {
			res.LineStyles = make([]editor.LineStyle, 0, min(bc, 64))
			res.LineBackgrounds = make([]editor.LineBackground, 0, 16)
			res.Replacements = make([]editor.Replacement, 0, min(bc*2, 128))
			res.Blocks = make([]editor.Block, 0, min(bc/4, 32))
		} else {
			res.LineStyles = make([]editor.LineStyle, 0, bc)
			res.LineBackgrounds = make([]editor.LineBackground, 0, max(8, bc/8))
			res.Replacements = make([]editor.Replacement, 0, bc*2)
			res.Blocks = make([]editor.Block, 0, max(8, bc/4))
		}
	}
	curOff, curLine := 0, 0
	winOn, winStart, winEnd := hooks.WindowEnabled, hooks.WindowStartLine, hooks.WindowEndLine

	var walk func(parent int)
	var projectBlock func(i int)
	projectBlock = func(i int) {
		b := s.AST.Block(i)
		switch b.Kind {
		case parser.Heading:
			l0 := advanceLineCursor(src, &curOff, &curLine, b.Start)
			endProbe := b.Start
			if b.End > b.Start {
				endProbe = b.End - 1
			}
			l1 := advanceLineCursor(src, &curOff, &curLine, endProbe)
			if !inLineWindow(winOn, winStart, winEnd, l0, l1) {
				return
			}
			scale := headingScale(b.Level)
			res.LineStyles = append(res.LineStyles, editor.LineStyle{
				Line: l0,
				Font: editor.Font{Size: baseSize * scale, Weight: 700},
			})
			if !isRangeTouched(touched, l0, l1) {
				markerEnd := b.Start
				for markerEnd < b.End && markerEnd < len(src) && src[markerEnd] == '#' {
					markerEnd++
				}
				for markerEnd < b.End && markerEnd < len(src) && (src[markerEnd] == ' ' || src[markerEnd] == '\t') {
					markerEnd++
				}
				if markerEnd > b.Start && (src[markerEnd-1] == ' ' || src[markerEnd-1] == '\t') {
					res.Replacements = append(res.Replacements, editor.Replacement{
						Start: b.Start,
						End:   markerEnd,
					})
				}
				projectInlines(s.AST, i, src, baseSize*scale, &res, hooks)
			}

		case parser.Paragraph:
			l0 := advanceLineCursor(src, &curOff, &curLine, b.Start)
			endProbe := b.Start
			if b.End > b.Start {
				endProbe = b.End - 1
			}
			l1 := advanceLineCursor(src, &curOff, &curLine, endProbe)
			if !inLineWindow(winOn, winStart, winEnd, l0, l1) {
				return
			}
			if hooks.RenderImage != nil {
				if imgs, ok := paragraphImages(s.AST, i); ok {
					renderImgs := func(e ui.Element, _ editor.Block) {
						e.Style(style.Padding(6, 0)).Children(func() {
							ui.Column().Style(style.Width(style.Fill), style.Gap(6)).Children(func() {
								for _, img := range imgs {
									hooks.RenderImage(img.dest, img.alt)
								}
							})
						})
					}
					if !isRangeTouched(touched, l0, l1) {
						if repStart, repEnd, canHide := blockHideRange(src, b.Start, b.End); canHide {
							res.Replacements = append(res.Replacements, editor.Replacement{
								Start: repStart,
								End:   repEnd,
							})
							res.Blocks = append(res.Blocks, editor.Block{
								Line:    l0,
								Height:  120,
								Label:   "Image",
								Content: renderImgs,
							})
						} else {
							res.Blocks = append(res.Blocks, editor.Block{
								Line:    l1,
								Height:  120,
								Label:   "Image",
								Content: renderImgs,
							})
						}
					} else {
						res.Blocks = append(res.Blocks, editor.Block{
							Line:    l1,
							Height:  120,
							Label:   "Image Preview",
							Content: renderImgs,
						})
					}
					return
				}
			}
			if !isRangeTouched(touched, l0, l1) {
				projectInlines(s.AST, i, src, baseSize, &res, hooks)
			}

		case parser.Table:
			l0 := advanceLineCursor(src, &curOff, &curLine, b.Start)
			endProbe := b.Start
			if b.End > b.Start {
				endProbe = b.End - 1
			}
			l1 := advanceLineCursor(src, &curOff, &curLine, endProbe)
			if !inLineWindow(winOn, winStart, winEnd, l0, l1) {
				return
			}
			showRawSource := false
			if hooks.TableEditor != nil {
				showRawSource = hooks.TableSourceActive && hooks.TableSourceLine == l0 && isRangeTouched(touched, l0, l1)
			} else {
				showRawSource = isRangeTouched(touched, l0, l1)
			}
			if !showRawSource {
				if repStart, repEnd, ok := blockHideRange(src, b.Start, b.End); ok {
					tableSnap, snapOK := extractTableSnapshotWithLines(s.AST, i, tableWidth, l0, l1, true)
					if !snapOK {
						return
					}
					if hooks.TableEditor != nil {
						hooks.TableEditor.SyncSnapshot(tableSnap, s.Buffer.Version())
					}
					var tableDoc *parser.Document
					localTableIdx := 0
					if hooks.RenderTable != nil {
						tableDoc = parser.New(DefaultMarkdownExtensions)
						tableDoc.Set(src[b.Start:b.End])
						for childIdx := range tableDoc.Children(0) {
							if tableDoc.Block(childIdx).Kind == parser.Table {
								localTableIdx = childIdx
								break
							}
						}
					}
					renderTable := hooks.RenderTable
					tableCtrl := hooks.TableEditor
					dark := hooks.Dark
					res.Replacements = append(res.Replacements, editor.Replacement{
						Start: repStart,
						End:   repEnd,
					})
					res.Blocks = append(res.Blocks, editor.Block{
						Line:        l0,
						Height:      float32(max(len(tableSnap.Rows), 2)) * 30,
						Interactive: tableCtrl != nil,
						Label:       "Table",
						Content: func(e ui.Element, _ editor.Block) {
							if renderTable != nil && localTableIdx > 0 {
								e.Children(func() { renderTable(tableDoc, localTableIdx) })
								return
							}
							if tableCtrl != nil {
								BuildInteractiveTableBlock(e, tableCtrl, tableSnap, dark)
								return
							}
							BuildFixedWidthTableSnapshot(e, tableSnap, dark)
						},
					})
				}
			}

		case parser.MathBlock:
			l0 := advanceLineCursor(src, &curOff, &curLine, b.Start)
			endProbe := b.Start
			if b.End > b.Start {
				endProbe = b.End - 1
			}
			l1 := advanceLineCursor(src, &curOff, &curLine, endProbe)
			if !inLineWindow(winOn, winStart, winEnd, l0, l1) {
				return
			}
			if hooks.RenderMath != nil && !isRangeTouched(touched, l0, l1) {
				if repStart, repEnd, ok := blockHideRange(src, b.Start, b.End); ok {
					tex := strings.TrimSpace(s.AST.Lines(i))
					if tex != "" {
						res.Replacements = append(res.Replacements, editor.Replacement{
							Start: repStart,
							End:   repEnd,
						})
						res.Blocks = append(res.Blocks, editor.Block{
							Line:   l0,
							Height: 56,
							Label:  "Display Math",
							Content: func(e ui.Element, _ editor.Block) {
								e.Style(style.Padding(6, 0)).Children(func() {
									hooks.RenderMath(tex)
								})
							},
						})
					}
				}
			}

		case parser.CodeBlock:
			l0 := advanceLineCursor(src, &curOff, &curLine, b.Start)
			endProbe := b.Start
			if b.End > b.Start {
				endProbe = b.End - 1
			}
			l1 := advanceLineCursor(src, &curOff, &curLine, endProbe)
			if !inLineWindow(winOn, winStart, winEnd, l0, l1) {
				return
			}
			if hooks.RenderMermaid != nil && strings.EqualFold(b.Language(), "mermaid") && !isRangeTouched(touched, l0, l1) {
				if repStart, repEnd, ok := blockHideRange(src, b.Start, b.End); ok {
					code := s.AST.Lines(i)
					if strings.TrimSpace(code) != "" {
						res.Replacements = append(res.Replacements, editor.Replacement{
							Start: repStart,
							End:   repEnd,
						})
						res.Blocks = append(res.Blocks, editor.Block{
							Line:   l0,
							Height: 160,
							Label:  "Mermaid Diagram",
							Content: func(e ui.Element, _ editor.Block) {
								e.Style(style.Padding(6, 0)).Children(func() {
									hooks.RenderMermaid(code)
								})
							},
						})
						return
					}
				}
			}
			codeSize := max(baseSize-1, 11)
			for line := l0; line <= l1; line++ {
				res.LineStyles = append(res.LineStyles, editor.LineStyle{
					Line: line,
					Font: editor.Font{Family: codeFont, Size: codeSize},
				})
			}
			res.LineBackgrounds = append(res.LineBackgrounds, editor.LineBackground{
				First: l0,
				Last:  l1,
				Color: codeBg,
			})

		case parser.Item:
			line := advanceLineCursor(src, &curOff, &curLine, b.Start)
			if inLineWindow(winOn, winStart, winEnd, line, line) && !isLineTouched(touched, line) {
				lineStart := lineStartInSource(src, b.Start)
				lineEnd := lineEndInSource(src, lineStart)
				itemStart := max(lineStart, min(b.Start, lineEnd))
				prefix := src[itemStart:lineEnd]
				if b.Task != parser.NoTask {
					if idx := strings.IndexByte(prefix, '['); idx >= 0 && idx+3 <= len(prefix) &&
						prefix[idx+2] == ']' &&
						(prefix[idx+1] == ' ' || prefix[idx+1] == 'x' || prefix[idx+1] == 'X') {
						checked := b.Task == parser.Checked
						boxStart := itemStart + idx
						boxEnd := boxStart + 3
						glyph := "☐"
						nextText := "[x]"
						label := "Task unchecked"
						if checked {
							glyph = "☑"
							nextText = "[ ]"
							label = "Task checked"
						}
						res.Replacements = append(res.Replacements, editor.Replacement{
							Start:       boxStart,
							End:         boxEnd,
							Interactive: true,
							Label:       label,
							Content: func(e ui.Element, r editor.Replacement) {
								e.Style(style.Width(style.Fill), style.Height(style.Fill), style.Align(style.Center), style.Justify(style.Center), style.Cursor(style.CursorPointer)).
									OnClick(func() {
										if hooks.OnToggleTask != nil {
											hooks.OnToggleTask(r.Start, r.End, nextText)
										}
									}).
									Children(func() {
										ui.Text(glyph).Style(style.TextColor(bulletColor))
									})
							},
						})
					}
				} else if !b.Ordered {
					trimmed := strings.TrimLeft(prefix, " \t")
					lead := len(prefix) - len(trimmed)
					if len(trimmed) >= 2 && (trimmed[0] == '-' || trimmed[0] == '*' || trimmed[0] == '+') && trimmed[1] == ' ' {
						mStart := itemStart + lead
						res.Replacements = append(res.Replacements, editor.Replacement{
							Start: mStart,
							End:   mStart + 1,
							Text:  "•",
							Color: bulletColor,
						})
					}
				}
			}
			if !winOn || line <= winEnd {
				walk(i)
			}

		case parser.List, parser.Quote, parser.FootnoteDefinition:
			walk(i)
		}
	}
	walk = func(parent int) {
		for i := range s.AST.Children(parent) {
			if parent == 0 {
				res.BlockCount++
			}
			projectBlock(i)
		}
	}

	if winOn {
		spans := s.BlockSpans()
		res.BlockCount = len(spans)
		if len(spans) > 0 {
			startIdx := sort.Search(len(spans), func(k int) bool {
				return spans[k].EndLineExcl > winStart
			})
			for k := startIdx; k < len(spans); k++ {
				sp := spans[k]
				if sp.StartLine > winEnd {
					break
				}
				curOff = sp.Start
				curLine = sp.StartLine
				projectBlock(sp.ASTBlock)
			}
		}
		return res
	}

	walk(0)
	return res
}

type paragraphImageRef struct {
	dest string
	alt  string
}

func paragraphImages(d *parser.Document, blockIdx int) ([]paragraphImageRef, bool) {
	if d == nil {
		return nil, false
	}
	in := d.Inlines(blockIdx)
	if len(in) == 0 {
		return nil, false
	}
	var refs []paragraphImageRef
	for k := 0; k < len(in); k = in[k].Next {
		n := in[k]
		switch n.Kind {
		case parser.Image:
			if n.Pending {
				return nil, false
			}
			refs = append(refs, paragraphImageRef{
				dest: n.Dest,
				alt:  parser.PlainText(in[k+1 : n.Next]),
			})
		case parser.SoftBreak, parser.LineBreak:
		case parser.Text:
			if strings.TrimSpace(n.Text) != "" {
				return nil, false
			}
		default:
			return nil, false
		}
	}
	return refs, len(refs) > 0
}

func headingScale(level int) float32 {
	switch level {
	case 1:
		return 1.65
	case 2:
		return 1.38
	case 3:
		return 1.18
	case 4:
		return 1.08
	default:
		return 1.02
	}
}

func lineStartInSource(src string, off int) int {
	if off <= 0 {
		return 0
	}
	if off > len(src) {
		off = len(src)
	}
	idx := strings.LastIndexByte(src[:off], '\n')
	if idx < 0 {
		return 0
	}
	return idx + 1
}

func lineEndInSource(src string, lineStart int) int {
	if lineStart >= len(src) {
		return len(src)
	}
	idx := strings.IndexByte(src[lineStart:], '\n')
	if idx < 0 {
		return len(src)
	}
	return lineStart + idx
}

func blockHideRange(src string, bStart, bEnd int) (start, end int, ok bool) {
	if bStart < 0 || bEnd <= bStart || bStart >= len(src) {
		return 0, 0, false
	}
	lineStart := lineStartInSource(src, bStart)
	fullLine := strings.Trim(src[lineStart:bStart], " \t") == ""
	if fullLine {
		start = lineStart
	} else {
		start = bStart
	}
	probe := min(len(src)-1, bEnd-1)
	nlRel := strings.IndexByte(src[probe:], '\n')
	if nlRel < 0 {
		end = len(src)
	} else if fullLine {
		end = probe + nlRel + 1
	} else {
		end = probe + nlRel
	}
	return start, end, end > start
}

func emitWrapperFold(in []parser.Inline, k int, walk func(from, to int), res *ProjectionResult) {
	n := in[k]
	if k+1 >= n.Next {
		return
	}
	firstStart := in[k+1].Start
	lastEnd := firstStart
	for c := k + 1; c < n.Next; c = in[c].Next {
		lastEnd = in[c].End
	}
	if firstStart > n.Start {
		res.Replacements = append(res.Replacements, editor.Replacement{
			Start: n.Start,
			End:   firstStart,
		})
	}
	walk(k+1, n.Next)
	if n.End > lastEnd {
		res.Replacements = append(res.Replacements, editor.Replacement{
			Start: lastEnd,
			End:   n.End,
		})
	}
}

func projectInlines(doc *parser.Document, blockIdx int, src string, size float32, res *ProjectionResult, hooks RenderHooks) {
	beforeLen := len(res.Replacements)
	in := doc.Inlines(blockIdx)
	var walk func(from, to int)
	walk = func(from, to int) {
		for k := from; k < to; k = in[k].Next {
			n := in[k]
			switch n.Kind {
			case parser.Strong, parser.Emphasis, parser.Strikethrough:
				emitWrapperFold(in, k, walk, res)

			case parser.Link:
				if !n.Auto {
					emitWrapperFold(in, k, walk, res)
				}

			case parser.Code:
				openEnd := n.Start
				for openEnd < n.End && openEnd < len(src) && src[openEnd] == '`' {
					openEnd++
				}
				ticks := openEnd - n.Start
				if ticks > 0 && n.End-ticks > openEnd {
					res.Replacements = append(res.Replacements,
						editor.Replacement{Start: n.Start, End: openEnd},
						editor.Replacement{Start: n.End - ticks, End: n.End},
					)
				}

			case parser.Math:
				if hooks.RenderInlineMath != nil && !n.Display {
					tex := n.Text
					if w, draw := hooks.RenderInlineMath(tex, size); draw != nil && w > 0 {
						res.Replacements = append(res.Replacements, editor.Replacement{
							Start:   n.Start,
							End:     n.End,
							Width:   w,
							Label:   fmt.Sprintf("Math %s", tex),
							Content: draw,
						})
					}
				}
			}
		}
	}
	walk(0, len(in))
	projectWikiLinksInBlock(doc, blockIdx, src, res, hooks, beforeLen)
}

func projectWikiLinksInBlock(doc *parser.Document, blockIdx int, src string, res *ProjectionResult, hooks RenderHooks, beforeLen int) {
	b := doc.Block(blockIdx)
	if b.Start < 0 || b.End <= b.Start || b.End > len(src) {
		return
	}
	blockSrc := src[b.Start:b.End]
	if !strings.Contains(blockSrc, "[[") {
		return
	}
	links := wiki.ScanLinks(blockSrc)
	if len(links) == 0 {
		return
	}

	linkColor := style.RGB(29, 78, 216)
	if hooks.Dark {
		linkColor = style.RGB(96, 165, 250)
	}
	added := false
	for _, l := range links {
		if l.Kind != wiki.LinkWiki && l.Kind != wiki.LinkEmbed {
			continue
		}
		gStart := b.Start + l.Start
		gEnd := b.Start + l.End
		if gEnd-gStart < 4 || replacementsOverlap(res.Replacements[beforeLen:], gStart, gEnd) {
			continue
		}
		openLen := 2
		if l.Kind == wiki.LinkEmbed {
			openLen = 3
		}
		openEnd := gStart + openLen
		closeStart := gEnd - 2
		if openEnd >= closeStart {
			continue
		}

		openText := ""
		var openColor style.Color
		if l.Kind == wiki.LinkEmbed {
			openText = "⊞ "
			openColor = linkColor
		}
		if l.Alias != "" {
			if pipeRel := strings.IndexByte(blockSrc[l.Start+openLen:l.End-2], '|'); pipeRel >= 0 {
				aliasOff := l.Start + openLen + pipeRel + 1
				for aliasOff < l.End-2 && (blockSrc[aliasOff] == ' ' || blockSrc[aliasOff] == '\t') {
					aliasOff++
				}
				if b.Start+aliasOff < closeStart {
					openEnd = b.Start + aliasOff
				}
			}
		}

		res.Replacements = append(res.Replacements, editor.Replacement{
			Start: gStart,
			End:   openEnd,
			Text:  openText,
			Color: openColor,
		})

		closeRep := editor.Replacement{
			Start: closeStart,
			End:   gEnd,
		}
		if hooks.OnOpenWikiLink != nil {
			target := l.RawTarget
			heading := l.Heading
			label := "Open " + target
			if target == "" && heading != "" {
				label = "Jump #" + heading
			}
			closeRep.Interactive = true
			closeRep.Label = label
			closeRep.Content = func(e ui.Element, _ editor.Replacement) {
				e.Style(style.Width(style.Fill), style.Height(style.Fill), style.Align(style.Center), style.Justify(style.Center), style.Cursor(style.CursorPointer)).
					OnClick(func() {
						hooks.OnOpenWikiLink(target, heading)
					}).
					Children(func() {
						ui.Text("↗").Style(style.TextColor(linkColor))
					})
			}
		}
		res.Replacements = append(res.Replacements, closeRep)
		added = true
	}

	if added && len(res.Replacements)-beforeLen > 1 {
		slice := res.Replacements[beforeLen:]
		sort.Slice(slice, func(i, j int) bool {
			if slice[i].Start != slice[j].Start {
				return slice[i].Start < slice[j].Start
			}
			return slice[i].End < slice[j].End
		})
	}
}

func replacementsOverlap(existing []editor.Replacement, start, end int) bool {
	for _, r := range existing {
		if r.Start < end && r.End > start {
			return true
		}
	}
	return false
}
