package wiki

import (
	"fmt"
	"net/url"
	"path"
	"strconv"
	"strings"
)

const (
	WikiSchemePrefix = "spanmd-wiki:"
	maxEmbedDepth    = 4
)

type WikiAction struct {
	Target  string
	Heading string
	From    string
	Line    int
}

// ParseWikiURI decodes a synthetic spanmd-wiki: URI produced by ExpandForPreview.
func ParseWikiURI(raw string) (WikiAction, bool) {
	if !strings.HasPrefix(raw, WikiSchemePrefix) {
		return WikiAction{}, false
	}
	rest := strings.TrimPrefix(raw, WikiSchemePrefix)
	if q := strings.IndexByte(rest, '?'); q >= 0 {
		rest = rest[q+1:]
	}
	vals, err := url.ParseQuery(rest)
	if err != nil {
		return WikiAction{}, false
	}
	line := 0
	if rawLine := strings.TrimSpace(vals.Get("line")); rawLine != "" {
		if parsed, perr := strconv.Atoi(rawLine); perr == nil && parsed > 0 {
			line = parsed
		}
	}
	return WikiAction{
		Target:  vals.Get("target"),
		Heading: vals.Get("heading"),
		From:    vals.Get("from"),
		Line:    line,
	}, true
}

// EncodeWikiURI builds a safe spanmd-wiki: destination URI carrying target, heading, and caller path.
func EncodeWikiURI(fromPath, target, heading string) string {
	return EncodeWikiURIWithLine(fromPath, target, heading, 0)
}

// EncodeWikiURIWithLine builds a safe spanmd-wiki: destination URI carrying optional 1-based line.
func EncodeWikiURIWithLine(fromPath, target, heading string, line int) string {
	vals := url.Values{}
	if target != "" {
		vals.Set("target", target)
	}
	if heading != "" {
		vals.Set("heading", heading)
	}
	if fromPath != "" {
		vals.Set("from", fromPath)
	}
	if line > 0 {
		vals.Set("line", strconv.Itoa(line))
	}
	return WikiSchemePrefix + "open?" + vals.Encode()
}

// ExpandForPreview rewrites [[wikilinks]] and ![[embeds]] outside fenced/inline code
// into clickable spanmd-wiki: markdown links and blockquoted embedded content.
// When raw contains no "[[", it returns raw directly with zero allocations.
func ExpandForPreview(
	raw string,
	docPath string,
	resolveTarget func(fromPath, rawTarget string) (resolvedPath string, ok bool),
	readDoc func(resolvedPath string) (string, bool),
) string {
	if !strings.Contains(raw, "[[") {
		return raw
	}
	visited := make(map[string]bool, 4)
	if key := slashClean(docPath); key != "" {
		visited[key] = true
	}
	return expandWithDepth(raw, docPath, resolveTarget, readDoc, visited, 0)
}

func expandWithDepth(
	raw string,
	docPath string,
	resolveTarget func(fromPath, rawTarget string) (string, bool),
	readDoc func(resolvedPath string) (string, bool),
	visited map[string]bool,
	depth int,
) string {
	if !strings.Contains(raw, "[[") {
		return raw
	}
	links := ScanLinks(raw)
	hasWikiToken := false
	for i := range links {
		if links[i].Kind == LinkWiki || links[i].Kind == LinkEmbed {
			hasWikiToken = true
			break
		}
	}
	if !hasWikiToken {
		return raw
	}

	var b strings.Builder
	b.Grow(len(raw) + 64)
	cursor := 0
	for i := range links {
		l := links[i]
		if l.Kind != LinkWiki && l.Kind != LinkEmbed {
			continue
		}
		if l.Start > cursor {
			b.WriteString(raw[cursor:l.Start])
		}
		if l.Kind == LinkWiki {
			b.WriteString(renderWikiLinkMarkdown(docPath, l))
		} else {
			b.WriteString(renderEmbedMarkdown(docPath, l, resolveTarget, readDoc, visited, depth))
		}
		cursor = l.End
	}
	if cursor < len(raw) {
		b.WriteString(raw[cursor:])
	}
	return b.String()
}

func renderWikiLinkMarkdown(fromPath string, l Link) string {
	label := wikiDisplayLabel(l)
	uri := EncodeWikiURI(fromPath, l.RawTarget, l.Heading)
	return "[" + escapeMarkdownLabel(label) + "](" + uri + ")"
}

func renderEmbedMarkdown(
	fromPath string,
	l Link,
	resolveTarget func(fromPath, rawTarget string) (string, bool),
	readDoc func(resolvedPath string) (string, bool),
	visited map[string]bool,
	depth int,
) string {
	label := wikiDisplayLabel(l)
	uri := EncodeWikiURI(fromPath, l.RawTarget, l.Heading)

	targetPath := ""
	ok := false
	if l.RawTarget == "" && l.Heading != "" {
		targetPath = fromPath
		ok = fromPath != ""
	} else if resolveTarget != nil {
		targetPath, ok = resolveTarget(fromPath, l.RawTarget)
	}
	if !ok || readDoc == nil {
		return fmt.Sprintf("\n> **[%s](%s)** — *unresolved embed*\n", escapeMarkdownLabel(label), uri)
	}

	cycleKey := slashClean(targetPath) + "#" + strings.ToLower(l.Heading)
	if depth >= maxEmbedDepth || visited[cycleKey] {
		return fmt.Sprintf("\n> **[%s](%s)** — *embed cycle skipped*\n", escapeMarkdownLabel(label), uri)
	}

	content, exists := readDoc(targetPath)
	if !exists {
		return fmt.Sprintf("\n> **[%s](%s)** — *missing embed*\n", escapeMarkdownLabel(label), uri)
	}

	body := content
	if l.Heading != "" {
		sec, found := ExtractSection(content, l.Heading)
		if !found {
			return fmt.Sprintf("\n> **[%s](%s)** — *section %q not found*\n", escapeMarkdownLabel(label), uri, l.Heading)
		}
		body = sec
	}

	visited[cycleKey] = true
	expanded := expandWithDepth(body, targetPath, resolveTarget, readDoc, visited, depth+1)
	delete(visited, cycleKey)

	return formatBlockquoteEmbed(label, uri, expanded)
}

func formatBlockquoteEmbed(label, uri, body string) string {
	var b strings.Builder
	b.Grow(len(body) + len(label) + len(uri) + 32)
	b.WriteString("\n> **[")
	b.WriteString(escapeMarkdownLabel(label))
	b.WriteString("](")
	b.WriteString(uri)
	b.WriteString(")**\n")
	trimmed := strings.Trim(body, "\r\n")
	if trimmed != "" {
		b.WriteString(">\n")
		for _, line := range strings.Split(strings.ReplaceAll(trimmed, "\r\n", "\n"), "\n") {
			if line == "" {
				b.WriteString(">\n")
			} else {
				b.WriteString("> ")
				b.WriteString(line)
				b.WriteByte('\n')
			}
		}
	}
	return b.String()
}

func wikiDisplayLabel(l Link) string {
	if l.Alias != "" {
		return l.Alias
	}
	if l.RawTarget == "" && l.Heading != "" {
		return "#" + l.Heading
	}
	if l.Heading != "" {
		return l.RawTarget + "#" + l.Heading
	}
	return l.RawTarget
}

func escapeMarkdownLabel(s string) string {
	s = strings.ReplaceAll(s, "[", `\[`)
	s = strings.ReplaceAll(s, "]", `\]`)
	return s
}

func slashClean(p string) string {
	if p == "" {
		return ""
	}
	slashed := strings.ReplaceAll(strings.TrimSpace(p), "\\", "/")
	prefix := ""
	if strings.HasPrefix(slashed, "//") {
		prefix = "//"
		slashed = slashed[2:]
	} else if len(slashed) >= 3 && ((slashed[0] >= 'a' && slashed[0] <= 'z') || (slashed[0] >= 'A' && slashed[0] <= 'Z')) && slashed[1] == ':' && slashed[2] == '/' {
		prefix = strings.ToLower(slashed[:2])
		slashed = slashed[2:]
	}
	cleaned := path.Clean(slashed)
	if cleaned == "." {
		return prefix
	}
	return prefix + cleaned
}

func slashRelFromRoot(rootSlash, targetSlash string) string {
	if rootSlash == "" {
		return strings.TrimPrefix(targetSlash, "/")
	}
	base := strings.TrimSuffix(rootSlash, "/")
	if targetSlash == base {
		return ""
	}
	if strings.HasPrefix(targetSlash, base+"/") {
		return targetSlash[len(base)+1:]
	}
	if strings.EqualFold(targetSlash[:min(len(targetSlash), len(base)+1)], base+"/") {
		return targetSlash[len(base)+1:]
	}
	return targetSlash
}

func slashRelBetweenDirs(fromDirSlash, toSlash string) string {
	fromParts := splitSlashNonEmpty(fromDirSlash)
	toParts := splitSlashNonEmpty(toSlash)
	common := 0
	for common < len(fromParts) && common < len(toParts) && fromParts[common] == toParts[common] {
		common++
	}
	ups := len(fromParts) - common
	parts := make([]string, 0, ups+len(toParts)-common)
	for i := 0; i < ups; i++ {
		parts = append(parts, "..")
	}
	parts = append(parts, toParts[common:]...)
	if len(parts) == 0 {
		return path.Base(toSlash)
	}
	return strings.Join(parts, "/")
}

func splitSlashNonEmpty(p string) []string {
	raw := strings.Split(p, "/")
	out := raw[:0]
	for _, seg := range raw {
		if seg != "" && seg != "." {
			out = append(out, seg)
		}
	}
	return out
}

func stripMarkdownExt(p string) string {
	lower := strings.ToLower(p)
	if strings.HasSuffix(lower, ".markdown") {
		return p[:len(p)-len(".markdown")]
	}
	if strings.HasSuffix(lower, ".md") {
		return p[:len(p)-len(".md")]
	}
	return p
}

func hasMarkdownExt(p string) string {
	lower := strings.ToLower(p)
	if strings.HasSuffix(lower, ".markdown") {
		return p[len(p)-len(".markdown"):]
	}
	if strings.HasSuffix(lower, ".md") {
		return p[len(p)-len(".md"):]
	}
	return ""
}
