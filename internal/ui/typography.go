package ui

import "runtime"

type ThemeTypography struct {
	ProseFont    string
	MonoFont     string
	BaseFontSize float32
	CodeFontSize float32
}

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

func DefaultTypography() ThemeTypography {
	return TypographyForOS(runtime.GOOS)
}
