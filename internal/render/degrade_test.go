package render

import (
	"context"
	"encoding/binary"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"github.com/egoist/mygo/ui/markdown/parser"
	"github.com/polestorm/gomathgo/fonts/stixtwo"
	"github.com/polestorm/gomathgo/formula"
)

func saveTestPNG(t testing.TB, path string, img image.Image) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatalf("create %s: %v", path, err)
	}
	defer f.Close()
	if err := png.Encode(f, img); err != nil {
		t.Fatalf("encode %s: %v", path, err)
	}
}

func rectToImage(r ui.Rect, pad int) image.Rectangle {
	return image.Rect(
		int(r.X)-pad,
		int(r.Y)-pad,
		int(math.Ceil(float64(r.X+r.W)))+pad,
		int(math.Ceil(float64(r.Y+r.H)))+pad,
	)
}

func countVisibleDarkPixels(img *image.RGBA, box image.Rectangle) (lightPx, redPx int) {
	b := box.Intersect(img.Bounds())
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			c := img.RGBAAt(x, y)
			if c.R > 165 && c.G > 165 && c.B > 165 {
				lightPx++
			}
			if c.R > 180 && c.G < 135 && c.B < 135 {
				redPx++
			}
		}
	}
	return lightPx, redPx
}

func TestDegradeCorpusAndCompatibility(t *testing.T) {
	mr, err := NewMathRenderer()
	if err != nil {
		t.Fatalf("NewMathRenderer: %v", err)
	}
	ctx := context.Background()

	corpus := []struct {
		name     string
		latex    string
		display  bool
		wantTier Tier
		wantTags []string
	}{
		{"inline_emc2", `E = mc^2`, false, TierDirect, nil},
		{"display_sum", `\sum_{n=1}^{\infty} \frac{1}{n^2} = \frac{\pi^2}{6}`, true, TierDirect, nil},
		{"stix_unicode_greek", `α + π ≤ ∞`, false, TierDirect, nil},
		{"inline_cjk", `\text{速度 } v = \frac{s}{t}`, false, TierDegradeRender, nil},
		{"display_cjk", `\text{速度 } v = \frac{s}{t}`, true, TierDegradeRender, nil},
		{"display_tag1", `x^2 + y^2 = 1 \tag{1}`, true, TierDegradeRender, []string{"(1)"}},
		{"display_aligned_cjk_int", `\begin{aligned} \text{动能 } E_k &= \frac{1}{2} m v^2 \\ \int_0^{\infty} e^{-x^2}\,dx &= \frac{\sqrt{\pi}}{2} \end{aligned}`, true, TierDegradeRender, nil},
		{"display_align_tags", `\begin{align} \text{位移 } s &= vt \tag{1} \\ \text{速度 } v &= \frac{s}{t} \tag{2} \end{align}`, true, TierDegradeRender, []string{"(1)", "(2)"}},
		{"display_matrix_cjk", `\text{旋转矩阵 } R(\theta) = \begin{pmatrix} \cos\theta & -\sin\theta \\ \sin\theta & \cos\theta \end{pmatrix}`, true, TierDegradeRender, nil},
		{"display_nested_frac_sub_cjk", `\frac{\text{路程}}{\text{时间}} = v_{\text{平均}}`, true, TierDegradeRender, nil},
		{"display_hex_color_cjk", `\textcolor{#ff6b6b}{\text{重点}}:\; x^2 + y^2 = 1`, true, TierDegradeRender, nil},
		{"display_rgb_model_cjk", `\textcolor[RGB]{255,107,107}{\text{红字}} + x`, true, TierDegradeRender, nil},
		{"display_html_model_cjk", `\textcolor[HTML]{FF6B6B}{\text{高亮}} + y`, true, TierDegradeRender, nil},
		{"display_strip_wrappers", `\colorbox{yellow}{a + b} + \textcolor{notacolor}{c} + \bm{x}`, true, TierDegradeRender, nil},
		{"display_boxed_cancel", `\boxed{E = mc^2} + \cancel{x}`, true, TierDirect, nil},
		{"display_mhchem", `\ce{CO2 + H2O <=> H2CO3}`, true, TierSourcePill, nil},
		{"unknown_cmd", `\totallyunknowncmd{x}`, true, TierSourcePill, nil},
		{"broken_braces", `\frac{1}{`, true, TierErrorCard, nil},
	}

	for _, tc := range corpus {
		art, err := mr.RenderUncached(ctx, MathRequest{LaTeX: tc.latex, Display: tc.display})
		if err != nil {
			t.Fatalf("%s: RenderUncached error: %v", tc.name, err)
		}
		if art.Tier != tc.wantTier {
			t.Fatalf("%s: got tier=%s (method=%s code=%s err=%s), want %s",
				tc.name, art.Tier, art.Method, art.ErrorCode, art.ErrorDetail, tc.wantTier)
		}
		if len(tc.wantTags) > 0 && strings.Join(art.RowTags, "|") != strings.Join(tc.wantTags, "|") {
			t.Fatalf("%s: RowTags=%v, want %v", tc.name, art.RowTags, tc.wantTags)
		}

		if art.Tier == TierDirect || art.Tier == TierDegradeRender {
			if len(art.SVG) == 0 {
				t.Fatalf("%s: empty SVG", tc.name)
			}
			parsed, err := ui.ParseSVG(art.SVG)
			if err != nil {
				t.Fatalf("%s ParseSVG: %v", tc.name, err)
			}
			if unsup := parsed.Unsupported(); len(unsup) > 0 {
				t.Fatalf("%s ParseSVG unsupported=%v", tc.name, unsup)
			}
			pw, ph := parsed.Size()
			if pw <= 0 || ph <= 0 {
				t.Fatalf("%s invalid ParseSVG size: (%.2f, %.2f)", tc.name, pw, ph)
			}
			expParsed, err := ui.ParseSVG(WithExplicitColor(art.SVG, "#E6EDF3"))
			if err != nil {
				t.Fatalf("%s WithExplicitColor ParseSVG: %v", tc.name, err)
			}
			img := expParsed.Image(max(1, int(math.Ceil(float64(pw)))), max(1, int(math.Ceil(float64(ph)))), color.Black)
			lightPx, redPx := countVisibleDarkPixels(img, img.Bounds())
			if lightPx == 0 && redPx == 0 {
				t.Fatalf("%s produced 0 dark-theme visible pixels", tc.name)
			}
			if (tc.name == "display_hex_color_cjk" || tc.name == "display_rgb_model_cjk" || tc.name == "display_html_model_cjk") && redPx == 0 {
				t.Fatalf("%s missing coral-red (#ff6b6b) pixels (lightPx=%d redPx=%d)", tc.name, lightPx, redPx)
			}
		}
	}

	var svgs [3]string
	for i := 0; i < 3; i++ {
		art, err := mr.RenderUncached(ctx, MathRequest{LaTeX: `x^2 + y^2 = 1 \tag{1}`, Display: true})
		if err != nil || art.Tier != TierDegradeRender || strings.Join(art.RowTags, ",") != "(1)" {
			t.Fatalf("repeat tag render %d failed: %+v (%v)", i, art, err)
		}
		svgs[i] = string(art.SVG)
	}
	if svgs[0] != svgs[1] || svgs[1] != svgs[2] {
		t.Fatalf("repeat tag renders differ across uncached invocations")
	}

	subArt, err := mr.RenderUncached(ctx, MathRequest{LaTeX: `\frac{\text{路程}}{\text{时间}} = v_{\text{平均}}`, Display: true})
	if err != nil || subArt.Tier != TierDegradeRender || !strings.Contains(string(subArt.SVG), ">平均</text>") {
		t.Fatalf("subscript CJK slot missing: %v / %s", err, string(subArt.SVG))
	}
	reFS := regexp.MustCompile(`font-size="([0-9.]+)"[^>]*>([^<]+)</text>`)
	for _, m := range reFS.FindAllStringSubmatch(string(subArt.SVG), -1) {
		fs, _ := strconv.ParseFloat(m[1], 64)
		if m[2] == "平均" && fs >= 800 {
			t.Fatalf("subscript slot %q did not scale down (font-size=%.2f)", m[2], fs)
		}
	}

	stMeasure := &rewriteState{hexRemap: map[string]string{}, rowTags: map[int][]string{}, noteSeen: map[string]bool{}}
	fixedMeasure := func(s string, bold, italic, mono bool) (float64, bool) {
		return 1.50, true
	}
	idNBSP := stMeasure.allocSlot("速度\u00A0", false, false, false, fixedMeasure)
	wantWidth := 1.50*slotFontRatio + 0.05
	if math.Abs(stMeasure.slots[idNBSP].widthEm-wantWidth) > 1e-6 {
		t.Fatalf("allocSlot added unexpected phantom width for nbsp: got %.6f want %.6f", stMeasure.slots[idNBSP].widthEm, wantWidth)
	}

	mml, err := formula.MathML(`\text{ZZSPMD0ZZ}`, formula.Options{Display: false})
	if err != nil {
		t.Fatal(err)
	}
	rewrittenMML, err := rewriteMathMLForSlots(mml, []slotStyle{{id: 0, widthEm: 1.5, sentinelID: "#fa0001"}}, map[string]string{})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(rewrittenMML), `<mstyle mathcolor="#fa0001"><mrow style="border-top:0.05em solid;padding-top:0.1em">`) {
		t.Fatalf("Pass 3 missing outer <mstyle> sentinel wrapper: %s", string(rewrittenMML))
	}

	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for k := 0; k < 20; k++ {
				a, err := mr.RenderUncached(ctx, MathRequest{LaTeX: `\begin{align} \text{位移 } s &= vt \tag{1} \\ \text{速度 } v &= \frac{s}{t} \tag{2} \end{align}`, Display: true})
				if err != nil || a.Tier != TierDegradeRender || !a.HasTextElement || len(a.RowTags) != 2 {
					t.Errorf("concurrent render failed: %+v (%v)", a, err)
					return
				}
			}
		}()
	}
	wg.Wait()
}

func TestDarkThemeMathVisualBaselineAndNoDeadlock(t *testing.T) {
	done := make(chan struct{})
	go func() {
		defer close(done)
		runDarkThemeMathVisualSuite(t)
	}()
	select {
	case <-done:
	case <-time.After(15 * time.Second):
		t.Fatal("DEADLOCK DETECTED: dark-theme <text> SVG rendering exceeded 15s watchdog")
	}
}

func runDarkThemeMathVisualSuite(t *testing.T) {
	mr, err := NewMathRenderer()
	if err != nil {
		t.Fatalf("NewMathRenderer: %v", err)
	}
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
	tagRects := make(map[string][]ui.Rect)

	hostMeasure := func(size float32) TextMeasureFunc {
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
			if strings.HasSuffix(s, " ") {
				adv += 0.28 * size
			}
			return float64(adv / size), adv > 0
		}
	}

	opts := &markdown.Options{
		Extensions: parser.Default | parser.ExtDollarMath,
		InlineMath: func(tex string, size float32) (markdown.InlineObject, bool) {
			art, err := mr.RenderUncached(ctx, MathRequest{LaTeX: tex, Display: false, FontSizePx: size, MeasureText: hostMeasure(size)})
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
				Height: float32(art.Metrics.AscentEm) * size,
				Depth:  float32(art.Metrics.DescentEm) * size,
				Draw: func(p *ui.Painter, r ui.Rect) {
					inlineRects[tex] = r
					p.Image(svgDoc, r, ui.Contain)
				},
			}, true
		},
		Math: func(tex string) {
			const blockEmPx = float32(16.0)
			art, err := mr.RenderUncached(ctx, MathRequest{LaTeX: tex, Display: true, FontSizePx: blockEmPx, MeasureText: hostMeasure(blockEmPx)})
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
					style.Padding(8, 12, 8, 12),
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
					style.Padding(8, 12, 8, 12),
					style.Gap(4),
					style.Width(style.Percent(100)),
				).Children(func() {
					ui.Text(fmt.Sprintf("[语法错误 · %s] %s", art.ErrorCode, art.ErrorDetail)).Style(style.TextColor(errFg), style.FontSize(12), style.FontWeight(600))
					ui.Text(tex).Style(style.TextColor(darkFg), style.Font("monospace"), style.FontSize(13))
				})
				return
			}

			svgDoc, perr := ui.ParseSVG(WithExplicitColor(art.SVG, textHex))
			if perr != nil {
				ui.Text("SVG Parse Error: " + perr.Error()).Style(style.TextColor(errFg))
				return
			}
			w := float32(art.Metrics.WidthEm) * blockEmPx
			h := float32(art.Metrics.AscentEm+art.Metrics.DescentEm) * blockEmPx
			ui.Column().Style(
				style.Background(cardBg),
				style.Radius(8),
				style.Padding(8, 14, 8, 14),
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
							tagRects[tex] = nil
							for _, tag := range art.RowTags {
								lbl := tag
								if lbl == "" {
									lbl = " "
								}
								ui.Text(lbl).Style(style.TextColor(mutedFg), style.FontSize(14))
							}
							tagRects[tex] = append(tagRects[tex], ui.Rect{X: 0, Y: 0, W: w, H: h})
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
		"# SpanMD 4 级原生公式降级基线（Dark 主题）",
		"",
		`行内基准对照：中文槽位 $\text{速度 } v = \frac{s}{t}$ 与纯英文快路径 $E = mc^2$。`,
		"",
		"## 1. 块级中文公式与右对齐标签",
		"",
		`$$\text{速度 } v = \frac{s}{t}$$`,
		"",
		`$$x^2 + y^2 = 1 \tag{1}$$`,
		"",
		"## 2. 多行 aligned / align 与嵌套下标",
		"",
		`$$\begin{aligned} \text{动能 } E_k &= \frac{1}{2} m v^2 \\ \int_0^{\infty} e^{-x^2}\,dx &= \frac{\sqrt{\pi}}{2} \end{aligned}$$`,
		"",
		`$$\begin{align} \text{位移 } s &= vt \tag{1} \\ \text{速度 } v &= \frac{s}{t} \tag{2} \end{align}$$`,
		"",
		`$$\frac{\text{路程}}{\text{时间}} = v_{\text{平均}}$$`,
		"",
		"## 3. 多色 / 装饰剥离 / 化学式胶囊 / 错误卡",
		"",
		`$$\textcolor{#ff6b6b}{\text{重点}}:\; \colorbox{yellow}{a + b} + \textcolor{notacolor}{c} + \boxed{x^2} + \cancel{y}$$`,
		"",
		`$$\ce{CO2 + H2O <=> H2CO3}$$`,
		"",
		`$$\frac{1}{$$`,
	}, "\n")

	const canvasW, canvasH = 940, 960
	tt := ui.NewTesterWith(func() {
		ui.Column().Style(
			style.Width(canvasW),
			style.Height(canvasH),
			style.Background(darkBg),
			style.TextColor(darkFg),
			style.Padding(16, 22, 16, 22),
			style.Gap(8),
		).Children(func() {
			markdown.View(docMD, opts)
		})
	}, canvasW, canvasH, ui.TesterOptions{Dark: true})
	tt.Frame()
	tt.Frame()

	img := tt.Image()
	outPath := os.Getenv("SPANMD_MATH_PNG_OUT")
	if outPath == "" {
		outPath = filepath.Join(t.TempDir(), "pr03-dark-math-baseline.png")
	}
	saveTestPNG(t, outPath, img)

	rCJK, ok1 := inlineRects[`\text{速度 } v = \frac{s}{t}`]
	rSimple, ok2 := inlineRects[`E = mc^2`]
	if !ok1 || !ok2 {
		t.Fatalf("missing inline rects: ok1=%v ok2=%v", ok1, ok2)
	}
	mCJK := inlineMetrics[`\text{速度 } v = \frac{s}{t}`]
	mSimple := inlineMetrics[`E = mc^2`]
	base1 := rCJK.Y + rCJK.H*float32(mCJK.AscentEm/(mCJK.AscentEm+mCJK.DescentEm))
	base2 := rSimple.Y + rSimple.H*float32(mSimple.AscentEm/(mSimple.AscentEm+mSimple.DescentEm))
	slotBaseDiff := math.Abs(float64(base1 - base2))
	t.Logf("INLINE_BASELINE_DIFF=%.2f px (cjkBase=%.2f simpleBase=%.2f)", slotBaseDiff, base1, base2)
	if slotBaseDiff > 1.0 {
		t.Fatalf("inline baseline diff %.2f px > 1.0 px", slotBaseDiff)
	}

	for tex, r := range inlineRects {
		light, _ := countVisibleDarkPixels(img, rectToImage(r, 1))
		t.Logf("INLINE_PIXELS %-30q lightPx=%d", tex, light)
		if light == 0 {
			t.Fatalf("inline %q invisible (lightPx=0)", tex)
		}
	}
	for tex, r := range blockRects {
		light, red := countVisibleDarkPixels(img, rectToImage(r, 2))
		t.Logf("BLOCK_PIXELS  %-42q lightPx=%d redPx=%d", tex, light, red)
		if light == 0 {
			t.Fatalf("block %q invisible (lightPx=0)", tex)
		}
		if strings.Contains(tex, `#ff6b6b`) && red == 0 {
			t.Fatalf("multicolor block %q missing red pixels", tex)
		}
		if _, tagged := tagRects[tex]; tagged {
			tagBand := image.Rect(int(r.X+r.W)+20, int(r.Y)-2, canvasW-20, int(math.Ceil(float64(r.Y+r.H)))+2)
			mPx := 0
			for y := tagBand.Min.Y; y < tagBand.Max.Y; y++ {
				for x := tagBand.Min.X; x < tagBand.Max.X; x++ {
					c := img.RGBAAt(x, y)
					if c.R > 110 && c.G > 110 && c.B > 110 {
						mPx++
					}
				}
			}
			t.Logf("TAG_BAND      %-42q mutedPx=%d", tex, mPx)
			if mPx == 0 {
				t.Fatalf("tagged formula %q has 0 visible tag pixels", tex)
			}
		}
	}
	t.Logf("Saved dark math PNG: %s", outPath)
}

func BenchmarkRenderMath_Direct_Simple(b *testing.B) {
	mr, err := NewMathRenderer()
	if err != nil {
		b.Fatal(err)
	}
	ctx := context.Background()
	req := MathRequest{LaTeX: `E = mc^2`, Display: false}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		art, err := mr.RenderUncached(ctx, req)
		if err != nil || art.Tier != TierDirect || len(art.SVG) == 0 {
			b.Fatalf("unexpected result: %+v (%v)", art, err)
		}
	}
}

func BenchmarkRenderMath_Direct_Sum(b *testing.B) {
	mr, err := NewMathRenderer()
	if err != nil {
		b.Fatal(err)
	}
	ctx := context.Background()
	req := MathRequest{LaTeX: `\sum_{n=1}^{\infty} \frac{1}{n^2} = \frac{\pi^2}{6}`, Display: true}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		art, err := mr.RenderUncached(ctx, req)
		if err != nil || art.Tier != TierDirect || len(art.SVG) == 0 {
			b.Fatalf("unexpected result: %+v (%v)", art, err)
		}
	}
}

func BenchmarkRenderMath_Degrade_InlineCJK(b *testing.B) {
	mr, err := NewMathRenderer()
	if err != nil {
		b.Fatal(err)
	}
	ctx := context.Background()
	req := MathRequest{LaTeX: `\text{速度 } v = \frac{s}{t}`, Display: false}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		art, err := mr.RenderUncached(ctx, req)
		if err != nil || art.Tier != TierDegradeRender || len(art.SVG) == 0 {
			b.Fatalf("unexpected result: %+v (%v)", art, err)
		}
	}
}

func BenchmarkRenderMath_Degrade_Tag1(b *testing.B) {
	mr, err := NewMathRenderer()
	if err != nil {
		b.Fatal(err)
	}
	ctx := context.Background()
	req := MathRequest{LaTeX: `x^2 + y^2 = 1 \tag{1}`, Display: true}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		art, err := mr.RenderUncached(ctx, req)
		if err != nil || art.Tier != TierDegradeRender || len(art.SVG) == 0 {
			b.Fatalf("unexpected result: %+v (%v)", art, err)
		}
	}
}

func BenchmarkRenderMath_Degrade_AlignedCJK(b *testing.B) {
	mr, err := NewMathRenderer()
	if err != nil {
		b.Fatal(err)
	}
	ctx := context.Background()
	req := MathRequest{
		LaTeX:   `\begin{aligned} \text{动能 } E_k &= \frac{1}{2} m v^2 \\ \int_0^{\infty} e^{-x^2}\,dx &= \frac{\sqrt{\pi}}{2} \end{aligned}`,
		Display: true,
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		art, err := mr.RenderUncached(ctx, req)
		if err != nil || art.Tier != TierDegradeRender || len(art.SVG) == 0 {
			b.Fatalf("unexpected result: %+v (%v)", art, err)
		}
	}
}

func BenchmarkRenderMath_Degrade_HexColorCJK(b *testing.B) {
	mr, err := NewMathRenderer()
	if err != nil {
		b.Fatal(err)
	}
	ctx := context.Background()
	req := MathRequest{LaTeX: `\textcolor{#ff6b6b}{\text{重点}}:\; x^2 + y^2 = 1`, Display: true}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		art, err := mr.RenderUncached(ctx, req)
		if err != nil || art.Tier != TierDegradeRender || len(art.SVG) == 0 {
			b.Fatalf("unexpected result: %+v (%v)", art, err)
		}
	}
}

func BenchmarkRenderMath_SourcePill_Mhchem(b *testing.B) {
	mr, err := NewMathRenderer()
	if err != nil {
		b.Fatal(err)
	}
	ctx := context.Background()
	req := MathRequest{LaTeX: `\ce{CO2 + H2O <=> H2CO3}`, Display: true}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		art, err := mr.RenderUncached(ctx, req)
		if err != nil || art.Tier != TierSourcePill {
			b.Fatalf("unexpected tier: %+v (%v)", art, err)
		}
	}
}

func BenchmarkRenderMath_ErrorCard_Syntax(b *testing.B) {
	mr, err := NewMathRenderer()
	if err != nil {
		b.Fatal(err)
	}
	ctx := context.Background()
	req := MathRequest{LaTeX: `\frac{1}{`, Display: true}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		art, err := mr.RenderUncached(ctx, req)
		if err != nil || art.Tier != TierErrorCard {
			b.Fatalf("unexpected tier: %+v (%v)", art, err)
		}
	}
}

func TestNeedsCJKSlotRuneMatchesSTIXTwoMathCmapAndBrailleDegrades(t *testing.T) {
	data := stixtwo.Data()
	numTables := int(binary.BigEndian.Uint16(data[4:6]))
	var cmapOff int
	for i := 0; i < numTables; i++ {
		rec := 12 + i*16
		if string(data[rec:rec+4]) == "cmap" {
			cmapOff = int(binary.BigEndian.Uint32(data[rec+8 : rec+12]))
			break
		}
	}
	if cmapOff == 0 {
		t.Fatal("missing cmap table in stixtwo font")
	}
	numSub := int(binary.BigEndian.Uint16(data[cmapOff+2 : cmapOff+4]))
	var f12Off int
	for i := 0; i < numSub; i++ {
		rec := cmapOff + 4 + i*8
		subOff := cmapOff + int(binary.BigEndian.Uint32(data[rec+4:rec+8]))
		if binary.BigEndian.Uint16(data[subOff:subOff+2]) == 12 {
			f12Off = subOff
			break
		}
	}
	if f12Off == 0 {
		t.Fatal("missing format-12 cmap subtable in stixtwo font")
	}
	covered := make(map[rune]bool)
	nGroups := int(binary.BigEndian.Uint32(data[f12Off+12 : f12Off+16]))
	for g := 0; g < nGroups; g++ {
		rec := f12Off + 16 + g*12
		start := rune(binary.BigEndian.Uint32(data[rec : rec+4]))
		end := rune(binary.BigEndian.Uint32(data[rec+4 : rec+8]))
		for cp := start; cp <= end; cp++ {
			covered[cp] = true
		}
	}
	for _, r := range []rune{'α', 'Ω', '×', '≤', '∑', '∫', '→', '⠀', '✁', '中'} {
		wantSlot := r >= 0x80 && !covered[r]
		if got := needsCJKSlotRune(r); got != wantSlot {
			t.Fatalf("needsCJKSlotRune(%U) = %v, want %v (in cmap=%v)", r, got, wantSlot, covered[r])
		}
	}
	mr, err := NewMathRenderer()
	if err != nil {
		t.Fatal(err)
	}
	art, err := mr.RenderUncached(context.Background(), MathRequest{LaTeX: `\text{⠀}`, Display: false})
	if err != nil || art.Tier != TierDegradeRender || !art.HasTextElement {
		t.Fatalf("Braille text degraded = (%v, %+v), want TierDegradeRender with text slot", err, art)
	}
}
