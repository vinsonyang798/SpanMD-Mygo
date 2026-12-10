package render

import (
	"math"
	"strings"
)

const slotFontRatio = 0.90

func needsCJKSlotRune(r rune) bool {
	if r < 0x80 {
		return false
	}
	// STIX Two Math covers Greek (U+0370..03FF) and Math operators (U+2000..2BFF).
	if (r >= 0x0370 && r <= 0x03FF) || (r >= 0x2000 && r <= 0x2BFF) {
		return false
	}
	return true
}

func containsSlotRune(s string) bool {
	for _, r := range s {
		if needsCJKSlotRune(r) {
			return true
		}
	}
	return false
}

func collapseTeXSpaces(s string) string {
	var b strings.Builder
	inSpace := false
	for _, r := range s {
		switch r {
		case ' ', '\t', '\n', '\r':
			if !inSpace {
				b.WriteByte(' ')
				inSpace = true
			}
		case '~':
			inSpace = false
			b.WriteRune('\u00A0')
		default:
			inSpace = false
			b.WriteRune(r)
		}
	}
	return b.String()
}

func estimateSlotWidthEm(s string, bold, mono bool) float64 {
	var units float64
	for _, r := range s {
		switch {
		case mono:
			if r >= 0x1100 {
				units += 1.00
			} else {
				units += 0.60
			}
		case r == ' ' || r == '\u00A0':
			units += 0.28
		case isWideCJK(r):
			units += 1.02
		case strings.ContainsRune("ilIjtfr1.,:;!'|()[]", r):
			units += 0.34
		case strings.ContainsRune("mwMW@#%&QGO", r):
			units += 0.84
		default:
			units += 0.56
		}
	}
	scale := slotFontRatio
	if bold {
		scale *= 1.04
	}
	return math.Max(0.25, units*scale+0.06)
}

func isWideCJK(r rune) bool {
	return (r >= 0x1100 && r <= 0x11FF) ||
		(r >= 0x2E80 && r <= 0x9FFF) ||
		(r >= 0xAC00 && r <= 0xD7AF) ||
		(r >= 0xF900 && r <= 0xFAFF) ||
		(r >= 0xFF01 && r <= 0xFF60) ||
		(r >= 0x20000 && r <= 0x2FA1F)
}
