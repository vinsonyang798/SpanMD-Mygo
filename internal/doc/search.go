package doc

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/egoist/mygo/ui/editor"
)

// SearchMatch represents a byte-accurate document match returned by FindMatches.
type SearchMatch struct {
	Start int
	End   int
	Line  int
	Col   int // Byte offset from start of Line.
}

// SearchState tracks active document search query, matches, and wrap-around index.
type SearchState struct {
	Query         string
	CaseSensitive bool
	Matches       []SearchMatch
	Active        int // -1 when empty
}

// Update recomputes matches against snap and selects the first match (or keeps Active=-1).
func (st *SearchState) Update(snap editor.Snapshot, query string, caseSensitive bool) int {
	st.Query = query
	st.CaseSensitive = caseSensitive
	st.Matches = FindMatches(snap, query, caseSensitive)
	if len(st.Matches) == 0 {
		st.Active = -1
		return 0
	}
	st.Active = 0
	return len(st.Matches)
}

// Clear resets search query and match state.
func (st *SearchState) Clear() {
	st.Query = ""
	st.Matches = nil
	st.Active = -1
}

// Current returns the currently selected SearchMatch, if any.
func (st *SearchState) Current() (SearchMatch, bool) {
	if st.Active < 0 || st.Active >= len(st.Matches) {
		return SearchMatch{}, false
	}
	return st.Matches[st.Active], true
}

// Next advances to the next match, wrapping around to match 0.
func (st *SearchState) Next() (SearchMatch, bool) {
	if len(st.Matches) == 0 {
		return SearchMatch{}, false
	}
	if st.Active < 0 {
		st.Active = 0
	} else {
		st.Active = (st.Active + 1) % len(st.Matches)
	}
	return st.Matches[st.Active], true
}

// Prev steps backward to the previous match, wrapping around to the last match.
func (st *SearchState) Prev() (SearchMatch, bool) {
	if len(st.Matches) == 0 {
		return SearchMatch{}, false
	}
	if st.Active < 0 {
		st.Active = len(st.Matches) - 1
	} else {
		st.Active = (st.Active + len(st.Matches) - 1) % len(st.Matches)
	}
	return st.Matches[st.Active], true
}

// SelectNearest activates the first match starting at or after byteOffset, wrapping to index 0.
func (st *SearchState) SelectNearest(byteOffset int) (SearchMatch, bool) {
	if len(st.Matches) == 0 {
		return SearchMatch{}, false
	}
	for i, m := range st.Matches {
		if m.Start >= byteOffset {
			st.Active = i
			return m, true
		}
	}
	st.Active = 0
	return st.Matches[0], true
}

// FindMatches finds all non-overlapping occurrences of query in snap with exact UTF-8 byte offsets.
func FindMatches(snap editor.Snapshot, query string, caseSensitive bool) []SearchMatch {
	if query == "" || snap.Len() == 0 {
		return nil
	}
	if strings.ContainsRune(query, '\n') {
		return findMatchesAcrossText(snap, query, caseSensitive)
	}

	var queryRunes []rune
	if !caseSensitive {
		queryRunes = []rune(query)
	}

	var out []SearchMatch
	lineCount := snap.LineCount()
	for lineIdx := 0; lineIdx < lineCount; lineIdx++ {
		line := snap.Line(lineIdx)
		if len(line) == 0 {
			continue
		}
		lineStart := snap.LineStart(lineIdx)
		if caseSensitive {
			pos := 0
			for {
				idx := strings.Index(line[pos:], query)
				if idx < 0 {
					break
				}
				startCol := pos + idx
				endCol := startCol + len(query)
				out = append(out, SearchMatch{
					Start: lineStart + startCol,
					End:   lineStart + endCol,
					Line:  lineIdx,
					Col:   startCol,
				})
				pos = endCol
			}
			continue
		}

		for i := 0; i < len(line); {
			if end, ok := matchFoldRunesAt(line, i, queryRunes); ok {
				out = append(out, SearchMatch{
					Start: lineStart + i,
					End:   lineStart + end,
					Line:  lineIdx,
					Col:   i,
				})
				i = end
				continue
			}
			_, w := utf8.DecodeRuneInString(line[i:])
			if w <= 0 {
				w = 1
			}
			i += w
		}
	}
	return out
}

func findMatchesAcrossText(snap editor.Snapshot, query string, caseSensitive bool) []SearchMatch {
	src := snap.String()
	var out []SearchMatch
	if caseSensitive {
		pos := 0
		for {
			idx := strings.Index(src[pos:], query)
			if idx < 0 {
				break
			}
			start := pos + idx
			end := start + len(query)
			p := snap.Pos(start)
			out = append(out, SearchMatch{
				Start: start,
				End:   end,
				Line:  p.Line,
				Col:   p.Col,
			})
			pos = end
		}
		return out
	}

	queryRunes := []rune(query)
	for i := 0; i < len(src); {
		if end, ok := matchFoldRunesAt(src, i, queryRunes); ok {
			p := snap.Pos(i)
			out = append(out, SearchMatch{
				Start: i,
				End:   end,
				Line:  p.Line,
				Col:   p.Col,
			})
			i = end
			continue
		}
		_, w := utf8.DecodeRuneInString(src[i:])
		if w <= 0 {
			w = 1
		}
		i += w
	}
	return out
}

func matchFoldRunesAt(s string, offset int, needle []rune) (int, bool) {
	pos := offset
	for _, nr := range needle {
		if pos >= len(s) {
			return 0, false
		}
		r, w := utf8.DecodeRuneInString(s[pos:])
		if w <= 0 || !runeFoldEqual(r, nr) {
			return 0, false
		}
		pos += w
	}
	return pos, true
}

func runeFoldEqual(a, b rune) bool {
	if a == b {
		return true
	}
	// Avoid calling SimpleFold on CJK ideographs or digits with no case folding.
	if a < 128 && b < 128 {
		if a >= 'A' && a <= 'Z' {
			a += 'a' - 'A'
		}
		if b >= 'A' && b <= 'Z' {
			b += 'a' - 'A'
		}
		return a == b
	}
	r := unicode.SimpleFold(a)
	for r != a {
		if r == b {
			return true
		}
		r = unicode.SimpleFold(r)
	}
	return false
}
