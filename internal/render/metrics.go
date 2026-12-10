package render

import (
	"context"
	"fmt"
	"strings"
	"sync/atomic"
)

const (
	// PlanBTierSourcePillThresholdLow is the lower boundary of SPEC-MYGO.md §8 watch band (5%).
	PlanBTierSourcePillThresholdLow = 0.05
	// PlanBTierSourcePillThresholdHigh is the upper boundary triggering Plan B evaluation (8%).
	PlanBTierSourcePillThresholdHigh = 0.08

	PlanBStatusBelow     = "below_threshold"
	PlanBStatusWatchBand = "watch_band"
	PlanBStatusTriggered = "triggered"
)

// ClassifyPlanBStatus maps a TierSourcePill ratio against SPEC-MYGO.md §8 thresholds (> 5%–8%).
func ClassifyPlanBStatus(rate float64) string {
	switch {
	case rate > PlanBTierSourcePillThresholdHigh:
		return PlanBStatusTriggered
	case rate > PlanBTierSourcePillThresholdLow:
		return PlanBStatusWatchBand
	default:
		return PlanBStatusBelow
	}
}

// MetricsSnapshot captures immutable lock-free counters for 4-tier math degradation
// and SPEC-MYGO.md §8 Plan B (sobek + MathJax) threshold evaluation.
type MetricsSnapshot struct {
	TierDirectCalls        uint64 `json:"tier_direct_calls"`
	TierDegradeRenderCalls uint64 `json:"tier_degrade_render_calls"`
	TierSourcePillCalls    uint64 `json:"tier_source_pill_calls"`
	TierErrorCardCalls     uint64 `json:"tier_error_card_calls"`
	TotalMathRenders       uint64 `json:"total_math_renders"`

	TierDirectUncached        uint64 `json:"tier_direct_uncached"`
	TierDegradeRenderUncached uint64 `json:"tier_degrade_render_uncached"`
	TierSourcePillUncached    uint64 `json:"tier_source_pill_uncached"`
	TierErrorCardUncached     uint64 `json:"tier_error_card_uncached"`
	TotalUncachedMathRenders  uint64 `json:"total_uncached_math_renders"`

	SourcePillDSLCalls         uint64 `json:"source_pill_dsl_calls"`
	SourcePillFallbackCalls    uint64 `json:"source_pill_fallback_calls"`
	SourcePillDSLUncached      uint64 `json:"source_pill_dsl_uncached"`
	SourcePillFallbackUncached uint64 `json:"source_pill_fallback_uncached"`

	// Valid rates exclude TierErrorCard (syntax errors in user input) per SPEC-MYGO.md §8.
	TierSourcePillRateValidCalls    float64 `json:"tier_source_pill_rate_valid_calls"`
	TierSourcePillRateAllCalls      float64 `json:"tier_source_pill_rate_all_calls"`
	TierSourcePillRateValidUncached float64 `json:"tier_source_pill_rate_valid_uncached"`
	TierSourcePillRateAllUncached   float64 `json:"tier_source_pill_rate_all_uncached"`

	PlanBThresholdLow  float64 `json:"plan_b_threshold_low"`
	PlanBThresholdHigh float64 `json:"plan_b_threshold_high"`
	PlanBStatus        string  `json:"plan_b_status"`
}

// SumCalls returns the sum of all per-tier call counters.
func (s MetricsSnapshot) SumCalls() uint64 {
	return s.TierDirectCalls + s.TierDegradeRenderCalls + s.TierSourcePillCalls + s.TierErrorCardCalls
}

// SumUncached returns the sum of all per-tier cache-miss compilation counters.
func (s MetricsSnapshot) SumUncached() uint64 {
	return s.TierDirectUncached + s.TierDegradeRenderUncached + s.TierSourcePillUncached + s.TierErrorCardUncached
}

// PlanBTriggered reports whether the effective valid-formula TierSourcePill ratio exceeds threshold.
func (s MetricsSnapshot) PlanBTriggered(threshold float64) bool {
	return s.effectiveValidRate() > threshold
}

func (s MetricsSnapshot) effectiveValidRate() float64 {
	if s.TierDirectCalls+s.TierDegradeRenderCalls+s.TierSourcePillCalls > 0 {
		return s.TierSourcePillRateValidCalls
	}
	if s.TierDirectUncached+s.TierDegradeRenderUncached+s.TierSourcePillUncached > 0 {
		return s.TierSourcePillRateValidUncached
	}
	return s.TierSourcePillRateValidCalls
}

// MetricsProvider is an optional interface exposed by EngineService for live telemetry queries.
type MetricsProvider interface {
	Metrics() MetricsSnapshot
	Stats() EngineStats
}

type tierMetrics struct {
	calls                      [4]atomic.Uint64
	uncached                   [4]atomic.Uint64
	sourcePillDSLCalls         atomic.Uint64
	sourcePillFallbackCalls    atomic.Uint64
	sourcePillDSLUncached      atomic.Uint64
	sourcePillFallbackUncached atomic.Uint64
}

func (m *tierMetrics) record(tier Tier, reason PrecheckReason, uncached bool) {
	if int(tier) >= len(m.calls) {
		return
	}
	m.calls[tier].Add(1)
	if tier == TierSourcePill {
		if reason&ReasonSemanticDSL != 0 {
			m.sourcePillDSLCalls.Add(1)
		} else {
			m.sourcePillFallbackCalls.Add(1)
		}
	}
	if uncached {
		m.uncached[tier].Add(1)
		if tier == TierSourcePill {
			if reason&ReasonSemanticDSL != 0 {
				m.sourcePillDSLUncached.Add(1)
			} else {
				m.sourcePillFallbackUncached.Add(1)
			}
		}
	}
}

func (m *tierMetrics) reset() {
	for i := range m.calls {
		m.calls[i].Store(0)
		m.uncached[i].Store(0)
	}
	m.sourcePillDSLCalls.Store(0)
	m.sourcePillFallbackCalls.Store(0)
	m.sourcePillDSLUncached.Store(0)
	m.sourcePillFallbackUncached.Store(0)
}

func (m *tierMetrics) snapshot() MetricsSnapshot {
	c0 := m.calls[TierDirect].Load()
	c1 := m.calls[TierDegradeRender].Load()
	c2 := m.calls[TierSourcePill].Load()
	c3 := m.calls[TierErrorCard].Load()
	cTotal := c0 + c1 + c2 + c3

	u0 := m.uncached[TierDirect].Load()
	u1 := m.uncached[TierDegradeRender].Load()
	u2 := m.uncached[TierSourcePill].Load()
	u3 := m.uncached[TierErrorCard].Load()
	uTotal := u0 + u1 + u2 + u3

	var validRateCalls, allRateCalls float64
	if validCalls := c0 + c1 + c2; validCalls > 0 {
		validRateCalls = float64(c2) / float64(validCalls)
	}
	if cTotal > 0 {
		allRateCalls = float64(c2) / float64(cTotal)
	}

	var validRateUncached, allRateUncached float64
	if validUncached := u0 + u1 + u2; validUncached > 0 {
		validRateUncached = float64(u2) / float64(validUncached)
	}
	if uTotal > 0 {
		allRateUncached = float64(u2) / float64(uTotal)
	}

	effRate := validRateCalls
	if c0+c1+c2 == 0 && u0+u1+u2 > 0 {
		effRate = validRateUncached
	}

	return MetricsSnapshot{
		TierDirectCalls:                 c0,
		TierDegradeRenderCalls:          c1,
		TierSourcePillCalls:             c2,
		TierErrorCardCalls:              c3,
		TotalMathRenders:                cTotal,
		TierDirectUncached:              u0,
		TierDegradeRenderUncached:       u1,
		TierSourcePillUncached:          u2,
		TierErrorCardUncached:           u3,
		TotalUncachedMathRenders:        uTotal,
		SourcePillDSLCalls:              m.sourcePillDSLCalls.Load(),
		SourcePillFallbackCalls:         m.sourcePillFallbackCalls.Load(),
		SourcePillDSLUncached:           m.sourcePillDSLUncached.Load(),
		SourcePillFallbackUncached:      m.sourcePillFallbackUncached.Load(),
		TierSourcePillRateValidCalls:    validRateCalls,
		TierSourcePillRateAllCalls:      allRateCalls,
		TierSourcePillRateValidUncached: validRateUncached,
		TierSourcePillRateAllUncached:   allRateUncached,
		PlanBThresholdLow:               PlanBTierSourcePillThresholdLow,
		PlanBThresholdHigh:              PlanBTierSourcePillThresholdHigh,
		PlanBStatus:                     ClassifyPlanBStatus(effRate),
	}
}

// EvaluateFormulaCorpus executes reqs against eng and summarizes exact per-corpus Tier 0/1/2/3 metrics.
func EvaluateFormulaCorpus(ctx context.Context, eng RenderEngine, reqs []MathRequest) (MetricsSnapshot, error) {
	if eng == nil {
		return MetricsSnapshot{}, fmt.Errorf("render engine is nil")
	}
	var m tierMetrics
	for _, req := range reqs {
		art, err := eng.RenderMath(ctx, req)
		if err != nil {
			return MetricsSnapshot{}, err
		}
		m.record(art.Tier, art.Reason, !art.CacheHit)
	}
	return m.snapshot(), nil
}

// SoakDocConfig parameterizes deterministic 200 KB+ dense document generation.
type SoakDocConfig struct {
	TargetBytes     int `json:"target_bytes"`
	Sections        int `json:"sections"`
	MermaidCount    int `json:"mermaid_count"`
	SourcePillCount int `json:"source_pill_count"`
	ErrorCardCount  int `json:"error_card_count"`
}

// DefaultSoakDocConfig returns PR-15's default 200 KB+ dense soak configuration
// (~225 KB, 18 chapters / 55 headings, 18 tables, 144 formulas, 16 Mermaid diagrams).
func DefaultSoakDocConfig() SoakDocConfig {
	return SoakDocConfig{
		TargetBytes:     225 * 1024,
		Sections:        18,
		MermaidCount:    16,
		SourcePillCount: 6,
		ErrorCardCount:  2,
	}
}

func (c SoakDocConfig) normalize() SoakDocConfig {
	def := DefaultSoakDocConfig()
	if c.TargetBytes <= 0 {
		c.TargetBytes = def.TargetBytes
	}
	if c.Sections <= 0 {
		c.Sections = def.Sections
	}
	if c.MermaidCount <= 0 {
		c.MermaidCount = def.MermaidCount
	}
	if c.SourcePillCount <= 0 {
		c.SourcePillCount = def.SourcePillCount
	}
	if c.ErrorCardCount <= 0 {
		c.ErrorCardCount = def.ErrorCardCount
	}
	return c
}

// SoakDocument contains a generated 200 KB+ LF Markdown corpus alongside its ground-truth manifest.
type SoakDocument struct {
	Markdown           string        `json:"-"`
	ByteSize           int           `json:"byte_size"`
	HeadingCount       int           `json:"heading_count"`
	TableCount         int           `json:"table_count"`
	FormulaRequests    []MathRequest `json:"-"`
	MermaidSources     []string      `json:"-"`
	ExpectedTierCounts [4]int        `json:"expected_tier_counts"`
}

// GenerateDenseSoakMarkdown produces a deterministic LF-only 200 KB+ dense Markdown corpus
// combining headings, GFM tables, mixed Tier 0/1/2/3 math formulas, and 8-family Mermaid diagrams.
func GenerateDenseSoakMarkdown(cfg SoakDocConfig) SoakDocument {
	cfg = cfg.normalize()

	tier0Inline := makeSoakTier0Inline(44)
	tier0Display := makeSoakTier0Display(44)
	tier1Display := makeSoakTier1Display(48)
	tier2Display := makeSoakTier2Display(cfg.SourcePillCount)
	tier3Display := makeSoakTier3Display(cfg.ErrorCardCount)
	mermaids := makeSoakMermaidCorpus(cfg.MermaidCount)

	var expected [4]int
	expected[TierDirect] = len(tier0Inline) + len(tier0Display)
	expected[TierDegradeRender] = len(tier1Display)
	expected[TierSourcePill] = len(tier2Display)
	expected[TierErrorCard] = len(tier3Display)

	totalFormulas := len(tier0Inline) + len(tier0Display) + len(tier1Display) + len(tier2Display) + len(tier3Display)
	reqs := make([]MathRequest, 0, totalFormulas)
	for _, tex := range tier0Inline {
		reqs = append(reqs, MathRequest{LaTeX: tex, Display: false})
	}
	for _, tex := range tier0Display {
		reqs = append(reqs, MathRequest{LaTeX: tex, Display: true})
	}
	for _, tex := range tier1Display {
		reqs = append(reqs, MathRequest{LaTeX: tex, Display: true})
	}
	for _, tex := range tier2Display {
		reqs = append(reqs, MathRequest{LaTeX: tex, Display: true})
	}
	for _, tex := range tier3Display {
		reqs = append(reqs, MathRequest{LaTeX: tex, Display: true})
	}

	sectionBlocks := make([]string, cfg.Sections)
	headings := 1 // H1 title

	t0InIdx, t0DispIdx, t1Idx, t2Idx, t3Idx, mIdx := 0, 0, 0, 0, 0, 0
	for s := 0; s < cfg.Sections; s++ {
		var sb strings.Builder
		fmt.Fprintf(&sb, "## %d. 第 %d 章 渲染管线与内存稳态评估 (Chapter %d)\n\n", s+1, s+1, s+1)
		headings++

		// Prose with distinct Tier 0 inline formulas (no dollar-sign bleed in surrounding text).
		fmt.Fprintf(&sb, "本节验证 **纯 Go 渲染内核** 在 *200 KB+ 密集混排文档* 中的增量重排与缓存收敛表现，")
		inlineAdded := 0
		for t0InIdx < len(tier0Inline) && (s == cfg.Sections-1 || inlineAdded < (len(tier0Inline)-t0InIdx+(cfg.Sections-s-1))/(cfg.Sections-s)) {
			if inlineAdded > 0 {
				sb.WriteString("，以及")
			}
			fmt.Fprintf(&sb, "观测指标 $%s$", tier0Inline[t0InIdx])
			t0InIdx++
			inlineAdded++
		}
		sb.WriteString("，并在 `EngineService` 与 `RenderBridge` 之间保持零死锁与严格有界缓存。\n\n")

		fmt.Fprintf(&sb, "### %d.1 数学分级退化样本\n\n", s+1)
		headings++

		dispTake := (len(tier0Display) - t0DispIdx + (cfg.Sections - s - 1)) / (cfg.Sections - s)
		for k := 0; k < dispTake && t0DispIdx < len(tier0Display); k++ {
			fmt.Fprintf(&sb, "$$\n%s\n$$\n\n", tier0Display[t0DispIdx])
			t0DispIdx++
		}

		t1Take := (len(tier1Display) - t1Idx + (cfg.Sections - s - 1)) / (cfg.Sections - s)
		for k := 0; k < t1Take && t1Idx < len(tier1Display); k++ {
			fmt.Fprintf(&sb, "$$\n%s\n$$\n\n", tier1Display[t1Idx])
			t1Idx++
		}

		t2Take := (len(tier2Display) - t2Idx + (cfg.Sections - s - 1)) / (cfg.Sections - s)
		for k := 0; k < t2Take && t2Idx < len(tier2Display); k++ {
			fmt.Fprintf(&sb, "$$\n%s\n$$\n\n", tier2Display[t2Idx])
			t2Idx++
		}

		t3Take := (len(tier3Display) - t3Idx + (cfg.Sections - s - 1)) / (cfg.Sections - s)
		for k := 0; k < t3Take && t3Idx < len(tier3Display); k++ {
			fmt.Fprintf(&sb, "$$\n%s\n$$\n\n", tier3Display[t3Idx])
			t3Idx++
		}

		fmt.Fprintf(&sb, "### %d.2 矢量架构图与遥测基线表\n\n", s+1)
		headings++

		mTake := (len(mermaids) - mIdx + (cfg.Sections - s - 1)) / (cfg.Sections - s)
		for k := 0; k < mTake && mIdx < len(mermaids); k++ {
			fmt.Fprintf(&sb, "```mermaid\n%s```\n\n", mermaids[mIdx])
			mIdx++
		}

		fmt.Fprintf(&sb, "| 维度 (Ch.%d) | Tier0/1 缓存 | HandleCache 上限 | P95 帧预算 | 状态 |\n", s+1)
		fmt.Fprintf(&sb, "| :--- | ---: | ---: | ---: | :---: |\n")
		fmt.Fprintf(&sb, "| 增量编辑 #%d | 512 | 256 | <= 8.3 ms | PASS |\n", s+1)
		fmt.Fprintf(&sb, "| 矢量重绘 #%d | 128 | <= 256 | 120 Hz | PASS |\n\n", s+1)

		fmt.Fprintf(&sb, "- [x] 验证第 %d 章表格固定列宽测算无膨胀\n", s+1)
		fmt.Fprintf(&sb, "- [ ] 持续监测第 %d 章滚动视口 GPU 句柄淘汰\n\n", s+1)
		sectionBlocks[s] = sb.String()
	}

	var doc strings.Builder
	doc.Grow(cfg.TargetBytes + 8192)
	doc.WriteString("# SpanMD Phase G4 200 KB+ 密集公式与 Mermaid 长稳压测基准文档\n\n")
	doc.WriteString("> 本文档由 `internal/render.GenerateDenseSoakMarkdown` 确定性生成，用于覆盖 `CGO_ENABLED=0` + MyGo Native UI 的长文档持续滚动、编辑、模式切换、256 句柄 LRU 淘汰与 Plan B 触发率观测。\n\n")

	baseBytes := doc.Len()
	for _, blk := range sectionBlocks {
		baseBytes += len(blk)
	}
	padNeeded := max(0, cfg.TargetBytes-baseBytes)
	padPerSection := (padNeeded + cfg.Sections - 1) / cfg.Sections

	padUnit := "在长稳运行窗口内，持续执行大纲跳转、跨章检索、Source/Split/LivePreview 四模切换与高频增量文本修改，观测 `VmRSS`、GC STW 停顿、帧耗时分布、`HandleCache` 水位以及 `TierSourcePill` 命中率是否保持平稳可控，且全程不触发 `<text>` SVG 自锁或主题前景色退黑。\n\n"
	for s, blk := range sectionBlocks {
		doc.WriteString(blk)
		writtenPad := 0
		paraIdx := 0
		for writtenPad < padPerSection {
			prefix := fmt.Sprintf("[Ch.%d.%d] ", s+1, paraIdx+1)
			doc.WriteString(prefix)
			doc.WriteString(padUnit)
			writtenPad += len(prefix) + len(padUnit)
			paraIdx++
		}
	}

	md := doc.String()
	return SoakDocument{
		Markdown:           md,
		ByteSize:           len(md),
		HeadingCount:       headings,
		TableCount:         cfg.Sections,
		FormulaRequests:    reqs,
		MermaidSources:     mermaids,
		ExpectedTierCounts: expected,
	}
}

func makeSoakTier0Inline(count int) []string {
	out := make([]string, count)
	for i := 0; i < count; i++ {
		switch i % 4 {
		case 0:
			out[i] = fmt.Sprintf(`E_{%d} = m_{%d} c^{2}`, i+1, i+1)
		case 1:
			out[i] = fmt.Sprintf(`\alpha_{%d} + \beta_{%d} = \gamma_{%d}`, i+1, i+1, (i%7)+1)
		case 2:
			out[i] = fmt.Sprintf(`\frac{x + %d}{y + %d}`, i+1, (i%5)+2)
		default:
			out[i] = fmt.Sprintf(`\sqrt{a^{2} + %d b^{2}}`, i+2)
		}
	}
	return out
}

func makeSoakTier0Display(count int) []string {
	out := make([]string, count)
	for i := 0; i < count; i++ {
		n := i + 1
		switch i % 4 {
		case 0:
			out[i] = fmt.Sprintf(`\sum_{k=1}^{%d} \frac{1}{k^{2} + %d} = \boxed{S_{%d}}`, (i%12)+3, n, n)
		case 1:
			out[i] = fmt.Sprintf(`\int_{0}^{%d} x^{%d}\,dx = \frac{%d^{%d}}{%d} + \cancel{0}`, n, (i%4)+1, n, (i%4)+2, (i%4)+2)
		case 2:
			out[i] = fmt.Sprintf(`A_{%d} = \begin{pmatrix} %d & -1 \\ 1 & %d \end{pmatrix}`, n, n, n+1)
		default:
			out[i] = fmt.Sprintf(`\textcolor{red}{F_{%d}} = \frac{G m_{1} m_{2}}{r^{2} + %d}`, n, n)
		}
	}
	return out
}

func makeSoakTier1Display(count int) []string {
	out := make([]string, count)
	for i := 0; i < count; i++ {
		n := i + 1
		switch i % 4 {
		case 0:
			out[i] = fmt.Sprintf(`\text{速度}_{%d}\, v = \frac{s_{%d}}{t} \tag{%d}`, n, n, n)
		case 1:
			out[i] = fmt.Sprintf(`\begin{align} \text{位移}_{%d}\, s &= v_{0} t + \frac{1}{2} a t^{2} \tag{%d} \\ \text{动量}_{%d}\, p &= m v \tag{%d} \end{align}`, n, n*2-1, n, n*2)
		case 2:
			out[i] = fmt.Sprintf(`\textcolor{#ff6b6b}{\text{重点公式}_{%d}}:\; \int_{0}^{%d} e^{-x^{2}}\,dx`, n, (i%5)+1)
		default:
			out[i] = fmt.Sprintf(`\colorbox{yellow}{\text{降级注释}_{%d}} + \frac{\text{分子}_{%d}}{\text{分母}}`, n, n)
		}
	}
	return out
}

func makeSoakTier2Display(count int) []string {
	templates := []string{
		`\ce{CO2 + H2O <=> H2CO3}`,
		`\pu{9.81 m/s^2}`,
		`\begin{tikzpicture} \draw (0,0) -- (1,1); \end{tikzpicture}`,
		`\ce{2H2 + O2 -> 2H2O}`,
		`\ce{NH3 + H+ <=> NH4+}`,
		`\begin{CD} A @>f>> B \end{CD}`,
	}
	out := make([]string, 0, count)
	for i := 0; i < count; i++ {
		if i < len(templates) {
			out = append(out, templates[i])
			continue
		}
		out = append(out, fmt.Sprintf(`\ce{%dH2 + O2 -> %dH2O}`, i, i))
	}
	return out
}

func makeSoakTier3Display(count int) []string {
	templates := []string{
		`\frac{1}{`,
		`\left(a + b`,
	}
	out := make([]string, 0, count)
	for i := 0; i < count; i++ {
		if i < len(templates) {
			out = append(out, templates[i])
			continue
		}
		out = append(out, fmt.Sprintf(`\frac{x_{%d}}{`, i))
	}
	return out
}

func makeSoakMermaidCorpus(count int) []string {
	out := make([]string, 0, count)
	for i := 0; i < count; i++ {
		n := i + 1
		switch i % 8 {
		case 0:
			out = append(out, fmt.Sprintf("flowchart LR\n  In%d[Markdown #%d] --> Parse%d{AST Sync}\n  Parse%d -->|Hit| Cache%d[ByteLRU]\n", n, n, n, n, n))
		case 1:
			out = append(out, fmt.Sprintf("flowchart TD\n  输入%d[中文公式 #%d] --> 预检%d{Precheck}\n  预检%d -->|CJK| 槽位%d[SVG Text]\n", n, n, n, n, n))
		case 2:
			out = append(out, fmt.Sprintf("sequenceDiagram\n  用户->>编辑器: 第%d章滚动编辑\n  编辑器-->>预览桥: 刷新第%d号公式缓存\n", n, n))
		case 3:
			out = append(out, fmt.Sprintf("classDiagram\n  class RenderBridge%d {\n    +ResolveExplicitSVG()\n    +HandleCacheLen()\n  }\n", n))
		case 4:
			out = append(out, fmt.Sprintf("stateDiagram-v2\n  [*] --> Read%d\n  Read%d --> Split%d\n  Split%d --> LivePreview%d\n", n, n, n, n, n))
		case 5:
			out = append(out, fmt.Sprintf("erDiagram\n  DOCUMENT_%d ||--o{ BLOCK_%d : contains\n  BLOCK_%d ||--o{ FORMULA_%d : renders\n", n, n, n, n))
		case 6:
			out = append(out, fmt.Sprintf("gantt\n  title SpanMD Soak Phase %d\n  section Pipeline\n  LRU Check :a%d, 2026-12-10, 2d\n", n, n))
		default:
			out = append(out, fmt.Sprintf("pie title Tier Mix #%d\n  \"Tier0 Direct\" : 61\n  \"Tier1 CJK\" : 33\n  \"Tier2 Pill\" : 4\n  \"Tier3 Err\" : 2\n", n))
		}
	}
	return out
}
