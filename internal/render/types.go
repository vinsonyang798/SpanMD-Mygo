package render

import (
	"context"
	"time"
)

// Tier classifies how a LaTeX math input is rendered without a JS VM or Wasm runtime.
type Tier uint8

const (
	TierDirect        Tier = iota // Tier 0: native gomathgo direct render
	TierDegradeRender             // Tier 1: stateless rewrite / CJK slot <text> injection / \tag extraction
	TierSourcePill                // Tier 2: domain DSL (\ce, \pu, tikz) or capability fallback pill
	TierErrorCard                 // Tier 3: structural syntax error diagnostic card
)

func (t Tier) String() string {
	switch t {
	case TierDirect:
		return "TierDirect"
	case TierDegradeRender:
		return "TierDegradeRender"
	case TierSourcePill:
		return "TierSourcePill"
	case TierErrorCard:
		return "TierErrorCard"
	default:
		return "TierUnknown"
	}
}

// PrecheckReason identifies the deterministic precheck flags detected for a formula.
type PrecheckReason uint16

const (
	ReasonNone             PrecheckReason = 0
	ReasonNonASCII         PrecheckReason = 1 << 0
	ReasonTag              PrecheckReason = 1 << 1
	ReasonUnsupportedColor PrecheckReason = 1 << 2
	ReasonWrapperMacro     PrecheckReason = 1 << 3
	ReasonSemanticDSL      PrecheckReason = 1 << 4
	ReasonEmptyInput       PrecheckReason = 1 << 5
)

func (r PrecheckReason) String() string {
	if r == ReasonNone {
		return "none"
	}
	var parts []string
	if r&ReasonSemanticDSL != 0 {
		parts = append(parts, "semantic-dsl")
	}
	if r&ReasonNonASCII != 0 {
		parts = append(parts, "non-ascii")
	}
	if r&ReasonTag != 0 {
		parts = append(parts, "tag/label")
	}
	if r&ReasonUnsupportedColor != 0 {
		parts = append(parts, "unsupported-color")
	}
	if r&ReasonWrapperMacro != 0 {
		parts = append(parts, "wrapper-macro")
	}
	if r&ReasonEmptyInput != 0 {
		parts = append(parts, "empty")
	}
	out := parts[0]
	for i := 1; i < len(parts); i++ {
		out += "+" + parts[i]
	}
	return out
}

// PrecheckResult holds the tier and trigger flags chosen by Precheck.
type PrecheckResult struct {
	Tier   Tier
	Reason PrecheckReason
}

// RenderMethod identifies the concrete rendering strategy used for a MathArtifact.
type RenderMethod string

const (
	MethodGoMathGoDirect  RenderMethod = "gomathgo-direct"
	MethodGoMathGoSlotSVG RenderMethod = "gomathgo+cjk-slot-text"
	MethodGoMathGoRewrite RenderMethod = "gomathgo+macro-rewrite"
	MethodSourcePill      RenderMethod = "degrade-source-pill"
	MethodErrorCard       RenderMethod = "degrade-error-card"
	MethodPlanBSobek      RenderMethod = "mathjax-sobek-purego" // Reserved under //go:build math_sobek_planb
)

// TextMeasureFunc measures UTF-8 slot width in em units via the host UI shaper.
// When nil (offline tests or async warmup), estimation falls back to EAW tables.
type TextMeasureFunc func(text string, bold, italic, mono bool) (widthEm float64, ok bool)

// MathRequest specifies inputs for rendering a single LaTeX formula.
type MathRequest struct {
	LaTeX        string
	Display      bool
	FontSizePx   float32
	MeasureText  TextMeasureFunc
	MeasureEpoch uint64 // 0 = offline EAW estimator (or uncached ad-hoc MeasureText); >=1 = UI font/DPI epoch for cache key isolation
}

// MathMetrics carries em-scaled layout dimensions around the mathematical baseline.
type MathMetrics struct {
	WidthEm  float64
	HeightEm float64 // Ascent above baseline
	DepthEm  float64 // Descent below baseline
	Display  bool
}

// MathArtifact is the pointer-free value-semantic output of RenderMath.
type MathArtifact struct {
	Tier           Tier
	Reason         PrecheckReason
	Method         RenderMethod
	SVG            []byte // Populated for TierDirect and TierDegradeRender.
	HasTextElement bool   // When true (e.g. CJK <text> slots), caller MUST avoid ui.Icon / Painter.Icon (Invariant I6).
	RowTags        []string
	DegradeNotes   []string
	Metrics        MathMetrics
	RawLaTeX       string
	ErrorCode      string
	ErrorDetail    string
	Duration       time.Duration
	CacheHit       bool
}

// DiagramArtifact is the rendered output of RenderMermaid.
type DiagramArtifact struct {
	SVG        []byte
	WidthPx    float32
	HeightPx   float32
	IsFallback bool
	ErrorMsg   string
	Duration   time.Duration
}

// RenderEngine isolates third-party math and diagram libraries behind byte/value outputs.
type RenderEngine interface {
	RenderMath(ctx context.Context, req MathRequest) (*MathArtifact, error)
	RenderMermaid(ctx context.Context, src string, dark bool) (*DiagramArtifact, error)
	Close() error
}
