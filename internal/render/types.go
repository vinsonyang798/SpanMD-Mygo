package render

import (
	"context"
	"time"
)

type Tier uint8

const (
	TierDirect Tier = iota
	TierDegradeRender
	TierSourcePill
	TierErrorCard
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

type PrecheckResult struct {
	Tier   Tier
	Reason PrecheckReason
}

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

type MathRequest struct {
	LaTeX        string
	Display      bool
	FontSizePx   float32
	MeasureText  TextMeasureFunc
	MeasureEpoch uint64 // 0 = offline EAW estimator (or uncached ad-hoc MeasureText); >=1 = UI font/DPI epoch for cache key isolation
}

type MathMetrics struct {
	WidthEm   float64
	AscentEm  float64
	DescentEm float64
	Display   bool
}

type MathArtifact struct {
	Tier           Tier
	Reason         PrecheckReason
	Method         RenderMethod
	SVG            []byte // Populated for TierDirect and TierDegradeRender.
	HasTextElement bool
	RowTags        []string
	DegradeNotes   []string
	Metrics        MathMetrics
	RawLaTeX       string
	ErrorCode      string
	ErrorDetail    string
	Duration       time.Duration
	CacheHit       bool
}

type DiagramArtifact struct {
	SVG        []byte
	WidthPx    float32
	HeightPx   float32
	IsFallback bool
	ErrorMsg   string
	Duration   time.Duration
}

type RenderEngine interface {
	RenderMath(ctx context.Context, req MathRequest) (*MathArtifact, error)
	RenderMermaid(ctx context.Context, src string, dark bool) (*DiagramArtifact, error)
	Close() error
}
