package ui

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"spanmd/internal/automation"
	"spanmd/internal/doc"
	spanfs "spanmd/internal/fs"
	"spanmd/internal/render"
)

func TestRenderBridge_256CapEvictionAndRebuildNoCorruption(t *testing.T) {
	watchdog := time.AfterFunc(15*time.Second, func() {
		panic("DEADLOCK DETECTED: TestRenderBridge_256CapEvictionAndRebuildNoCorruption exceeded 15s")
	})
	defer watchdog.Stop()

	svc, err := render.NewEngineService()
	if err != nil {
		t.Fatalf("NewEngineService: %v", err)
	}
	defer func() { _ = svc.Close() }()

	darkTheme := NewSpanMDTheme(true, DefaultTypography())
	lightTheme := NewSpanMDTheme(false, DefaultTypography())
	bridge := NewRenderBridge(svc, spanfs.NewDefaultFs(), darkTheme, DefaultHandleCacheCapacity)
	if bridge.HandleCacheCap() != DefaultHandleCacheCapacity {
		t.Fatalf("HandleCacheCap=%d, want %d", bridge.HandleCacheCap(), DefaultHandleCacheCapacity)
	}

	ctx := context.Background()
	cjkRedArt, err := svc.RenderMath(ctx, render.MathRequest{
		LaTeX:   `\textcolor{#ff6b6b}{\text{重点公式}_{0}}:\; E = mc^2`,
		Display: true,
	})
	if err != nil || !cjkRedArt.HasTextElement || len(cjkRedArt.SVG) == 0 {
		t.Fatalf("cjkRedArt unexpected: art=%+v err=%v", cjkRedArt, err)
	}
	mermaidArt, err := svc.RenderMermaid(ctx, "flowchart LR\n  CacheEvict[LRU 256] --> RebuildSVG[Crisp GPU Draw]\n", true)
	if err != nil || mermaidArt.IsFallback || len(mermaidArt.SVG) == 0 {
		t.Fatalf("mermaidArt unexpected: art=%+v err=%v", mermaidArt, err)
	}

	evictedCJK0, err := bridge.ResolveExplicitSVG(cjkRedArt.SVG, true, darkTheme.ForegroundHex)
	if err != nil || evictedCJK0 == nil {
		t.Fatalf("ResolveExplicitSVG cjkRedArt: %v", err)
	}
	if _, err := bridge.ResolveExplicitSVG(mermaidArt.SVG, true, darkTheme.ForegroundHex); err != nil {
		t.Fatalf("ResolveExplicitSVG mermaidArt: %v", err)
	}

	// Push 338 distinct SVG keys (mixing formulas & themes) so total resolves = 340 > 256.
	var lastInlineSVG *ui.SVG
	for i := 2; i < 340; i++ {
		raw := []byte(fmt.Sprintf(
			`<svg xmlns="http://www.w3.org/2000/svg" width="84" height="24" viewBox="0 0 84 24"><rect id="r%d" x="%d" y="2" width="%d" height="18" fill="currentColor"/></svg>`,
			i, 2+(i%11), 10+(i%53),
		))
		fg := darkTheme.ForegroundHex
		if i%3 == 0 {
			fg = lightTheme.ForegroundHex
		}
		h, rerr := bridge.ResolveExplicitSVG(raw, i%2 == 0, fg)
		if rerr != nil || h == nil {
			t.Fatalf("ResolveExplicitSVG[%d]: %v", i, rerr)
		}
		lastInlineSVG = h
		if curLen := bridge.HandleCacheLen(); curLen > DefaultHandleCacheCapacity {
			t.Fatalf("HandleCacheLen=%d exceeded 256 at step %d", curLen, i)
		}
	}

	st := bridge.Stats()
	if st.Len != DefaultHandleCacheCapacity || st.Cap != DefaultHandleCacheCapacity || st.HighWater != DefaultHandleCacheCapacity {
		t.Fatalf("unexpected bounded HandleCacheStats: %+v", st)
	}
	if st.Evictions < 84 {
		t.Fatalf("expected >=84 evictions for 340 inserts into 256-cap LRU, got %d", st.Evictions)
	}

	// Re-resolve earliest evicted handles and draw alongside a retained handle via ui.Image (I6).
	rebuiltCJK, err := bridge.ResolveExplicitSVG(cjkRedArt.SVG, true, darkTheme.ForegroundHex)
	if err != nil || rebuiltCJK == nil {
		t.Fatalf("rebuild cjkRedArt after eviction failed: %v", err)
	}
	if rebuiltCJK == evictedCJK0 {
		t.Fatalf("expected evicted CJK handle to be rebuilt (fresh *ui.SVG pointer) instead of stale cache hit")
	}
	rebuiltMermaid, err := bridge.ResolveExplicitSVG(mermaidArt.SVG, true, darkTheme.ForegroundHex)
	if err != nil || rebuiltMermaid == nil {
		t.Fatalf("rebuild mermaidArt after eviction failed: %v", err)
	}
	if bridge.HandleCacheLen() > DefaultHandleCacheCapacity || bridge.HandleCacheEvictions() <= st.Evictions {
		t.Fatalf("post-rebuild LRU invariant failed: len=%d evictions=%d (before=%d)",
			bridge.HandleCacheLen(), bridge.HandleCacheEvictions(), st.Evictions)
	}

	tt := ui.NewTesterWith(func() {
		ui.Column().Style(
			style.Width(640),
			style.Height(400),
			style.Background(darkTheme.CanvasBg),
			style.Padding(12),
			style.Gap(10),
		).Children(func() {
			cw, ch := rebuiltCJK.Size()
			ui.Image(rebuiltCJK).Fit(ui.Contain).Style(style.Width(max(cw*2.4, 240)), style.Height(max(ch*2.4, 64)))
			mw, mh := rebuiltMermaid.Size()
			ui.Image(rebuiltMermaid).Fit(ui.Contain).Style(style.Width(min(mw, 560)), style.Height(min(mh, 160)))
			ui.Image(lastInlineSVG).Fit(ui.Contain).Style(style.Width(84), style.Height(24))
		})
	}, 640, 400, ui.TesterOptions{Dark: true})
	defer tt.Close()
	tt.Frame()

	if len(tt.Untracked()) != 0 || len(tt.OwnedWrites()) != 0 || len(tt.StaticEffects()) != 0 {
		t.Fatalf("reactive violation in evicted SVG redraw: untracked=%v owned=%v static=%v",
			tt.Untracked(), tt.OwnedWrites(), tt.StaticEffects())
	}

	img := tt.Image()
	b := img.Bounds()
	var brightPx, redPx int
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			c := img.RGBAAt(x, y)
			if c.R > 160 || c.G > 160 || c.B > 160 {
				brightPx++
			}
			if c.R > 190 && c.G < 150 && c.B < 150 && int(c.R)-int(c.G) > 50 {
				redPx++
			}
		}
	}
	if brightPx < 300 || redPx < 40 {
		t.Fatalf("evicted dark SVG redraw pixel check failed: brightPx=%d redPx=%d", brightPx, redPx)
	}
}

func TestWorkspaceModel_RenderMetricsActionAndDense200KB(t *testing.T) {
	soak := render.GenerateDenseSoakMarkdown(render.DefaultSoakDocConfig())

	tmp := t.TempDir()
	docPath := filepath.Join(tmp, "soak-200kb.md")
	if err := os.WriteFile(docPath, []byte(soak.Markdown), 0o644); err != nil {
		t.Fatalf("write soak-200kb.md: %v", err)
	}

	svc, err := render.NewEngineService()
	if err != nil {
		t.Fatalf("NewEngineService: %v", err)
	}
	defer func() { _ = svc.Close() }()

	reg := automation.NewRegistry()
	model := NewWorkspaceModel(spanfs.NewDefaultFs(), svc, reg)
	ctx := context.Background()
	if err := model.OpenPath(ctx, docPath); err != nil {
		t.Fatalf("OpenPath(soak-200kb.md): %v", err)
	}

	shell := NewShell(model, nil)
	tt := ui.NewTesterWith(shell.Build, 1200, 820, ui.TesterOptions{Dark: true})
	defer tt.Close()

	// Exercise Read virtualized outline jump, Split, and LivePreview modes over 200 KB+ doc.
	tt.Frame()
	readMetricsRaw, err := model.Dispatch(ctx, ActionRenderMetrics)
	if err != nil {
		t.Fatalf("ActionRenderMetrics in Read mode failed: %v", err)
	}
	readMetrics, ok := readMetricsRaw.(map[string]any)
	if !ok {
		t.Fatalf("ActionRenderMetrics payload type = %T", readMetricsRaw)
	}
	if got := readMetrics["dispatched"]; got != ActionRenderMetrics {
		t.Fatalf("dispatched = %v, want %s", got, ActionRenderMetrics)
	}

	if !model.OutlineJumpNext() {
		t.Fatalf("OutlineJumpNext failed on dense 200 KB doc")
	}
	tt.Frame()

	model.SetMode(doc.ModeSplit)
	tt.Frame()
	if _, err := model.Dispatch(ctx, ActionOutlineJumpNext); err != nil {
		t.Fatalf("OutlineJumpNext in Split mode: %v", err)
	}
	tt.Frame()

	model.SetMode(doc.ModeLivePreview)
	tt.Frame()
	if !model.InsertText("压测") || !model.Undo() {
		t.Fatalf("LivePreview edit/undo failed on dense 200 KB doc")
	}
	tt.Frame()

	// Also exercise RenderBridge inline + display + Mermaid hooks across the full generated corpus.
	hooks := model.LivePreviewRenderHooks(nil, 760)
	for _, req := range soak.FormulaRequests {
		if req.Display {
			_, _ = svc.RenderMath(ctx, req)
		} else {
			_, _ = hooks.RenderInlineMath(req.LaTeX, 14)
		}
	}
	for _, msrc := range soak.MermaidSources {
		if _, merr := svc.RenderMermaid(ctx, msrc, true); merr != nil {
			t.Fatalf("RenderMermaid: %v", merr)
		}
	}

	finalRaw, err := model.Dispatch(ctx, ActionRenderMetrics)
	if err != nil {
		t.Fatalf("final ActionRenderMetrics failed: %v", err)
	}
	payload := finalRaw.(map[string]any)
	rm := payload["render_metrics"].(render.MetricsSnapshot)
	bs := payload["bridge_stats"].(HandleCacheStats)
	rt := payload["runtime"].(map[string]any)

	if bs.Cap != DefaultHandleCacheCapacity || bs.Len > DefaultHandleCacheCapacity || bs.HighWater > DefaultHandleCacheCapacity {
		t.Fatalf("bridge_stats exceeded bound 256: %+v", bs)
	}
	if rm.SumCalls() != rm.TotalMathRenders || rm.TotalMathRenders == 0 {
		t.Fatalf("invalid render_metrics sum=%d total=%d", rm.SumCalls(), rm.TotalMathRenders)
	}
	if rm.SumUncached() != rm.TotalUncachedMathRenders || rm.TotalUncachedMathRenders == 0 {
		t.Fatalf("invalid render_metrics uncached sum=%d total=%d", rm.SumUncached(), rm.TotalUncachedMathRenders)
	}
	if rt["heap_alloc_bytes"] == uint64(0) {
		t.Fatalf("unexpected zero heap_alloc_bytes in runtime metrics: %+v", rt)
	}

	if len(tt.Untracked()) != 0 || len(tt.OwnedWrites()) != 0 || len(tt.StaticEffects()) != 0 {
		t.Fatalf("reactive violation in 200KB workspace soak: untracked=%v owned=%v static=%v",
			tt.Untracked(), tt.OwnedWrites(), tt.StaticEffects())
	}
}

func BenchmarkDense200KBIncrementalEdit(b *testing.B) {
	soak := render.GenerateDenseSoakMarkdown(render.DefaultSoakDocConfig())
	sess := doc.NewDocumentSession("soak-200kb.md", soak.Markdown, doc.ModeSource)

	midAnchor := strings.Index(soak.Markdown[len(soak.Markdown)/2:], "正文")
	if midAnchor < 0 {
		midAnchor = strings.Index(soak.Markdown[len(soak.Markdown)/2:], "本节验证")
	}
	if midAnchor < 0 {
		b.Fatal("mid-document anchor not found")
	}
	editPos := len(soak.Markdown)/2 + midAnchor

	toggle := true
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if toggle {
			if !sess.ApplyEdit(editPos, editPos, "x") {
				b.Fatal("ApplyEdit insert failed")
			}
		} else {
			if !sess.ApplyEdit(editPos, editPos+1, "") {
				b.Fatal("ApplyEdit delete failed")
			}
		}
		toggle = !toggle
	}
}

func BenchmarkDense200KB_UIFrameProfile(b *testing.B) {
	soak := render.GenerateDenseSoakMarkdown(render.DefaultSoakDocConfig())
	tmp := b.TempDir()
	docPath := filepath.Join(tmp, "soak-200kb.md")
	if err := os.WriteFile(docPath, []byte(soak.Markdown), 0o644); err != nil {
		b.Fatal(err)
	}
	svc, err := render.NewEngineService()
	if err != nil {
		b.Fatal(err)
	}
	defer func() { _ = svc.Close() }()

	reg := automation.NewRegistry()
	model := NewWorkspaceModel(spanfs.NewDefaultFs(), svc, reg)
	ctx := context.Background()
	if err := model.OpenPath(ctx, docPath); err != nil {
		b.Fatal(err)
	}
	shell := NewShell(model, nil)
	tt := ui.NewTesterWith(shell.Build, 1280, 820, ui.TesterOptions{Dark: true})
	defer tt.Close()
	tt.Frame()

	steps := []struct {
		name string
		fn   func()
	}{
		{"Read_Jump", func() { model.SetMode(doc.ModeRead); model.OutlineJumpNext() }},
		{"Split_Jump", func() { model.SetMode(doc.ModeSplit); model.OutlineJumpNext() }},
		{"Split_EditUndo", func() { model.InsertText("x"); model.Undo() }},
		{"LivePreview_Jump", func() { model.SetMode(doc.ModeLivePreview); model.OutlineJumpNext() }},
		{"LivePreview_EditUndo", func() { model.InsertText("x"); model.Undo() }},
		{"Source_Jump", func() { model.SetMode(doc.ModeSource); model.OutlineJumpNext() }},
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		s := steps[i%len(steps)]
		s.fn()
		tt.Frame()
	}
}

func TestDense200KB_StepTimingBreakdown(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping UI frame breakdown in short mode")
	}
	soak := render.GenerateDenseSoakMarkdown(render.DefaultSoakDocConfig())
	tmp := t.TempDir()
	docPath := filepath.Join(tmp, "soak-200kb.md")
	if err := os.WriteFile(docPath, []byte(soak.Markdown), 0o644); err != nil {
		t.Fatal(err)
	}
	svc, err := render.NewEngineService()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = svc.Close() }()

	reg := automation.NewRegistry()
	model := NewWorkspaceModel(spanfs.NewDefaultFs(), svc, reg)
	ctx := context.Background()
	if err := model.OpenPath(ctx, docPath); err != nil {
		t.Fatal(err)
	}
	shell := NewShell(model, nil)
	tt := ui.NewTesterWith(shell.Build, 1280, 820, ui.TesterOptions{Dark: true})
	defer tt.Close()

	step := func(label string, fn func()) {
		t0 := time.Now()
		if fn != nil {
			fn()
		}
		tAct := time.Since(t0)
		t1 := time.Now()
		tt.Frame()
		tFrm := time.Since(t1)
		t.Logf("%-28s action=%8.3fms frame=%8.3fms total=%8.3fms", label, float64(tAct.Nanoseconds())/1e6, float64(tFrm.Nanoseconds())/1e6, float64((tAct+tFrm).Nanoseconds())/1e6)
	}

	step("01_init_read", nil)
	step("02_read_jump5", func() { _ = model.OutlineJump(5) })
	step("03_enter_split", func() { model.SetMode(doc.ModeSplit) })
	step("04_split_jump10", func() { _ = model.OutlineJump(10) })
	step("05_split_insert", func() { model.InsertText("soak ") })
	step("06_split_undo", func() { model.Undo() })
	step("07_enter_livepreview", func() { model.SetMode(doc.ModeLivePreview) })
	step("08_livepreview_jump15", func() { _ = model.OutlineJump(15) })
	step("09_livepreview_insert", func() { model.InsertText("x") })
	step("10_livepreview_undo", func() { model.Undo() })
	step("11_enter_source", func() { model.SetMode(doc.ModeSource) })
	step("12_source_jump20", func() { _ = model.OutlineJump(20) })
	step("13_enter_read", func() { model.SetMode(doc.ModeRead) })
	step("14_reenter_split", func() { model.SetMode(doc.ModeSplit) })
	step("15_reenter_livepreview", func() { model.SetMode(doc.ModeLivePreview) })
	step("16_reenter_source", func() { model.SetMode(doc.ModeSource) })
}

