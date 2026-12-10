//go:build math_sobek_planb

package render

import (
	"context"
	"errors"
)

// ErrPlanBNotProvisioned indicates the optional sobek + MathJax bundle is not linked yet.
// Plan B activates only when SPEC-MYGO.md section 8 thresholds are met (>5-8% TierSourcePill rate).
var ErrPlanBNotProvisioned = errors.New("math_sobek_planb engine slot is reserved and not provisioned in v1")

type planBMathEngine struct{}

func newPlanBMathEngine() (*planBMathEngine, error) {
	return nil, ErrPlanBNotProvisioned
}

func (p *planBMathEngine) RenderMath(ctx context.Context, req MathRequest) (*MathArtifact, error) {
	return nil, ErrPlanBNotProvisioned
}

func (p *planBMathEngine) Close() error {
	return nil
}
