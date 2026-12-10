package doc

import "strings"

const (
	FormatBold          = "**"
	FormatItalic        = "*"
	FormatInlineCode    = "`"
	FormatStrikethrough = "~~"
)

// ToggleBold toggles Markdown bold (`**...**`) around [start, end).
func (s *DocumentSession) ToggleBold(start, end int) (int, int, bool) {
	return s.ToggleInlineWrap(start, end, FormatBold)
}

// ToggleItalic toggles Markdown italic (`*...*`) around [start, end).
func (s *DocumentSession) ToggleItalic(start, end int) (int, int, bool) {
	return s.ToggleInlineWrap(start, end, FormatItalic)
}

// ToggleInlineCode toggles inline code (“ `...` “) around [start, end).
func (s *DocumentSession) ToggleInlineCode(start, end int) (int, int, bool) {
	return s.ToggleInlineWrap(start, end, FormatInlineCode)
}

// ToggleStrikethrough toggles strikethrough (`~~...~~`) around [start, end).
func (s *DocumentSession) ToggleStrikethrough(start, end int) (int, int, bool) {
	return s.ToggleInlineWrap(start, end, FormatStrikethrough)
}

// ToggleInlineWrap toggles inline Markdown formatting markers (`**`, `*`, "`", `~~`)
// matching archive/rust-gpui/crates/spanmd-core/src/buffer/formatting.rs verbatim.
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

	// Case 1: The selection itself starts and ends with marker -> unwrap inside.
	wrappedInside := len(selected) >= mlen*2 &&
		strings.HasPrefix(selected, marker) &&
		strings.HasSuffix(selected, marker) &&
		!(marker == "*" && len(selected) >= 4 && strings.HasPrefix(selected, "**") && strings.HasSuffix(selected, "**"))
	if wrappedInside {
		inner := selected[mlen : len(selected)-mlen]
		changed = s.ApplyEdit(start, end, inner)
		return start, start + len(inner), changed
	}

	// Case 2: Immediately surrounding text matches marker -> unwrap outside.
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

	// Case 3: Empty selection -> insert marker pair and place caret in the middle.
	if start == end {
		changed = s.ApplyEdit(start, start, marker+marker)
		caret := start + mlen
		return caret, caret, changed
	}

	// Case 4: Wrap non-empty selection and keep inner text selected.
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
