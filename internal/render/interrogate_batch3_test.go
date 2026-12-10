package render

import (
	"bytes"
	"context"
	"fmt"
	"math"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func mustParseRenderSVG(t *testing.T, label string, svg []byte) {
	t.Helper()
	if len(svg) == 0 {
		t.Fatalf("%s: empty SVG", label)
	}
	parsed, err := ui.ParseSVG(svg)
	if err != nil {
		t.Fatalf("%s: ui.ParseSVG failed: %v\nsvg=%s", label, err, string(svg))
	}
	if unsup := parsed.Unsupported(); len(unsup) > 0 {
		t.Fatalf("%s: ui.ParseSVG unsupported elements=%v", label, unsup)
	}
	w, h := parsed.Size()
	if w <= 0 || h <= 0 {
		t.Fatalf("%s: invalid SVG dimensions (%v, %v)", label, w, h)
	}
}

func TestBatch3_PR03_1_SentinelCollisionsWithUserInput(t *testing.T) {
	mr, err := NewMathRenderer()
	if err != nil {
		t.Fatalf("NewMathRenderer: %v", err)
	}
	ctx := context.Background()

	// 1. User text literally contains "ZZSPMD0ZZ" alongside a CJK slot.
	a1, err := mr.RenderUncached(ctx, MathRequest{LaTeX: `\text{ZZSPMD0ZZ}+中文`, Display: false})
	if err != nil {
		t.Fatalf("ZZSPMD0ZZ render error: %v", err)
	}
	if a1.Tier != TierDegradeRender {
		t.Fatalf("ZZSPMD0ZZ tier=%s, want TierDegradeRender (err=%s)", a1.Tier, a1.ErrorDetail)
	}
	mustParseRenderSVG(t, "zzspmd0zz", a1.SVG)
	if got := strings.Count(string(a1.SVG), ">中文</text>"); got != 1 {
		t.Fatalf("ZZSPMD0ZZ colliding with slot 0 emitted >中文</text> %d times, want 1", got)
	}

	// 2. User \textcolor{#fa0001}{\overline{x}} alongside CJK slot (#fa0001 overline rect must survive).
	a2, err := mr.RenderUncached(ctx, MathRequest{LaTeX: `\textcolor{#fa0001}{\overline{x}}+中文`, Display: false})
	if err != nil {
		t.Fatalf("overline #fa0001 error: %v", err)
	}
	if a2.Tier != TierDegradeRender {
		t.Fatalf("overline #fa0001 tier=%s, want TierDegradeRender (err=%s)", a2.Tier, a2.ErrorDetail)
	}
	mustParseRenderSVG(t, "overline_fa0001", a2.SVG)
	if !bytes.Contains(a2.SVG, []byte(`fill="#fa0001"`)) {
		t.Fatalf("overline #fa0001 rect was consumed by slot sentinel")
	}
	if got := strings.Count(string(a2.SVG), ">中文</text>"); got != 1 {
		t.Fatalf("overline #fa0001 emitted >中文</text> %d times, want 1", got)
	}

	// 3. User \textcolor{#fa0001}{\frac{a}{b}} alongside \text{中文} (fraction bar rect must survive).
	a3, err := mr.RenderUncached(ctx, MathRequest{LaTeX: `\textcolor{#fa0001}{\frac{a}{b}}+\text{中文}`, Display: true})
	if err != nil {
		t.Fatalf("frac #fa0001 error: %v", err)
	}
	if a3.Tier != TierDegradeRender {
		t.Fatalf("frac #fa0001 tier=%s, want TierDegradeRender (err=%s)", a3.Tier, a3.ErrorDetail)
	}
	mustParseRenderSVG(t, "frac_fa0001", a3.SVG)
	if !bytes.Contains(a3.SVG, []byte(`fill="#fa0001"`)) {
		t.Fatalf("fraction #fa0001 bar rect was consumed by slot sentinel")
	}
	if got := strings.Count(string(a3.SVG), ">中文</text>"); got != 1 {
		t.Fatalf("frac #fa0001 emitted >中文</text> %d times, want 1", got)
	}

	// 4. Direct #fa0001 CJK text styling without collision.
	a4, err := mr.RenderUncached(ctx, MathRequest{LaTeX: `\textcolor{#fa0001}{\text{中文}}`, Display: false})
	if err != nil {
		t.Fatalf("direct #fa0001 CJK error: %v", err)
	}
	if a4.Tier != TierDegradeRender {
		t.Fatalf("direct #fa0001 tier=%s, want TierDegradeRender", a4.Tier)
	}
	mustParseRenderSVG(t, "direct_fa0001_cjk", a4.SVG)
	if !bytes.Contains(a4.SVG, []byte(`fill="#fa0001"`)) || strings.Count(string(a4.SVG), ">中文</text>") != 1 {
		t.Fatalf("direct #fa0001 CJK malformed SVG: %s", string(a4.SVG))
	}

	// 5. [RGB]{250,0,1} and [HTML]{FA0001} resolve to #fa0001 dynamically and must also avoid slot collision.
	a5, err := mr.RenderUncached(ctx, MathRequest{LaTeX: `\textcolor[RGB]{250,0,1}{\frac{a}{b}}+\text{中文}`, Display: true})
	if err != nil {
		t.Fatalf("rgb 250,0,1 error: %v", err)
	}
	if a5.Tier != TierDegradeRender {
		t.Fatalf("rgb 250,0,1 tier=%s, want TierDegradeRender", a5.Tier)
	}
	mustParseRenderSVG(t, "rgb_250_0_1", a5.SVG)
	if !bytes.Contains(a5.SVG, []byte(`fill="#fa0001"`)) || strings.Count(string(a5.SVG), ">中文</text>") != 1 {
		t.Fatalf("[RGB]{250,0,1} collided with slot sentinel")
	}

	a6, err := mr.RenderUncached(ctx, MathRequest{LaTeX: `\textcolor[HTML]{FA0001}{\overline{x}}+\text{中文}`, Display: false})
	if err != nil {
		t.Fatalf("html FA0001 error: %v", err)
	}
	if a6.Tier != TierDegradeRender {
		t.Fatalf("html FA0001 tier=%s, want TierDegradeRender", a6.Tier)
	}
	mustParseRenderSVG(t, "html_FA0001", a6.SVG)
	if !bytes.Contains(a6.SVG, []byte(`fill="#fa0001"`)) || strings.Count(string(a6.SVG), ">中文</text>") != 1 {
		t.Fatalf("[HTML]{FA0001} collided with slot sentinel")
	}

	// 6. User \textcolor{Purple}{a} + \textcolor{#ff0000}{b} preserves both #8c24ff and #ff0000.
	a7, err := mr.RenderUncached(ctx, MathRequest{LaTeX: `\textcolor{Purple}{a}+\textcolor{#ff0000}{b}`, Display: false})
	if err != nil {
		t.Fatalf("Purple+#ff0000 error: %v", err)
	}
	if a7.Tier != TierDegradeRender {
		t.Fatalf("Purple+#ff0000 tier=%s, want TierDegradeRender", a7.Tier)
	}
	mustParseRenderSVG(t, "purple_and_red", a7.SVG)
	if !bytes.Contains(a7.SVG, []byte(`fill="#8c24ff"`)) || !bytes.Contains(a7.SVG, []byte(`fill="#ff0000"`)) {
		t.Fatalf("Purple (#8c24ff) and #ff0000 not both preserved: %s", string(a7.SVG))
	}
}

func TestBatch3_PR03_2_RefAndEqrefUnderscores(t *testing.T) {
	mr, err := NewMathRenderer()
	if err != nil {
		t.Fatalf("NewMathRenderer: %v", err)
	}
	ctx := context.Background()

	for _, tc := range []struct {
		name  string
		latex string
	}{
		{"ref_underscores", `\ref{fig_1_2}`},
		{"eqref_underscores", `\eqref{eq:a_b_c}`},
	} {
		art, err := mr.RenderUncached(ctx, MathRequest{LaTeX: tc.latex, Display: false})
		if err != nil {
			t.Fatalf("%s error: %v", tc.name, err)
		}
		if art.Tier != TierDegradeRender {
			t.Fatalf("%s tier=%s (code=%s detail=%s), want TierDegradeRender", tc.name, art.Tier, art.ErrorCode, art.ErrorDetail)
		}
		mustParseRenderSVG(t, tc.name, art.SVG)
	}

	artCJK, err := mr.RenderUncached(ctx, MathRequest{LaTeX: `\ref{图_1_2}`, Display: false})
	if err != nil {
		t.Fatalf("ref CJK error: %v", err)
	}
	if artCJK.Tier != TierDegradeRender {
		t.Fatalf("ref CJK tier=%s (code=%s), want TierDegradeRender", artCJK.Tier, artCJK.ErrorCode)
	}
	mustParseRenderSVG(t, "ref_cjk_underscore", artCJK.SVG)
	if !strings.Contains(string(artCJK.SVG), ">图_1_2</text>") {
		t.Fatalf("ref CJK missing >图_1_2</text>: %s", string(artCJK.SVG))
	}
}

func TestBatch3_PR03_3_PrecheckAndRewriteSkipTeXComments(t *testing.T) {
	if got := Precheck("E = mc^2 % \\ce{H2O}\n"); got.Tier != TierDirect || got.Reason != ReasonNone {
		t.Fatalf("commented \\ce: got tier=%s reason=%s, want TierDirect/none", got.Tier, got.Reason)
	}
	if got := Precheck("50\\% % \\ce{H2O}\n"); got.Tier != TierDirect || got.Reason != ReasonNone {
		t.Fatalf("escaped percent before comment: got tier=%s reason=%s, want TierDirect/none", got.Tier, got.Reason)
	}
	if got := Precheck("x^2 + y^2 = 1 % \\tag{99}\n"); got.Tier != TierDirect || got.Reason != ReasonNone {
		t.Fatalf("commented \\tag: got tier=%s reason=%s, want TierDirect/none", got.Tier, got.Reason)
	}
	if got := Precheck("% \\ce{H2O}\n"); got.Tier != TierErrorCard || got.Reason != ReasonEmptyInput {
		t.Fatalf("comment-only input: got tier=%s reason=%s, want TierErrorCard/empty", got.Tier, got.Reason)
	}
	if allocs := testing.AllocsPerRun(50, func() {
		_ = Precheck("E = mc^2 % \\ce{H2O}\n")
	}); allocs != 0 {
		t.Fatalf("Precheck with comment allocated %v times, want 0", allocs)
	}

	mr, err := NewMathRenderer()
	if err != nil {
		t.Fatalf("NewMathRenderer: %v", err)
	}
	ctx := context.Background()

	a1, err := mr.RenderUncached(ctx, MathRequest{LaTeX: "\\text{速度 } x^2 = 1 % \\tag{99}\n", Display: true})
	if err != nil {
		t.Fatalf("render with commented tag error: %v", err)
	}
	if a1.Tier != TierDegradeRender || len(a1.RowTags) != 0 {
		t.Fatalf("commented \\tag leaked RowTags=%v (tier=%s)", a1.RowTags, a1.Tier)
	}
	mustParseRenderSVG(t, "commented_tag", a1.SVG)

	a2, err := mr.RenderUncached(ctx, MathRequest{LaTeX: "x^2 + y^2 = 1 \\tag{1} % 中文注释\n", Display: true})
	if err != nil {
		t.Fatalf("render with commented CJK error: %v", err)
	}
	if a2.Tier != TierDegradeRender || a2.HasTextElement || len(a2.RowTags) != 1 || a2.RowTags[0] != "(1)" {
		t.Fatalf("commented CJK unexpected artifact: tier=%s hasText=%v rowTags=%v", a2.Tier, a2.HasTextElement, a2.RowTags)
	}
}

func TestBatch3_PR03_4_TextWrapperNestedColorAndEscapes(t *testing.T) {
	mr, err := NewMathRenderer()
	if err != nil {
		t.Fatalf("NewMathRenderer: %v", err)
	}
	ctx := context.Background()

	a1, err := mr.RenderUncached(ctx, MathRequest{LaTeX: `\text{速度 \textcolor{#00ff00}{快} 50\% 中文}`, Display: true})
	if err != nil {
		t.Fatalf("nested textcolor render error: %v", err)
	}
	if a1.Tier != TierDegradeRender || !a1.HasTextElement {
		t.Fatalf("nested textcolor tier=%s hasText=%v (err=%s)", a1.Tier, a1.HasTextElement, a1.ErrorDetail)
	}
	mustParseRenderSVG(t, "nested_textcolor_in_text", a1.SVG)
	svg1 := string(a1.SVG)
	if strings.Contains(svg1, `\textcolor`) || strings.Contains(svg1, "Purple") || strings.Contains(svg1, `\%`) {
		t.Fatalf("raw TeX leaked into SVG <text>: %s", svg1)
	}
	if !strings.Contains(svg1, `fill="#00ff00">快</text>`) {
		t.Fatalf("missing green-colored >快</text>: %s", svg1)
	}
	if !strings.Contains(svg1, "50%") || !strings.Contains(svg1, "中文") {
		t.Fatalf("missing unescaped 50%% or 中文: %s", svg1)
	}

	a2, err := mr.RenderUncached(ctx, MathRequest{LaTeX: `\text{前 {\color{#00ff00} 绿字} 后}`, Display: false})
	if err != nil {
		t.Fatalf("nested \\color render error: %v", err)
	}
	if a2.Tier != TierDegradeRender {
		t.Fatalf("nested \\color tier=%s (err=%s)", a2.Tier, a2.ErrorDetail)
	}
	mustParseRenderSVG(t, "nested_brace_color_in_text", a2.SVG)
	svg2 := string(a2.SVG)
	if strings.Contains(svg2, `\color`) || strings.Contains(svg2, "{") || strings.Contains(svg2, "}") {
		t.Fatalf("raw \\color or braces leaked into SVG: %s", svg2)
	}
	if !strings.Contains(svg2, `fill="#00ff00">绿字</text>`) {
		t.Fatalf("missing green >绿字</text>: %s", svg2)
	}

	a3, err := mr.RenderUncached(ctx, MathRequest{LaTeX: `\text{前 \textbf{粗} \textit{斜} \texttt{码} 50\% \& A\_B}`, Display: false})
	if err != nil {
		t.Fatalf("nested styles in text error: %v", err)
	}
	if a3.Tier != TierDegradeRender {
		t.Fatalf("nested styles tier=%s (err=%s)", a3.Tier, a3.ErrorDetail)
	}
	mustParseRenderSVG(t, "nested_styles_in_text", a3.SVG)
	svg3 := string(a3.SVG)
	if !strings.Contains(svg3, `font-weight="700"`) || !strings.Contains(svg3, `font-style="italic"`) || !strings.Contains(svg3, `font-family="monospace"`) {
		t.Fatalf("missing nested bold/italic/mono attributes: %s", svg3)
	}
	if !strings.Contains(svg3, "50%") || !strings.Contains(svg3, "&amp;") || !strings.Contains(svg3, "A_B") {
		t.Fatalf("missing unescaped symbols 50%% / &amp; / A_B: %s", svg3)
	}

	a4, err := mr.RenderUncached(ctx, MathRequest{LaTeX: `v_{\text{速度 \textcolor{#00ff00}{快}}}`, Display: true})
	if err != nil {
		t.Fatalf("subscript multi-atom text error: %v", err)
	}
	if a4.Tier != TierDegradeRender {
		t.Fatalf("subscript multi-atom tier=%s (err=%s)", a4.Tier, a4.ErrorDetail)
	}
	mustParseRenderSVG(t, "subscript_multi_atom_text", a4.SVG)
	if !strings.Contains(string(a4.SVG), `fill="#00ff00">快</text>`) {
		t.Fatalf("subscript multi-atom missing green >快</text>: %s", string(a4.SVG))
	}
}

func TestBatch3_PR03_5_ColorSentinelDeduplication(t *testing.T) {
	mr, err := NewMathRenderer()
	if err != nil {
		t.Fatalf("NewMathRenderer: %v", err)
	}
	var parts []string
	for i := 0; i < 12; i++ {
		parts = append(parts, `\textcolor{#ff6b6b}{x}`)
	}
	parts = append(parts, `\textcolor[HTML]{FF6B6B}{y}`, `\textcolor[RGB]{255,107,107}{z}`)
	tex := strings.Join(parts, " + ")

	art, err := mr.RenderUncached(context.Background(), MathRequest{LaTeX: tex, Display: true})
	if err != nil {
		t.Fatalf("RenderUncached error: %v", err)
	}
	if art.Tier != TierDegradeRender {
		t.Fatalf("tier=%s, want TierDegradeRender (err=%s)", art.Tier, art.ErrorDetail)
	}
	for _, note := range art.DegradeNotes {
		if strings.Contains(note, "颜色槽位耗尽") {
			t.Fatalf("unexpected sentinel exhaustion note despite identical hex: %q", note)
		}
	}
	mustParseRenderSVG(t, "dedup_color_sentinels", art.SVG)
	if strings.Count(string(art.SVG), "#ff6b6b") < 12 {
		t.Fatalf("expected repeated #ff6b6b coloring across elements, got count=%d", strings.Count(string(art.SVG), "#ff6b6b"))
	}
}

func TestBatch3_PR03_6_FColorBoxOptionalModel(t *testing.T) {
	mr, err := NewMathRenderer()
	if err != nil {
		t.Fatalf("NewMathRenderer: %v", err)
	}
	ctx := context.Background()

	for _, tc := range []struct {
		name  string
		latex string
	}{
		{"fcolorbox_RGB", `\fcolorbox[RGB]{255,0,0}{0,255,0}{x}`},
		{"fcolorbox_HTML", `\fcolorbox[HTML]{FF0000}{00FF00}{x}`},
		{"fcolorbox_dual_models", `\fcolorbox[RGB]{255,0,0}[HTML]{00FF00}{x}`},
		{"fcolorbox_named", `\fcolorbox{red}{yellow}{x}`},
	} {
		art, err := mr.RenderUncached(ctx, MathRequest{LaTeX: tc.latex, Display: false})
		if err != nil {
			t.Fatalf("%s error: %v", tc.name, err)
		}
		if art.Tier != TierDegradeRender {
			t.Fatalf("%s tier=%s (code=%s detail=%s), want TierDegradeRender", tc.name, art.Tier, art.ErrorCode, art.ErrorDetail)
		}
		mustParseRenderSVG(t, tc.name, art.SVG)
	}
}

func TestBatch3_PR03_7_RGBColorRejectsNaNAndInf(t *testing.T) {
	for _, spec := range []string{"NaN,0,0", "+Inf,0,0", "-Inf,0,0"} {
		if hex, ok := parseColorSpecToHex("rgb", spec); ok || hex != "" {
			t.Fatalf("parseColorSpecToHex(rgb, %q) = (%q, %v), want (\"\", false)", spec, hex, ok)
		}
	}

	mr, err := NewMathRenderer()
	if err != nil {
		t.Fatalf("NewMathRenderer: %v", err)
	}
	ctx := context.Background()
	for _, tex := range []string{`\textcolor[rgb]{NaN,0,0}{x}`, `\textcolor[rgb]{+Inf,0,0}{x}`} {
		art, err := mr.RenderUncached(ctx, MathRequest{LaTeX: tex, Display: false})
		if err != nil {
			t.Fatalf("%s error: %v", tex, err)
		}
		if art.Tier != TierDegradeRender {
			t.Fatalf("%s tier=%s (code=%s detail=%s), want TierDegradeRender", tex, art.Tier, art.ErrorCode, art.ErrorDetail)
		}
		mustParseRenderSVG(t, tex, art.SVG)
		svg := string(art.SVG)
		if strings.Contains(svg, "-8000") || strings.Contains(svg, "NaN") || strings.Contains(svg, "Inf") {
			t.Fatalf("%s leaked malformed color into SVG: %s", tex, svg)
		}
	}
}

func TestBatch3_PR03_8_BmBoldCJKAndAlignedPostTag(t *testing.T) {
	mr, err := NewMathRenderer()
	if err != nil {
		t.Fatalf("NewMathRenderer: %v", err)
	}
	ctx := context.Background()

	for _, cmd := range []string{`\bm{中文}`, `\boldsymbol{中文}`} {
		art, err := mr.RenderUncached(ctx, MathRequest{LaTeX: cmd, Display: false})
		if err != nil {
			t.Fatalf("%s error: %v", cmd, err)
		}
		if art.Tier != TierDegradeRender {
			t.Fatalf("%s tier=%s, want TierDegradeRender", cmd, art.Tier)
		}
		mustParseRenderSVG(t, cmd, art.SVG)
		svg := string(art.SVG)
		if !strings.Contains(svg, `font-weight="700"`) || !strings.Contains(svg, ">中文</text>") {
			t.Fatalf("%s missing font-weight=\"700\" or >中文</text>: %s", cmd, svg)
		}
	}

	for _, tc := range []struct {
		name     string
		latex    string
		wantTags []string
	}{
		{"aligned_post_tag", `\begin{aligned} a &= b \\ c &= d \end{aligned} \tag{1}`, []string{"(1)"}},
		{"gathered_post_tag", `\begin{gathered} a \\ b \end{gathered} \tag{2}`, []string{"(2)"}},
		{"split_post_tag", `\begin{split} a &= b \\ &= c \end{split} \tag{3}`, []string{"(3)"}},
		{"align_two_tags", `\begin{align} a &= b \tag{1} \\ c &= d \tag{2} \end{align}`, []string{"(1)", "(2)"}},
		{"align_blank_first", `\begin{align} a &= b \\ c &= d \tag{2} \end{align}`, []string{"", "(2)"}},
		{"align_nested_aligned", `\begin{align} \begin{aligned} x &= 1 \\ y &= 2 \end{aligned} \tag{1} \\ z &= 3 \tag{2} \end{align}`, []string{"(1)", "(2)"}},
	} {
		art, err := mr.RenderUncached(ctx, MathRequest{LaTeX: tc.latex, Display: true})
		if err != nil {
			t.Fatalf("%s error: %v", tc.name, err)
		}
		if art.Tier != TierDegradeRender {
			t.Fatalf("%s tier=%s (err=%s)", tc.name, art.Tier, art.ErrorDetail)
		}
		if strings.Join(art.RowTags, "|") != strings.Join(tc.wantTags, "|") {
			t.Fatalf("%s RowTags=%q, want %q", tc.name, art.RowTags, tc.wantTags)
		}
	}
}

func TestBatch3_PR04_1_CacheHitDeepClonesSlices(t *testing.T) {
	svc, err := NewEngineService()
	if err != nil {
		t.Fatalf("NewEngineService: %v", err)
	}
	defer svc.Close()
	ctx := context.Background()

	req := MathRequest{LaTeX: `\textcolor{notacolor}{\text{速度}} + x \tag{1}`, Display: true}
	m0, err := svc.RenderMath(ctx, req)
	if err != nil || len(m0.SVG) == 0 || len(m0.RowTags) == 0 || len(m0.DegradeNotes) == 0 {
		t.Fatalf("seed RenderMath failed: %+v (%v)", m0, err)
	}
	wantSVG := string(m0.SVG)
	wantTag := m0.RowTags[0]
	wantNote := m0.DegradeNotes[0]

	h1, err := svc.RenderMath(ctx, req)
	if err != nil || !h1.CacheHit {
		t.Fatalf("first cache hit failed: %+v (%v)", h1, err)
	}
	h1.SVG[0] = '!'
	h1.RowTags[0] = "MUTATED"
	h1.DegradeNotes[0] = "MUTATED"

	h2, err := svc.RenderMath(ctx, req)
	if err != nil || !h2.CacheHit {
		t.Fatalf("second cache hit failed: %+v (%v)", h2, err)
	}
	if string(h2.SVG) != wantSVG || h2.RowTags[0] != wantTag || h2.DegradeNotes[0] != wantNote {
		t.Fatalf("math cache hit aliased caller mutation: svgPrefix=%q tag=%q note=%q", string(h2.SVG[:8]), h2.RowTags[0], h2.DegradeNotes[0])
	}

	diaSrc := "flowchart LR\n  A-->B\n"
	d0, err := svc.RenderMermaid(ctx, diaSrc, true)
	if err != nil || len(d0.SVG) == 0 {
		t.Fatalf("seed RenderMermaid failed: %+v (%v)", d0, err)
	}
	wantDia := string(d0.SVG)

	d1, err := svc.RenderMermaid(ctx, diaSrc, true)
	if err != nil {
		t.Fatalf("hit RenderMermaid failed: %v", err)
	}
	d1.SVG[0] = '!'
	d2, err := svc.RenderMermaid(ctx, diaSrc, true)
	if err != nil {
		t.Fatalf("second hit RenderMermaid failed: %v", err)
	}
	if string(d2.SVG) != wantDia {
		t.Fatalf("mermaid cache hit aliased caller mutation")
	}

	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 40; i++ {
				hm, err := svc.RenderMath(ctx, req)
				if err != nil || string(hm.SVG) != wantSVG {
					t.Errorf("concurrent math hit mismatch: err=%v", err)
					return
				}
				hm.SVG[0] = '?'
				hm.RowTags[0] = "?"
				hm.DegradeNotes[0] = "?"

				hd, err := svc.RenderMermaid(ctx, diaSrc, true)
				if err != nil || string(hd.SVG) != wantDia {
					t.Errorf("concurrent mermaid hit mismatch: err=%v", err)
					return
				}
				hd.SVG[0] = '?'
			}
		}()
	}
	wg.Wait()
}

func TestBatch3_PR04_2_NilMeasureTextDoesNotPoisonEpochCache(t *testing.T) {
	svc, err := NewEngineService()
	if err != nil {
		t.Fatalf("NewEngineService: %v", err)
	}
	defer svc.Close()
	ctx := context.Background()

	// Warmup/offline call with MeasureText == nil and non-zero MeasureEpoch must not poison MeasureText != nil cache key.
	nilArt, err := svc.RenderMath(ctx, MathRequest{
		LaTeX:        `\text{速度 } v`,
		Display:      true,
		MeasureText:  nil,
		MeasureEpoch: 1,
	})
	if err != nil {
		t.Fatalf("nil MeasureText RenderMath error: %v", err)
	}

	var calls atomic.Int32
	custom := func(text string, bold, italic, mono bool) (float64, bool) {
		calls.Add(1)
		return 4.5, true
	}

	m1, err := svc.RenderMath(ctx, MathRequest{
		LaTeX:        `\text{速度 } v`,
		Display:      true,
		MeasureText:  custom,
		MeasureEpoch: 1,
	})
	if err != nil {
		t.Fatalf("custom MeasureText RenderMath error: %v", err)
	}
	if m1.CacheHit {
		t.Fatalf("custom MeasureText hit stale EAW cache entry (calls=%d)", calls.Load())
	}
	if calls.Load() == 0 {
		t.Fatalf("custom MeasureText was never called")
	}
	if math.Abs(m1.Metrics.WidthEm-nilArt.Metrics.WidthEm) < 0.1 {
		t.Fatalf("custom MeasureText width (%v) did not differ from EAW (%v)", m1.Metrics.WidthEm, nilArt.Metrics.WidthEm)
	}

	callsBefore := calls.Load()
	m2, err := svc.RenderMath(ctx, MathRequest{
		LaTeX:        `\text{速度 } v`,
		Display:      true,
		MeasureText:  custom,
		MeasureEpoch: 1,
	})
	if err != nil || !m2.CacheHit || calls.Load() != callsBefore {
		t.Fatalf("second custom call expected cache hit without extra measure calls (hit=%v before=%d after=%d)", m2.CacheHit, callsBefore, calls.Load())
	}
}

func TestBatch3_PR04_3_CloseRacesWithInFlightRenders(t *testing.T) {
	ctx := context.Background()

	// 1. Deterministic interleaving: Close() finishes while RenderMath is mid-flight inside MeasureText.
	svc, err := NewEngineService()
	if err != nil {
		t.Fatalf("NewEngineService: %v", err)
	}
	entered := make(chan struct{})
	proceed := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = svc.RenderMath(ctx, MathRequest{
			LaTeX:        `\text{速度 } v`,
			Display:      true,
			MeasureEpoch: 1,
			MeasureText: func(text string, bold, italic, mono bool) (float64, bool) {
				close(entered)
				<-proceed
				return 1.5, true
			},
		})
	}()

	<-entered
	if err := svc.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	close(proceed)
	<-done

	if st := svc.Stats(); st.MathEntries != 0 || st.MermaidEntries != 0 {
		t.Fatalf("post-close cache populated by in-flight render: %+v", st)
	}

	// 2. High-concurrency Close() vs Math & Mermaid stress rounds.
	for round := 0; round < 20; round++ {
		s, err := NewEngineService()
		if err != nil {
			t.Fatalf("round %d NewEngineService: %v", round, err)
		}
		var wg sync.WaitGroup
		for g := 0; g < 6; g++ {
			wg.Add(1)
			go func(id int) {
				defer wg.Done()
				for k := 0; k < 4; k++ {
					_, _ = s.RenderMath(ctx, MathRequest{LaTeX: fmt.Sprintf(`x + %d + \text{测}`, id*10+k), Display: false})
					_, _ = s.RenderMermaid(ctx, fmt.Sprintf("flowchart LR\n  A%d-->B%d\n", id, k), true)
				}
			}(g)
		}
		time.Sleep(50 * time.Microsecond)
		if err := s.Close(); err != nil {
			t.Fatalf("round %d Close: %v", round, err)
		}
		wg.Wait()
		if st := s.Stats(); st.MathEntries != 0 || st.MermaidEntries != 0 {
			t.Fatalf("round %d post-close cache non-empty: %+v", round, st)
		}
	}
}

func TestBatch3_PR04_4_MermaidRejectsNaNInfAndNUL(t *testing.T) {
	mr := NewMermaidRenderer()
	ctx := context.Background()

	for _, tc := range []struct {
		name string
		src  string
	}{
		{"pie_nan", "pie\n  \"A\" : NaN\n  \"B\" : 1\n"},
		{"pie_inf", "pie\n  \"A\" : Inf\n  \"B\" : 1\n"},
		{"pie_single_inf", "pie\n  \"A\" : +Inf\n"},
		{"pie_single_nan", "pie\n  \"A\" : NaN\n"},
		{"flowchart_nul", "flowchart LR\n  A[bad\x00label] --> B[ok]\n"},
	} {
		art, err := mr.RenderUncached(ctx, tc.src, true)
		if err != nil {
			t.Fatalf("%s returned error instead of fallback: %v", tc.name, err)
		}
		if !art.IsFallback || len(art.SVG) != 0 || strings.TrimSpace(art.ErrorMsg) == "" {
			t.Fatalf("%s expected IsFallback=true & empty SVG, got fallback=%v len=%d msg=%q", tc.name, art.IsFallback, len(art.SVG), art.ErrorMsg)
		}
	}

	// Non-regression guards: valid text labels containing "Information"/"NaN Check" and zero-sum pie chart must succeed cleanly.
	for _, tc := range []struct {
		name string
		src  string
	}{
		{"flowchart_information_nan_label", "flowchart LR\n  A[Information] --> B[NaN Check]\n"},
		{"pie_zero_sum", "pie\n  \"A\" : 0\n"},
	} {
		okArt, err := mr.RenderUncached(ctx, tc.src, true)
		if err != nil {
			t.Fatalf("%s error: %v", tc.name, err)
		}
		if okArt.IsFallback || len(okArt.SVG) == 0 {
			t.Fatalf("%s falsely downgraded: fallback=%v msg=%q", tc.name, okArt.IsFallback, okArt.ErrorMsg)
		}
		mustParseRenderSVG(t, tc.name, okArt.SVG)
	}
}
