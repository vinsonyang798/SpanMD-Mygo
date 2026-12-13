package wiki

import (
	"net/url"
	"path"
	"strings"
	"unicode"
	"unicode/utf8"
)

type LinkKind uint8

const (
	LinkMarkdown LinkKind = iota + 1
	LinkWiki
	LinkEmbed
)

type ByteEdit struct {
	Start       int
	End         int
	Replacement string
}

type Link struct {
	Kind        LinkKind
	Start       int
	End         int
	TargetStart int
	TargetEnd   int
	RawTarget   string
	Heading     string
	Alias       string
	Line        int
	Excerpt     string
}

const maxExcerptBytes = 160

// ScanLinks scans wikilinks ([[...]]), embeds (![[...]]), and relative
// markdown document links ([label](path.md)) outside fenced and inline code.
func ScanLinks(src string) []Link {
	if src == "" {
		return nil
	}
	if !strings.Contains(src, "[[") && !strings.Contains(src, "](") {
		return nil
	}
	var out []Link
	walkMarkdownLines(src, false, func(lineIdx int, lineStart int, lineEnd int, inFence bool) bool {
		if inFence {
			return true
		}
		line := src[lineStart:lineEnd]
		out = scanLineLinks(out, line, lineStart, lineIdx+1)
		return true
	})
	return out
}

// ExtractTitle returns the first non-empty ATX H1 heading outside fenced code,
// or an empty string if none exists.
func ExtractTitle(src string) string {
	var title string
	walkMarkdownLines(src, false, func(_ int, lineStart int, lineEnd int, inFence bool) bool {
		if inFence {
			return true
		}
		level, text, ok := parseATXHeading(src[lineStart:lineEnd])
		if ok && level == 1 && text != "" {
			title = strings.Clone(text)
			return false
		}
		return true
	})
	return title
}

// ExtractSection returns the body under the first ATX heading matching query
// (case-insensitive trimmed text or heading slug), stopping before the next
// heading of equal or higher precedence (level <= matchedLevel).
func ExtractSection(src string, heading string) (string, bool) {
	query := strings.TrimSpace(heading)
	if query == "" {
		return "", false
	}
	querySlug := HeadingSlug(query)
	matchedLevel := 0
	bodyStart := -1
	bodyEnd := len(src)

	walkMarkdownLines(src, false, func(_ int, lineStart int, lineEnd int, inFence bool) bool {
		if inFence {
			return true
		}
		level, text, ok := parseATXHeading(src[lineStart:lineEnd])
		if !ok {
			return true
		}
		if matchedLevel == 0 {
			if headingMatches(text, query, querySlug) {
				matchedLevel = level
				bodyStart = lineEnd
				if bodyStart < len(src) && src[bodyStart] == '\r' {
					bodyStart++
				}
				if bodyStart < len(src) && src[bodyStart] == '\n' {
					bodyStart++
				}
			}
			return true
		}
		if level <= matchedLevel {
			bodyEnd = lineStart
			return false
		}
		return true
	})

	if matchedLevel == 0 || bodyStart < 0 {
		return "", false
	}
	if bodyStart >= bodyEnd {
		return "", true
	}
	section := strings.Trim(src[bodyStart:bodyEnd], "\r\n")
	return strings.Clone(section), true
}

// HeadingSlug converts heading text into a GitHub/MyGo-style lowercase anchor slug.
func HeadingSlug(heading string) string {
	var b strings.Builder
	b.Grow(len(heading))
	lastDash := false
	for _, r := range strings.ToLower(strings.TrimSpace(heading)) {
		switch {
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			b.WriteRune(r)
			lastDash = false
		case r == '_' || r == '-':
			if b.Len() > 0 && !lastDash {
				b.WriteByte('-')
				lastDash = true
			}
		case unicode.IsSpace(r):
			if b.Len() > 0 && !lastDash {
				b.WriteByte('-')
				lastDash = true
			}
		}
	}
	return strings.TrimRight(b.String(), "-")
}

func headingMatches(candidate, query, querySlug string) bool {
	if strings.EqualFold(strings.TrimSpace(candidate), query) {
		return true
	}
	if querySlug != "" && HeadingSlug(candidate) == querySlug {
		return true
	}
	return false
}

func scanLineLinks(out []Link, line string, lineStart int, lineNum int) []Link {
	hasWiki := strings.Contains(line, "[[")
	hasMD := strings.Contains(line, "](")
	if !hasWiki && !hasMD {
		return out
	}

	excerpt := buildExcerpt(line)
	for i := 0; i < len(line); {
		if line[i] == '\\' && i+1 < len(line) {
			i += 2
			continue
		}
		if line[i] == '`' {
			i = skipInlineCode(line, i)
			continue
		}
		if hasWiki && strings.HasPrefix(line[i:], "![[") {
			if l, next, ok := parseWikiAt(line, lineStart, i, true, lineNum, excerpt); ok {
				out = append(out, l)
				i = next
				continue
			}
		}
		if hasWiki && strings.HasPrefix(line[i:], "[[") {
			if l, next, ok := parseWikiAt(line, lineStart, i, false, lineNum, excerpt); ok {
				out = append(out, l)
				i = next
				continue
			}
		}
		if hasMD && line[i] == '[' && (i == 0 || line[i-1] != '!') {
			if l, next, ok := parseMarkdownLinkAt(line, lineStart, i, lineNum, excerpt); ok {
				out = append(out, l)
				i = next
				continue
			}
		}
		_, width := utf8.DecodeRuneInString(line[i:])
		if width <= 0 {
			width = 1
		}
		i += width
	}
	return out
}

func parseWikiAt(line string, lineStart int, pos int, embed bool, lineNum int, excerpt string) (Link, int, bool) {
	openLen := 2
	kind := LinkWiki
	if embed {
		openLen = 3
		kind = LinkEmbed
	}
	innerStart := pos + openLen
	closeRel := strings.Index(line[innerStart:], "]]")
	if closeRel < 0 {
		return Link{}, pos + openLen, false
	}
	innerEnd := innerStart + closeRel
	inner := line[innerStart:innerEnd]
	if strings.TrimSpace(inner) == "" || strings.Contains(inner, "[[") {
		return Link{}, innerEnd + 2, false
	}

	targetPart := inner
	alias := ""
	if pipe := strings.IndexByte(inner, '|'); pipe >= 0 {
		targetPart = inner[:pipe]
		alias = strings.TrimSpace(inner[pipe+1:])
	}

	rawTargetRel := targetPart
	heading := ""
	if hash := strings.IndexByte(targetPart, '#'); hash >= 0 {
		rawTargetRel = targetPart[:hash]
		heading = strings.TrimSpace(targetPart[hash+1:])
	}

	trimmedTarget, leadBytes, trailBytes := trimSpaceBounds(rawTargetRel)
	targetStart := lineStart + innerStart + leadBytes
	targetEnd := lineStart + innerStart + len(rawTargetRel) - trailBytes
	if trimmedTarget == "" && heading == "" {
		return Link{}, innerEnd + 2, false
	}

	return Link{
		Kind:        kind,
		Start:       lineStart + pos,
		End:         lineStart + innerEnd + 2,
		TargetStart: targetStart,
		TargetEnd:   targetEnd,
		RawTarget:   strings.Clone(trimmedTarget),
		Heading:     strings.Clone(heading),
		Alias:       strings.Clone(alias),
		Line:        lineNum,
		Excerpt:     excerpt,
	}, innerEnd + 2, true
}

func parseMarkdownLinkAt(line string, lineStart int, pos int, lineNum int, excerpt string) (Link, int, bool) {
	labelEnd := findClosingBracket(line, pos+1)
	if labelEnd < 0 || labelEnd+1 >= len(line) || line[labelEnd+1] != '(' {
		return Link{}, pos + 1, false
	}
	destStart := labelEnd + 2
	destEnd := findClosingParen(line, destStart)
	if destEnd < 0 {
		return Link{}, pos + 1, false
	}

	rawDest := line[destStart:destEnd]
	pathStartRel, pathEndRel, ok := extractMarkdownDestBounds(rawDest)
	if !ok {
		return Link{}, destEnd + 1, false
	}
	fullDest := rawDest[pathStartRel:pathEndRel]
	pathOnly := fullDest
	heading := ""
	if hash := strings.IndexByte(fullDest, '#'); hash >= 0 {
		pathOnly = fullDest[:hash]
		heading = strings.TrimSpace(fullDest[hash+1:])
	}
	if !isLocalDocDestination(pathOnly) {
		return Link{}, destEnd + 1, false
	}

	targetStart := lineStart + destStart + pathStartRel
	targetEnd := targetStart + len(pathOnly)
	label := strings.TrimSpace(line[pos+1 : labelEnd])
	return Link{
		Kind:        LinkMarkdown,
		Start:       lineStart + pos,
		End:         lineStart + destEnd + 1,
		TargetStart: targetStart,
		TargetEnd:   targetEnd,
		RawTarget:   strings.Clone(pathOnly),
		Heading:     strings.Clone(heading),
		Alias:       strings.Clone(label),
		Line:        lineNum,
		Excerpt:     excerpt,
	}, destEnd + 1, true
}

func findClosingBracket(s string, start int) int {
	depth := 1
	for i := start; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) {
			i++
			continue
		}
		if s[i] == '`' {
			i = skipInlineCode(s, i) - 1
			continue
		}
		switch s[i] {
		case '[':
			depth++
		case ']':
			depth--
			if depth == 0 {
				return i
			}
		}
	}
	return -1
}

func findClosingParen(s string, start int) int {
	depth := 1
	inAngle := false
	for i := start; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) {
			i++
			continue
		}
		switch s[i] {
		case '<':
			inAngle = true
		case '>':
			inAngle = false
		case '(':
			if !inAngle {
				depth++
			}
		case ')':
			if !inAngle {
				depth--
				if depth == 0 {
					return i
				}
			}
		}
	}
	return -1
}

func extractMarkdownDestBounds(raw string) (int, int, bool) {
	trimmed, lead, trail := trimSpaceBounds(raw)
	if trimmed == "" {
		return 0, 0, false
	}
	innerStart := lead
	innerEnd := len(raw) - trail
	if raw[innerStart] == '<' {
		if closeIdx := strings.IndexByte(raw[innerStart+1:innerEnd], '>'); closeIdx >= 0 {
			s := innerStart + 1
			e := s + closeIdx
			if s == e {
				return 0, 0, false
			}
			return s, e, true
		}
		return 0, 0, false
	}
	// Strip optional markdown link title separated by ASCII whitespace.
	end := innerStart
	for end < innerEnd && raw[end] != ' ' && raw[end] != '\t' {
		end++
	}
	if end == innerStart {
		return 0, 0, false
	}
	return innerStart, end, true
}

func isLocalDocDestination(rawPath string) bool {
	if rawPath == "" {
		return false
	}
	if hasURIScheme(rawPath) {
		return false
	}
	unquoted := rawPath
	if decoded, err := url.PathUnescape(rawPath); err == nil {
		unquoted = decoded
	}
	ext := strings.ToLower(path.Ext(strings.ReplaceAll(unquoted, "\\", "/")))
	return ext == "" || ext == ".md" || ext == ".markdown"
}

func hasURIScheme(raw string) bool {
	colon := strings.IndexByte(raw, ':')
	if colon <= 0 {
		return false
	}
	// Avoid misclassifying Windows drive letters like C:\note.md.
	if colon == 1 && ((raw[0] >= 'a' && raw[0] <= 'z') || (raw[0] >= 'A' && raw[0] <= 'Z')) {
		return false
	}
	for i := 0; i < colon; i++ {
		c := raw[i]
		isAlpha := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
		isDigit := c >= '0' && c <= '9'
		if !isAlpha && !(i > 0 && (isDigit || c == '+' || c == '-' || c == '.')) {
			return false
		}
	}
	return true
}

func skipInlineCode(line string, pos int) int {
	ticks := 0
	for pos+ticks < len(line) && line[pos+ticks] == '`' {
		ticks++
	}
	i := pos + ticks
	for i < len(line) {
		if line[i] != '`' {
			i++
			continue
		}
		run := 0
		for i+run < len(line) && line[i+run] == '`' {
			run++
		}
		if run == ticks {
			return i + run
		}
		i += run
	}
	return pos + ticks
}

func walkMarkdownLines(src string, _ bool, fn func(lineIdx, lineStart, lineEnd int, inFence bool) bool) {
	fenceChar := byte(0)
	fenceLen := 0
	lineIdx := 0
	for pos := 0; pos <= len(src); {
		lineStart := pos
		nl := strings.IndexByte(src[pos:], '\n')
		lineEnd := len(src)
		nextPos := len(src) + 1
		if nl >= 0 {
			lineEnd = pos + nl
			nextPos = lineEnd + 1
		}
		cleanEnd := lineEnd
		if cleanEnd > lineStart && src[cleanEnd-1] == '\r' {
			cleanEnd--
		}
		line := src[lineStart:cleanEnd]

		isFenceToggle := false
		if ch, flen, ok := parseFenceMarker(line); ok {
			if fenceChar == 0 {
				fenceChar = ch
				fenceLen = flen
				isFenceToggle = true
			} else if ch == fenceChar && flen >= fenceLen && strings.TrimSpace(trimFenceTail(line, ch, flen)) == "" {
				fenceChar = 0
				fenceLen = 0
				isFenceToggle = true
			}
		}

		inFence := fenceChar != 0 || isFenceToggle
		if !fn(lineIdx, lineStart, cleanEnd, inFence) {
			return
		}
		if nextPos > len(src) {
			break
		}
		pos = nextPos
		lineIdx++
	}
}

func parseFenceMarker(line string) (byte, int, bool) {
	i := 0
	for i < len(line) && i < 3 && line[i] == ' ' {
		i++
	}
	if i >= len(line) || (line[i] != '`' && line[i] != '~') {
		return 0, 0, false
	}
	ch := line[i]
	n := 0
	for i+n < len(line) && line[i+n] == ch {
		n++
	}
	if n < 3 {
		return 0, 0, false
	}
	if ch == '`' && strings.IndexByte(line[i+n:], '`') >= 0 {
		return 0, 0, false
	}
	return ch, n, true
}

func trimFenceTail(line string, ch byte, minLen int) string {
	i := 0
	for i < len(line) && i < 3 && line[i] == ' ' {
		i++
	}
	for i < len(line) && line[i] == ch {
		i++
	}
	return line[i:]
}

func parseATXHeading(line string) (int, string, bool) {
	i := 0
	for i < len(line) && i < 3 && line[i] == ' ' {
		i++
	}
	level := 0
	for i+level < len(line) && line[i+level] == '#' {
		level++
	}
	if level < 1 || level > 6 {
		return 0, "", false
	}
	if i+level < len(line) && line[i+level] != ' ' && line[i+level] != '\t' {
		return 0, "", false
	}
	rest := strings.TrimSpace(line[i+level:])
	// Strip optional closing ATX hashes when preceded by whitespace.
	trimmed := strings.TrimRight(rest, "#")
	if len(trimmed) < len(rest) && (trimmed == "" || trimmed[len(trimmed)-1] == ' ' || trimmed[len(trimmed)-1] == '\t') {
		rest = strings.TrimSpace(trimmed)
	}
	return level, rest, true
}

func trimSpaceBounds(s string) (string, int, int) {
	lead := 0
	for lead < len(s) && (s[lead] == ' ' || s[lead] == '\t') {
		lead++
	}
	trail := 0
	for len(s)-trail > lead && (s[len(s)-1-trail] == ' ' || s[len(s)-1-trail] == '\t') {
		trail++
	}
	return s[lead : len(s)-trail], lead, trail
}

func buildExcerpt(line string) string {
	trimmed := strings.TrimSpace(line)
	if len(trimmed) <= maxExcerptBytes {
		return strings.Clone(trimmed)
	}
	limit := maxExcerptBytes - 3
	for limit > 0 && !utf8.RuneStart(trimmed[limit]) {
		limit--
	}
	return strings.Clone(trimmed[:limit]) + "..."
}
