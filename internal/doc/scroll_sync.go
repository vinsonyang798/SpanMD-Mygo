package doc

import (
	"sort"

	"github.com/egoist/mygo/ui/markdown/parser"
)

// BlockSpan captures exact source byte and 0-indexed half-open line bounds for a top-level Markdown block.
type BlockSpan struct {
	Index     int
	ASTBlock  int
	Kind      parser.Kind
	Start     int
	End       int
	StartLine int
	EndLine   int // Half-open exclusive line index matching Rust block_line_range.
}

// syncTopBlocksInPlace updates top-level block spans reusing backing storage (zero allocs once warmed).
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
			Index:     idx,
			ASTBlock:  astBlock,
			Kind:      b.Kind,
			Start:     b.Start,
			End:       b.End,
			StartLine: startLine,
			EndLine:   endLine,
		})
		idx++
	}
}

// BlockSpans returns the ordered slice of top-level blocks paired with byte and line ranges.
func (s *DocumentSession) BlockSpans() []BlockSpan {
	return s.topBlocks
}

// BlockCount returns the number of top-level Markdown blocks in the session.
func (s *DocumentSession) BlockCount() int {
	return len(s.topBlocks)
}

// BlockIndexForByte maps a byte offset to its top-level block index in O(log N),
// matching the Golden Oracle's exact containment -> EOF boundary -> nearest preceding fallback order.
func (s *DocumentSession) BlockIndexForByte(byteOffset int) (int, bool) {
	n := len(s.topBlocks)
	if n == 0 {
		return 0, false
	}

	// First index whose End > byteOffset; scan small neighbor window or check exact containment.
	i := sort.Search(n, func(i int) bool {
		return s.topBlocks[i].Start > byteOffset
	})
	// Check block starting at or before byteOffset for [Start, End) containment.
	if i > 0 {
		prev := s.topBlocks[i-1]
		if byteOffset >= prev.Start && byteOffset < prev.End {
			return prev.Index, true
		}
		if byteOffset == prev.End {
			return prev.Index, true
		}
		return prev.Index, true
	}
	return 0, true
}

// BlockIndexForLine maps a 0-indexed source line number to a top-level block index.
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

// LineForBlockIndex returns the 0-indexed starting line of top-level block blockIdx.
func (s *DocumentSession) LineForBlockIndex(blockIdx int) int {
	if blockIdx < 0 || blockIdx >= len(s.topBlocks) {
		return 0
	}
	return s.topBlocks[blockIdx].StartLine
}

// BlockLineRange returns the half-open 0-indexed line range [startLine, endLine) for blockIdx.
func (s *DocumentSession) BlockLineRange(blockIdx int) (startLine, endLine int, ok bool) {
	if blockIdx < 0 || blockIdx >= len(s.topBlocks) {
		return 0, 0, false
	}
	b := s.topBlocks[blockIdx]
	return b.StartLine, b.EndLine, true
}

// BlockByteSpan returns the source byte span [start, end) for blockIdx.
func (s *DocumentSession) BlockByteSpan(blockIdx int) (start, end int, ok bool) {
	if blockIdx < 0 || blockIdx >= len(s.topBlocks) {
		return 0, 0, false
	}
	b := s.topBlocks[blockIdx]
	return b.Start, b.End, true
}

// ActivateBlock returns the clamped start byte offset of top-level blockIdx.
func (s *DocumentSession) ActivateBlock(blockIdx int) (targetByte int, ok bool) {
	start, _, ok := s.BlockByteSpan(blockIdx)
	if !ok {
		return 0, false
	}
	return s.ClampByte(start), true
}

// StepPrevBlock returns the end byte offset of the last line of the block preceding curBlockIdx.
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

// StepNextBlock returns the start byte offset of the top-level block following curBlockIdx.
func (s *DocumentSession) StepNextBlock(curBlockIdx int) (targetByte int, ok bool) {
	if curBlockIdx < 0 || curBlockIdx+1 >= len(s.topBlocks) {
		return 0, false
	}
	return s.ActivateBlock(curBlockIdx + 1)
}
