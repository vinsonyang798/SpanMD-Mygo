package doc

import (
	"sort"

	"github.com/egoist/mygo/ui/markdown/parser"
)

// BlockSpan captures exact source byte and 0-indexed half-open line bounds for a top-level Markdown block.
type BlockSpan struct {
	Index       int
	ASTBlock    int
	Kind        parser.Kind
	Start       int
	End         int
	StartLine   int
	EndLineExcl int
}

func (s *DocumentSession) syncTopBlocksInPlace(src string) {
	s.topBlocks = s.topBlocks[:0]
	if s.AST == nil {
		return
	}
	idx := 0
	curOff, curLine := 0, 0
	for astBlock := range s.AST.Children(0) {
		b := s.AST.Block(astBlock)
		startLine := advanceLineCursor(src, &curOff, &curLine, b.Start)
		endProbe := b.Start
		if b.End > b.Start {
			endProbe = b.End - 1
		}
		endLine := advanceLineCursor(src, &curOff, &curLine, endProbe) + 1
		s.topBlocks = append(s.topBlocks, BlockSpan{
			Index:       idx,
			ASTBlock:    astBlock,
			Kind:        b.Kind,
			Start:       b.Start,
			End:         b.End,
			StartLine:   startLine,
			EndLineExcl: endLine,
		})
		idx++
	}
}

func (s *DocumentSession) BlockSpans() []BlockSpan {
	return s.topBlocks
}

func (s *DocumentSession) BlockCount() int {
	return len(s.topBlocks)
}

func (s *DocumentSession) NormalizedSource() string {
	if s == nil {
		return ""
	}
	if s.AST != nil {
		return s.AST.Source()
	}
	if s.Buffer != nil {
		return s.Buffer.String()
	}
	return ""
}

func (s *DocumentSession) BlockSource(span BlockSpan) string {
	src := s.NormalizedSource()
	start := max(0, min(span.Start, len(src)))
	end := max(start, min(span.End, len(src)))
	return src[start:end]
}

func (s *DocumentSession) BlockIndexForByte(byteOffset int) (int, bool) {
	n := len(s.topBlocks)
	if n == 0 {
		return 0, false
	}

	i := sort.Search(n, func(i int) bool {
		return s.topBlocks[i].Start > byteOffset
	})
	if i > 0 {
		return s.topBlocks[i-1].Index, true
	}
	return 0, true
}

func (s *DocumentSession) BlockIndexForLine(line int) (int, bool) {
	if len(s.topBlocks) == 0 || s.Buffer == nil {
		return 0, false
	}
	snap := s.Buffer.Snapshot()
	if line < 0 {
		line = 0
	}
	if lc := snap.LineCount(); line >= lc {
		line = lc - 1
	}
	return s.BlockIndexForByte(snap.LineStart(line))
}

func (s *DocumentSession) LineForBlockIndex(blockIdx int) int {
	if blockIdx < 0 || blockIdx >= len(s.topBlocks) {
		return 0
	}
	return s.topBlocks[blockIdx].StartLine
}

func (s *DocumentSession) BlockLineRange(blockIdx int) (startLine, endLine int, ok bool) {
	if blockIdx < 0 || blockIdx >= len(s.topBlocks) {
		return 0, 0, false
	}
	b := s.topBlocks[blockIdx]
	return b.StartLine, b.EndLineExcl, true
}

func (s *DocumentSession) BlockByteSpan(blockIdx int) (start, end int, ok bool) {
	if blockIdx < 0 || blockIdx >= len(s.topBlocks) {
		return 0, 0, false
	}
	b := s.topBlocks[blockIdx]
	return b.Start, b.End, true
}

func (s *DocumentSession) ActivateBlock(blockIdx int) (targetByte int, ok bool) {
	start, _, ok := s.BlockByteSpan(blockIdx)
	if !ok {
		return 0, false
	}
	return s.ClampByte(start), true
}

func (s *DocumentSession) StepPrevBlock(curBlockIdx int) (targetByte int, ok bool) {
	if curBlockIdx <= 0 || s.Buffer == nil {
		return 0, false
	}
	prevIdx := curBlockIdx - 1
	_, endLine, ok := s.BlockLineRange(prevIdx)
	if !ok {
		return 0, false
	}
	lastLine := max(0, endLine-1)
	snap := s.Buffer.Snapshot()
	if lc := snap.LineCount(); lastLine >= lc {
		lastLine = lc - 1
	}
	return snap.LineEnd(lastLine), true
}

func (s *DocumentSession) StepNextBlock(curBlockIdx int) (targetByte int, ok bool) {
	if curBlockIdx < 0 || curBlockIdx+1 >= len(s.topBlocks) {
		return 0, false
	}
	return s.ActivateBlock(curBlockIdx + 1)
}
