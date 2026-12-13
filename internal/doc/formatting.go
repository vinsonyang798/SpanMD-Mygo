package doc

import "strings"

const (
	FormatBold          = "**"
	FormatItalic        = "*"
	FormatInlineCode    = "`"
	FormatStrikethrough = "~~"
)

func (s *DocumentSession) ToggleBold(start, end int) (int, int, bool) {
	return s.ToggleInlineWrap(start, end, FormatBold)
}

func (s *DocumentSession) ToggleItalic(start, end int) (int, int, bool) {
	return s.ToggleInlineWrap(start, end, FormatItalic)
}

func (s *DocumentSession) ToggleInlineCode(start, end int) (int, int, bool) {
	return s.ToggleInlineWrap(start, end, FormatInlineCode)
}

func (s *DocumentSession) ToggleStrikethrough(start, end int) (int, int, bool) {
	return s.ToggleInlineWrap(start, end, FormatStrikethrough)
}

func (s *DocumentSession) ToggleInlineWrap(start, end int, marker string) (newStart, newEnd int, changed bool) {
	if s.Buffer == nil {
		return start, end, false
	}
	start = s.ClampByte(start)
	end = max(start, s.ClampByte(end))
	mlen := len(marker)
	if mlen == 0 {
		return start, end, false
	}

	snap := s.Buffer.Snapshot()
	selected := snap.Slice(start, end)

	wrappedInside := len(selected) >= mlen*2 &&
		strings.HasPrefix(selected, marker) &&
		strings.HasSuffix(selected, marker) &&
		!(marker == "*" && len(selected) >= 4 && strings.HasPrefix(selected, "**") && strings.HasSuffix(selected, "**"))
	if wrappedInside {
		inner := selected[mlen : len(selected)-mlen]
		changed = s.ApplyEdit(start, end, inner)
		return start, start + len(inner), changed
	}

	outerMatches := false
	if marker == "*" {
		leftStars := countAdjacentStarsLeft(snap, start)
		rightStars := countAdjacentStarsRight(snap, end)
		outerMatches = min(leftStars, rightStars)%2 == 1
	} else if start >= mlen && end+mlen <= snap.Len() {
		leftMarker := snap.Slice(start-mlen, start)
		rightMarker := snap.Slice(end, end+mlen)
		outerMatches = leftMarker == marker && rightMarker == marker
	}
	if outerMatches {
		outerStart := start - mlen
		outerEnd := end + mlen
		changed = s.ApplyEdit(outerStart, outerEnd, selected)
		return outerStart, outerStart + len(selected), changed
	}

	if start == end {
		changed = s.ApplyEdit(start, start, marker+marker)
		caret := start + mlen
		return caret, caret, changed
	}

	changed = s.ApplyEdit(start, end, marker+selected+marker)
	return start + mlen, start + mlen + len(selected), changed
}

func countAdjacentStarsLeft(snap interface {
	Slice(start, end int) string
}, start int) int {
	count := 0
	for start-count > 0 && snap.Slice(start-count-1, start-count) == "*" {
		count++
	}
	return count
}

func countAdjacentStarsRight(snap interface {
	Len() int
	Slice(start, end int) string
}, end int) int {
	count := 0
	total := snap.Len()
	for end+count < total && snap.Slice(end+count, end+count+1) == "*" {
		count++
	}
	return count
}
