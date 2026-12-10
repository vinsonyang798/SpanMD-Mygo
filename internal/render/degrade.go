package render

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/polestorm/gomathgo/fonts/stixtwo"
	"github.com/polestorm/gomathgo/formula"
	"github.com/polestorm/gomathgo/mathsvg"
)

const (
	slotAscentEm      = 0.65
	slotDescentEm     = 0.18
	slotRulePadEm     = 0.10
	slotRuleThick     = 0.05
	slotTopTotalEm    = slotAscentEm + slotRulePadEm + slotRuleThick // 0.80 em => 800 SVG units at scale=1
	overlineStyleAttr = "border-top:0.05em solid;padding-top:0.1em"
)

// MathRenderer compiles LaTeX formulas into SVG artifacts using pure-Go gomathgo
// and the 4-tier stateless degradation pipeline.
type MathRenderer struct {
	stixFont *mathsvg.Font
}

// NewMathRenderer parses the embedded STIX Two Math font tables once.
func NewMathRenderer() (*MathRenderer, error) {
	font, err := mathsvg.ParseFont(stixtwo.Data())
	if err != nil {
		return nil, fmt.Errorf("parse stixtwo font: %w", err)
	}
	return &MathRenderer{stixFont: font}, nil
}

// RenderUncached executes Precheck routing and rendering without touching any cache.
// Every call creates fresh local state so concurrent renders and repeated \tag calls are strictly idempotent.
func (r *MathRenderer) RenderUncached(ctx context.Context, req MathRequest) (*MathArtifact, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	start := time.Now()
	pre := Precheck(req.LaTeX)

	var art *MathArtifact
	switch pre.Tier {
	case TierDirect:
		art = r.renderDirect(req.LaTeX, req.Display, pre)
	case TierDegradeRender:
		art = r.renderDegraded(req.LaTeX, req.Display, pre, req.MeasureText)
	case TierSourcePill:
		art = &MathArtifact{
			Tier:         TierSourcePill,
			Reason:       pre.Reason,
			Method:       MethodSourcePill,
			RawLaTeX:     req.LaTeX,
			DegradeNotes: []string{describeSourcePillReason(pre.Reason, "")},
			ErrorCode:    "unsupported-dsl",
			ErrorDetail:  "扩展语法（化学式/绘图环境）以源码胶囊降级展示",
			Metrics:      MathMetrics{Display: req.Display},
		}
	case TierErrorCard:
		art = &MathArtifact{
			Tier:        TierErrorCard,
			Reason:      pre.Reason,
			Method:      MethodErrorCard,
			RawLaTeX:    req.LaTeX,
			ErrorCode:   "empty-input",
			ErrorDetail: "空公式内容",
			Metrics:     MathMetrics{Display: req.Display},
		}
	}

	art.Duration = time.Since(start)
	return art, nil
}

func (r *MathRenderer) renderDirect(latex string, display bool, pre PrecheckResult) *MathArtifact {
	img, err := mathsvg.FromLaTeX(latex, r.stixFont, formula.Options{Display: display})
	if err == nil {
		return &MathArtifact{
			Tier:           TierDirect,
			Reason:         pre.Reason,
			Method:         MethodGoMathGoDirect,
			SVG:            img.SVG,
			HasTextElement: false,
			Metrics: MathMetrics{
				WidthEm:  img.Width,
				HeightEm: img.Height,
				DepthEm:  img.Depth,
				Display:  display,
			},
			RawLaTeX: latex,
		}
	}
	return r.failureArtifact(latex, display, pre.Reason, err, nil, nil)
}

func (r *MathRenderer) failureArtifact(
	rawLatex string,
	display bool,
	reason PrecheckReason,
	err error,
	tags []string,
	notes []string,
) *MathArtifact {
	tier, code := classifyGoMathGoError(err)
	method := MethodSourcePill
	if tier == TierErrorCard {
		method = MethodErrorCard
	}
	if tier == TierSourcePill && len(notes) == 0 {
		notes = []string{describeSourcePillReason(reason, code)}
	}
	return &MathArtifact{
		Tier:         tier,
		Reason:       reason,
		Method:       method,
		RowTags:      tags,
		DegradeNotes: notes,
		RawLaTeX:     rawLatex,
		ErrorCode:    code,
		ErrorDetail:  err.Error(),
		Metrics:      MathMetrics{Display: display},
	}
}

func classifyGoMathGoError(err error) (Tier, string) {
	var fe *formula.Error
	if errors.As(err, &fe) {
		switch fe.Code {
		case formula.ErrUnbalancedBraces,
			formula.ErrUnbalancedDelimiters,
			formula.ErrUnbalancedEnvironment,
			formula.ErrInvalidDelimiter,
			formula.ErrMissingArgument,
			formula.ErrDoubleSuperscript,
			formula.ErrDoubleSubscript,
			formula.ErrMisplacedLimits,
			formula.ErrMisplacedAlignment,
			formula.ErrInputTooLong,
			formula.ErrNestingTooDeep,
			formula.ErrInvalidCharacter:
			return TierErrorCard, string(fe.Code)
		default:
			return TierSourcePill, string(fe.Code)
		}
	}
	var me *mathsvg.Error
	if errors.As(err, &me) {
		return TierSourcePill, string(me.Code)
	}
	return TierSourcePill, "render-error"
}

func describeSourcePillReason(r PrecheckReason, code string) string {
	if r&ReasonSemanticDSL != 0 {
		return "包含化学式/绘图等扩展领域语法，按源码胶囊展示"
	}
	if code != "" {
		return "超出纯 Go 数学子集 (" + code + ")，保留原式显示"
	}
	return "保留 LaTeX 源码展示"
}

type slotStyle struct {
	id         int
	marker     string
	text       string
	bold       bool
	italic     bool
	mono       bool
	colorHex   string
	widthEm    float64
	sentinelID string
}

type rewriteState struct {
	rawSrc           string
	rawSrcLower      string
	hexRemap         map[string]string
	colorToSentinel  map[string]string
	usedUserHex      map[string]bool
	usedSentinels    int
	rowTags          map[int][]string
	rowCount         int
	notes            []string
	noteSeen         map[string]bool
	slots            []slotStyle
	slotMarkerPrefix string
	nextSlotHex      int
}

func (s *rewriteState) addNote(msg string) {
	if !s.noteSeen[msg] {
		s.noteSeen[msg] = true
		s.notes = append(s.notes, msg)
	}
}

func (s *rewriteState) totalTagCount() int {
	total := 0
	for _, ts := range s.rowTags {
		total += len(ts)
	}
	return total
}

func chooseSafeSlotPrefix(rawSrc, pass1 string) string {
	const base = "ZZSPMD"
	if !strings.Contains(rawSrc, base) && !strings.Contains(pass1, base) {
		return base
	}
	for k := 1; ; k++ {
		cand := fmt.Sprintf("ZZSPMD%dQ", k)
		if !strings.Contains(rawSrc, cand) && !strings.Contains(pass1, cand) {
			return cand
		}
	}
}

func (s *rewriteState) allocColorSentinel(targetHex string) (string, bool) {
	norm := strings.ToLower(targetHex)
	if s.usedUserHex == nil {
		s.usedUserHex = make(map[string]bool)
	}
	s.usedUserHex[norm] = true
	if s.colorToSentinel == nil {
		s.colorToSentinel = make(map[string]string)
	}
	if existing, ok := s.colorToSentinel[norm]; ok {
		return existing, true
	}
	rawLower := s.rawSrcLower
	if rawLower == "" && s.rawSrc != "" {
		rawLower = strings.ToLower(s.rawSrc)
		s.rawSrcLower = rawLower
	}
	for s.usedSentinels < len(sentinelColorPool) {
		cand := sentinelColorPool[s.usedSentinels]
		s.usedSentinels++
		hexLower := strings.ToLower(cand.gomathHex)
		if strings.Contains(s.rawSrc, cand.latexName) ||
			strings.Contains(rawLower, hexLower) ||
			strings.Contains(rawLower, strings.TrimPrefix(hexLower, "#")) {
			continue
		}
		if s.hexRemap == nil {
			s.hexRemap = make(map[string]string)
		}
		s.hexRemap[hexLower] = norm
		s.colorToSentinel[norm] = cand.latexName
		return cand.latexName, true
	}
	return "", false
}

func (s *rewriteState) nextFreeSlotHex() string {
	if s.nextSlotHex <= 0 {
		s.nextSlotHex = 1
	}
	rawLower := s.rawSrcLower
	if rawLower == "" && s.rawSrc != "" {
		rawLower = strings.ToLower(s.rawSrc)
		s.rawSrcLower = rawLower
	}
	for {
		cand := fmt.Sprintf("#fa%04x", s.nextSlotHex)
		s.nextSlotHex++
		if s.usedUserHex[cand] || strings.Contains(rawLower, cand) || strings.Contains(rawLower, cand[1:]) {
			continue
		}
		return cand
	}
}

func (s *rewriteState) allocSlot(text string, bold, italic, mono bool, measure TextMeasureFunc) int {
	id := len(s.slots)
	var w float64
	if measure != nil {
		if mw, ok := measure(text, bold, italic, mono); ok && mw > 0 {
			w = mw*slotFontRatio + 0.05
			if strings.HasSuffix(text, " ") || strings.HasSuffix(text, "\u00A0") {
				// Host ShapeText trims trailing whitespace; add +0.25em compensation (Pitfall 6).
				w += 0.25
			}
		}
	}
	if w <= 0 {
		w = estimateSlotWidthEm(text, bold, mono)
	}
	prefix := s.slotMarkerPrefix
	if prefix == "" {
		prefix = "ZZSPMD"
	}
	marker := fmt.Sprintf("%s%dZZ", prefix, id)
	sentinel := s.nextFreeSlotHex()
	s.slots = append(s.slots, slotStyle{
		id:         id,
		marker:     marker,
		text:       text,
		bold:       bold,
		italic:     italic,
		mono:       mono,
		widthEm:    w,
		sentinelID: sentinel,
	})
	return id
}

func (r *MathRenderer) renderDegraded(latex string, display bool, pre PrecheckResult, measure TextMeasureFunc) *MathArtifact {
	st := &rewriteState{
		rawSrc:          latex,
		rawSrcLower:     strings.ToLower(latex),
		hexRemap:        make(map[string]string),
		colorToSentinel: make(map[string]string),
		usedUserHex:     make(map[string]bool),
		rowTags:         make(map[int][]string),
		rowCount:        1,
		noteSeen:        make(map[string]bool),
		nextSlotHex:     1,
	}

	pass1 := strings.TrimSpace(st.rewriteSegment(latex, 0, false))
	if pass1 == "" && len(st.rowTags) > 0 {
		pass1 = `\quad`
	}
	st.slotMarkerPrefix = chooseSafeSlotPrefix(st.rawSrc, pass1)

	var flatTags []string
	for row := 0; row < st.rowCount; row++ {
		if ts, ok := st.rowTags[row]; ok && len(ts) > 0 {
			flatTags = append(flatTags, strings.Join(ts, ", "))
		} else if len(st.rowTags) > 0 && st.rowCount > 1 {
			flatTags = append(flatTags, "")
		}
	}

	pass2 := st.extractNonASCIISlots(pass1, measure)

	mml, err := formula.MathML(pass2, formula.Options{Display: display})
	if err != nil {
		return r.failureArtifact(latex, display, pre.Reason, err, flatTags, st.notes)
	}

	if len(st.slots) == 0 && len(st.hexRemap) == 0 {
		img, err := mathsvg.FromMathML(mml, r.stixFont)
		if err != nil {
			return r.failureArtifact(latex, display, pre.Reason, err, flatTags, st.notes)
		}
		return &MathArtifact{
			Tier:           TierDegradeRender,
			Reason:         pre.Reason,
			Method:         MethodGoMathGoRewrite,
			SVG:            img.SVG,
			HasTextElement: false,
			RowTags:        flatTags,
			DegradeNotes:   st.notes,
			Metrics: MathMetrics{
				WidthEm:  img.Width,
				HeightEm: img.Height,
				DepthEm:  img.Depth,
				Display:  display,
			},
			RawLaTeX: latex,
		}
	}

	mmlRewritten, err := rewriteMathMLForSlots(mml, st.slots, st.hexRemap)
	if err != nil {
		return r.failureArtifact(latex, display, pre.Reason, err, flatTags, st.notes)
	}

	img, err := mathsvg.FromMathML(mmlRewritten, r.stixFont)
	if err != nil {
		return r.failureArtifact(latex, display, pre.Reason, err, flatTags, st.notes)
	}

	svgOut := img.SVG
	hasText := false
	if len(st.slots) > 0 {
		svgOut, hasText = replaceSVGSentinels(img.SVG, st.slots)
	}

	method := MethodGoMathGoRewrite
	if hasText {
		method = MethodGoMathGoSlotSVG
	}

	return &MathArtifact{
		Tier:           TierDegradeRender,
		Reason:         pre.Reason,
		Method:         method,
		SVG:            svgOut,
		HasTextElement: hasText,
		RowTags:        flatTags,
		DegradeNotes:   st.notes,
		Metrics: MathMetrics{
			WidthEm:  img.Width,
			HeightEm: img.Height,
			DepthEm:  img.Depth,
			Display:  display,
		},
		RawLaTeX: latex,
	}
}

func (s *rewriteState) rewriteSegment(src string, rowOffset int, insideMathEnv bool) string {
	var b strings.Builder
	curRow := rowOffset
	for i := 0; i < len(src); {
		if src[i] == '%' {
			for i < len(src) && src[i] != '\n' {
				i++
			}
			continue
		}
		if src[i] != '\\' {
			b.WriteByte(src[i])
			i++
			continue
		}
		if i+1 >= len(src) {
			b.WriteByte('\\')
			break
		}
		if src[i+1] == '\\' {
			b.WriteString(`\\`)
			i += 2
			j := skipSpaces(src, i)
			if j < len(src) && src[j] == '[' {
				if end := strings.IndexByte(src[j+1:], ']'); end >= 0 {
					b.WriteString(src[i : j+1+end+1])
					i = j + 1 + end + 1
				}
			}
			if insideMathEnv {
				curRow++
				if curRow+1 > s.rowCount {
					s.rowCount = curRow + 1
				}
			}
			continue
		}
		if !isASCIILetter(src[i+1]) {
			rn, sz := utf8.DecodeRuneInString(src[i+1:])
			b.WriteByte('\\')
			b.WriteRune(rn)
			i += 1 + sz
			continue
		}

		cmdStart := i + 1
		j := cmdStart
		for j < len(src) && isASCIILetter(src[j]) {
			j++
		}
		cmd := src[cmdStart:j]

		switch cmd {
		case "tag":
			starred := false
			k := j
			if k < len(src) && src[k] == '*' {
				starred = true
				k++
			}
			arg, nextIdx, ok := readBracedArg(src, k)
			if !ok {
				b.WriteString(src[i:k])
				i = k
				continue
			}
			lbl := strings.TrimSpace(arg)
			if !starred && lbl != "" {
				lbl = "(" + lbl + ")"
			}
			s.rowTags[curRow] = append(s.rowTags[curRow], lbl)
			i = nextIdx

		case "label":
			if _, nextIdx, ok := readBracedArg(src, j); ok {
				s.addNote(`剥离 \label 引用锚点`)
				i = nextIdx
				continue
			}
			b.WriteString(`\label`)
			i = j

		case "nonumber", "notag":
			s.addNote(`剥离 \` + cmd)
			i = j

		case "eqref", "ref":
			arg, nextIdx, ok := readBracedArg(src, j)
			if !ok {
				b.WriteString(src[i:j])
				i = j
				continue
			}
			lbl := strings.TrimSpace(arg)
			if cmd == "eqref" {
				b.WriteString(`\text{(` + escapeTeXText(lbl) + `)}`)
			} else {
				b.WriteString(`\text{` + escapeTeXText(lbl) + `}`)
			}
			s.addNote(`降级 \` + cmd + ` 为纯文本引用`)
			i = nextIdx

		case "textcolor":
			model, colorSpec, body, nextIdx, ok := readColorArgs(src, j, true)
			if !ok {
				b.WriteString(src[i:j])
				i = j
				continue
			}
			rewrittenBody := s.rewriteSegment(body, curRow, insideMathEnv)
			if hexColor, hexOK := parseColorSpecToHex(model, colorSpec); hexOK {
				if isGoMathGoColor(strings.TrimSpace(colorSpec)) && model == "" {
					b.WriteString(`\textcolor{` + strings.TrimSpace(colorSpec) + `}{` + rewrittenBody + `}`)
				} else if sent, sentOK := s.allocColorSentinel(hexColor); sentOK {
					b.WriteString(`\textcolor{` + sent + `}{` + rewrittenBody + `}`)
				} else {
					b.WriteString(rewrittenBody)
					s.addNote(`颜色槽位耗尽，已保留内容`)
				}
			} else if isGoMathGoColor(strings.TrimSpace(colorSpec)) && model == "" {
				b.WriteString(`\textcolor{` + strings.TrimSpace(colorSpec) + `}{` + rewrittenBody + `}`)
			} else {
				b.WriteString(`{` + rewrittenBody + `}`)
				s.addNote(fmt.Sprintf(`已剥离不支持颜色 \textcolor{%s} 并保留内容`, strings.TrimSpace(colorSpec)))
			}
			i = nextIdx

		case "color":
			model, colorSpec, _, nextIdx, ok := readColorArgs(src, j, false)
			if !ok {
				b.WriteString(src[i:j])
				i = j
				continue
			}
			if hexColor, hexOK := parseColorSpecToHex(model, colorSpec); hexOK {
				if sent, sentOK := s.allocColorSentinel(hexColor); sentOK {
					b.WriteString(`\color{` + sent + `}`)
				} else {
					s.addNote(`颜色槽位耗尽，已忽略 \color`)
				}
			} else if isGoMathGoColor(strings.TrimSpace(colorSpec)) && model == "" {
				b.WriteString(`\color{` + strings.TrimSpace(colorSpec) + `}`)
			} else {
				s.addNote(fmt.Sprintf(`已剥离不支持颜色 \color{%s} 并保留作用域内容`, strings.TrimSpace(colorSpec)))
			}
			i = nextIdx

		case "colorbox":
			_, _, body, nextIdx, ok := readColorArgs(src, j, true)
			if !ok {
				b.WriteString(src[i:j])
				i = j
				continue
			}
			s.addNote(`已剥离 \colorbox 背景色并保留内容`)
			b.WriteString(`{` + s.rewriteSegment(body, curRow, insideMathEnv) + `}`)
			i = nextIdx

		case "fcolorbox":
			if _, _, _, next1, ok1 := readColorArgs(src, j, false); ok1 {
				if _, _, body, next2, ok2 := readColorArgs(src, next1, true); ok2 {
					s.addNote(`已将 \fcolorbox 降级为 \boxed 并保留内容`)
					b.WriteString(`\boxed{` + s.rewriteSegment(body, curRow, insideMathEnv) + `}`)
					i = next2
					continue
				}
			}
			b.WriteString(src[i:j])
			i = j

		case "href", "class", "htmlClass", "cssId", "style":
			if _, next1, ok1 := readBracedArg(src, j); ok1 {
				if body, next2, ok2 := readBracedArg(src, next1); ok2 {
					s.addNote(`已剥离装饰宏 \` + cmd + ` 并保留内容`)
					b.WriteString(`{` + s.rewriteSegment(body, curRow, insideMathEnv) + `}`)
					i = next2
					continue
				}
			}
			b.WriteString(src[i:j])
			i = j

		case "url":
			if body, nextIdx, ok := readBracedArg(src, j); ok {
				s.addNote(`已将 \url 转为文本展示`)
				b.WriteString(`\text{` + body + `}`)
				i = nextIdx
				continue
			}
			b.WriteString(src[i:j])
			i = j

		case "sout", "uline":
			if body, nextIdx, ok := readBracedArg(src, j); ok {
				s.addNote(`已剥离修饰命令 \` + cmd + ` 并保留内容`)
				b.WriteString(`{` + s.rewriteSegment(body, curRow, insideMathEnv) + `}`)
				i = nextIdx
				continue
			}
			b.WriteString(src[i:j])
			i = j

		case "smash":
			k := skipSpaces(src, j)
			if k < len(src) && src[k] == '[' {
				if end := strings.IndexByte(src[k+1:], ']'); end >= 0 {
					k = k + 1 + end + 1
				}
			}
			if body, nextIdx, ok := readBracedArg(src, k); ok {
				s.addNote(`已剥离 \smash 并保留内容`)
				b.WriteString(`{` + s.rewriteSegment(body, curRow, insideMathEnv) + `}`)
				i = nextIdx
				continue
			}
			b.WriteString(src[i:j])
			i = j

		case "substack":
			if body, nextIdx, ok := readBracedArg(src, j); ok {
				s.addNote(`已将 \substack 转为 smallmatrix`)
				b.WriteString(`\begin{smallmatrix}` + s.rewriteSegment(body, curRow, false) + `\end{smallmatrix}`)
				i = nextIdx
				continue
			}
			b.WriteString(src[i:j])
			i = j

		case "begin":
			envName, envBody, nextIdx, ok := readEnvironment(src, j)
			if !ok {
				b.WriteString(src[i:j])
				i = j
				continue
			}
			isOuterMultiRow := envName == "align" || envName == "align*" ||
				envName == "gather" || envName == "gather*" ||
				envName == "alignat" || envName == "alignat*"
			isSubMultiRow := envName == "aligned" || envName == "gathered" || envName == "split"
			prevRowCount := s.rowCount
			tagsBefore := s.totalTagCount()
			inner := s.rewriteSegment(envBody, curRow, isOuterMultiRow || isSubMultiRow)
			if isSubMultiRow && s.totalTagCount() == tagsBefore {
				s.rowCount = prevRowCount
			} else if isOuterMultiRow && curRow+1 > s.rowCount {
				s.rowCount = curRow + 1
			}
			b.WriteString(`\begin{` + envName + `}` + inner + `\end{` + envName + `}`)
			i = nextIdx

		default:
			b.WriteString(src[i:j])
			i = j
		}
	}
	return b.String()
}

func escapeTeXText(s string) string {
	var b strings.Builder
	b.Grow(len(s) + 4)
	for i := 0; i < len(s); i++ {
		switch c := s[i]; c {
		case '{', '}', '$', '%', '&', '#', '_':
			b.WriteByte('\\')
			b.WriteByte(c)
		case '\\':
			b.WriteByte(' ')
		default:
			b.WriteByte(c)
		}
	}
	return b.String()
}

func (s *rewriteState) extractNonASCIISlots(src string, measure TextMeasureFunc) string {
	var b strings.Builder
	for i := 0; i < len(src); {
		if src[i] == '%' {
			for i < len(src) && src[i] != '\n' {
				i++
			}
			continue
		}
		if src[i] >= 0x80 {
			start := i
			hasMissing := false
			for i < len(src) && src[i] >= 0x80 {
				rn, sz := utf8.DecodeRuneInString(src[i:])
				if needsCJKSlotRune(rn) {
					hasMissing = true
				}
				i += sz
			}
			run := src[start:i]
			if !hasMissing {
				b.WriteString(run)
				continue
			}
			id := s.allocSlot(run, false, false, false, measure)
			b.WriteString(fmt.Sprintf(`\text{%s}`, s.slots[id].marker))
			continue
		}

		if src[i] == '\\' {
			if i+1 >= len(src) {
				b.WriteByte('\\')
				break
			}
			if !isASCIILetter(src[i+1]) {
				rn, sz := utf8.DecodeRuneInString(src[i+1:])
				b.WriteByte('\\')
				b.WriteRune(rn)
				i += 1 + sz
				continue
			}
			cmdStart := i + 1
			j := cmdStart
			for j < len(src) && isASCIILetter(src[j]) {
				j++
			}
			cmd := src[cmdStart:j]
			if isTextWrapperCmd(cmd) {
				if rawArg, nextIdx, ok := readBracedArg(src, j); ok && containsSlotRune(rawArg) {
					bold := cmd == "textbf" || cmd == "mathbf" || cmd == "boldsymbol" || cmd == "bm"
					italic := cmd == "textit" || cmd == "mathit"
					mono := cmd == "texttt" || cmd == "mathtt"
					outStr, atoms := s.emitTextWrapperSlots(rawArg, bold, italic, mono, measure)
					if atoms > 1 {
						b.WriteByte('{')
						b.WriteString(outStr)
						b.WriteByte('}')
					} else {
						b.WriteString(outStr)
					}
					i = nextIdx
					continue
				}
			}
			b.WriteString(src[i:j])
			i = j
			continue
		}

		b.WriteByte(src[i])
		i++
	}
	return b.String()
}

func (s *rewriteState) emitTextWrapperSlots(rawArg string, bold, italic, mono bool, measure TextMeasureFunc) (string, int) {
	var out, plainBuf strings.Builder
	atoms := 0
	flush := func() {
		if plainBuf.Len() == 0 {
			return
		}
		clean := collapseTeXSpaces(plainBuf.String())
		plainBuf.Reset()
		if clean == "" {
			return
		}
		id := s.allocSlot(clean, bold, italic, mono, measure)
		out.WriteString(fmt.Sprintf(`\text{%s}`, s.slots[id].marker))
		atoms++
	}
	s.walkTextWrapper(&out, &plainBuf, &atoms, flush, rawArg, bold, italic, mono, measure)
	flush()
	return out.String(), atoms
}

func (s *rewriteState) walkTextWrapper(
	out, plainBuf *strings.Builder,
	atoms *int,
	flush func(),
	rawArg string,
	bold, italic, mono bool,
	measure TextMeasureFunc,
) {
	for i := 0; i < len(rawArg); {
		if rawArg[i] == '%' {
			for i < len(rawArg) && rawArg[i] != '\n' {
				i++
			}
			continue
		}
		if rawArg[i] == '~' {
			plainBuf.WriteRune('\u00A0')
			i++
			continue
		}
		if rawArg[i] == '{' {
			if inner, nextIdx, ok := readBracedArg(rawArg, i); ok {
				trimmed := strings.TrimLeft(inner, " \t\r\n")
				if strings.HasPrefix(trimmed, `\color`) &&
					(len(trimmed) == len(`\color`) || !isASCIILetter(trimmed[len(`\color`)])) {
					if _, colorSpec, _, nextColorIdx, cok := readColorArgs(trimmed, len(`\color`), false); cok {
						flush()
						restStart := skipSpaces(trimmed, nextColorIdx)
						subOut, _ := s.emitTextWrapperSlots(trimmed[restStart:], bold, italic, mono, measure)
						if subOut != "" {
							out.WriteString(`{\color{` + strings.TrimSpace(colorSpec) + `}` + subOut + `}`)
							*atoms++
						}
						i = nextIdx
						continue
					}
				}
				s.walkTextWrapper(out, plainBuf, atoms, flush, inner, bold, italic, mono, measure)
				i = nextIdx
				continue
			}
			plainBuf.WriteByte('{')
			i++
			continue
		}
		if rawArg[i] == '\\' {
			if i+1 >= len(rawArg) {
				i++
				continue
			}
			if !isASCIILetter(rawArg[i+1]) {
				switch rawArg[i+1] {
				case '{', '}', '$', '%', '&', '#', '_':
					plainBuf.WriteByte(rawArg[i+1])
					i += 2
				case ' ', ';', ':':
					plainBuf.WriteByte(' ')
					i += 2
				case ',':
					plainBuf.WriteRune('\u2009')
					i += 2
				case '!':
					i += 2
				default:
					rn, sz := utf8.DecodeRuneInString(rawArg[i+1:])
					plainBuf.WriteRune(rn)
					i += 1 + sz
				}
				continue
			}
			cmdStart := i + 1
			j := cmdStart
			for j < len(rawArg) && isASCIILetter(rawArg[j]) {
				j++
			}
			subCmd := rawArg[cmdStart:j]
			switch subCmd {
			case "textcolor":
				if _, colorSpec, body, nextIdx, ok := readColorArgs(rawArg, j, true); ok {
					flush()
					subOut, _ := s.emitTextWrapperSlots(body, bold, italic, mono, measure)
					if subOut != "" {
						out.WriteString(`\textcolor{` + strings.TrimSpace(colorSpec) + `}{` + subOut + `}`)
						*atoms++
					}
					i = nextIdx
					continue
				}
			case "textbf", "mathbf", "boldsymbol", "bm":
				if body, nextIdx, ok := readBracedArg(rawArg, j); ok {
					flush()
					subOut, subAtoms := s.emitTextWrapperSlots(body, true, italic, mono, measure)
					out.WriteString(subOut)
					*atoms += subAtoms
					i = nextIdx
					continue
				}
			case "textit", "mathit":
				if body, nextIdx, ok := readBracedArg(rawArg, j); ok {
					flush()
					subOut, subAtoms := s.emitTextWrapperSlots(body, bold, true, mono, measure)
					out.WriteString(subOut)
					*atoms += subAtoms
					i = nextIdx
					continue
				}
			case "texttt", "mathtt":
				if body, nextIdx, ok := readBracedArg(rawArg, j); ok {
					flush()
					subOut, subAtoms := s.emitTextWrapperSlots(body, bold, italic, true, measure)
					out.WriteString(subOut)
					*atoms += subAtoms
					i = nextIdx
					continue
				}
			case "text", "textrm", "textnormal", "textsf", "mbox", "hbox", "mathrm", "mathsf":
				if body, nextIdx, ok := readBracedArg(rawArg, j); ok {
					s.walkTextWrapper(out, plainBuf, atoms, flush, body, bold, italic, mono, measure)
					i = nextIdx
					continue
				}
			}
			plainBuf.WriteString(rawArg[i:j])
			i = j
			continue
		}
		rn, sz := utf8.DecodeRuneInString(rawArg[i:])
		plainBuf.WriteRune(rn)
		i += sz
	}
}

func isTextWrapperCmd(cmd string) bool {
	switch cmd {
	case "text", "textrm", "textnormal", "textbf", "textit", "textsf", "texttt",
		"mbox", "hbox", "mathrm", "mathbf", "mathit", "mathsf", "mathtt",
		"bm", "boldsymbol":
		return true
	default:
		return false
	}
}

func readBracedArg(src string, idx int) (string, int, bool) {
	i := skipSpaces(src, idx)
	if i >= len(src) || src[i] != '{' {
		return "", idx, false
	}
	i++
	start := i
	depth := 1
	for i < len(src) {
		if src[i] == '\\' && i+1 < len(src) {
			i += 2
			continue
		}
		switch src[i] {
		case '%':
			for i < len(src) && src[i] != '\n' {
				i++
			}
			continue
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return src[start:i], i + 1, true
			}
		}
		i++
	}
	return "", idx, false
}

func readColorArgs(src string, idx int, hasBody bool) (model, colorSpec, body string, nextIdx int, ok bool) {
	i := skipSpaces(src, idx)
	if i < len(src) && src[i] == '[' {
		end := strings.IndexByte(src[i+1:], ']')
		if end < 0 {
			return "", "", "", idx, false
		}
		model = strings.TrimSpace(src[i+1 : i+1+end])
		i = i + 1 + end + 1
	}
	colorSpec, nextIdx, ok = readBracedArg(src, i)
	if !ok {
		return "", "", "", idx, false
	}
	if !hasBody {
		return model, colorSpec, "", nextIdx, true
	}
	body, next2, ok2 := readBracedArg(src, nextIdx)
	if !ok2 {
		return "", "", "", idx, false
	}
	return model, colorSpec, body, next2, true
}

func readEnvironment(src string, idx int) (name, body string, nextIdx int, ok bool) {
	name, i, ok := readBracedArg(src, idx)
	if !ok {
		return "", "", idx, false
	}
	name = strings.TrimSpace(name)
	bodyStart := i
	depth := 1
	for i < len(src) {
		if src[i] == '%' {
			for i < len(src) && src[i] != '\n' {
				i++
			}
			continue
		}
		if src[i] != '\\' {
			i++
			continue
		}
		if strings.HasPrefix(src[i:], `\begin`) && (i+len(`\begin`) >= len(src) || !isASCIILetter(src[i+len(`\begin`)])) {
			after := i + len(`\begin`)
			if subName, nIdx, subOK := readBracedArg(src, after); subOK && strings.TrimSpace(subName) == name {
				depth++
				i = nIdx
				continue
			}
		}
		if strings.HasPrefix(src[i:], `\end`) && (i+len(`\end`) >= len(src) || !isASCIILetter(src[i+len(`\end`)])) {
			after := i + len(`\end`)
			if subName, nIdx, subOK := readBracedArg(src, after); subOK && strings.TrimSpace(subName) == name {
				depth--
				if depth == 0 {
					return name, src[bodyStart:i], nIdx, true
				}
				i = nIdx
				continue
			}
		}
		if i+1 < len(src) && !isASCIILetter(src[i+1]) {
			i += 2
			continue
		}
		i++
	}
	return "", "", idx, false
}

// Pass 3: Rewrite MathML sentinel <mtext> into outer <mstyle mathcolor="#faXXXX"><mrow style="border-top:..."> + <mspace>
// and restore hex color sentinels (Pitfall 6).
func rewriteMathMLForSlots(mml []byte, slots []slotStyle, hexRemap map[string]string) ([]byte, error) {
	markerToSlot := make(map[string]int, len(slots))
	for idx, sl := range slots {
		m := sl.marker
		if m == "" {
			m = fmt.Sprintf("ZZSPMD%dZZ", sl.id)
		}
		markerToSlot[m] = idx
	}

	dec := xml.NewDecoder(bytes.NewReader(mml))
	var out bytes.Buffer
	out.Grow(len(mml) + len(slots)*128)

	var colorStack []string
	var pendingMText bool
	var mtextBuf strings.Builder

	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("parse formula mathml: %w", err)
		}

		switch t := tok.(type) {
		case xml.StartElement:
			curColor := ""
			if len(colorStack) > 0 {
				curColor = colorStack[len(colorStack)-1]
			}
			for i := range t.Attr {
				if t.Attr[i].Name.Local == "mathcolor" {
					v := strings.ToLower(t.Attr[i].Value)
					if mapped, ok := hexRemap[v]; ok {
						t.Attr[i].Value = mapped
					}
					curColor = t.Attr[i].Value
				}
			}
			colorStack = append(colorStack, curColor)

			if t.Name.Local == "mtext" {
				pendingMText = true
				mtextBuf.Reset()
				continue
			}

			out.WriteByte('<')
			out.WriteString(t.Name.Local)
			for _, a := range t.Attr {
				out.WriteByte(' ')
				out.WriteString(a.Name.Local)
				out.WriteString(`="`)
				xml.EscapeText(&out, []byte(a.Value))
				out.WriteByte('"')
			}
			out.WriteByte('>')

		case xml.CharData:
			if pendingMText {
				mtextBuf.Write(t)
				continue
			}
			xml.EscapeText(&out, t)

		case xml.EndElement:
			curColor := ""
			if len(colorStack) > 0 {
				curColor = colorStack[len(colorStack)-1]
				colorStack = colorStack[:len(colorStack)-1]
			}

			if pendingMText && t.Name.Local == "mtext" {
				pendingMText = false
				txt := mtextBuf.String()
				if slotID, ok := markerToSlot[txt]; ok {
					slots[slotID].colorHex = curColor
					fmt.Fprintf(&out,
						`<mstyle mathcolor="%s"><mrow style="%s"><mspace width="%.4fem" height="%.4fem" depth="%.4fem"/></mrow></mstyle>`,
						slots[slotID].sentinelID, overlineStyleAttr, slots[slotID].widthEm, slotAscentEm, slotDescentEm,
					)
					continue
				}
				out.WriteString("<mtext>")
				xml.EscapeText(&out, []byte(txt))
				out.WriteString("</mtext>")
				continue
			}

			out.WriteString("</")
			out.WriteString(t.Name.Local)
			out.WriteByte('>')
		}
	}
	return out.Bytes(), nil
}

func parseSlotMarker(s string) (int, bool) {
	if !strings.HasPrefix(s, "ZZSPMD") || !strings.HasSuffix(s, "ZZ") {
		return -1, false
	}
	numStr := s[len("ZZSPMD") : len(s)-len("ZZ")]
	id, err := strconv.Atoi(numStr)
	if err != nil {
		return -1, false
	}
	return id, true
}

// Pass 4: Replace sentinel <rect fill="#faXXXX"> elements with native Y-down SVG <text> nodes.
func replaceSVGSentinels(svg []byte, slots []slotStyle) ([]byte, bool) {
	byHex := make(map[string]slotStyle, len(slots))
	for _, sl := range slots {
		byHex[sl.sentinelID] = sl
	}

	s := string(svg)
	var out strings.Builder
	out.Grow(len(s) + len(slots)*64)

	replaced := 0
	pos := 0
	for {
		idx := strings.Index(s[pos:], "<rect ")
		if idx < 0 {
			out.WriteString(s[pos:])
			break
		}
		absIdx := pos + idx
		out.WriteString(s[pos:absIdx])
		end := strings.Index(s[absIdx:], "/>")
		if end < 0 {
			out.WriteString(s[absIdx:])
			break
		}
		tag := s[absIdx : absIdx+end+2]
		if sl, matchedHex, x, y, h, ok := matchSentinelRect(tag, byHex); ok {
			delete(byHex, matchedHex)
			scale := h / (slotRuleThick * 1000.0)
			baselineY := y + (slotTopTotalEm*1000.0)*scale
			fontSize := (slotFontRatio * 1000.0) * scale

			family := "sans-serif"
			if sl.mono {
				family = "monospace"
			}
			fill := "currentColor"
			if sl.colorHex != "" {
				fill = sl.colorHex
			}

			out.WriteString(`<text x="`)
			out.WriteString(formatSVGNum(x))
			out.WriteString(`" y="`)
			out.WriteString(formatSVGNum(baselineY))
			out.WriteString(`" font-size="`)
			out.WriteString(formatSVGNum(fontSize))
			out.WriteString(`" font-family="`)
			out.WriteString(family)
			out.WriteByte('"')
			if sl.bold {
				out.WriteString(` font-weight="700"`)
			}
			if sl.italic {
				out.WriteString(` font-style="italic"`)
			}
			out.WriteString(` xml:space="preserve" fill="`)
			out.WriteString(fill)
			out.WriteString(`">`)
			xml.EscapeText(&out, []byte(sl.text))
			out.WriteString(`</text>`)
			replaced++
		} else {
			out.WriteString(tag)
		}
		pos = absIdx + end + 2
	}

	return []byte(out.String()), replaced > 0
}

func matchSentinelRect(tag string, byHex map[string]slotStyle) (slotStyle, string, float64, float64, float64, bool) {
	fill, ok := extractAttr(tag, "fill")
	if !ok {
		return slotStyle{}, "", 0, 0, 0, false
	}
	hexKey := strings.ToLower(fill)
	sl, found := byHex[hexKey]
	if !found {
		return slotStyle{}, "", 0, 0, 0, false
	}
	xs, ok1 := extractAttr(tag, "x")
	ys, ok2 := extractAttr(tag, "y")
	ws, ok3 := extractAttr(tag, "width")
	hs, ok4 := extractAttr(tag, "height")
	if !ok1 || !ok2 || !ok3 || !ok4 {
		return slotStyle{}, "", 0, 0, 0, false
	}
	x, err1 := strconv.ParseFloat(xs, 64)
	y, err2 := strconv.ParseFloat(ys, 64)
	w, err3 := strconv.ParseFloat(ws, 64)
	h, err4 := strconv.ParseFloat(hs, 64)
	if err1 != nil || err2 != nil || err3 != nil || err4 != nil || w <= 0 || h <= 0 {
		return slotStyle{}, "", 0, 0, 0, false
	}
	return sl, hexKey, x, y, h, true
}

func extractAttr(tag, name string) (string, bool) {
	needle := " " + name + `="`
	idx := strings.Index(tag, needle)
	if idx < 0 {
		return "", false
	}
	start := idx + len(needle)
	end := strings.IndexByte(tag[start:], '"')
	if end < 0 {
		return "", false
	}
	return tag[start : start+end], true
}

func formatSVGNum(v float64) string {
	s := strconv.FormatFloat(v, 'f', 2, 64)
	if strings.Contains(s, ".") {
		s = strings.TrimRight(strings.TrimRight(s, "0"), ".")
	}
	if s == "-0" {
		return "0"
	}
	return s
}
