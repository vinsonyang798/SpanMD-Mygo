package render

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
)

func TestRenderEngine_InterfaceAndLifecycle(t *testing.T) {
	svc, err := NewEngineService()
	if err != nil {
		t.Fatalf("NewEngineService: %v", err)
	}
	var eng RenderEngine = svc

	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := eng.RenderMath(canceledCtx, MathRequest{LaTeX: `E = mc^2`}); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled RenderMath err=%v, want context.Canceled", err)
	}
	if _, err := eng.RenderMermaid(canceledCtx, "flowchart LR\n  A-->B", true); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled RenderMermaid err=%v, want context.Canceled", err)
	}

	if err := eng.Close(); err != nil {
		t.Fatalf("first Close: %v", err)
	}
	if err := eng.Close(); err != nil {
		t.Fatalf("idempotent second Close: %v", err)
	}

	ctx := context.Background()
	if _, err := eng.RenderMath(ctx, MathRequest{LaTeX: `E = mc^2`}); !errors.Is(err, ErrEngineClosed) {
		t.Fatalf("post-close RenderMath err=%v, want ErrEngineClosed", err)
	}
	if _, err := eng.RenderMermaid(ctx, "flowchart LR\n  A-->B", true); !errors.Is(err, ErrEngineClosed) {
		t.Fatalf("post-close RenderMermaid err=%v, want ErrEngineClosed", err)
	}
}

func TestByteLRU_EvictionAt512(t *testing.T) {
	svc, err := NewEngineService()
	if err != nil {
		t.Fatalf("NewEngineService: %v", err)
	}
	defer svc.Close()
	if svc.Stats().MathCap != DefaultMathCacheCapacity {
		t.Fatalf("MathCap=%d, want %d", svc.Stats().MathCap, DefaultMathCacheCapacity)
	}

	ctx := context.Background()
	for i := 0; i < DefaultMathCacheCapacity; i++ {
		tex := fmt.Sprintf(`x + %d`, i)
		art, err := svc.RenderMath(ctx, MathRequest{LaTeX: tex, Display: false})
		if err != nil {
			t.Fatalf("seed %d: %v", i, err)
		}
		if art.CacheHit {
			t.Fatalf("seed %d unexpectedly hit cache", i)
		}
	}
	if got := svc.Stats().MathEntries; got != DefaultMathCacheCapacity {
		t.Fatalf("MathEntries=%d after filling cache, want %d", got, DefaultMathCacheCapacity)
	}

	// Touch entry 0 so entry 1 becomes LRU victim.
	hit0, err := svc.RenderMath(ctx, MathRequest{LaTeX: `x + 0`, Display: false})
	if err != nil || !hit0.CacheHit {
		t.Fatalf("expected x+0 cache hit, got hit=%v err=%v", hit0.CacheHit, err)
	}

	// Insert the 513th formula; should evict x + 1 while retaining x + 0.
	miss512, err := svc.RenderMath(ctx, MathRequest{LaTeX: fmt.Sprintf(`x + %d`, DefaultMathCacheCapacity), Display: false})
	if err != nil || miss512.CacheHit {
		t.Fatalf("expected x+512 cache miss, got hit=%v err=%v", miss512.CacheHit, err)
	}
	if got := svc.Stats().MathEntries; got != DefaultMathCacheCapacity {
		t.Fatalf("MathEntries=%d after eviction, want bounded %d", got, DefaultMathCacheCapacity)
	}

	stillHit0, err := svc.RenderMath(ctx, MathRequest{LaTeX: `x + 0`, Display: false})
	if err != nil || !stillHit0.CacheHit {
		t.Fatalf("x+0 should have stayed cached after MRU promotion, got hit=%v err=%v", stillHit0.CacheHit, err)
	}
	evicted1, err := svc.RenderMath(ctx, MathRequest{LaTeX: `x + 1`, Display: false})
	if err != nil || evicted1.CacheHit {
		t.Fatalf("x+1 should have been evicted as LRU victim, got hit=%v err=%v", evicted1.CacheHit, err)
	}
}

func TestEngineService_CachingAndEpochIsolation(t *testing.T) {
	svc, err := NewEngineService()
	if err != nil {
		t.Fatalf("NewEngineService: %v", err)
	}
	defer svc.Close()
	ctx := context.Background()

	// Offline / epoch=0 hit path & caller slice mutation isolation.
	m1, err := svc.RenderMath(ctx, MathRequest{LaTeX: `\text{速度 } v = \frac{s}{t}`, Display: true})
	if err != nil || m1.CacheHit || !m1.HasTextElement {
		t.Fatalf("first RenderMath unexpected: hit=%v text=%v err=%v", m1.CacheHit, m1.HasTextElement, err)
	}
	origSVG := string(m1.SVG)
	m1.SVG[0] = 'X'

	m2, err := svc.RenderMath(ctx, MathRequest{LaTeX: `\text{速度 } v = \frac{s}{t}`, Display: true})
	if err != nil || !m2.CacheHit {
		t.Fatalf("second RenderMath expected CacheHit=true, got hit=%v err=%v", m2.CacheHit, err)
	}
	if string(m2.SVG) != origSVG {
		t.Fatalf("cached SVG mutated when caller modified returned slice")
	}

	// MeasureEpoch != 0 isolates cache entries by shaper epoch; ad-hoc MeasureText with epoch=0 bypasses cache.
	adHoc := func(s string, bold, italic, mono bool) (float64, bool) { return 2.2, true }
	adhoc1, err := svc.RenderMath(ctx, MathRequest{LaTeX: `\text{速度 } v`, Display: false, MeasureText: adHoc})
	if err != nil || adhoc1.CacheHit {
		t.Fatalf("ad-hoc MeasureText should miss, got hit=%v err=%v", adhoc1.CacheHit, err)
	}
	adhoc2, err := svc.RenderMath(ctx, MathRequest{LaTeX: `\text{速度 } v`, Display: false, MeasureText: adHoc})
	if err != nil || adhoc2.CacheHit {
		t.Fatalf("ad-hoc MeasureText (epoch=0) should bypass cache, got hit=%v err=%v", adhoc2.CacheHit, err)
	}

	ep1Miss, err := svc.RenderMath(ctx, MathRequest{LaTeX: `\text{速度 } v`, Display: false, MeasureText: adHoc, MeasureEpoch: 1})
	if err != nil || ep1Miss.CacheHit {
		t.Fatalf("epoch=1 first call should miss, got hit=%v err=%v", ep1Miss.CacheHit, err)
	}
	ep1Hit, err := svc.RenderMath(ctx, MathRequest{LaTeX: `\text{速度 } v`, Display: false, MeasureText: adHoc, MeasureEpoch: 1})
	if err != nil || !ep1Hit.CacheHit {
		t.Fatalf("epoch=1 second call should hit, got hit=%v err=%v", ep1Hit.CacheHit, err)
	}
	ep2Miss, err := svc.RenderMath(ctx, MathRequest{LaTeX: `\text{速度 } v`, Display: false, MeasureText: adHoc, MeasureEpoch: 2})
	if err != nil || ep2Miss.CacheHit {
		t.Fatalf("epoch=2 should not collide with epoch=1, got hit=%v err=%v", ep2Miss.CacheHit, err)
	}

	// Mermaid caches separately for dark vs light.
	diaSrc := "flowchart LR\n  A --> B\n"
	if _, err := svc.RenderMermaid(ctx, diaSrc, true); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.RenderMermaid(ctx, diaSrc, true); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.RenderMermaid(ctx, diaSrc, false); err != nil {
		t.Fatal(err)
	}
	st := svc.Stats()
	if st.MermaidHits != 1 || st.MermaidMisses != 2 || st.MermaidEntries != 2 {
		t.Fatalf("unexpected Mermaid cache stats: %+v", st)
	}

	svc.ClearCache()
	st = svc.Stats()
	if st.MathEntries != 0 || st.MermaidEntries != 0 {
		t.Fatalf("ClearCache left entries behind: %+v", st)
	}
}

func TestEngineService_ConcurrentRace(t *testing.T) {
	svc, err := NewEngineService(WithMathCacheCapacity(16), WithMermaidCacheCapacity(16))
	if err != nil {
		t.Fatalf("NewEngineService: %v", err)
	}
	defer svc.Close()

	ctx := context.Background()
	mathInputs := []MathRequest{
		{LaTeX: `E = mc^2`, Display: false},
		{LaTeX: `\text{速度 } v = \frac{s}{t} \tag{1}`, Display: true},
		{LaTeX: `\textcolor{#ff6b6b}{\text{重点}} + x`, Display: true},
		{LaTeX: `\ce{CO2 + H2O}`, Display: true},
		{LaTeX: `\frac{1}{`, Display: true},
	}
	mermaidCases := phaseG1MermaidCorpus()

	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < 16; i++ {
				mr := mathInputs[(id+i)%len(mathInputs)]
				if _, err := svc.RenderMath(ctx, mr); err != nil {
					t.Errorf("concurrent RenderMath error: %v", err)
					return
				}
				mc := mermaidCases[(id+i)%len(mermaidCases)]
				if _, err := svc.RenderMermaid(ctx, mc.src, (id+i)%2 == 0); err != nil {
					t.Errorf("concurrent RenderMermaid error: %v", err)
					return
				}
				if _, err := svc.RenderMermaid(ctx, "invalid %%%", true); err != nil {
					t.Errorf("concurrent invalid Mermaid error: %v", err)
					return
				}
			}
		}(g)
	}
	wg.Wait()
}

func BenchmarkRender_CacheHit(b *testing.B) {
	svc, err := NewEngineService()
	if err != nil {
		b.Fatal(err)
	}
	defer svc.Close()

	ctx := context.Background()
	req := MathRequest{LaTeX: `\text{速度 } v = \frac{s}{t}`, Display: true}
	if _, err := svc.RenderMath(ctx, req); err != nil {
		b.Fatal(err)
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		art, err := svc.RenderMath(ctx, req)
		if err != nil || !art.CacheHit || len(art.SVG) == 0 {
			b.Fatalf("expected cache hit, got hit=%v len=%d err=%v", art.CacheHit, len(art.SVG), err)
		}
	}
}
