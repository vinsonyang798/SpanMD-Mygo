package fs

import "strings"

// Newline returns the primary newline sequence for e.
func (e LineEnding) Newline() string {
	if e == LineEndingCRLF {
		return "\r\n"
	}
	return "\n"
}

// DetectLineEnding inspects text in a single pass and classifies LF, CRLF, or MIXED.
// Documents without newlines default to LineEndingLF.
func DetectLineEnding(text string) LineEnding {
	var crlfCount, lfCount int
	for i := 0; i < len(text); i++ {
		if text[i] == '\n' {
			if i > 0 && text[i-1] == '\r' {
				crlfCount++
			} else {
				lfCount++
			}
		}
	}
	switch {
	case crlfCount > 0 && lfCount > 0:
		return LineEndingMixed
	case crlfCount > 0:
		return LineEndingCRLF
	default:
		return LineEndingLF
	}
}

// Apply transforms content to match expected line ending e without altering lone '\r'.
// LineEndingMixed returns content verbatim to preserve mixed line endings per Invariant I2.
func (e LineEnding) Apply(content string) string {
	switch e {
	case LineEndingMixed:
		return content
	case LineEndingLF:
		if !strings.Contains(content, "\r\n") {
			return content
		}
		return strings.ReplaceAll(content, "\r\n", "\n")
	case LineEndingCRLF:
		needsChange := false
		for i := 0; i < len(content); i++ {
			if content[i] == '\n' && (i == 0 || content[i-1] != '\r') {
				needsChange = true
				break
			}
		}
		if !needsChange {
			return content
		}
		var b strings.Builder
		b.Grow(len(content) + 32)
		for i := 0; i < len(content); i++ {
			ch := content[i]
			if ch == '\n' && (i == 0 || content[i-1] != '\r') {
				b.WriteByte('\r')
			}
			b.WriteByte(ch)
		}
		return b.String()
	default:
		return content
	}
}
