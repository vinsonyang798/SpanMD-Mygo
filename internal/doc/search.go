package doc

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/egoist/mygo/ui/editor"
)

type SearchMatch struct {
	Start int
	End   int
	Line  int
	Col   int // Byte offset from start of Line.
}

type SearchState struct {
	Query         string
	CaseSensitive bool
	Matches       []SearchMatch
	Active        int // -1 when empty
}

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

func (st *SearchState) Clear() {
	st.Query = ""
	st.Matches = nil
	st.Active = -1
}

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

func FindMatches(snap editor.Snapshot, query string, caseSensitive bool) []SearchMatch {
	if query == "" || snap.Len() == 0 {
		return nil
	}
	if strings.ContainsRune(query, '\n') {
		return findMatchesAcrossText(snap, query, caseSensitive)
	}

	if caseSensitive {
		return findMatchesCaseSensitiveLines(snap, query)
	}
	if isASCIIString(query) {
		return findMatchesASCIIFoldLines(snap, strings.ToLower(query))
	}

	queryRunes := []rune(query)
	firstFold := collectFoldRunes(queryRunes[0])
	var out []SearchMatch
	forEachSnapshotLine(snap, func(lineIdx, lineStart int, line string) {
		if len(line) == 0 {
			return
		}
		for i := 0; i < len(line); {
			r, w := utf8.DecodeRuneInString(line[i:])
			if w <= 0 {
				w = 1
			}
			if !runeInSlice(r, firstFold) {
				i += w
				continue
			}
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
			i += w
		}
	})
	return out
}

func forEachSnapshotLine(snap editor.Snapshot, fn func(lineIdx, lineStart int, line string)) {
	n := snap.Len()
	if n == 0 {
		return
	}
	var carry []byte
	lineIdx := 0
	lineStart := 0
	snap.Chunks(0, n, func(chunk string) bool {
		pos := 0
		if len(carry) > 0 {
			nl := strings.IndexByte(chunk, '\n')
			if nl < 0 {
				carry = append(carry, chunk...)
				return true
			}
			carry = append(carry, chunk[:nl]...)
			line := string(carry)
			fn(lineIdx, lineStart, line)
			lineStart += len(line) + 1
			lineIdx++
			carry = carry[:0]
			pos = nl + 1
		}
		for pos < len(chunk) {
			nl := strings.IndexByte(chunk[pos:], '\n')
			if nl < 0 {
				carry = append(carry, chunk[pos:]...)
				break
			}
			line := chunk[pos : pos+nl]
			fn(lineIdx, lineStart, line)
			lineStart += len(line) + 1
			lineIdx++
			pos += nl + 1
		}
		return true
	})
	if len(carry) > 0 {
		fn(lineIdx, lineStart, string(carry))
	}
}

func findMatchesCaseSensitiveLines(snap editor.Snapshot, query string) []SearchMatch {
	var out []SearchMatch
	qLen := len(query)
	forEachSnapshotLine(snap, func(lineIdx, lineStart int, line string) {
		if len(line) < qLen {
			return
		}
		pos := 0
		for {
			idx := strings.Index(line[pos:], query)
			if idx < 0 {
				break
			}
			startCol := pos + idx
			endCol := startCol + qLen
			out = append(out, SearchMatch{
				Start: lineStart + startCol,
				End:   lineStart + endCol,
				Line:  lineIdx,
				Col:   startCol,
			})
			pos = endCol
		}
	})
	return out
}

func findMatchesASCIIFoldLines(snap editor.Snapshot, lowerQuery string) []SearchMatch {
	var out []SearchMatch
	qLen := len(lowerQuery)
	if qLen == 0 {
		return nil
	}
	firstLo := lowerQuery[0]
	firstHi := firstLo
	if firstLo >= 'a' && firstLo <= 'z' {
		firstHi = firstLo - ('a' - 'A')
	}
	hasAlphaFirst := firstLo != firstHi

	forEachSnapshotLine(snap, func(lineIdx, lineStart int, line string) {
		lineLen := len(line)
		if lineLen < qLen {
			return
		}
		limit := lineLen - qLen
		if !hasAlphaFirst {
			for pos := 0; pos <= limit; {
				idx := strings.IndexByte(line[pos:limit+1], firstLo)
				if idx < 0 {
					break
				}
				startCol := pos + idx
				if qLen == 1 || asciiEqualLower(line[startCol+1:startCol+qLen], lowerQuery[1:]) {
					endCol := startCol + qLen
					out = append(out, SearchMatch{
						Start: lineStart + startCol,
						End:   lineStart + endCol,
						Line:  lineIdx,
						Col:   startCol,
					})
					pos = endCol
					continue
				}
				pos = startCol + 1
			}
			return
		}

		for pos := 0; pos <= limit; {
			b := line[pos]
			if b != firstLo && b != firstHi {
				pos++
				continue
			}
			if qLen == 1 || asciiEqualLower(line[pos+1:pos+qLen], lowerQuery[1:]) {
				endCol := pos + qLen
				out = append(out, SearchMatch{
					Start: lineStart + pos,
					End:   lineStart + endCol,
					Line:  lineIdx,
					Col:   pos,
				})
				pos = endCol
				continue
			}
			pos++
		}
	})
	return out
}

func isASCIIString(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= utf8.RuneSelf {
			return false
		}
	}
	return true
}

func asciiEqualLower(s, lower string) bool {
	for i := 0; i < len(lower); i++ {
		c := s[i]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		if c != lower[i] {
			return false
		}
	}
	return true
}

func collectFoldRunes(r rune) []rune {
	out := []rune{r}
	for f := unicode.SimpleFold(r); f != r; f = unicode.SimpleFold(f) {
		out = append(out, f)
	}
	return out
}

func runeInSlice(r rune, set []rune) bool {
	for _, x := range set {
		if r == x {
			return true
		}
	}
	return false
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

func asciiToLower(r rune) rune {
	if r >= 'A' && r <= 'Z' {
		return r + ('a' - 'A')
	}
	return r
}

func runeFoldEqual(a, b rune) bool {
	if a == b {
		return true
	}
	if a < utf8.RuneSelf && b < utf8.RuneSelf {
		return asciiToLower(a) == asciiToLower(b)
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
