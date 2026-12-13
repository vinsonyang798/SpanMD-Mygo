package ctl

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"unicode"
)

const DefaultMaxReadChars = 24000

type OutlineItem struct {
	Index    int    `json:"index"`
	Level    int    `json:"level"`
	Title    string `json:"title"`
	AnchorID string `json:"anchor_id"`
	Line     int    `json:"line"`
	EndLine  int    `json:"end_line"`
}

func SHA256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func NormalizeLF(s string) string {
	if strings.IndexByte(s, '\r') < 0 {
		return s
	}
	s = strings.ReplaceAll(s, "\r\n", "\n")
	return strings.ReplaceAll(s, "\r", "\n")
}

func CountLinesLF(norm string) int {
	if norm == "" {
		return 1
	}
	return strings.Count(norm, "\n") + 1
}

// ExtractOutline extracts 1-based ATX and Setext headings while skipping YAML
// frontmatter and fenced code blocks, matching SpanMD's heading slug rules.
func ExtractOutline(content string) []OutlineItem {
	norm := NormalizeLF(content)
	lines := strings.Split(norm, "\n")
	if len(lines) == 0 {
		return nil
	}

	i := 0
	if strings.TrimSpace(lines[0]) == "---" {
		for j := 1; j < len(lines); j++ {
			t := strings.TrimSpace(lines[j])
			if t == "---" || t == "..." {
				i = j + 1
				break
			}
		}
	}

	var (
		items     []OutlineItem
		inFence   bool
		fenceChar byte
		fenceLen  int
		slugUsed  = make(map[string]int)
	)

	nextSlug := func(title string) string {
		base := slugifyHeading(title)
		n := slugUsed[base]
		slugUsed[base] = n + 1
		if n == 0 {
			return base
		}
		return base + "-" + strconv.Itoa(n)
	}

	for ; i < len(lines); i++ {
		line := lines[i]
		if fc, fl, ok := parseFenceDelimiter(line); ok {
			if !inFence {
				inFence = true
				fenceChar = fc
				fenceLen = fl
				continue
			}
			if fc == fenceChar && fl >= fenceLen && strings.TrimSpace(strings.TrimLeft(line, " \t")[fl:]) == "" {
				inFence = false
				fenceChar = 0
				fenceLen = 0
				continue
			}
		}
		if inFence {
			continue
		}

		if lvl, title, ok := parseATXHeading(line); ok {
			items = append(items, OutlineItem{
				Index:    len(items),
				Level:    lvl,
				Title:    title,
				AnchorID: nextSlug(title),
				Line:     i + 1,
			})
			continue
		}

		if i+1 < len(lines) {
			if lvl, ok := parseSetextUnderline(lines[i+1]); ok {
				title := strings.TrimSpace(line)
				if title != "" && !strings.HasPrefix(strings.TrimLeft(title, " \t"), "#") {
					items = append(items, OutlineItem{
						Index:    len(items),
						Level:    lvl,
						Title:    title,
						AnchorID: nextSlug(title),
						Line:     i + 1,
					})
					i++
				}
			}
		}
	}

	total := len(lines)
	for idx := range items {
		if idx+1 < len(items) {
			items[idx].EndLine = max(items[idx].Line, items[idx+1].Line-1)
		} else {
			items[idx].EndLine = total
		}
	}
	return items
}

func parseFenceDelimiter(line string) (char byte, count int, ok bool) {
	trimmed := trimUpToThreeSpaces(line)
	if len(trimmed) < 3 {
		return 0, 0, false
	}
	ch := trimmed[0]
	if ch != '`' && ch != '~' {
		return 0, 0, false
	}
	n := 0
	for n < len(trimmed) && trimmed[n] == ch {
		n++
	}
	if n < 3 {
		return 0, 0, false
	}
	if ch == '`' && strings.IndexByte(trimmed[n:], '`') >= 0 {
		return 0, 0, false
	}
	return ch, n, true
}

func parseATXHeading(line string) (level int, title string, ok bool) {
	trimmed := trimUpToThreeSpaces(line)
	if !strings.HasPrefix(trimmed, "#") {
		return 0, "", false
	}
	n := 0
	for n < len(trimmed) && trimmed[n] == '#' {
		n++
	}
	if n < 1 || n > 6 {
		return 0, "", false
	}
	rest := trimmed[n:]
	if rest != "" && rest[0] != ' ' && rest[0] != '\t' {
		return 0, "", false
	}
	rest = strings.TrimSpace(rest)
	rest = stripTrailingATXHashes(rest)
	return n, rest, true
}

func stripTrailingATXHashes(s string) string {
	trimmed := strings.TrimRight(s, " \t")
	i := len(trimmed)
	for i > 0 && trimmed[i-1] == '#' {
		i--
	}
	if i == len(trimmed) {
		return trimmed
	}
	if i == 0 {
		return ""
	}
	if trimmed[i-1] == ' ' || trimmed[i-1] == '\t' {
		return strings.TrimRight(trimmed[:i], " \t")
	}
	return trimmed
}

func parseSetextUnderline(line string) (int, bool) {
	trimmed := strings.TrimSpace(trimUpToThreeSpaces(line))
	if trimmed == "" {
		return 0, false
	}
	ch := trimmed[0]
	if ch != '=' && ch != '-' {
		return 0, false
	}
	for i := 0; i < len(trimmed); i++ {
		if trimmed[i] != ch {
			return 0, false
		}
	}
	if ch == '=' {
		return 1, true
	}
	return 2, true
}

func trimUpToThreeSpaces(s string) string {
	spaces := 0
	for spaces < 3 && spaces < len(s) && s[spaces] == ' ' {
		spaces++
	}
	return s[spaces:]
}

func slugifyHeading(title string) string {
	var b strings.Builder
	prevDash := false
	for _, r := range strings.ToLower(strings.TrimSpace(title)) {
		switch {
		case unicode.IsLetter(r) || unicode.IsNumber(r):
			b.WriteRune(r)
			prevDash = false
		case r == '-' || r == '_' || unicode.IsSpace(r):
			if b.Len() > 0 && !prevDash {
				b.WriteByte('-')
				prevDash = true
			}
		}
	}
	out := strings.Trim(b.String(), "-")
	if out == "" {
		return "section"
	}
	return out
}

func SliceLines(content string, startLine, endLine, maxLines, maxChars int) (text string, totalLines, actualStart, actualEnd int, truncated bool) {
	norm := NormalizeLF(content)
	lines := strings.Split(norm, "\n")
	totalLines = len(lines)
	if totalLines == 0 {
		return "", 1, 1, 1, false
	}
	if maxLines <= 0 {
		maxLines = 200
	}
	if maxChars <= 0 {
		maxChars = DefaultMaxReadChars
	}
	if startLine <= 0 {
		startLine = 1
	}
	if startLine > totalLines {
		startLine = totalLines
	}
	if endLine <= 0 || endLine > totalLines {
		endLine = min(totalLines, startLine+maxLines-1)
	}
	if endLine < startLine {
		endLine = startLine
	}
	if endLine-startLine+1 > maxLines {
		endLine = startLine + maxLines - 1
		truncated = true
	}
	if endLine < totalLines {
		truncated = true
	}

	var b strings.Builder
	actualStart = startLine
	actualEnd = startLine - 1
	for ln := startLine; ln <= endLine; ln++ {
		lineText := lines[ln-1]
		addLen := len(lineText)
		if actualEnd >= actualStart {
			addLen++
		}
		if b.Len() > 0 && b.Len()+addLen > maxChars {
			truncated = true
			break
		}
		if actualEnd >= actualStart {
			b.WriteByte('\n')
		}
		if len(lineText) > maxChars && b.Len() == 0 {
			b.WriteString(truncateUTF8Prefix(lineText, maxChars))
			actualEnd = ln
			truncated = true
			break
		}
		b.WriteString(lineText)
		actualEnd = ln
	}
	if actualEnd < actualStart {
		actualEnd = actualStart
	}
	return b.String(), totalLines, actualStart, actualEnd, truncated
}

func truncateUTF8Prefix(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	cut := maxBytes
	for cut > 0 && (s[cut]&0xc0) == 0x80 {
		cut--
	}
	return s[:cut]
}

func ExtractSection(content, query string, maxChars int) (OutlineItem, string, bool, error) {
	outline := ExtractOutline(content)
	if len(outline) == 0 {
		return OutlineItem{}, "", false, fmt.Errorf("document has no headings")
	}
	trimmed := strings.TrimSpace(query)
	if trimmed == "" {
		return OutlineItem{}, "", false, fmt.Errorf("heading selector must be non-empty")
	}
	var target *OutlineItem
	if idxStr, ok := strings.CutPrefix(trimmed, "#"); ok {
		if idx, err := strconv.Atoi(idxStr); err == nil && idx >= 0 && idx < len(outline) {
			target = &outline[idx]
		}
	}
	if target == nil {
		if idx, err := strconv.Atoi(trimmed); err == nil && idx >= 0 && idx < len(outline) {
			target = &outline[idx]
		}
	}
	low := strings.ToLower(trimmed)
	if target == nil {
		for i := range outline {
			if strings.EqualFold(outline[i].AnchorID, trimmed) || strings.EqualFold(outline[i].Title, trimmed) {
				target = &outline[i]
				break
			}
		}
	}
	if target == nil {
		var matches []*OutlineItem
		for i := range outline {
			if strings.Contains(strings.ToLower(outline[i].Title), low) || strings.Contains(strings.ToLower(outline[i].AnchorID), low) {
				matches = append(matches, &outline[i])
			}
		}
		if len(matches) > 0 {
			sort.Slice(matches, func(i, j int) bool {
				return matches[i].Line < matches[j].Line
			})
			target = matches[0]
		}
	}
	if target == nil {
		return OutlineItem{}, "", false, fmt.Errorf("heading %q not found", query)
	}
	if maxChars <= 0 {
		maxChars = DefaultMaxReadChars
	}
	text, _, _, _, trunc := SliceLines(content, target.Line, target.EndLine, target.EndLine-target.Line+1, maxChars)
	return *target, text, trunc, nil
}
