package render

import (
	"bytes"
	"context"
	"fmt"
	"math"
	"strings"
	"sync"
	"testing"
)

func TestDenseSoakMarkdownGenerator(t *testing.T) {
	doc1 := GenerateDenseSoakMarkdown(DefaultSoakDocConfig())
	doc2 := GenerateDenseSoakMarkdown(DefaultSoakDocConfig())

	if doc1.Markdown != doc2.Markdown {
		t.Fatalf("GenerateDenseSoakMarkdown is not deterministic")
	}
	if doc1.ByteSize < 200*1024 {
		t.Fatalf("ByteSize=%d, want >= 200 KB (%d)", doc1.ByteSize, 200*1024)
	}
	if doc1.HeadingCount < 18 {
		t.Fatalf("HeadingCount=%d, want >= 18", doc1.HeadingCount)
	}
	if doc1.TableCount < 18 {
		t.Fatalf("TableCount=%d, want >= 18", doc1.TableCount)
	}
	if len(doc1.FormulaRequests) < 120 {
		t.Fatalf("len(FormulaRequests)=%d, want >= 120", len(doc1.FormulaRequests))
	}
	if len(doc1.MermaidSources) < 15 {
		t.Fatalf("len(MermaidSources)=%d, want >= 15", len(doc1.MermaidSources))
	}
	if bytes.Contains([]byte(doc1.Markdown), []byte("\r\n")) {
		t.Fatalf("generated soak doc unexpectedly contains CRLF bytes")
	}
	if fences := strings.Count(doc1.Markdown, "```mermaid"); fences != len(doc1.MermaidSources) {
		t.Fatalf("markdown mermaid fences=%d != len(MermaidSources)=%d", fences, len(doc1.MermaidSources))
	}
	sumExpected := doc1.ExpectedTierCounts[0] + doc1.ExpectedTierCounts[1] + doc1.ExpectedTierCounts[2] + doc1.ExpectedTierCounts[3]
	if sumExpected != len(doc1.FormulaRequests) {
		t.Fatalf("sumExpected=%d != len(FormulaRequests)=%d", sumExpected, len(doc1.FormulaRequests))
	}
}

func TestTierMetrics_SumAndPlanBThresholds(t *testing.T) {
	svc, err := NewEngineService()
	if err != nil {
		t.Fatalf("NewEngineService: %v", err)
	}
	defer func() { _ = svc.Close() }()

	ctx := context.Background()
	doc := GenerateDenseSoakMarkdown(DefaultSoakDocConfig())

	// Pass 1: cold miss compilation across full dense soak formula corpus.
	for i, req := range doc.FormulaRequests {
		art, err := svc.RenderMath(ctx, req)
		if err != nil {
			t.Fatalf("RenderMath[%d] %q failed: %v", i, req.LaTeX, err)
		}
		if art.Tier == TierSourcePill || art.Tier == TierErrorCard {
			continue
		}
		if len(art.SVG) == 0 {
			t.Fatalf("RenderMath[%d] tier=%s returned empty SVG", i, art.Tier)
		}
	}

	m1 := svc.Metrics()
	if m1.SumCalls() != m1.TotalMathRenders || m1.TotalMathRenders != uint64(len(doc.FormulaRequests)) {
		t.Fatalf("calls mismatch: sum=%d total=%d reqs=%d", m1.SumCalls(), m1.TotalMathRenders, len(doc.FormulaRequests))
	}
	if m1.SumUncached() != m1.TotalUncachedMathRenders || m1.TotalUncachedMathRenders != uint64(len(doc.FormulaRequests)) {
		t.Fatalf("uncached mismatch: sum=%d total=%d reqs=%d", m1.SumUncached(), m1.TotalUncachedMathRenders, len(doc.FormulaRequests))
	}
	if m1.TierDirectCalls != uint64(doc.ExpectedTierCounts[TierDirect]) ||
		m1.TierDegradeRenderCalls != uint64(doc.ExpectedTierCounts[TierDegradeRender]) ||
		m1.TierSourcePillCalls != uint64(doc.ExpectedTierCounts[TierSourcePill]) ||
		m1.TierErrorCardCalls != uint64(doc.ExpectedTierCounts[TierErrorCard]) {
		t.Fatalf("tier distribution mismatch: got=[%d %d %d %d] want=%v",
			m1.TierDirectCalls, m1.TierDegradeRenderCalls, m1.TierSourcePillCalls, m1.TierErrorCardCalls, doc.ExpectedTierCounts)
	}
	if m1.SourcePillDSLCalls != uint64(doc.ExpectedTierCounts[TierSourcePill]) {
		t.Fatalf("SourcePillDSLCalls=%d, want %d", m1.SourcePillDSLCalls, doc.ExpectedTierCounts[TierSourcePill])
	}

	wantRateValid := float64(doc.ExpectedTierCounts[TierSourcePill]) / float64(doc.ExpectedTierCounts[TierDirect]+doc.ExpectedTierCounts[TierDegradeRender]+doc.ExpectedTierCounts[TierSourcePill])
	if math.Abs(m1.TierSourcePillRateValidCalls-wantRateValid) > 1e-9 {
		t.Fatalf("TierSourcePillRateValidCalls=%.8f, want %.8f", m1.TierSourcePillRateValidCalls, wantRateValid)
	}
	if m1.PlanBStatus != PlanBStatusBelow || m1.PlanBTriggered(PlanBTierSourcePillThresholdLow) {
		t.Fatalf("soak corpus expected PlanBStatus=%q (<5%%), got status=%q rate=%.4f",
			PlanBStatusBelow, m1.PlanBStatus, m1.TierSourcePillRateValidCalls)
	}

	// Pass 2: hot cache hits must increment call counters cleanly without bumping uncached counters.
	for i, req := range doc.FormulaRequests {
		art, err := svc.RenderMath(ctx, req)
		if err != nil {
			t.Fatalf("warm RenderMath[%d] failed: %v", i, err)
		}
		if !art.CacheHit {
			t.Fatalf("warm RenderMath[%d] unexpected miss for %q", i, req.LaTeX)
		}
	}
	m2 := svc.Metrics()
	if m2.TotalMathRenders != uint64(2*len(doc.FormulaRequests)) || m2.SumCalls() != m2.TotalMathRenders {
		t.Fatalf("warm TotalMathRenders=%d sum=%d, want %d", m2.TotalMathRenders, m2.SumCalls(), 2*len(doc.FormulaRequests))
	}
	if m2.TotalUncachedMathRenders != uint64(len(doc.FormulaRequests)) || m2.SumUncached() != m2.TotalUncachedMathRenders {
		t.Fatalf("warm uncached mutated unexpectedly: total=%d sum=%d", m2.TotalUncachedMathRenders, m2.SumUncached())
	}

	// Watch band (6.00% TierSourcePill: 3 / 50) & Triggered band (10.00%: 5 / 50).
	watchReqs := make([]MathRequest, 0, 50)
	for i := 0; i < 47; i++ {
		watchReqs = append(watchReqs, MathRequest{LaTeX: fmt.Sprintf(`x + %d`, i), Display: false})
	}
	for i := 0; i < 3; i++ {
		watchReqs = append(watchReqs, MathRequest{LaTeX: fmt.Sprintf(`\ce{%dH2 + O2}`, i+1), Display: true})
	}
	watchSnap, err := EvaluateFormulaCorpus(ctx, svc, watchReqs)
	if err != nil {
		t.Fatalf("EvaluateFormulaCorpus(watch): %v", err)
	}
	if watchSnap.PlanBStatus != PlanBStatusWatchBand || !watchSnap.PlanBTriggered(PlanBTierSourcePillThresholdLow) || watchSnap.PlanBTriggered(PlanBTierSourcePillThresholdHigh) {
		t.Fatalf("watch band unexpected: %+v", watchSnap)
	}

	trigReqs := make([]MathRequest, 0, 50)
	for i := 0; i < 45; i++ {
		trigReqs = append(trigReqs, MathRequest{LaTeX: fmt.Sprintf(`y + %d`, i), Display: false})
	}
	for i := 0; i < 5; i++ {
		trigReqs = append(trigReqs, MathRequest{LaTeX: fmt.Sprintf(`\pu{%d m/s}`, i+1), Display: true})
	}
	trigSnap, err := EvaluateFormulaCorpus(ctx, svc, trigReqs)
	if err != nil {
		t.Fatalf("EvaluateFormulaCorpus(triggered): %v", err)
	}
	if trigSnap.PlanBStatus != PlanBStatusTriggered || !trigSnap.PlanBTriggered(PlanBTierSourcePillThresholdHigh) {
		t.Fatalf("triggered band unexpected: %+v", trigSnap)
	}

	svc.ResetMetrics()
	zero := svc.Metrics()
	if zero.TotalMathRenders != 0 || zero.TotalUncachedMathRenders != 0 || zero.SumCalls() != 0 {
		t.Fatalf("ResetMetrics left non-zero counts: %+v", zero)
	}
}

func TestRenderSoak_BoundedByteLRUAndRace(t *testing.T) {
	svc, err := NewEngineService()
	if err != nil {
		t.Fatalf("NewEngineService: %v", err)
	}
	defer func() { _ = svc.Close() }()

	ctx := context.Background()
	doc := GenerateDenseSoakMarkdown(DefaultSoakDocConfig())

	for i, src := range doc.MermaidSources {
		art, err := svc.RenderMermaid(ctx, src, true)
		if err != nil || art.IsFallback || len(art.SVG) == 0 {
			t.Fatalf("soak Mermaid[%d] failed: err=%v fallback=%v msg=%q len=%d",
				i, err, art != nil && art.IsFallback, func() string {
					if art != nil {
						return art.ErrorMsg
					}
					return ""
				}(), func() int {
					if art != nil {
						return len(art.SVG)
					}
					return 0
				}())
		}
	}

	// Push 720 distinct formulas (> 512 MathCache cap) across concurrent goroutines.
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for i := 0; i < 90; i++ {
				idx := worker*90 + i
				var req MathRequest
				switch idx % 4 {
				case 0:
					req = MathRequest{LaTeX: fmt.Sprintf(`E_{%d} = m c^2 + %d`, idx, idx), Display: false}
				case 1:
					req = MathRequest{LaTeX: fmt.Sprintf(`\text{样本}_{%d} = \frac{a}{b} \tag{%d}`, idx, idx+1), Display: true}
				case 2:
					req = doc.FormulaRequests[idx%len(doc.FormulaRequests)]
				default:
					req = MathRequest{LaTeX: fmt.Sprintf(`\ce{%dH2 + O2 -> %dH2O}`, idx%10+1, idx%10+1), Display: true}
				}
				if _, err := svc.RenderMath(ctx, req); err != nil {
					t.Errorf("concurrent soak RenderMath(%d): %v", idx, err)
					return
				}
				ms := doc.MermaidSources[idx%len(doc.MermaidSources)]
				if _, err := svc.RenderMermaid(ctx, ms, idx%2 == 0); err != nil {
					t.Errorf("concurrent soak RenderMermaid(%d): %v", idx, err)
					return
				}
			}
		}(g)
	}
	wg.Wait()

	stats := svc.Stats()
	if stats.MathEntries > DefaultMathCacheCapacity {
		t.Fatalf("MathEntries=%d exceeded bound %d", stats.MathEntries, DefaultMathCacheCapacity)
	}
	if stats.MermaidEntries > DefaultMermaidCacheCapacity {
		t.Fatalf("MermaidEntries=%d exceeded bound %d", stats.MermaidEntries, DefaultMermaidCacheCapacity)
	}
	m := svc.Metrics()
	if m.SumCalls() != m.TotalMathRenders || m.TotalMathRenders != 720 {
		t.Fatalf("TotalMathRenders=%d sum=%d, want 720", m.TotalMathRenders, m.SumCalls())
	}
	if m.SumUncached() != m.TotalUncachedMathRenders {
		t.Fatalf("SumUncached=%d != TotalUncachedMathRenders=%d", m.SumUncached(), m.TotalUncachedMathRenders)
	}
}

func BenchmarkSoak200KB_RenderCorpusCold(b *testing.B) {
	svc, err := NewEngineService()
	if err != nil {
		b.Fatal(err)
	}
	defer func() { _ = svc.Close() }()

	doc := GenerateDenseSoakMarkdown(DefaultSoakDocConfig())
	ctx := context.Background()

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		b.StopTimer()
		svc.ClearCache()
		b.StartTimer()
		for _, req := range doc.FormulaRequests {
			if _, err := svc.RenderMath(ctx, req); err != nil {
				b.Fatal(err)
			}
		}
		for _, src := range doc.MermaidSources {
			if _, err := svc.RenderMermaid(ctx, src, true); err != nil {
				b.Fatal(err)
			}
		}
	}
}

func TestPlanBMetricsWarmCacheResetAndBoundary(t *testing.T) {
	// Boundary consistency against SPEC-MYGO.md §8 (> 5%-8%).
	boundaryCases := []struct {
		rate        float64
		wantStatus  string
		thresh      float64
		wantTrigger bool
	}{
		{0.05, PlanBStatusBelow, PlanBTierSourcePillThresholdLow, false},
		{0.0501, PlanBStatusWatchBand, PlanBTierSourcePillThresholdLow, true},
		{0.08, PlanBStatusWatchBand, PlanBTierSourcePillThresholdHigh, false},
		{0.0801, PlanBStatusTriggered, PlanBTierSourcePillThresholdHigh, true},
	}
	for _, bc := range boundaryCases {
		if got := ClassifyPlanBStatus(bc.rate); got != bc.wantStatus {
			t.Fatalf("ClassifyPlanBStatus(%.4f) = %q, want %q", bc.rate, got, bc.wantStatus)
		}
		snap := MetricsSnapshot{
			TotalMathRenders:             1,
			TierDirectCalls:              1,
			TierSourcePillRateValidCalls: bc.rate,
		}
		if got := snap.PlanBTriggered(bc.thresh); got != bc.wantTrigger {
			t.Fatalf("PlanBTriggered(rate=%.4f, thresh=%.2f) = %v, want %v", bc.rate, bc.thresh, got, bc.wantTrigger)
		}
	}

	ctx := context.Background()

	// 1. Warm cache: 49 cached Tier0 hits + 1 uncached Tier2 (2% valid Tier2 calls -> below_threshold).
	svc1, err := NewEngineService()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = svc1.Close() }()
	for i := 0; i < 49; i++ {
		if _, err := svc1.RenderMath(ctx, MathRequest{LaTeX: fmt.Sprintf(`x + %d`, i), Display: false}); err != nil {
			t.Fatal(err)
		}
	}
	svc1.ResetMetrics()
	for i := 0; i < 49; i++ {
		if _, err := svc1.RenderMath(ctx, MathRequest{LaTeX: fmt.Sprintf(`x + %d`, i), Display: false}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := svc1.RenderMath(ctx, MathRequest{LaTeX: `\ce{H2O}`, Display: true}); err != nil {
		t.Fatal(err)
	}
	m1 := svc1.Metrics()
	if m1.PlanBStatus != PlanBStatusBelow || m1.PlanBTriggered(PlanBTierSourcePillThresholdLow) {
		t.Fatalf("warm 2%% Tier2 inverted: %+v", m1)
	}

	// 2. Warm cache: 10 cached Tier2 hits + 1 uncached Tier0 (90.9% valid Tier2 calls -> triggered).
	svc2, err := NewEngineService()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = svc2.Close() }()
	for i := 0; i < 10; i++ {
		if _, err := svc2.RenderMath(ctx, MathRequest{LaTeX: fmt.Sprintf(`\ce{H%dO}`, i+1), Display: true}); err != nil {
			t.Fatal(err)
		}
	}
	svc2.ResetMetrics()
	for i := 0; i < 10; i++ {
		if _, err := svc2.RenderMath(ctx, MathRequest{LaTeX: fmt.Sprintf(`\ce{H%dO}`, i+1), Display: true}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := svc2.RenderMath(ctx, MathRequest{LaTeX: `y + 1`, Display: false}); err != nil {
		t.Fatal(err)
	}
	m2 := svc2.Metrics()
	if m2.PlanBStatus != PlanBStatusTriggered || !m2.PlanBTriggered(PlanBTierSourcePillThresholdHigh) {
		t.Fatalf("warm 90.9%% Tier2 inverted: %+v", m2)
	}

	// 3. Warm cache: 100 cached Tier2 hits + 1 uncached Tier3 syntax error (100% valid Tier2 calls -> triggered).
	svc3, err := NewEngineService()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = svc3.Close() }()
	for i := 0; i < 20; i++ {
		if _, err := svc3.RenderMath(ctx, MathRequest{LaTeX: fmt.Sprintf(`\ce{N%d}`, i+1), Display: true}); err != nil {
			t.Fatal(err)
		}
	}
	svc3.ResetMetrics()
	for i := 0; i < 100; i++ {
		if _, err := svc3.RenderMath(ctx, MathRequest{LaTeX: fmt.Sprintf(`\ce{N%d}`, (i%20)+1), Display: true}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := svc3.RenderMath(ctx, MathRequest{LaTeX: `\frac{1}{`, Display: false}); err != nil {
		t.Fatal(err)
	}
	m3 := svc3.Metrics()
	if m3.PlanBStatus != PlanBStatusTriggered || !m3.PlanBTriggered(PlanBTierSourcePillThresholdHigh) {
		t.Fatalf("warm 100%% valid Tier2 with cold error inverted: %+v", m3)
	}
}

func BenchmarkSoak200KB_RenderCorpusWarm(b *testing.B) {
	svc, err := NewEngineService()
	if err != nil {
		b.Fatal(err)
	}
	defer func() { _ = svc.Close() }()

	doc := GenerateDenseSoakMarkdown(DefaultSoakDocConfig())
	ctx := context.Background()
	for _, req := range doc.FormulaRequests {
		if _, err := svc.RenderMath(ctx, req); err != nil {
			b.Fatal(err)
		}
	}
	for _, src := range doc.MermaidSources {
		if _, err := svc.RenderMermaid(ctx, src, true); err != nil {
			b.Fatal(err)
		}
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		for _, req := range doc.FormulaRequests {
			if _, err := svc.RenderMath(ctx, req); err != nil {
				b.Fatal(err)
			}
		}
		for _, src := range doc.MermaidSources {
			if _, err := svc.RenderMermaid(ctx, src, true); err != nil {
				b.Fatal(err)
			}
		}
	}
}

