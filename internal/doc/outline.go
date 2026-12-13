package doc

import (
	"strings"

	"github.com/egoist/mygo/ui/markdown"
	"github.com/egoist/mygo/ui/markdown/parser"
)

type HeadingItem struct {
	Level      int
	Title      string
	AnchorID   string
	Start      int
	End        int
	Line       int
	BlockIndex int
	astRev     uint32
	baseSlug   string
	rawLen     int
	rawHashLo  uint64
	rawHashHi  uint64
	hasBracket bool
}

func hashHeadingSpan(src string, start, end int) (length int, lo, hi uint64, hasBracket bool) {
	if start < 0 {
		start = 0
	}
	if end > len(src) {
		end = len(src)
	}
	if end < start {
		end = start
	}
	sub := src[start:end]
	const (
		offset64a = 14695981039346656037
		prime64a  = 1099511628211
		offset64b = 0xcbf29ce484222325 ^ 0x9e3779b97f4a7c15
		prime64b  = 0x100000001b3
	)
	lo = offset64a
	hi = offset64b
	for i := 0; i < len(sub); i++ {
		c := sub[i]
		if c == '[' {
			hasBracket = true
		}
		lo ^= uint64(c)
		lo *= prime64a
		hi ^= uint64(c) + uint64(i)*0x9e3779b9
		hi *= prime64b
	}
	return len(sub), lo, hi, hasBracket
}

func extractHeadingPlainText(ast *parser.Document, blockIdx int) string {
	return parser.PlainText(ast.Inlines(blockIdx))
}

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

func (s *DocumentSession) syncOutlineInPlace(src string, forceRebuild bool) {
	if s.AST == nil {
		s.Outline = s.Outline[:0]
		return
	}

	canUpdateInPlace := !forceRebuild && len(s.Outline) > 0
	if canUpdateInPlace {
		for _, prev := range s.Outline {
			if prev.hasBracket {
				// Brackets in headings can resolve against reference definitions edited elsewhere in the document.
				canUpdateInPlace = false
				break
			}
		}
	}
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
			if headingPos >= len(s.Outline) || s.Outline[headingPos].Level != b.Level {
				canUpdateInPlace = false
				break
			}
			rawLen, hLo, hHi, hasBr := hashHeadingSpan(src, b.Start, b.End)
			if hasBr ||
				s.Outline[headingPos].rawLen != rawLen ||
				s.Outline[headingPos].rawHashLo != hLo ||
				s.Outline[headingPos].rawHashHi != hHi {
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

	s.outlinePrev, s.Outline = s.Outline, s.outlinePrev[:0]
	oldOutline := s.outlinePrev
	var prevByHash map[uint64][]HeadingItem
	if !forceRebuild && len(oldOutline) > 16 {
		prevByHash = make(map[uint64][]HeadingItem, len(oldOutline))
		for _, oh := range oldOutline {
			if !oh.hasBracket {
				prevByHash[oh.rawHashLo] = append(prevByHash[oh.rawHashLo], oh)
			}
		}
	}

	seenCap := len(oldOutline)
	seen := make(map[string]int, seenCap)
	topBlockIdx = -1
	curOff, curLine = 0, 0
	outIdx := 0
	for i := 1; i < s.AST.Len(); i++ {
		b := s.AST.Block(i)
		if b.Parent == 0 {
			topBlockIdx++
		}
		if b.Kind != parser.Heading {
			continue
		}
		rawLen, hLo, hHi, hasBr := hashHeadingSpan(src, b.Start, b.End)
		var title, base string
		reused := false
		if !forceRebuild && !hasBr {
			for _, probe := range [3]int{outIdx, outIdx - 1, outIdx + 1} {
				if probe >= 0 && probe < len(oldOutline) {
					oh := oldOutline[probe]
					if !oh.hasBracket && oh.Level == b.Level && oh.rawLen == rawLen && oh.rawHashLo == hLo && oh.rawHashHi == hHi {
						title = oh.Title
						base = oh.baseSlug
						reused = true
						break
					}
				}
			}
			if !reused && prevByHash != nil {
				for _, oh := range prevByHash[hLo] {
					if oh.Level == b.Level && oh.rawLen == rawLen && oh.rawHashHi == hHi {
						title = oh.Title
						base = oh.baseSlug
						reused = true
						break
					}
				}
			}
		}
		if !reused {
			title = extractHeadingPlainText(s.AST, i)
			b = s.AST.Block(i)
			base = markdown.Slug(title)
		}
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
			baseSlug:   base,
			rawLen:     rawLen,
			rawHashLo:  hLo,
			rawHashHi:  hHi,
			hasBracket: hasBr,
		})
		outIdx++
	}
	clear(s.outlinePrev)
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

// FindHeadingByAnchor returns the outline index matching query (exact AnchorID,
// trimmed anchor, case-insensitive heading title, or markdown slug), or -1 if none.
func FindHeadingByAnchor(outline []HeadingItem, query string) int {
	trimmed := strings.TrimSpace(query)
	if trimmed == "" || len(outline) == 0 {
		return -1
	}
	noHash := strings.TrimPrefix(trimmed, "#")
	if noHash == "" {
		return -1
	}
	for i, h := range outline {
		if h.AnchorID == trimmed || h.AnchorID == noHash || strings.EqualFold(h.AnchorID, noHash) {
			return i
		}
	}
	for i, h := range outline {
		if strings.EqualFold(strings.TrimSpace(h.Title), noHash) {
			return i
		}
	}
	if slug := markdown.Slug(noHash); slug != "" {
		for i, h := range outline {
			if h.AnchorID == slug || strings.EqualFold(h.baseSlug, slug) {
				return i
			}
		}
	}
	return -1
}

func (s *DocumentSession) FindHeadingByAnchor(anchorID string) (HeadingItem, bool) {
	if s == nil {
		return HeadingItem{}, false
	}
	if idx := FindHeadingByAnchor(s.Outline, anchorID); idx >= 0 {
		return s.Outline[idx], true
	}
	return HeadingItem{}, false
}
