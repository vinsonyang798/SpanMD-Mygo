package fs

import (
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"unicode/utf8"
)

// StripWindowsExtendedPrefix removes Windows extended-length path prefixes (`\\?\` and `\\?\UNC\`)
// while retaining the standard UNC prefix (`\\`) for UNC paths.
func StripWindowsExtendedPrefix(raw string) string {
	if len(raw) >= 8 && strings.EqualFold(raw[:8], `\\?\UNC\`) {
		return `\\` + raw[8:]
	}
	if len(raw) >= 4 && raw[:4] == `\\?\` {
		return raw[4:]
	}
	return raw
}

// ParseWslUncRoot extracts `(uncRoot, distro, true)` from Windows WSL2 UNC paths such as
// `\\wsl.localhost\<Distro>\...`, `//wsl.localhost/<Distro>/...`, `\\?\UNC\wsl.localhost\<Distro>\...`, or `\\wsl$\<Distro>\...`.
func ParseWslUncRoot(raw string) (uncRoot, distro string, ok bool) {
	cleaned := StripWindowsExtendedPrefix(raw)
	if !strings.HasPrefix(cleaned, `\\`) && !strings.HasPrefix(cleaned, "//") {
		return "", "", false
	}
	rest := cleaned[2:]
	parts := strings.FieldsFunc(rest, func(r rune) bool {
		return r == '\\' || r == '/'
	})
	if len(parts) < 2 {
		return "", "", false
	}
	host := parts[0]
	if !strings.EqualFold(host, "wsl.localhost") && !strings.EqualFold(host, "wsl$") {
		return "", "", false
	}
	distro = parts[1]
	if distro == "" {
		return "", "", false
	}
	return `\\` + host + `\` + distro, distro, true
}

func wslUncDir(normWslPath string) string {
	uncRoot, _, ok := ParseWslUncRoot(normWslPath)
	if !ok {
		return ""
	}
	if len(normWslPath) <= len(uncRoot) {
		return uncRoot
	}
	idx := strings.LastIndexByte(normWslPath, '\\')
	if idx <= len(uncRoot) {
		return uncRoot
	}
	return normWslPath[:idx]
}

// IsWslUncPath reports whether raw points inside a Windows WSL2 UNC share.
func IsWslUncPath(raw string) bool {
	_, _, ok := ParseWslUncRoot(raw)
	return ok
}

// NormalizePathSync strips Windows extended prefixes, preserves WSL2 UNC roots, resolves
// symlinks when present, and lexically cleans missing tail components above the deepest existing ancestor.
func NormalizePathSync(raw string) string {
	if raw == "" {
		return ""
	}
	cleaned := StripWindowsExtendedPrefix(raw)
	if uncRoot, _, ok := ParseWslUncRoot(cleaned); ok {
		return normalizeWslUncPath(uncRoot, cleaned)
	}

	abs := cleaned
	if a, err := filepath.Abs(cleaned); err == nil {
		abs = StripWindowsExtendedPrefix(a)
	}

	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		return StripWindowsExtendedPrefix(filepath.Clean(resolved))
	}

	var tail []string
	cur := abs
	for {
		parent := filepath.Dir(cur)
		base := filepath.Base(cur)
		if parent == cur {
			break
		}
		tail = append(tail, base)
		if resolvedParent, err := filepath.EvalSymlinks(parent); err == nil {
			parts := make([]string, 0, 1+len(tail))
			parts = append(parts, StripWindowsExtendedPrefix(resolvedParent))
			for i := len(tail) - 1; i >= 0; i-- {
				parts = append(parts, tail[i])
			}
			return StripWindowsExtendedPrefix(filepath.Clean(filepath.Join(parts...)))
		}
		cur = parent
	}
	return StripWindowsExtendedPrefix(filepath.Clean(abs))
}

func normalizeWslUncPath(uncRoot, full string) string {
	rest := full[2:]
	parts := strings.FieldsFunc(rest, func(r rune) bool {
		return r == '\\' || r == '/'
	})
	if len(parts) <= 2 {
		return uncRoot
	}
	relSlash := path.Clean("/" + strings.Join(parts[2:], "/"))
	relTrim := strings.TrimPrefix(relSlash, "/")
	if relTrim == "" || relTrim == "." {
		return uncRoot
	}
	return uncRoot + `\` + strings.ReplaceAll(relTrim, "/", `\`)
}

func normalizeLexical(raw string) string {
	if raw == "" {
		return "."
	}
	cleaned := StripWindowsExtendedPrefix(raw)
	if uncRoot, _, ok := ParseWslUncRoot(cleaned); ok {
		return normalizeWslUncPath(uncRoot, cleaned)
	}
	return StripWindowsExtendedPrefix(filepath.Clean(cleaned))
}

// StripMarkdownLinkWrappers removes surrounding whitespace and optional `<...>` Markdown delimiters.
func StripMarkdownLinkWrappers(rawLink string) string {
	trimmed := strings.TrimSpace(rawLink)
	if strings.HasPrefix(trimmed, "<") && strings.HasSuffix(trimmed, ">") && len(trimmed) >= 2 {
		return strings.TrimSpace(trimmed[1 : len(trimmed)-1])
	}
	return trimmed
}

// IsDataURI reports whether link begins with `data:` (case-insensitive).
func IsDataURI(link string) bool {
	trimmed := strings.TrimSpace(link)
	return len(trimmed) >= 5 && strings.EqualFold(trimmed[:5], "data:")
}

var externalPrefixes = []string{
	"http://",
	"https://",
	"mailto:",
	"tel:",
	"ftp://",
	"ftps://",
	"blob:",
	"about:",
	"javascript:",
}

// IsExternalURI reports whether link is empty, an anchor fragment, or a non-local URI scheme.
func IsExternalURI(link string) bool {
	trimmed := strings.TrimSpace(link)
	if trimmed == "" || strings.HasPrefix(trimmed, "#") {
		return true
	}
	lower := strings.ToLower(trimmed)
	for _, prefix := range externalPrefixes {
		if strings.HasPrefix(lower, prefix) {
			return true
		}
	}
	return false
}

// StripFileScheme removes a `file://` or `file://localhost` scheme prefix when present.
func StripFileScheme(link string) (string, bool) {
	if len(link) < 7 || !strings.EqualFold(link[:7], "file://") {
		return "", false
	}
	rest := link[7:]
	if len(rest) >= 9 && strings.EqualFold(rest[:9], "localhost") {
		after := rest[9:]
		if strings.HasPrefix(after, "/") {
			rest = after
		}
	}
	lowerRest := strings.ToLower(rest)
	if strings.HasPrefix(lowerRest, "wsl.localhost/") || strings.HasPrefix(lowerRest, "wsl$/") ||
		strings.HasPrefix(lowerRest, `wsl.localhost\`) || strings.HasPrefix(lowerRest, `wsl$\`) {
		rest = "//" + rest
	}
	if runtime.GOOS == "windows" && len(rest) >= 3 && rest[0] == '/' && rest[2] == ':' {
		rest = rest[1:]
	}
	return rest, true
}

// StripQueryAndFragment removes `#fragment` and `?query` suffixes from a link string.
func StripQueryAndFragment(link string) string {
	if idx := strings.IndexByte(link, '#'); idx >= 0 {
		link = link[:idx]
	}
	if idx := strings.IndexByte(link, '?'); idx >= 0 {
		link = link[:idx]
	}
	return link
}

// PercentDecode decodes `%XX` UTF-8 escapes in a local link path, returning input unchanged if invalid UTF-8 results.
func PercentDecode(input string) string {
	if !strings.ContainsRune(input, '%') {
		return input
	}
	out := make([]byte, 0, len(input))
	for i := 0; i < len(input); {
		if input[i] == '%' && i+2 < len(input) {
			hi, ok1 := hexVal(input[i+1])
			lo, ok2 := hexVal(input[i+2])
			if ok1 && ok2 {
				out = append(out, (hi<<4)|lo)
				i += 3
				continue
			}
		}
		out = append(out, input[i])
		i++
	}
	if !utf8.Valid(out) {
		return input
	}
	return string(out)
}

func hexVal(b byte) (byte, bool) {
	switch {
	case b >= '0' && b <= '9':
		return b - '0', true
	case b >= 'a' && b <= 'f':
		return b - 'a' + 10, true
	case b >= 'A' && b <= 'F':
		return b - 'A' + 10, true
	default:
		return 0, false
	}
}

// FindRepoRoot walks upward from dir looking for a `.git` marker.
func FindRepoRoot(dir string) (string, bool) {
	cur := normalizeLexical(dir)
	for {
		if _, err := os.Stat(filepath.Join(cur, ".git")); err == nil {
			return cur, true
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return "", false
		}
		cur = parent
	}
}
