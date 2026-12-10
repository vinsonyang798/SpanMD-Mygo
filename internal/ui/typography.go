// Package ui implements SpanMD's MyGo 1.0 native window shell, typography,
// editor selection controller, safe SVG/image render bridge, workspace state,
// and M1-M3 actions.
package ui

import "runtime"

// ThemeTypography decouples prose and monospace font selection and base sizes
// across Linux, Windows, and macOS (Invariant I5).
type ThemeTypography struct {
	ProseFont    string
	MonoFont     string
	BaseFontSize float32
	CodeFontSize float32
}

// TypographyForOS returns the platform-canonical typography tokens for goos.
func TypographyForOS(goos string) ThemeTypography {
	switch goos {
	case "windows":
		return ThemeTypography{
			ProseFont:    "Microsoft YaHei UI",
			MonoFont:     "Cascadia Mono",
			BaseFontSize: 15,
			CodeFontSize: 13.5,
		}
	case "darwin":
		return ThemeTypography{
			ProseFont:    "PingFang SC",
			MonoFont:     "SF Mono",
			BaseFontSize: 15,
			CodeFontSize: 13,
		}
	default:
		return ThemeTypography{
			ProseFont:    "Noto Sans CJK SC",
			MonoFont:     "JetBrains Mono",
			BaseFontSize: 15,
			CodeFontSize: 13.5,
		}
	}
}

// DefaultTypography returns the canonical typography tokens for the current runtime OS.
func DefaultTypography() ThemeTypography {
	return TypographyForOS(runtime.GOOS)
}
