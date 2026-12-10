package render

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"time"
)

const (
	DefaultMathCacheCapacity    = 512
	DefaultMermaidCacheCapacity = 128
)

var ErrEngineClosed = errors.New("render engine closed")

type engineConfig struct {
	mathCacheCap    int
	mermaidCacheCap int
}

// EngineOption configures EngineService construction.
type EngineOption func(*engineConfig)

// WithMathCacheCapacity overrides the bounded math LRU capacity (<= 0 disables caching).
func WithMathCacheCapacity(n int) EngineOption {
	return func(c *engineConfig) {
		c.mathCacheCap = n
	}
}

// WithMermaidCacheCapacity overrides the bounded Mermaid LRU capacity (<= 0 disables caching).
func WithMermaidCacheCapacity(n int) EngineOption {
	return func(c *engineConfig) {
		c.mermaidCacheCap = n
	}
}

// EngineStats exposes bounded cache capacities and hit/miss counters for telemetry and tests.
type EngineStats struct {
	MathEntries    int
	MathCap        int
	MathHits       uint64
	MathMisses     uint64
	MermaidEntries int
	MermaidCap     int
	MermaidHits    uint64
	MermaidMisses  uint64
}

// EngineService is the unified RenderEngine composing MathRenderer, MermaidRenderer,
// and bounded byte-slice LRU caches while hiding third-party library types.
type EngineService struct {
	math         *MathRenderer
	mermaid      *MermaidRenderer
	mathCache    *byteLRU[mathCacheKey, MathArtifact]
	mermaidCache *byteLRU[mermaidCacheKey, DiagramArtifact]

	metrics       tierMetrics
	mathHits      atomic.Uint64
	mathMisses    atomic.Uint64
	mermaidHits   atomic.Uint64
	mermaidMisses atomic.Uint64
	closeMu       sync.RWMutex
	closed        atomic.Bool
}

var (
	_ RenderEngine    = (*EngineService)(nil)
	_ MetricsProvider = (*EngineService)(nil)
)

// NewEngineService constructs the v1 pure-Go RenderEngine with bounded caches (512 math, 128 Mermaid by default).
func NewEngineService(opts ...EngineOption) (*EngineService, error) {
	cfg := engineConfig{
		mathCacheCap:    DefaultMathCacheCapacity,
		mermaidCacheCap: DefaultMermaidCacheCapacity,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}

	mr, err := NewMathRenderer()
	if err != nil {
		return nil, err
	}
	return &EngineService{
		math:         mr,
		mermaid:      NewMermaidRenderer(),
		mathCache:    newByteLRU[mathCacheKey, MathArtifact](cfg.mathCacheCap),
		mermaidCache: newByteLRU[mermaidCacheKey, DiagramArtifact](cfg.mermaidCacheCap),
	}, nil
}

// RenderMath compiles or retrieves a cached MathArtifact across all 4 tiers.
func (s *EngineService) RenderMath(ctx context.Context, req MathRequest) (*MathArtifact, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if s.closed.Load() {
		return nil, ErrEngineClosed
	}

	start := time.Now()
	hasMeasurer := req.MeasureText != nil
	cacheable := s.mathCache != nil && (!hasMeasurer || req.MeasureEpoch != 0)
	var key mathCacheKey
	if cacheable {
		effectiveEpoch := req.MeasureEpoch
		if !hasMeasurer {
			effectiveEpoch = 0
		}
		key = mathCacheKey{
			hash:         sha256String(req.LaTeX),
			display:      req.Display,
			measureEpoch: effectiveEpoch,
			hasMeasurer:  hasMeasurer,
		}
		if cached, ok := s.mathCache.Get(key); ok {
			s.mathHits.Add(1)
			s.metrics.record(cached.Tier, cached.Reason, false)
			cp := cloneMathArtifact(&cached)
			cp.CacheHit = true
			cp.Duration = time.Since(start)
			return &cp, nil
		}
	}

	s.mathMisses.Add(1)
	art, err := s.math.RenderUncached(ctx, req)
	if err != nil {
		return nil, err
	}
	s.metrics.record(art.Tier, art.Reason, true)
	if cacheable {
		s.closeMu.RLock()
		if !s.closed.Load() {
			s.mathCache.Put(key, cloneMathArtifact(art))
		}
		s.closeMu.RUnlock()
	}
	return art, nil
}

// RenderMermaid compiles or retrieves a cached DiagramArtifact for Mermaid source.
func (s *EngineService) RenderMermaid(ctx context.Context, src string, dark bool) (*DiagramArtifact, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if s.closed.Load() {
		return nil, ErrEngineClosed
	}

	start := time.Now()
	var key mermaidCacheKey
	if s.mermaidCache != nil {
		key = mermaidCacheKey{
			hash: sha256String(src),
			dark: dark,
		}
		if cached, ok := s.mermaidCache.Get(key); ok {
			s.mermaidHits.Add(1)
			cp := cloneDiagramArtifact(&cached)
			cp.Duration = time.Since(start)
			return &cp, nil
		}
	}

	s.mermaidMisses.Add(1)
	art, err := s.mermaid.RenderUncached(ctx, src, dark)
	if err != nil {
		return nil, err
	}
	if s.mermaidCache != nil {
		s.closeMu.RLock()
		if !s.closed.Load() {
			s.mermaidCache.Put(key, cloneDiagramArtifact(art))
		}
		s.closeMu.RUnlock()
	}
	return art, nil
}

// ClearCache clears both math and Mermaid bounded LRU caches.
func (s *EngineService) ClearCache() {
	s.mathCache.Clear()
	s.mermaidCache.Clear()
}

// Stats returns a point-in-time snapshot of cache occupancy and hit/miss counters.
func (s *EngineService) Stats() EngineStats {
	return EngineStats{
		MathEntries:    s.mathCache.Len(),
		MathCap:        s.mathCache.Cap(),
		MathHits:       s.mathHits.Load(),
		MathMisses:     s.mathMisses.Load(),
		MermaidEntries: s.mermaidCache.Len(),
		MermaidCap:     s.mermaidCache.Cap(),
		MermaidHits:    s.mermaidHits.Load(),
		MermaidMisses:  s.mermaidMisses.Load(),
	}
}

// Metrics returns an immutable snapshot of per-tier math telemetry and Plan B evaluation state.
func (s *EngineService) Metrics() MetricsSnapshot {
	return s.metrics.snapshot()
}

// ResetMetrics resets all per-tier math telemetry counters to zero.
func (s *EngineService) ResetMetrics() {
	s.metrics.reset()
}

// Close releases cached SVG buffers and rejects subsequent render calls with ErrEngineClosed.
func (s *EngineService) Close() error {
	s.closeMu.Lock()
	defer s.closeMu.Unlock()
	if s.closed.Swap(true) {
		return nil
	}
	s.ClearCache()
	return nil
}
