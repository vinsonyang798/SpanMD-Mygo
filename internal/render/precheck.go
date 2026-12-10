package render

import "unicode/utf8"

// Precheck classifies a LaTeX math input in a single allocation-free linear scan.
// Supported ASCII inputs allocate 0 bytes and stay on the TierDirect fast path.
func Precheck(latex string) PrecheckResult {
	n := len(latex)
	trimmedNonSpace := false
	var reason PrecheckReason

	for i := 0; i < n; {
		b := latex[i]
		if b >= 0x80 {
			r, sz := utf8.DecodeRuneInString(latex[i:])
			if needsCJKSlotRune(r) {
				reason |= ReasonNonASCII
			}
			trimmedNonSpace = true
			i += sz
			continue
		}
		if b == '%' {
			for i < n && latex[i] != '\n' {
				i++
			}
			continue
		}
		if b != '\\' {
			if b != ' ' && b != '\t' && b != '\n' && b != '\r' {
				trimmedNonSpace = true
			}
			i++
			continue
		}

		trimmedNonSpace = true
		i++
		if i >= n {
			break
		}
		if !isASCIILetter(latex[i]) {
			i++
			continue
		}

		start := i
		for i < n && isASCIILetter(latex[i]) {
			i++
		}
		cmd := latex[start:i]

		switch cmd {
		case "ce", "pu":
			return PrecheckResult{Tier: TierSourcePill, Reason: reason | ReasonSemanticDSL}

		case "begin":
			switch peekBracedToken(latex, i) {
			case "tikzpicture", "CD", "xymatrix", "pgfpicture", "circuitikz":
				return PrecheckResult{Tier: TierSourcePill, Reason: reason | ReasonSemanticDSL}
			}

		case "tag":
			reason |= ReasonTag
			if i < n && latex[i] == '*' {
				i++
			}

		case "label", "nonumber", "notag", "eqref", "ref":
			reason |= ReasonTag

		case "textcolor", "color":
			if colorNeedsRewrite(latex, i) {
				reason |= ReasonUnsupportedColor
			}

		case "colorbox", "fcolorbox", "href", "url", "class", "htmlClass", "cssId", "style",
			"substack", "sout", "uline", "smash":
			reason |= ReasonWrapperMacro
		}
	}

	if !trimmedNonSpace {
		return PrecheckResult{Tier: TierErrorCard, Reason: ReasonEmptyInput}
	}
	if reason != ReasonNone {
		return PrecheckResult{Tier: TierDegradeRender, Reason: reason}
	}
	return PrecheckResult{Tier: TierDirect, Reason: ReasonNone}
}

func isASCIILetter(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}

func skipSpaces(s string, idx int) int {
	for idx < len(s) {
		switch s[idx] {
		case ' ', '\t', '\n', '\r':
			idx++
		case '%':
			for idx < len(s) && s[idx] != '\n' {
				idx++
			}
		default:
			return idx
		}
	}
	return idx
}

func peekBracedToken(s string, idx int) string {
	idx = skipSpaces(s, idx)
	if idx >= len(s) || s[idx] != '{' {
		return ""
	}
	idx++
	start := idx
	for idx < len(s) && s[idx] != '}' && s[idx] != '\n' {
		idx++
	}
	if idx >= len(s) || s[idx] != '}' {
		return ""
	}
	return trimASCIISpace(s[start:idx])
}

func colorNeedsRewrite(s string, idx int) bool {
	idx = skipSpaces(s, idx)
	if idx >= len(s) {
		return false
	}
	if s[idx] == '[' {
		return true
	}
	if s[idx] != '{' {
		return false
	}
	idx++
	end := idx
	for end < len(s) && s[end] != '}' && s[end] != '{' && s[end] != '\n' {
		end++
	}
	if end >= len(s) || s[end] != '}' {
		return true
	}
	name := trimASCIISpace(s[idx:end])
	if len(name) == 0 || name[0] == '#' {
		return true
	}
	return !isGoMathGoColor(name)
}

func trimASCIISpace(s string) string {
	for len(s) > 0 && (s[0] == ' ' || s[0] == '\t') {
		s = s[1:]
	}
	for len(s) > 0 && (s[len(s)-1] == ' ' || s[len(s)-1] == '\t') {
		s = s[:len(s)-1]
	}
	return s
}
