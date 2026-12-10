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

// SlugifyHeading generates a GFM-compatible anchor slug preserving Unicode/CJK letters and digits.
func SlugifyHeading(text string) string {
	trimmed := strings.TrimSpace(text)
	var b strings.Builder
	b.Grow(len(trimmed))
	prevDash := false
	for _, r := range trimmed {
		switch {
		case unicode.IsLetter(r) || unicode.IsNumber(r):
			b.WriteRune(unicode.ToLower(r))
			prevDash = false
		case (unicode.IsSpace(r) || r == '-' || r == '_') && !prevDash && b.Len() > 0:
			b.WriteByte('-')
			prevDash = true
		}
	}
	out := strings.TrimRight(b.String(), "-")
	if out == "" {
		return "section"
	}
	return out
}

func extractHeadingPlainText(ast *parser.Document, blockIdx int) string {
	inlines := ast.Inlines(blockIdx)
	var b strings.Builder
	b.Grow(32)
	for _, in := range inlines {
		switch in.Kind {
		case parser.Text, parser.Code, parser.Math, parser.HTML, parser.FootnoteRef, parser.Mention, parser.Reference:
			b.WriteString(in.Text)
		case parser.SoftBreak, parser.LineBreak:
			b.WriteByte(' ')
		}
	}
	return b.String()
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
	slugCounts := make(map[string]int)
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
		count := slugCounts[base]
		anchor := base
		if count > 0 {
			anchor = base + "-" + itoaDecimal(count)
		}
		slugCounts[base] = count + 1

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

// OutlineIndexAtByte returns the index of the active heading at or before byteOffset, or -1 if none.
func (s *DocumentSession) OutlineIndexAtByte(byteOffset int) int {
	active := -1
	for i := range s.Outline {
		if s.Outline[i].Start <= byteOffset {
			active = i
		} else {
			break
		}
	}
	return active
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
