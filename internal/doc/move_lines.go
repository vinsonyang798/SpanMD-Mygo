package doc

import (
	"sort"

	"github.com/egoist/mygo/ui/editor"
	"github.com/egoist/mygo/ui/markdown/parser"
)

// MoveLinesPlan describes how Alt+Up/Down should move selected lines in Source/Split or LivePreview.
type MoveLinesPlan struct {
	Allowed         bool
	Steps           int
	ExpandSelection bool
	BlockSelStart   int
	BlockSelEnd     int
	CaretRelOffset  int
}

func isAtomicMultiLineKind(k parser.Kind) bool {
	return k == parser.Table || k == parser.CodeBlock || k == parser.MathBlock
}

func selectionLineSpan(snap editor.Snapshot, sel editor.Selection) (fromLine, toLine int) {
	aOff := clampByteInSnap(snap, sel.Start())
	zOff := clampByteInSnap(snap, sel.End())
	a := snap.LineOf(aOff)
	z := snap.LineOf(zOff)
	if z > a && zOff == snap.LineStart(z) {
		z--
	}
	return a, z
}

func blockSpanAtLine(spans []BlockSpan, line int) (BlockSpan, bool) {
	if len(spans) == 0 {
		return BlockSpan{}, false
	}
	idx := sort.Search(len(spans), func(i int) bool {
		return spans[i].EndLineExcl > line
	})
	if idx < len(spans) && line >= spans[idx].StartLine && line < spans[idx].EndLineExcl {
		return spans[idx], true
	}
	return BlockSpan{}, false
}

// PlanMoveLines computes a line- or atomic-block-preserving move plan for dir (-1 up, +1 down).
func PlanMoveLines(sess *DocumentSession, sel editor.Selection, livePreview bool, dir int) MoveLinesPlan {
	if sess == nil || sess.Buffer == nil || dir == 0 {
		return MoveLinesPlan{}
	}
	sess.SyncASTIfNeeded()
	snap := sess.Buffer.Snapshot()
	lc := snap.LineCount()
	if lc <= 1 {
		return MoveLinesPlan{}
	}
	fromLine, toLine := selectionLineSpan(snap, sel)
	if (dir < 0 && fromLine <= 0) || (dir > 0 && toLine >= lc-1) {
		return MoveLinesPlan{}
	}
	if !livePreview {
		return MoveLinesPlan{Allowed: true, Steps: 1}
	}

	spans := sess.BlockSpans()
	startIdx := sort.Search(len(spans), func(i int) bool {
		return spans[i].EndLineExcl > fromLine
	})
	for i := startIdx; i < len(spans) && spans[i].StartLine <= toLine; i++ {
		sp := spans[i]
		bLen := sp.EndLineExcl - sp.StartLine
		if !isAtomicMultiLineKind(sp.Kind) || bLen <= 1 {
			continue
		}
		coversEntireBlock := fromLine <= sp.StartLine && toLine >= sp.EndLineExcl-1
		if coversEntireBlock {
			continue
		}

		if sp.Kind == parser.Table {
			// Protect header (StartLine) and separator (StartLine+1) from partial line moves.
			if fromLine <= sp.StartLine+1 {
				return MoveLinesPlan{}
			}
			// Body rows may only swap within [StartLine+2, EndLineExcl-1].
			if dir < 0 && fromLine <= sp.StartLine+2 {
				return MoveLinesPlan{}
			}
			if dir > 0 && toLine >= sp.EndLineExcl-1 {
				return MoveLinesPlan{}
			}
			return MoveLinesPlan{Allowed: true, Steps: 1}
		}

		// CodeBlock or MathBlock: allow strictly interior movement within fences, or expand delimiter
		// cursor/selection to swap the entire atomic block.
		if fromLine >= sp.StartLine+1 && toLine <= sp.EndLineExcl-2 {
			if (dir < 0 && fromLine == sp.StartLine+1) || (dir > 0 && toLine == sp.EndLineExcl-2) {
				return MoveLinesPlan{}
			}
			return MoveLinesPlan{Allowed: true, Steps: 1}
		}

		adjLine := sp.StartLine - 1
		if dir > 0 {
			adjLine = sp.EndLineExcl
		}
		if adjLine < 0 || adjLine >= lc {
			return MoveLinesPlan{}
		}
		steps := 1
		if adj, ok := blockSpanAtLine(spans, adjLine); ok && isAtomicMultiLineKind(adj.Kind) && adj.EndLineExcl-adj.StartLine > 1 {
			steps = adj.EndLineExcl - adj.StartLine
		}
		blockStart := snap.LineStart(sp.StartLine)
		blockEnd := snap.LineEnd(sp.EndLineExcl - 1)
		head := clampByteInSnap(snap, sel.Head)
		rel := max(0, min(head-blockStart, blockEnd-blockStart))
		return MoveLinesPlan{
			Allowed:         true,
			Steps:           steps,
			ExpandSelection: true,
			BlockSelStart:   blockStart,
			BlockSelEnd:     blockEnd,
			CaretRelOffset:  rel,
		}
	}

	adjLine := fromLine - 1
	if dir > 0 {
		adjLine = toLine + 1
	}
	if adjLine < 0 || adjLine >= lc {
		return MoveLinesPlan{}
	}
	if adj, ok := blockSpanAtLine(spans, adjLine); ok && isAtomicMultiLineKind(adj.Kind) && adj.EndLineExcl-adj.StartLine > 1 {
		return MoveLinesPlan{
			Allowed: true,
			Steps:   adj.EndLineExcl - adj.StartLine,
		}
	}
	return MoveLinesPlan{Allowed: true, Steps: 1}
}
