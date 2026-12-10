package render

import "testing"

func TestPrecheckClassification(t *testing.T) {
	cases := []struct {
		name     string
		latex    string
		wantTier Tier
	}{
		{"ascii_emc2", `E = mc^2`, TierDirect},
		{"ascii_sum", `\sum_{n=1}^{\infty} \frac{1}{n^2} = \frac{\pi^2}{6}`, TierDirect},
		{"ascii_boxed_cancel", `\boxed{E = mc^2} + \cancel{x}`, TierDirect},
		{"ascii_named_color", `\textcolor{red}{x^2} + {\color{blue} y^2}`, TierDirect},
		{"ascii_aligned", `\begin{aligned} a &= b \\ c &= d \end{aligned}`, TierDirect},
		{"ascii_bm", `\bm{x} + \boldsymbol{\alpha}`, TierDirect},
		{"stix_unicode_greek_math", `α + π ≤ ∞`, TierDirect},
		{"cjk_text", `\text{速度 } v = \frac{s}{t}`, TierDegradeRender},
		{"cjk_aligned", `\begin{aligned} \text{动能 } E_k &= \frac{1}{2} m v^2 \\ \int_0^{\infty} e^{-x^2}\,dx &= \frac{\sqrt{\pi}}{2} \end{aligned}`, TierDegradeRender},
		{"tag1", `x^2 + y^2 = 1 \tag{1}`, TierDegradeRender},
		{"tag_star", `x^2 + y^2 = 1 \tag*{[A]}`, TierDegradeRender},
		{"hex_color", `\textcolor{#ff6b6b}{\text{重点}}:\; x^2 + y^2 = 1`, TierDegradeRender},
		{"rgb_upper_color", `\textcolor[RGB]{255,107,107}{x}`, TierDegradeRender},
		{"rgb_lower_color", `\textcolor[rgb]{1.0,0.42,0.42}{x}`, TierDegradeRender},
		{"html_color", `\textcolor[HTML]{FF6B6B}{x}`, TierDegradeRender},
		{"unknown_color", `\textcolor{notacolor}{c}`, TierDegradeRender},
		{"colorbox", `\colorbox{yellow}{a + b}`, TierDegradeRender},
		{"mhchem_ce", `\ce{CO2 + H2O <=> H2CO3}`, TierSourcePill},
		{"mhchem_pu", `\pu{9.8 m/s^2}`, TierSourcePill},
		{"tikz", `\begin{tikzpicture} \draw (0,0) -- (1,1); \end{tikzpicture}`, TierSourcePill},
		{"cd_env", `\begin{CD} A @>>> B \end{CD}`, TierSourcePill},
		{"empty_ws", "   \t\n ", TierErrorCard},
	}

	for _, tc := range cases {
		got := Precheck(tc.latex)
		if got.Tier != tc.wantTier {
			t.Errorf("%s (%q): Precheck.Tier=%s (reason=%s), want %s",
				tc.name, tc.latex, got.Tier, got.Reason, tc.wantTier)
		}
	}
}

func TestPrecheckZeroAllocsOnASCII(t *testing.T) {
	inputs := []struct {
		name  string
		latex string
	}{
		{"ascii_simple", `E = mc^2`},
		{"ascii_sum", `\sum_{n=1}^{\infty} \frac{1}{n^2} = \frac{\pi^2}{6}`},
		{"ascii_boxed_aligned", `\begin{aligned} \boxed{a} &= b + c \\ \textcolor{red}{d} &= e \end{aligned}`},
		{"cjk", `\text{速度 } v = \frac{s}{t}`},
		{"tag", `x^2 + y^2 = 1 \tag{1}`},
	}
	for _, tc := range inputs {
		allocs := testing.AllocsPerRun(50, func() {
			_ = Precheck(tc.latex)
		})
		if allocs != 0 {
			t.Fatalf("%s: Precheck allocated %v times, want 0", tc.name, allocs)
		}
	}
}

func BenchmarkPrecheck_ASCII_Simple(b *testing.B) {
	const tex = `E = mc^2`
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		if res := Precheck(tex); res.Tier != TierDirect {
			b.Fatalf("unexpected tier: %v", res.Tier)
		}
	}
}

func BenchmarkPrecheck_ASCII_Sum(b *testing.B) {
	const tex = `\sum_{n=1}^{\infty} \frac{1}{n^2} = \frac{\pi^2}{6}`
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		if res := Precheck(tex); res.Tier != TierDirect {
			b.Fatalf("unexpected tier: %v", res.Tier)
		}
	}
}

func BenchmarkPrecheck_ASCII_BoxedAligned(b *testing.B) {
	const tex = `\begin{aligned} \boxed{a} &= b + c \\ \textcolor{red}{d} &= e \end{aligned}`
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		if res := Precheck(tex); res.Tier != TierDirect {
			b.Fatalf("unexpected tier: %v", res.Tier)
		}
	}
}

func BenchmarkPrecheck_CJK(b *testing.B) {
	const tex = `\text{速度 } v = \frac{s}{t}`
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		if res := Precheck(tex); res.Tier != TierDegradeRender {
			b.Fatalf("unexpected tier: %v", res.Tier)
		}
	}
}

func BenchmarkPrecheck_Tag(b *testing.B) {
	const tex = `x^2 + y^2 = 1 \tag{1}`
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		if res := Precheck(tex); res.Tier != TierDegradeRender {
			b.Fatalf("unexpected tier: %v", res.Tier)
		}
	}
}

func BenchmarkPrecheck_Mhchem(b *testing.B) {
	const tex = `\ce{CO2 + H2O <=> H2CO3}`
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		if res := Precheck(tex); res.Tier != TierSourcePill {
			b.Fatalf("unexpected tier: %v", res.Tier)
		}
	}
}
