package doc

import (
	"strings"
	"unicode"

	"github.com/egoist/mygo/ui/markdown/parser"
)

// HeadingItem represents a document heading entry in the outline panel.
type HeadingItem struct {
	Level      int
	Title      string
	AnchorID   string
	Start      int
	End        int
	Line       int
	BlockIndex int
	astRev     uint32
}

// SlugifyHeading generates a GFM/MyGo-markdown-compatible anchor slug matching markdown.Slug.
func SlugifyHeading(text string) string {
	var b strings.Builder
	b.Grow(len(text))
	for _, r := range strings.ToLower(strings.TrimSpace(text)) {
		switch {
		case r == ' ':
			b.WriteByte('-')
		case r == '-' || r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r):
			b.WriteRune(r)
		}
	}
	return b.String()
}

func extractHeadingPlainText(ast *parser.Document, blockIdx int) string {
	return parser.PlainText(ast.Inlines(blockIdx))
}

// advanceLineCursor moves a monotonic byte cursor forward to target and returns the 0-indexed line number.
func advanceLineCursor(src string, curOff, curLine *int, target int) int {
	if target < 0 {
		target = 0
	}
	if target > len(src) {
		target = len(src)
	}
	if target < *curOff {
		*curOff = 0
		*curLine = 0
	}
	if target > *curOff {
		*curLine += strings.Count(src[*curOff:target], "\n")
		*curOff = target
	}
	return *curLine
}

// syncOutlineInPlace updates heading byte/line offsets in place with zero heap allocations
// whenever all headings keep identical levels, count, and non-zero inline AST revisions.
func (s *DocumentSession) syncOutlineInPlace(src string, forceRebuild bool) {
	if s.AST == nil {
		s.Outline = s.Outline[:0]
		return
	}

	canUpdateInPlace := !forceRebuild
	headingPos := 0
	topBlockIdx := -1
	curOff, curLine := 0, 0

	if canUpdateInPlace {
		for i := 1; i < s.AST.Len(); i++ {
			b := s.AST.Block(i)
			if b.Parent == 0 {
				topBlockIdx++
			}
			if b.Kind != parser.Heading {
				continue
			}
			// Ensure inline revision is populated on unchanged headings (zero alloc when cached/oldInl).
			_ = s.AST.Inlines(i)
			b = s.AST.Block(i)
			rev := b.Revision()
			if headingPos >= len(s.Outline) ||
				rev == 0 ||
				s.Outline[headingPos].astRev != rev ||
				s.Outline[headingPos].Level != b.Level {
				canUpdateInPlace = false
				break
			}
			s.Outline[headingPos].Start = b.Start
			s.Outline[headingPos].End = b.End
			s.Outline[headingPos].Line = advanceLineCursor(src, &curOff, &curLine, b.Start)
			s.Outline[headingPos].BlockIndex = topBlockIdx
			headingPos++
		}
		if canUpdateInPlace && headingPos == len(s.Outline) {
			return
		}
	}

	s.Outline = s.Outline[:0]
	seen := make(map[string]int)
	topBlockIdx = -1
	curOff, curLine = 0, 0
	for i := 1; i < s.AST.Len(); i++ {
		b := s.AST.Block(i)
		if b.Parent == 0 {
			topBlockIdx++
		}
		if b.Kind != parser.Heading {
			continue
		}
		title := extractHeadingPlainText(s.AST, i)
		b = s.AST.Block(i)
		base := SlugifyHeading(title)
		anchor := base
		for _, taken := seen[anchor]; taken; _, taken = seen[anchor] {
			seen[base]++
			anchor = base + "-" + itoaDecimal(seen[base])
		}
		seen[anchor] = 0

		s.Outline = append(s.Outline, HeadingItem{
			Level:      b.Level,
			Title:      title,
			AnchorID:   anchor,
			Start:      b.Start,
			End:        b.End,
			Line:       advanceLineCursor(src, &curOff, &curLine, b.Start),
			BlockIndex: topBlockIdx,
			astRev:     b.Revision(),
		})
	}
}

func itoaDecimal(n int) string {
	if n == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}

const (
	outlineKeyByte  uint8 = 0
	outlineKeyLine  uint8 = 1
	outlineKeyBlock uint8 = 2
)

// outlineIndexAtLE returns the last heading index whose selected offset <= target via binary search, or -1.
func outlineIndexAtLE(outline []HeadingItem, target int, kind uint8) int {
	if len(outline) == 0 {
		return -1
	}
	lo, hi := 0, len(outline)
	for lo < hi {
		mid := lo + (hi-lo)/2
		var v int
		switch kind {
		case outlineKeyLine:
			v = outline[mid].Line
		case outlineKeyBlock:
			v = outline[mid].BlockIndex
		default:
			v = outline[mid].Start
		}
		if v <= target {
			lo = mid + 1
		} else {
			hi = mid
		}
	}
	return lo - 1
}

// OutlineIndexAtByte returns the index of the active heading at or before byteOffset, or -1 if none.
func (s *DocumentSession) OutlineIndexAtByte(byteOffset int) int {
	if s == nil {
		return -1
	}
	return outlineIndexAtLE(s.Outline, byteOffset, outlineKeyByte)
}

// OutlineIndexAtLine returns the index of the active heading at or before 0-indexed line, or -1 if none.
func (s *DocumentSession) OutlineIndexAtLine(line int) int {
	if s == nil {
		return -1
	}
	return outlineIndexAtLE(s.Outline, line, outlineKeyLine)
}

// OutlineIndexAtBlock returns the index of the active heading at or before top-level blockIdx, or -1 if none.
func (s *DocumentSession) OutlineIndexAtBlock(blockIdx int) int {
	if s == nil {
		return -1
	}
	return outlineIndexAtLE(s.Outline, blockIdx, outlineKeyBlock)
}

// NextHeading returns the next outline heading after byteOffset, wrapping to index 0.
func (s *DocumentSession) NextHeading(byteOffset int) (HeadingItem, bool) {
	if len(s.Outline) == 0 {
		return HeadingItem{}, false
	}
	cur := s.OutlineIndexAtByte(byteOffset)
	next := 0
	if cur >= 0 {
		next = (cur + 1) % len(s.Outline)
	}
	return s.Outline[next], true
}

// PrevHeading returns the previous outline heading before byteOffset, wrapping to the last heading.
func (s *DocumentSession) PrevHeading(byteOffset int) (HeadingItem, bool) {
	if len(s.Outline) == 0 {
		return HeadingItem{}, false
	}
	cur := s.OutlineIndexAtByte(byteOffset)
	prev := len(s.Outline) - 1
	if cur >= 0 {
		prev = (cur + len(s.Outline) - 1) % len(s.Outline)
	}
	return s.Outline[prev], true
}

// FindHeadingByAnchor looks up an outline entry by its deduplicated GFM anchor ID.
func (s *DocumentSession) FindHeadingByAnchor(anchorID string) (HeadingItem, bool) {
	for _, h := range s.Outline {
		if h.AnchorID == anchorID {
			return h, true
		}
	}
	return HeadingItem{}, false
}
