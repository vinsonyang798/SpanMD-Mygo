package render

import (
	"bytes"
	"fmt"
	"math"
	"strconv"
	"strings"
)

// WithExplicitColor converts fill="currentColor" to explicit fgHex while preserving
// explicit hex colors (such as #ff6b6b from \textcolor) so dark-mode drawing stays visible
// without invoking Painter.Icon (Invariant I6).
func WithExplicitColor(svgBytes []byte, fgHex string) []byte {
	if fgHex == "" {
		return svgBytes
	}
	return bytes.ReplaceAll(svgBytes, []byte(`fill="currentColor"`), []byte(`fill="`+fgHex+`"`))
}

type colorSentinel struct {
	latexName string
	gomathHex string
}

var sentinelColorPool = []colorSentinel{
	{latexName: "Purple", gomathHex: "#8c24ff"},
	{latexName: "Violet", gomathHex: "#361fff"},
	{latexName: "Orange", gomathHex: "#ff6321"},
	{latexName: "Brown", gomathHex: "#660000"},
	{latexName: "olive", gomathHex: "#808000"},
	{latexName: "lime", gomathHex: "#bfff00"},
	{latexName: "teal", gomathHex: "#008080"},
	{latexName: "RedOrange", gomathHex: "#ff3b21"},
	{latexName: "OliveGreen", gomathHex: "#009900"},
	{latexName: "RoyalBlue", gomathHex: "#0080ff"},
}

func isGoMathGoColor(name string) bool {
	switch name {
	case "black", "white", "red", "green", "blue", "cyan", "magenta", "yellow",
		"darkgray", "gray", "lightgray", "brown", "lime", "olive", "orange",
		"pink", "purple", "teal", "violet",
		"Black", "White", "Red", "Green", "Blue", "Cyan", "Magenta", "Yellow",
		"Gray", "Orange", "Purple", "Brown", "Violet", "RoyalBlue", "RedOrange", "OliveGreen":
		return true
	default:
		return false
	}
}

// parseColorSpecToHex resolves #hex, [HTML], [RGB] (0-255), and [rgb] (0-1) specifications.
// Exact uppercase "RGB" is checked before case-insensitive "rgb".
func parseColorSpecToHex(model, spec string) (string, bool) {
	s := strings.TrimSpace(spec)
	if model == "" {
		return normalizeHexColor(s)
	}
	if model == "RGB" {
		parts := strings.Split(s, ",")
		if len(parts) != 3 {
			return "", false
		}
		var vals [3]int
		for i, p := range parts {
			v, err := strconv.Atoi(strings.TrimSpace(p))
			if err != nil || v < 0 || v > 255 {
				return "", false
			}
			vals[i] = v
		}
		return fmt.Sprintf("#%02x%02x%02x", vals[0], vals[1], vals[2]), true
	}

	switch strings.ToLower(model) {
	case "html":
		if !strings.HasPrefix(s, "#") {
			s = "#" + s
		}
		return normalizeHexColor(s)
	case "rgb":
		parts := strings.Split(s, ",")
		if len(parts) != 3 {
			return "", false
		}
		var vals [3]int
		for i, p := range parts {
			f, err := strconv.ParseFloat(strings.TrimSpace(p), 64)
			if err != nil || math.IsNaN(f) || math.IsInf(f, 0) || f < 0 || f > 1 {
				return "", false
			}
			vals[i] = int(math.Round(f * 255))
		}
		return fmt.Sprintf("#%02x%02x%02x", vals[0], vals[1], vals[2]), true
	default:
		return "", false
	}
}

func normalizeHexColor(s string) (string, bool) {
	if len(s) == 7 && s[0] == '#' {
		for i := 1; i < 7; i++ {
			if !isHexDigit(s[i]) {
				return "", false
			}
		}
		return strings.ToLower(s), true
	}
	if len(s) == 4 && s[0] == '#' {
		for i := 1; i < 4; i++ {
			if !isHexDigit(s[i]) {
				return "", false
			}
		}
		return strings.ToLower(string([]byte{'#', s[1], s[1], s[2], s[2], s[3], s[3]})), true
	}
	return "", false
}

func isHexDigit(b byte) bool {
	return (b >= '0' && b <= '9') || (b >= 'a' && b <= 'f') || (b >= 'A' && b <= 'F')
}
