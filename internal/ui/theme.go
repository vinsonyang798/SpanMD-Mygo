package ui

import (
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/egoist/mygo/ui/markdown"
)

// SpanMDTheme bundles SpanMD's light/dark colors, hex foreground for SVG
// explicit coloring (Invariant I6), platform typography, and MyGo theme values.
type SpanMDTheme struct {
	Dark          bool
	Typography    ThemeTypography
	UI            *ui.Theme
	ForegroundHex string

	CanvasBg    style.Color
	SurfaceBg   style.Color
	CardBg      style.Color
	CardBorder  style.Color
	HeaderBg    style.Color
	StatusBg    style.Color
	TextColor   style.Color
	MutedText   style.Color
	LinkColor   style.Color
	AccentBg    style.Color
	AccentText  style.Color
	CodeBg      style.Color
	CodeBorder  style.Color
	TableBorder style.Color
	TableHeader style.Color
	PillBg      style.Color
	PillBorder  style.Color
	PillText    style.Color
	ErrorBg     style.Color
	ErrorBorder style.Color
	ErrorText   style.Color
}

// NewSpanMDTheme constructs SpanMD's light or dark theme with normalized typography.
func NewSpanMDTheme(dark bool, typo ThemeTypography) SpanMDTheme {
	def := DefaultTypography()
	if typo.ProseFont == "" {
		typo.ProseFont = def.ProseFont
	}
	if typo.MonoFont == "" {
		typo.MonoFont = def.MonoFont
	}
	if typo.BaseFontSize <= 0 {
		typo.BaseFontSize = def.BaseFontSize
	}
	if typo.CodeFontSize <= 0 {
		typo.CodeFontSize = def.CodeFontSize
	}

	if dark {
		uiTheme := ui.DarkTheme()
		canvasBg := style.Hex("#0d1117")
		surfaceBg := style.Hex("#161b22")
		cardBg := style.Hex("#11161d")
		cardBorder := style.Hex("#30363d")
		textColor := style.Hex("#e6edf3")
		muted := style.Hex("#8b949e")
		accent := style.Hex("#3b82f6")

		uiTheme.Background = canvasBg
		uiTheme.Surface = surfaceBg
		uiTheme.Border = cardBorder
		uiTheme.Text = textColor
		uiTheme.TextMuted = muted
		uiTheme.Accent = accent
		uiTheme.Font = typo.ProseFont
		uiTheme.FontSize = typo.BaseFontSize

		return SpanMDTheme{
			Dark:          true,
			Typography:    typo,
			UI:            uiTheme,
			ForegroundHex: "#E6EDF3",
			CanvasBg:      canvasBg,
			SurfaceBg:     surfaceBg,
			CardBg:        cardBg,
			CardBorder:    cardBorder,
			HeaderBg:      surfaceBg,
			StatusBg:      surfaceBg,
			TextColor:     textColor,
			MutedText:     muted,
			LinkColor:     style.Hex("#58a6ff"),
			AccentBg:      style.Hex("#1f6feb"),
			AccentText:    style.Hex("#ffffff"),
			CodeBg:        style.Hex("#161b22"),
			CodeBorder:    cardBorder,
			TableBorder:   cardBorder,
			TableHeader:   style.Hex("#1c2330"),
			PillBg:        style.Hex("#16202e"),
			PillBorder:    style.Hex("#3b82f6"),
			PillText:      style.Hex("#93c5fd"),
			ErrorBg:       style.Hex("#2a1215"),
			ErrorBorder:   style.Hex("#ef4444"),
			ErrorText:     style.Hex("#fca5a5"),
		}
	}

	uiTheme := ui.LightTheme()
	canvasBg := style.Hex("#ffffff")
	surfaceBg := style.Hex("#f6f8fa")
	cardBg := style.Hex("#f8fafc")
	cardBorder := style.Hex("#d0d7de")
	textColor := style.Hex("#18181b")
	muted := style.Hex("#57606a")
	accent := style.Hex("#2563eb")

	uiTheme.Background = canvasBg
	uiTheme.Surface = surfaceBg
	uiTheme.Border = cardBorder
	uiTheme.Text = textColor
	uiTheme.TextMuted = muted
	uiTheme.Accent = accent
	uiTheme.Font = typo.ProseFont
	uiTheme.FontSize = typo.BaseFontSize

	return SpanMDTheme{
		Dark:          false,
		Typography:    typo,
		UI:            uiTheme,
		ForegroundHex: "#18181B",
		CanvasBg:      canvasBg,
		SurfaceBg:     surfaceBg,
		CardBg:        cardBg,
		CardBorder:    cardBorder,
		HeaderBg:      surfaceBg,
		StatusBg:      surfaceBg,
		TextColor:     textColor,
		MutedText:     muted,
		LinkColor:     style.Hex("#0969da"),
		AccentBg:      accent,
		AccentText:    style.Hex("#ffffff"),
		CodeBg:        style.Hex("#f3f4f6"),
		CodeBorder:    cardBorder,
		TableBorder:   cardBorder,
		TableHeader:   style.Hex("#eaeef2"),
		PillBg:        style.Hex("#eff6ff"),
		PillBorder:    style.Hex("#93c5fd"),
		PillText:      style.Hex("#1d4ed8"),
		ErrorBg:       style.Hex("#fef2f2"),
		ErrorBorder:   style.Hex("#dc2626"),
		ErrorText:     style.Hex("#991b1b"),
	}
}

// MarkdownTheme builds a configured *markdown.Theme matching t.
func (t SpanMDTheme) MarkdownTheme() *markdown.Theme {
	base := t.Typography.BaseFontSize
	if base <= 0 {
		base = 15
	}
	codeRatio := t.Typography.CodeFontSize / base
	if codeRatio <= 0 {
		codeRatio = 0.875
	}
	th := markdown.DefaultTheme(t.UI)
	th.FontSize = base
	th.Font = t.Typography.ProseFont
	th.CodeFont = t.Typography.MonoFont
	th.Text = t.TextColor
	th.Muted = t.MutedText
	th.Link = t.LinkColor
	th.Strong = t.TextColor
	th.Code = t.TextColor
	th.CodeBackground = t.CodeBg
	th.CodeSize = codeRatio
	th.InlineCodeSize = codeRatio
	th.CodeBlockBackground = t.CodeBg
	th.CodeBlockBorder = t.CodeBorder
	th.TableBorder = t.TableBorder
	th.TableHeader = t.TableHeader
	th.TableCellPadding = [2]float32{0.65, 0.45}
	th.TableMaxColumn = 28

	sizes := [6]float32{1.75, 1.4, 1.18, 1.05, 0.95, 0.9}
	weights := [6]style.Weight{700, 650, 600, 600, 600, 600}
	for i := range th.Headings {
		col := t.TextColor
		if i == 5 {
			col = t.MutedText
		}
		th.Headings[i] = markdown.HeadingStyle{
			Size:   sizes[i],
			Weight: weights[i],
			Color:  col,
			Top:    1.2,
			Bottom: 0.45,
			Rule:   i < 2,
		}
	}
	return th
}

// EditorTheme returns an editor.Theme synchronized with SpanMD's colors.
func (t SpanMDTheme) EditorTheme() *editor.Theme {
	th := editor.DefaultTheme(t.UI)
	th.Background = t.CanvasBg
	th.Text = t.TextColor
	th.LineNumber = t.MutedText.Alpha(0.75)
	th.ActiveLineNumber = t.TextColor
	return th
}
