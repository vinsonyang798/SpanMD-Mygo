package render

import (
	"context"
	"fmt"
	"image"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"github.com/egoist/mygo/ui/markdown/parser"
)

func TestPhaseG1DarkVisualBaselineAndNoDeadlock(t *testing.T) {
	done := make(chan struct{})
	timer := time.AfterFunc(15*time.Second, func() {
		panic("DEADLOCK DETECTED: Phase G1 dark-theme visual baseline exceeded 15s watchdog")
	})
	defer timer.Stop()

	svc, err := NewEngineService()
	if err != nil {
		t.Fatalf("NewEngineService: %v", err)
	}
	defer svc.Close()
	var eng RenderEngine = svc

	go func() {
		defer close(done)
		runPhaseG1DarkMathBaseline(t, eng)
		runPhaseG1DarkMermaidBaseline(t, eng)
	}()

	select {
	case <-done:
	case <-time.After(15 * time.Second):
		t.Fatal("DEADLOCK DETECTED: Phase G1 dark-theme visual suite timed out at 15s")
	}
}

func hostShapeTextMeasure(size float32) TextMeasureFunc {
	uictx := ui.Current()
	if uictx == nil || size <= 0 {
		return nil
	}
	return func(s string, bold, italic, mono bool) (float64, bool) {
		st := style.FontSize(size)
		if bold {
			st = style.Of(st, style.FontWeight(700))
		}
		if italic {
			st = style.Of(st, style.Italic(true))
		}
		if mono {
			st = style.Of(st, style.Font("monospace"))
		}
		l := uictx.ShapeText(s, st, 0)
		adv := l.Width
		if len(l.Lines) > 0 && l.Lines[0].Width > adv {
			adv = l.Lines[0].Width
		}
		return float64(adv / size), adv > 0
	}
}

func countForegroundRGBPixels(img *image.RGBA, box image.Rectangle, minChan uint8) int {
	b := box.Intersect(img.Bounds())
	count := 0
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			c := img.RGBAAt(x, y)
			if c.R > minChan || c.G > minChan || c.B > minChan {
				count++
			}
		}
	}
	return count
}

func runPhaseG1DarkMathBaseline(t *testing.T, eng RenderEngine) {
	t.Helper()
	ctx := context.Background()

	darkFg := style.RGB(0xE6, 0xED, 0xF3)
	mutedFg := style.RGB(0x8B, 0x94, 0x9E)
	darkBg := style.RGB(0x0D, 0x11, 0x17)
	cardBg := style.RGB(0x16, 0x1B, 0x22)
	pillBg := style.RGB(0x16, 0x20, 0x2E)
	pillBorder := style.RGB(0x30, 0x36, 0x3D)
	pillBadgeFg := style.RGB(0x79, 0xC0, 0xFF)
	errBg := style.RGB(0x3B, 0x16, 0x1A)
	errFg := style.RGB(0xFF, 0x8B, 0x8B)
	errBorder := style.RGB(0x8E, 0x2B, 0x33)
	const textHex = "#E6EDF3"

	inlineRects := make(map[string]ui.Rect)
	inlineMetrics := make(map[string]MathMetrics)
	blockRects := make(map[string]ui.Rect)
	tagRects := make(map[string]bool)
	var bottomMarker ui.Rect
	var lastCardRect ui.Rect

	opts := &markdown.Options{
		Extensions: parser.Default | parser.ExtDollarMath,
		InlineMath: func(tex string, size float32) (markdown.InlineObject, bool) {
			art, err := eng.RenderMath(ctx, MathRequest{
				LaTeX:        tex,
				Display:      false,
				FontSizePx:   size,
				MeasureText:  hostShapeTextMeasure(size),
				MeasureEpoch: 1,
			})
			if err != nil || art.Tier == TierSourcePill || art.Tier == TierErrorCard {
				return markdown.InlineObject{}, false
			}
			svgDoc, err := ui.ParseSVG(WithExplicitColor(art.SVG, textHex))
			if err != nil {
				return markdown.InlineObject{}, false
			}
			inlineMetrics[tex] = art.Metrics
			return markdown.InlineObject{
				Width:  float32(art.Metrics.WidthEm) * size,
				Height: float32(art.Metrics.HeightEm) * size,
				Depth:  float32(art.Metrics.DepthEm) * size,
				Draw: func(p *ui.Painter, r ui.Rect) {
					inlineRects[tex] = r
					// Always use p.Image(WithExplicitColor) — NEVER p.Icon (Invariant I6).
					p.Image(svgDoc, r, ui.Contain)
				},
			}, true
		},
		Math: func(tex string) {
			const blockEmPx = float32(16.0)
			art, err := eng.RenderMath(ctx, MathRequest{
				LaTeX:        tex,
				Display:      true,
				FontSizePx:   blockEmPx,
				MeasureText:  hostShapeTextMeasure(blockEmPx),
				MeasureEpoch: 1,
			})
			if err != nil {
				ui.Text("Render Error: " + err.Error()).Style(style.TextColor(errFg))
				return
			}
			switch art.Tier {
			case TierSourcePill:
				ui.Column().Style(
					style.Background(pillBg),
					style.BorderWidth(1),
					style.BorderColor(pillBorder),
					style.Radius(6),
					style.Padding(7, 12, 7, 12),
					style.Gap(4),
					style.Width(style.Percent(100)),
				).Children(func() {
					ui.Text("[扩展语法 · 源码保留展示]").Style(style.TextColor(pillBadgeFg), style.FontSize(12), style.FontWeight(600))
					ui.Text("$$ "+tex+" $$").Style(style.TextColor(darkFg), style.Font("monospace"), style.FontSize(13))
				})
				return
			case TierErrorCard:
				ui.Column().Style(
					style.Background(errBg),
					style.BorderWidth(1),
					style.BorderColor(errBorder),
					style.Radius(6),
					style.Padding(7, 12, 7, 12),
					style.Gap(4),
					style.Width(style.Percent(100)),
				).Children(func() {
					ui.Text(fmt.Sprintf("[语法错误 · %s] %s", art.ErrorCode, art.ErrorDetail)).Style(style.TextColor(errFg), style.FontSize(12), style.FontWeight(600))
					ui.Text(tex).Style(style.TextColor(darkFg), style.Font("monospace"), style.FontSize(13))
					ui.Box().Style(style.Width(1), style.Height(1)).Draw(func(_ *ui.Painter, r ui.Rect) {
						lastCardRect = r
					})
				})
				return
			}

			svgDoc, perr := ui.ParseSVG(WithExplicitColor(art.SVG, textHex))
			if perr != nil {
				ui.Text("SVG Parse Error: " + perr.Error()).Style(style.TextColor(errFg))
				return
			}
			w := float32(art.Metrics.WidthEm) * blockEmPx
			h := float32(art.Metrics.HeightEm+art.Metrics.DepthEm) * blockEmPx
			ui.Column().Style(
				style.Background(cardBg),
				style.Radius(8),
				style.Padding(7, 14, 7, 14),
				style.Gap(4),
				style.Width(style.Percent(100)),
			).Children(func() {
				ui.Row().Style(style.Width(style.Percent(100)), style.Align(style.Center)).Children(func() {
					ui.Box().Style(style.Grow(1), style.Basis(0))
					el := ui.Image(svgDoc).Fit(ui.Contain).Style(style.Width(w), style.Height(h), style.TextColor(darkFg))
					el.Draw(func(p *ui.Painter, r ui.Rect) {
						blockRects[tex] = r
						p.Image(svgDoc, r, ui.Contain)
					})
					if len(art.RowTags) > 0 {
						ui.Column().Style(
							style.Grow(1),
							style.Basis(0),
							style.Align(style.End),
							style.Justify(style.SpaceAround),
							style.Height(h),
						).Children(func() {
							tagRects[tex] = true
							for _, tag := range art.RowTags {
								lbl := tag
								if lbl == "" {
									lbl = " "
								}
								ui.Text(lbl).Style(style.TextColor(mutedFg), style.FontSize(14))
							}
						})
					} else {
						ui.Box().Style(style.Grow(1), style.Basis(0))
					}
				})
				if len(art.DegradeNotes) > 0 {
					ui.Text("降级说明: "+strings.Join(art.DegradeNotes, "；")).Style(style.TextColor(mutedFg), style.FontSize(11))
				}
			})
		},
	}

	docMD := strings.Join([]string{
		"# SpanMD Phase G1 公式渲染与 4 级降级基线（Dark 主题）",
		"",
		`行内基准对照：中文槽位 $\text{速度 } v = \frac{s}{t}$ 与纯英文快路径 $E = mc^2$。`,
		"",
		"## 1. TierDirect 原生快路径与 CJK / 标签基础用例",
		"",
		`$$\sum_{n=1}^{\infty} \frac{1}{n^2} = \frac{\pi^2}{6}$$`,
		"",
		`$$\boxed{E = mc^2} + \cancel{x}$$`,
		"",
		`$$\text{速度 } v = \frac{s}{t}$$`,
		"",
		`$$x^2 + y^2 = 1 \tag{1}$$`,
		"",
		"## 2. 多行 aligned / align 矩阵与嵌套下标",
		"",
		`$$\begin{aligned} \text{动能 } E_k &= \frac{1}{2} m v^2 \\ \int_0^{\infty} e^{-x^2}\,dx &= \frac{\sqrt{\pi}}{2} \end{aligned}$$`,
		"",
		`$$\begin{align} \text{位移 } s &= vt \tag{1} \\ \text{速度 } v &= \frac{s}{t} \tag{2} \end{align}$$`,
		"",
		`$$\text{旋转矩阵 } R(\theta) = \begin{pmatrix} \cos\theta & -\sin\theta \\ \sin\theta & \cos\theta \end{pmatrix}$$`,
		"",
		`$$\frac{\text{路程}}{\text{时间}} = v_{\text{平均}}$$`,
		"",
		"## 3. 多色 #hex/[RGB] 透传、装饰剥离、化学式胶囊与错误卡",
		"",
		`$$\textcolor{#ff6b6b}{\text{重点}}:\; \colorbox{yellow}{a + b} + \textcolor{notacolor}{c} + \textcolor[RGB]{255,107,107}{\text{红字}}$$`,
		"",
		`$$\ce{CO2 + H2O <=> H2CO3}$$`,
		"",
		`$$\frac{1}{$$`,
	}, "\n")

	const canvasW, canvasH = 980, 990
	tt := ui.NewTesterWith(func() {
		ui.Column().Style(
			style.Width(canvasW),
			style.Height(canvasH),
			style.Background(darkBg),
			style.TextColor(darkFg),
			style.Padding(16, 22, 16, 22),
			style.Gap(6),
		).Children(func() {
			markdown.View(docMD, opts)
			ui.Box().Style(style.Width(2), style.Height(2)).Draw(func(_ *ui.Painter, r ui.Rect) {
				bottomMarker = r
			})
		})
	}, canvasW, canvasH, ui.TesterOptions{Dark: true})
	defer tt.Close()
	tt.Frame()
	tt.Frame()

	img := tt.Image()
	outPath := os.Getenv("SPANMD_G1_MATH_PNG")
	if outPath == "" {
		outPath = filepath.Join(t.TempDir(), "pr04-dark-math-baseline.png")
	}
	saveTestPNG(t, outPath, img)

	if len(inlineRects) != 2 {
		t.Fatalf("rendered %d inline formulas, want 2", len(inlineRects))
	}
	if len(blockRects) != 9 {
		t.Fatalf("rendered %d SVG block formulas, want 9 (plus pill + error card = 12 categories)", len(blockRects))
	}

	rCJK := inlineRects[`\text{速度 } v = \frac{s}{t}`]
	rSimple := inlineRects[`E = mc^2`]
	mCJK := inlineMetrics[`\text{速度 } v = \frac{s}{t}`]
	mSimple := inlineMetrics[`E = mc^2`]
	base1 := rCJK.Y + rCJK.H*float32(mCJK.HeightEm/(mCJK.HeightEm+mCJK.DepthEm))
	base2 := rSimple.Y + rSimple.H*float32(mSimple.HeightEm/(mSimple.HeightEm+mSimple.DepthEm))
	slotBaseDiff := math.Abs(float64(base1 - base2))
	t.Logf("G1_MATH_INLINE_BASELINE_DIFF=%.2f px (cjkBase=%.2f simpleBase=%.2f)", slotBaseDiff, base1, base2)
	if slotBaseDiff > 1.0 {
		t.Fatalf("inline baseline diff %.2f px > 1.0 px", slotBaseDiff)
	}

	for tex, r := range inlineRects {
		light, _ := countVisibleDarkPixels(img, rectToImage(r, 1))
		t.Logf("G1_MATH_INLINE %-30q lightPx=%d", tex, light)
		if light == 0 {
			t.Fatalf("inline %q invisible (lightPx=0)", tex)
		}
	}
	for tex, r := range blockRects {
		if r.Y < 0 || r.Y+r.H > float32(canvasH)-4 {
			t.Fatalf("block %q clipped outside canvasH=%d: rect=%+v", tex, canvasH, r)
		}
		light, red := countVisibleDarkPixels(img, rectToImage(r, 2))
		t.Logf("G1_MATH_BLOCK  %-44q lightPx=%d redPx=%d rect=(%.1f,%.1f,%.1f,%.1f)",
			tex, light, red, r.X, r.Y, r.W, r.H)
		if light == 0 {
			t.Fatalf("block %q invisible (lightPx=0)", tex)
		}
		if strings.Contains(tex, `#ff6b6b`) && red < 20 {
			t.Fatalf("multicolor block %q insufficient coral-red pixels: redPx=%d", tex, red)
		}
		if tagRects[tex] {
			tagBand := image.Rect(int(r.X+r.W)+20, int(r.Y)-2, canvasW-20, int(math.Ceil(float64(r.Y+r.H)))+2)
			mPx := countForegroundRGBPixels(img, tagBand, 110)
			t.Logf("G1_MATH_TAG    %-44q mutedPx=%d", tex, mPx)
			if mPx == 0 {
				t.Fatalf("tagged formula %q has 0 visible right-aligned tag pixels", tex)
			}
		}
	}
	if lastCardRect.Y+lastCardRect.H <= 0 || lastCardRect.Y+lastCardRect.H > float32(canvasH)-4 {
		t.Fatalf("final error card clipped or unplaced at bottom: lastCard=%+v bottomMarker=%+v canvasH=%d",
			lastCardRect, bottomMarker, canvasH)
	}
	t.Logf("G1_MATH_PNG=%s (lastCardBottom=%.1f bottomMarkerBottom=%.1f canvasH=%d)",
		outPath, lastCardRect.Y+lastCardRect.H, bottomMarker.Y+bottomMarker.H, canvasH)
}

func runPhaseG1DarkMermaidBaseline(t *testing.T, eng RenderEngine) {
	t.Helper()
	ctx := context.Background()

	darkFg := style.RGB(0xE6, 0xED, 0xF3)
	mutedFg := style.RGB(0x8B, 0x94, 0x9E)
	darkBg := style.RGB(0x0D, 0x11, 0x17)
	cardBg := style.RGB(0x16, 0x1B, 0x22)
	cardBorder := style.RGB(0x30, 0x36, 0x3D)
	accentFg := style.RGB(0x79, 0xC0, 0xFF)
	errBg := style.RGB(0x3B, 0x16, 0x1A)
	errFg := style.RGB(0xFF, 0x8B, 0x8B)
	errBorder := style.RGB(0x8E, 0x2B, 0x33)

	type renderedDiagram struct {
		name  string
		svg   *ui.SVG
		drawW float32
		drawH float32
	}

	corpus := phaseG1MermaidCorpus()
	if len(corpus) != 8 {
		t.Fatalf("expected 8 Mermaid families, got %d", len(corpus))
	}

	const maxCellW float32 = 580
	const maxCellH float32 = 228
	var items []renderedDiagram
	for _, tc := range corpus {
		art, err := eng.RenderMermaid(ctx, tc.src, true)
		if err != nil {
			t.Fatalf("%s: RenderMermaid error: %v", tc.name, err)
		}
		if art.IsFallback || len(art.SVG) == 0 {
			t.Fatalf("%s: unexpected fallback (%q)", tc.name, art.ErrorMsg)
		}
		svgDoc, perr := ui.ParseSVG(WithExplicitColor(art.SVG, "#E6EDF3"))
		if perr != nil {
			t.Fatalf("%s: ui.ParseSVG error: %v", tc.name, perr)
		}
		if unsup := svgDoc.Unsupported(); len(unsup) > 0 {
			t.Fatalf("%s: ui.ParseSVG unsupported=%v", tc.name, unsup)
		}
		w, h := art.WidthPx, art.HeightPx
		if w <= 0 || h <= 0 {
			w, h = svgDoc.Size()
		}
		scale := float32(1.0)
		if scale*w > maxCellW {
			scale = maxCellW / w
		}
		if scale*h > maxCellH {
			scale = maxCellH / h
		}
		items = append(items, renderedDiagram{
			name:  tc.name,
			svg:   svgDoc,
			drawW: w * scale,
			drawH: h * scale,
		})
	}

	badArt, err := eng.RenderMermaid(ctx, "not a valid mermaid syntax @@@", true)
	if err != nil || !badArt.IsFallback || badArt.ErrorMsg == "" {
		t.Fatalf("malformed Mermaid fallback check failed: %+v (%v)", badArt, err)
	}

	diagRects := make(map[string]ui.Rect, len(items))
	var fallbackRect ui.Rect

	const canvasW, canvasH = 1280, 1300
	tt := ui.NewTesterWith(func() {
		ui.Column().Style(
			style.Width(canvasW),
			style.Height(canvasH),
			style.Background(darkBg),
			style.TextColor(darkFg),
			style.Padding(16, 20, 16, 20),
			style.Gap(12),
		).Children(func() {
			ui.Row().Style(style.Width(style.Percent(100)), style.Align(style.Center), style.Justify(style.SpaceBetween)).Children(func() {
				ui.Text("SpanMD Phase G1 Mermaid 8 类图表暗色基线（go-mermaid@v0.1.6 · Dark 主题）").
					Style(style.TextColor(darkFg), style.FontSize(18), style.FontWeight(700))
				ui.Text("Zero WebView · Zero <foreignObject> · Never Icon() (Invariant I6)").
					Style(style.TextColor(mutedFg), style.FontSize(12))
			})

			for rowIdx := 0; rowIdx < len(items); rowIdx += 2 {
				ui.Row().Style(style.Width(style.Percent(100)), style.Gap(16)).Children(func() {
					for colIdx := 0; colIdx < 2 && rowIdx+colIdx < len(items); colIdx++ {
						item := items[rowIdx+colIdx]
						ui.Column().Style(
							style.Width(612),
							style.Background(cardBg),
							style.BorderWidth(1),
							style.BorderColor(cardBorder),
							style.Radius(8),
							style.Padding(10, 14, 10, 14),
							style.Gap(8),
						).Children(func() {
							ui.Text(item.name).Style(style.TextColor(accentFg), style.FontSize(13), style.FontWeight(600))
							ui.Column().Style(
								style.Width(maxCellW),
								style.Height(maxCellH),
								style.Align(style.Center),
								style.Justify(style.Center),
							).Children(func() {
								el := ui.Image(item.svg).Fit(ui.Contain).Style(style.Width(item.drawW), style.Height(item.drawH))
								el.Draw(func(p *ui.Painter, r ui.Rect) {
									diagRects[item.name] = r
									// Always draw via p.Image — NEVER p.Icon (Invariant I6).
									p.Image(item.svg, r, ui.Contain)
								})
							})
						})
					}
				})
			}

			ui.Column().Style(
				style.Background(errBg),
				style.BorderWidth(1),
				style.BorderColor(errBorder),
				style.Radius(6),
				style.Padding(8, 12, 8, 12),
				style.Gap(4),
				style.Width(style.Percent(100)),
			).Children(func() {
				ui.Text("[Mermaid 降级兜底] "+badArt.ErrorMsg).Style(style.TextColor(errFg), style.FontSize(12), style.FontWeight(600))
				ui.Text("not a valid mermaid syntax @@@").Style(style.TextColor(darkFg), style.Font("monospace"), style.FontSize(12))
				ui.Box().Style(style.Width(1), style.Height(1)).Draw(func(_ *ui.Painter, r ui.Rect) {
					fallbackRect = r
				})
			})
		})
	}, canvasW, canvasH, ui.TesterOptions{Dark: true})
	defer tt.Close()
	tt.Frame()
	tt.Frame()

	img := tt.Image()
	outPath := os.Getenv("SPANMD_G1_MERMAID_PNG")
	if outPath == "" {
		outPath = filepath.Join(t.TempDir(), "pr04-dark-mermaid-baseline.png")
	}
	saveTestPNG(t, outPath, img)

	if len(diagRects) != 8 {
		t.Fatalf("drawn %d Mermaid diagrams, want 8", len(diagRects))
	}
	for _, item := range items {
		r, ok := diagRects[item.name]
		if !ok {
			t.Fatalf("diagram %s missing drawn rect", item.name)
		}
		if r.W <= 0 || r.H <= 0 || r.Y < 0 || r.Y+r.H > float32(canvasH)-4 || r.X < 0 || r.X+r.W > float32(canvasW)-4 {
			t.Fatalf("diagram %s clipped outside canvas (%d x %d): rect=%+v", item.name, canvasW, canvasH, r)
		}
		fgPx := countForegroundRGBPixels(img, rectToImage(r, 0), 95)
		t.Logf("G1_MERMAID %-18s fgPx=%d rect=(%.1f,%.1f,%.1f,%.1f)", item.name, fgPx, r.X, r.Y, r.W, r.H)
		if fgPx <= 50 {
			t.Fatalf("diagram %s rendered insufficient visible dark-theme pixels: fgPx=%d", item.name, fgPx)
		}
	}
	if fallbackRect.Y+fallbackRect.H <= 0 || fallbackRect.Y+fallbackRect.H > float32(canvasH)-4 {
		t.Fatalf("Mermaid fallback card clipped at bottom: rect=%+v canvasH=%d", fallbackRect, canvasH)
	}
	t.Logf("G1_MERMAID_PNG=%s (fallbackBottom=%.1f canvasH=%d)", outPath, fallbackRect.Y+fallbackRect.H, canvasH)
}
