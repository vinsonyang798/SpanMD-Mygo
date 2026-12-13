package ui

import (
	"context"
	"fmt"
	"math"
	"sort"
	"strings"
	"sync/atomic"
	"time"
	"unicode"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/egoist/mygo/ui/markdown"
	"github.com/egoist/mygo/ui/markdown/parser"

	"spanmd/internal/automation"
	"spanmd/internal/doc"
)

const splitPerBlockThreshold = 64

type previewBlockItem struct {
	Index int
	Level int
	Text  string
	Path  string
	IsDir bool
}

type splitScrollSync struct {
	alive                    atomic.Bool
	activeSess               *doc.DocumentSession
	activeState              *editor.State
	isLarge                  bool
	listEl                   *ui.ListElement[previewBlockItem, int]
	scrollCol                ui.Element
	blockEls                 map[int]ui.Element
	gtBlockEls               map[int]ui.Element
	lastSourceY              float64
	hasLastSourceY           bool
	lastPreviewY             float32
	hasLastPreviewY          bool
	lastSyncedBlock          int
	lastSourceSyncedBlock    int
	suppressSourceOn         bool
	suppressSourceY          float64
	suppressPreviewOn        bool
	suppressPreviewY         float32
	suppressPreviewFromGT64  bool
	suppressPreviewTargetBlk int
	suppressPreviewSetAt     time.Time
	suppressBlockSync        bool
	sourcePostPending        bool
	pendingSourceY           float64
	previewPostPending       bool
	pendingPreviewY          float32
	lastPreviewJumpSeq       uint64
	previewOutlineSync       func(y, maxY float32)
}

type refDefByteRange struct {
	start int
	end   int
}

type refBlockKey struct {
	hashLo uint64
	hashHi uint64
	length int
}

func hashPreviewBlock(s string) refBlockKey {
	const (
		offset64a = 14695981039346656037
		prime64a  = 1099511628211
		offset64b = 0xcbf29ce484222325 ^ 0x9e3779b97f4a7c15
		prime64b  = 0x100000001b3
	)
	lo := uint64(offset64a)
	hi := uint64(offset64b)
	for i := 0; i < len(s); i++ {
		c := s[i]
		lo ^= uint64(c)
		lo *= prime64a
		hi ^= uint64(c) + uint64(i)*0x9e3779b9
		hi *= prime64b
	}
	return refBlockKey{hashLo: lo, hashHi: hi, length: len(s)}
}

func normalizeLinkRefLabelBuf(buf []byte, raw string) (string, []byte) {
	// Zero-alloc fast path for already-normalized single-token ASCII labels (e.g. "x", "spec", "inline").
	fast := true
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		if c >= utf8RuneSelf || (c >= 'A' && c <= 'Z') || c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\v' || c == '\f' {
			fast = false
			break
		}
	}
	if fast {
		return raw, buf
	}

	buf = buf[:0]
	inSpace := true
	allASCII := true
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		if c >= utf8RuneSelf {
			allASCII = false
			break
		}
		if c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\v' || c == '\f' {
			if !inSpace && len(buf) > 0 {
				buf = append(buf, ' ')
				inSpace = true
			}
			continue
		}
		inSpace = false
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		buf = append(buf, c)
	}
	if allASCII {
		for len(buf) > 0 && buf[len(buf)-1] == ' ' {
			buf = buf[:len(buf)-1]
		}
		return "", buf
	}

	buf = buf[:0]
	inSpace = true
	for _, r := range raw {
		if unicode.IsSpace(r) {
			if !inSpace && len(buf) > 0 {
				buf = append(buf, ' ')
				inSpace = true
			}
			continue
		}
		inSpace = false
		buf = utf8AppendRune(buf, unicode.ToLower(r))
	}
	for len(buf) > 0 && buf[len(buf)-1] == ' ' {
		buf = buf[:len(buf)-1]
	}
	return "", buf
}

func normalizeLinkRefLabel(raw string) string {
	var stackBuf [128]byte
	s, out := normalizeLinkRefLabelBuf(stackBuf[:0], raw)
	if s != "" {
		return s
	}
	return string(out)
}

const utf8RuneSelf = 0x80

func utf8AppendRune(b []byte, r rune) []byte {
	return append(b, string(r)...)
}

func blockNeedsLinkRefDefs(blockSrc, refDefs string, labels map[string]struct{}, kind parser.Kind) bool {
	if refDefs == "" || strings.IndexByte(blockSrc, '[') < 0 {
		return false
	}
	switch kind {
	case parser.CodeBlock, parser.MathBlock, parser.HTMLBlock, parser.Frontmatter:
		return false
	}
	if len(labels) == 0 {
		return true
	}
	var stackBuf [128]byte
	for i := 0; i < len(blockSrc); i++ {
		if blockSrc[i] == '\\' && i+1 < len(blockSrc) {
			i++
			continue
		}
		if blockSrc[i] != '[' {
			continue
		}
		limit := min(len(blockSrc), i+1002)
		closeIdx := -1
		for j := i + 1; j < limit; j++ {
			if blockSrc[j] == '\\' && j+1 < limit {
				j++
				continue
			}
			if blockSrc[j] == '[' {
				// Advance outer loop directly to j-1 so the next iteration examines this inner '['.
				i = j - 1
				break
			}
			if blockSrc[j] == ']' {
				closeIdx = j
				break
			}
		}
		if closeIdx > i+1 {
			fast, norm := normalizeLinkRefLabelBuf(stackBuf[:0], blockSrc[i+1:closeIdx])
			var matched bool
			if fast != "" {
				_, matched = labels[fast]
			} else {
				_, matched = labels[string(norm)]
			}
			if matched {
				return true
			}
			i = closeIdx
		}
	}
	return false
}

func appendLinkRefDefsIfNeeded(blockSrc, refDefs string, kind parser.Kind) string {
	if !blockNeedsLinkRefDefs(blockSrc, refDefs, nil, kind) {
		return blockSrc
	}
	return strings.TrimRight(blockSrc, "\r\n") + "\n\n" + refDefs
}

func appendLinkRefDefsWithLabels(blockSrc, refDefs string, labels map[string]struct{}, kind parser.Kind) string {
	if !blockNeedsLinkRefDefs(blockSrc, refDefs, labels, kind) {
		return blockSrc
	}
	return strings.TrimRight(blockSrc, "\r\n") + "\n\n" + refDefs
}

func isValidRefDestAndOptTitle(rest string) (hasDest, hasTitle bool) {
	rest = strings.TrimSpace(rest)
	if rest == "" {
		return false, false
	}
	var afterDest string
	if rest[0] == '<' {
		closed := -1
		for i := 1; i < len(rest); i++ {
			if rest[i] == '\\' && i+1 < len(rest) {
				i++
				continue
			}
			if rest[i] == '<' {
				return false, false
			}
			if rest[i] == '>' {
				closed = i
				break
			}
		}
		if closed < 0 {
			return false, false
		}
		afterDest = strings.TrimSpace(rest[closed+1:])
	} else {
		i := 0
		for i < len(rest) && rest[i] != ' ' && rest[i] != '\t' {
			if rest[i] < 0x20 || rest[i] == 0x7f {
				return false, false
			}
			i++
		}
		if i == 0 {
			return false, false
		}
		afterDest = strings.TrimSpace(rest[i:])
	}
	if afterDest == "" {
		return true, false
	}
	if isSingleLineRefTitle(afterDest) {
		return true, true
	}
	return false, false
}

func isSingleLineRefTitle(s string) bool {
	s = strings.TrimSpace(s)
	if len(s) < 2 {
		return false
	}
	open := s[0]
	var closeByte byte
	switch open {
	case '"', '\'':
		closeByte = open
	case '(':
		closeByte = ')'
	default:
		return false
	}
	for i := 1; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) {
			i++
			continue
		}
		if open == '(' && s[i] == '(' {
			return false
		}
		if s[i] == closeByte {
			return strings.TrimSpace(s[i+1:]) == ""
		}
	}
	return false
}

type streamLineSlice struct {
	start int
	raw   string
	valid bool
}

func nextStreamLine(src string, pos *int) streamLineSlice {
	if *pos >= len(src) {
		return streamLineSlice{}
	}
	start := *pos
	nl := strings.IndexByte(src[start:], '\n')
	var end int
	if nl < 0 {
		end = len(src)
		*pos = len(src)
	} else {
		end = start + nl
		*pos = end + 1
	}
	return streamLineSlice{
		start: start,
		raw:   strings.TrimSuffix(src[start:end], "\r"),
		valid: true,
	}
}

func extractLinkRefDefsBlock(sess *doc.DocumentSession, src string) string {
	refDefs, _ := extractLinkRefDefsAndLabels(sess, src)
	return refDefs
}

func extractLinkRefDefsAndLabels(sess *doc.DocumentSession, src string) (string, map[string]struct{}) {
	if !strings.Contains(src, "]:") {
		return "", nil
	}
	var excluded []refDefByteRange
	if sess != nil {
		for _, span := range sess.BlockSpans() {
			switch span.Kind {
			case parser.CodeBlock, parser.MathBlock, parser.HTMLBlock, parser.Frontmatter:
				start := max(0, min(span.Start, len(src)))
				end := max(start, min(span.End, len(src)))
				if end > start {
					excluded = append(excluded, refDefByteRange{start: start, end: end})
				}
			}
		}
	}

	exIdx := 0
	isExcluded := func(off int) bool {
		for exIdx < len(excluded) && off >= excluded[exIdx].end {
			exIdx++
		}
		return exIdx < len(excluded) && off >= excluded[exIdx].start && off < excluded[exIdx].end
	}

	pos := 0
	l0 := nextStreamLine(src, &pos)
	l1 := nextStreamLine(src, &pos)
	l2 := nextStreamLine(src, &pos)
	advance := func(steps int) {
		for s := 0; s < steps; s++ {
			l0, l1, l2 = l1, l2, nextStreamLine(src, &pos)
		}
	}

	var defBuf strings.Builder
	var labels map[string]struct{}
	for l0.valid {
		if isExcluded(l0.start) {
			advance(1)
			continue
		}
		raw := l0.raw
		trimmed := strings.TrimLeft(raw, " ")
		if len(raw)-len(trimmed) > 3 || !strings.HasPrefix(trimmed, "[") || strings.HasPrefix(trimmed, "[^") {
			advance(1)
			continue
		}
		labelEnd := -1
		validLabel := true
		for j := 1; j < len(trimmed); j++ {
			if trimmed[j] == '\\' && j+1 < len(trimmed) {
				j++
				continue
			}
			if trimmed[j] == '[' {
				validLabel = false
				break
			}
			if trimmed[j] == ']' {
				labelEnd = j
				break
			}
		}
		if !validLabel || labelEnd <= 1 || labelEnd+1 >= len(trimmed) || trimmed[labelEnd+1] != ':' {
			advance(1)
			continue
		}
		normLabel := normalizeLinkRefLabel(trimmed[1:labelEnd])
		if normLabel == "" {
			advance(1)
			continue
		}

		afterColon := strings.TrimSpace(trimmed[labelEnd+2:])
		consume := 1
		hasDest := false
		hasTitle := false
		if afterColon != "" {
			hasDest, hasTitle = isValidRefDestAndOptTitle(afterColon)
		} else if l1.valid && !isExcluded(l1.start) {
			nextTrimmed := strings.TrimSpace(l1.raw)
			if nextTrimmed != "" {
				hasDest, hasTitle = isValidRefDestAndOptTitle(nextTrimmed)
				if hasDest {
					consume = 2
				}
			}
		}
		if !hasDest {
			advance(1)
			continue
		}
		titleLine := l1
		if consume == 2 {
			titleLine = l2
		}
		if !hasTitle && titleLine.valid && !isExcluded(titleLine.start) {
			candTitle := strings.TrimSpace(titleLine.raw)
			if candTitle != "" && isSingleLineRefTitle(candTitle) {
				consume++
			}
		}
		if defBuf.Len() > 0 {
			defBuf.WriteByte('\n')
		}
		defBuf.WriteString(l0.raw)
		if consume >= 2 && l1.valid {
			defBuf.WriteByte('\n')
			defBuf.WriteString(l1.raw)
		}
		if consume >= 3 && l2.valid {
			defBuf.WriteByte('\n')
			defBuf.WriteString(l2.raw)
		}
		if labels == nil {
			labels = make(map[string]struct{})
		}
		labels[normLabel] = struct{}{}
		advance(consume)
	}
	return defBuf.String(), labels
}

func buildPreviewBlockItems(sess *doc.DocumentSession, rawContent string) []previewBlockItem {
	items, _, _ := buildPreviewBlockItemsCached(sess, rawContent, "", nil)
	return items
}

func buildPreviewBlockItemsCached(sess *doc.DocumentSession, rawContent, prevRefDefs string, prevEntries map[refBlockKey]string) ([]previewBlockItem, string, map[refBlockKey]string) {
	if sess == nil {
		return nil, "", nil
	}
	spans := sess.BlockSpans()
	if len(spans) == 0 {
		return nil, "", nil
	}
	src := sess.NormalizedSource()
	if src == "" {
		src = rawContent
	}
	refDefs, labels := extractLinkRefDefsAndLabels(sess, src)
	out := make([]previewBlockItem, 0, len(spans))
	var nextEntries map[refBlockKey]string
	for _, span := range spans {
		rawBlk := sess.BlockSource(span)
		text := rawBlk
		if blockNeedsLinkRefDefs(rawBlk, refDefs, labels, span.Kind) {
			key := hashPreviewBlock(rawBlk)
			if refDefs == prevRefDefs && prevEntries != nil {
				if cached, ok := prevEntries[key]; ok {
					text = cached
				} else {
					text = strings.TrimRight(rawBlk, "\r\n") + "\n\n" + refDefs
				}
			} else {
				text = strings.TrimRight(rawBlk, "\r\n") + "\n\n" + refDefs
			}
			if nextEntries == nil {
				nextEntries = make(map[refBlockKey]string)
			}
			nextEntries[key] = text
		}
		out = append(out, previewBlockItem{
			Index: span.Index,
			Text:  text,
		})
	}
	return out, refDefs, nextEntries
}

func sourceBlockAndFracAtY(sess *doc.DocumentSession, st *editor.State, srcY float64) (blockIdx int, frac float64, ok bool) {
	if sess == nil || st == nil || st.Buffer == nil {
		return 0, 0, false
	}
	spans := sess.BlockSpans()
	if len(spans) == 0 {
		return 0, 0, false
	}
	lineCount := st.Buffer.LineCount()
	if lineCount <= 0 {
		return 0, 0, false
	}
	topLine := sort.Search(lineCount, func(l int) bool {
		return st.LineTop(l) > srcY+0.5
	}) - 1
	if topLine < 0 {
		topLine = 0
	}
	if topLine >= lineCount {
		topLine = lineCount - 1
	}
	bi := sort.Search(len(spans), func(i int) bool {
		return spans[i].StartLine > topLine
	}) - 1
	if bi < 0 {
		bi = 0
	}
	if bi >= len(spans) {
		bi = len(spans) - 1
	}
	startLine := max(0, min(spans[bi].StartLine, lineCount-1))
	spanStartY := st.LineTop(startLine)
	nextLine := spans[bi].EndLineExcl
	if bi+1 < len(spans) {
		nextLine = spans[bi+1].StartLine
	}
	var spanEndY float64
	if nextLine >= lineCount {
		spanEndY = st.LineTop(lineCount)
	} else {
		spanEndY = st.LineTop(max(0, nextLine))
	}
	if spanEndY > spanStartY+0.5 {
		frac = (srcY - spanStartY) / (spanEndY - spanStartY)
		if frac < 0 {
			frac = 0
		} else if frac > 1 {
			frac = 1
		}
	}
	return bi, frac, true
}

func sourceYForBlockFrac(spans []doc.BlockSpan, st *editor.State, bi int, frac float64) float64 {
	if len(spans) == 0 || st == nil || st.Buffer == nil {
		return 0
	}
	if bi < 0 {
		bi = 0
	}
	if bi >= len(spans) {
		bi = len(spans) - 1
	}
	lineCount := st.Buffer.LineCount()
	if lineCount <= 0 {
		return 0
	}
	startLine := max(0, min(spans[bi].StartLine, lineCount-1))
	spanStartY := st.LineTop(startLine)
	nextLine := spans[bi].EndLineExcl
	if bi+1 < len(spans) {
		nextLine = spans[bi+1].StartLine
	}
	var spanEndY float64
	if nextLine >= lineCount {
		spanEndY = st.LineTop(lineCount)
	} else {
		spanEndY = st.LineTop(max(0, nextLine))
	}
	if spanEndY > spanStartY+0.5 && frac > 0 {
		if frac > 1 {
			frac = 1
		}
		return spanStartY + frac*(spanEndY-spanStartY)
	}
	return spanStartY
}

func BuildSplitPane(ctx *ui.Context, m *WorkspaceModel, dispatch func(string)) {
	if m == nil {
		return
	}
	if ctx == nil {
		ctx = ui.Current()
	}
	if dispatch == nil {
		dispatch = func(action string) {
			_, _ = m.Dispatch(context.Background(), action)
		}
	}

	th := m.Theme
	m.ClearPreviewBlockBounds()
	sync := &splitScrollSync{
		lastSyncedBlock:          -1,
		lastSourceSyncedBlock:    -1,
		suppressPreviewTargetBlk: -1,
		gtBlockEls:               make(map[int]ui.Element),
		lastPreviewJumpSeq:       m.OutlineJumpSeq(),
	}
	sync.alive.Store(true)
	ui.OnCleanup(func() {
		sync.alive.Store(false)
	})

	if m.ReadScroll != nil {
		ui.Effect(func() {
			py := m.ReadScroll.Y()
			m.SetScrollOffsetY(py)
			if !sync.alive.Load() {
				return
			}
			sync.pendingPreviewY = py
			if !sync.previewPostPending {
				sync.previewPostPending = true
				ctx.Post(func() {
					sync.previewPostPending = false
					if !sync.alive.Load() {
						return
					}
					curPY := sync.pendingPreviewY
					if sync.suppressPreviewFromGT64 {
						wasGT64 := sync.suppressPreviewFromGT64
						setAt := sync.suppressPreviewSetAt
						targetBlk := sync.suppressPreviewTargetBlk
						sync.suppressPreviewFromGT64 = false
						sync.suppressPreviewTargetBlk = -1
						if wasGT64 && time.Since(setAt) <= 250*time.Millisecond {
							if sync.listEl != nil {
								firstBlk, _ := sync.listEl.Visible()
								if firstBlk == targetBlk || curPY >= float32(m.ReadScroll.MaxY())-2.0 {
									sync.lastPreviewY = curPY
									sync.hasLastPreviewY = true
									return
								}
							} else {
								sync.lastPreviewY = curPY
								sync.hasLastPreviewY = true
								return
							}
						}
					}
					if sync.suppressPreviewOn {
						if math.Abs(float64(curPY-sync.suppressPreviewY)) <= 2.0 {
							sync.suppressPreviewOn = false
							sync.lastPreviewY = curPY
							sync.hasLastPreviewY = true
							return
						}
						sync.suppressPreviewOn = false
					}
					if sync.suppressBlockSync {
						sync.lastPreviewY = curPY
						sync.hasLastPreviewY = true
						return
					}
					if sync.hasLastPreviewY && math.Abs(float64(curPY-sync.lastPreviewY)) <= 0.5 {
						return
					}
					sync.lastPreviewY = curPY
					sync.hasLastPreviewY = true

					if seq := m.OutlineJumpSeq(); seq != sync.lastPreviewJumpSeq {
						sync.lastPreviewJumpSeq = seq
					} else if sync.previewOutlineSync != nil {
						sync.previewOutlineSync(curPY, float32(m.ReadScroll.MaxY()))
					}
					sess := sync.activeSess
					st := sync.activeState
					if sess == nil || st == nil || st.Buffer == nil || st.ViewportHeight() <= 0 {
						return
					}
					maxPrevY := float64(m.ReadScroll.MaxY())
					maxSrcY := st.LineTop(st.Buffer.LineCount()) - st.ViewportHeight()
					if maxSrcY <= 0.5 {
						return
					}
					spans := sess.BlockSpans()
					var targetSrcY float64
					computedByAnchor := false
					if curPY <= 0.5 {
						targetSrcY = 0
						computedByAnchor = true
					} else if maxPrevY > 0.5 && float64(curPY) >= maxPrevY-1.0 {
						targetSrcY = maxSrcY
						computedByAnchor = true
					} else if sync.isLarge && sync.listEl != nil && len(spans) > 0 {
						firstBlk, lastBlk := sync.listEl.Visible()
						if lastBlk > firstBlk && firstBlk >= 0 && firstBlk < len(spans) {
							frac := 0.0
							if el, ok := sync.gtBlockEls[firstBlk]; ok && el.Valid() && el.Bounds().H > 0 {
								listTop := sync.listEl.Bounds().Y
								eb := el.Bounds()
								if eb.H > 0 {
									frac = math.Max(0, math.Min(1, float64(listTop-eb.Y)/float64(eb.H)))
								}
							}
							targetSrcY = sourceYForBlockFrac(spans, st, firstBlk, frac)
							computedByAnchor = true
						}
					} else if !sync.isLarge && sync.scrollCol.Valid() && len(sync.blockEls) > 0 && len(spans) > 0 {
						scTop := sync.scrollCol.Bounds().Y
						anchorIdx := len(spans) - 1
						found := false
						for _, sp := range spans {
							el, ok := sync.blockEls[sp.Index]
							if !ok || !el.Valid() {
								continue
							}
							eb := el.Bounds()
							if eb.W <= 0 && eb.H <= 0 {
								continue
							}
							if eb.Y+eb.H > scTop+0.5 {
								anchorIdx = sp.Index
								found = true
								break
							}
						}
						if found {
							eb := sync.blockEls[anchorIdx].Bounds()
							frac := 0.0
							if eb.H > 0.5 {
								frac = math.Max(0, math.Min(1, float64(scTop-eb.Y)/float64(eb.H)))
							}
							targetSrcY = sourceYForBlockFrac(spans, st, anchorIdx, frac)
							computedByAnchor = true
						}
					}
					if !computedByAnchor {
						if maxPrevY > 0.5 {
							ratio := math.Max(0, math.Min(1, float64(curPY)/maxPrevY))
							targetSrcY = ratio * maxSrcY
						} else {
							return
						}
					}
					if targetSrcY < 0 {
						targetSrcY = 0
					} else if targetSrcY > maxSrcY {
						targetSrcY = maxSrcY
					}
					if math.Abs(targetSrcY-st.ScrollY()) <= 1.0 {
						return
					}
					st.SetScrollY(targetSrcY)
					actualSrcY := st.ScrollY()
					sync.suppressSourceOn = true
					sync.suppressSourceY = actualSrcY
					sync.lastSourceY = actualSrcY
					sync.hasLastSourceY = true
				})
			}
		})
	}

	activeBlockStyle := style.Of(
		style.BorderWidth(0, 0, 0, 3),
		style.BorderColor(th.AccentBg),
		style.Background(th.SurfaceBg),
	)
	inactiveBlockStyle := style.Of(
		style.BorderWidth(0, 0, 0, 3),
		style.BorderColor(style.Transparent),
		style.Background(style.Transparent),
	)

	ui.Row().
		Style(
			style.Grow(1),
			style.MinHeight(0),
			style.MinWidth(0),
			style.Width(style.Fill),
			style.Height(style.Fill),
			style.Align(style.Stretch),
		).
		Children(func() {
			ui.Column().
				Key(automation.SemanticEditorSourcePane).
				Role(ui.RoleRegion).
				Label("Source Pane").
				Style(
					style.Grow(1),
					style.Basis(0),
					style.MinWidth(0),
					style.MinHeight(0),
					style.Height(style.Fill),
					style.Background(th.CanvasBg),
					style.BorderWidth(0, 1, 0, 0),
					style.BorderColor(th.CardBorder),
				).
				Children(func() {
					ui.DynamicOn(func() string {
						return m.DocPathSig.Get()
					}, func(_ string) {
						sess := m.ActiveSession()
						if sess == nil || sess.State == nil {
							return
						}
						st := sess.State
						sync.activeSess = sess
						sync.activeState = st
						sync.lastSourceY = st.ScrollY()
						sync.hasLastSourceY = true
						sync.suppressSourceOn = false
						sync.sourcePostPending = false
						st.LineBackgrounds = nil
						if len(st.LineStyles()) > 0 {
							st.SetLineStyles(nil)
						}
						if len(st.Replacements()) > 0 {
							st.SetReplacements(nil)
						}
						if len(st.Blocks()) > 0 {
							st.SetBlocks(nil)
						}
						m.ConfigureEditorState(sess, dispatch)
						watchEditorSync(st, m.SyncFromEditor)

						ui.Show(func() bool {
							return m.IMEMarkedTextSig.Get() != ""
						}, func() {
							ui.Row().
								Key("editor.ime_preedit").
								Style(
									style.Width(style.Fill),
									style.Shrink(0),
									style.Background(th.PillBg),
									style.BorderWidth(0, 0, 1, 0),
									style.BorderColor(th.PillBorder),
									style.Padding(3, 10, 3, 10),
								).
								Children(func() {
									ui.Text(func() string {
										return "IME: " + m.IMEMarkedTextSig.Get()
									}).Style(
										style.Font(th.Typography.ProseFont),
										style.FontSize(12),
										style.TextColor(th.PillText),
									)
								})
						})

						sourceOutlineSync := newEditorOutlineScrollSync(m)
						edEl := editor.View(st).
							DrawOver(func(_ *ui.Painter, _ ui.Rect) {
								if !sync.alive.Load() || sync.activeState != st || st.ViewportHeight() <= 0 || m.ReadScroll == nil {
									return
								}
								curY := st.ScrollY()
								if sync.suppressSourceOn {
									diff := math.Abs(curY - sync.suppressSourceY)
									sync.suppressSourceOn = false
									sync.lastSourceY = curY
									sync.hasLastSourceY = true
									sourceOutlineSync.AbsorbJump(m, st)
									if diff <= 2.0 {
										return
									}
								}
								sourceOutlineSync.Observe(ctx, m, st)
								if sync.hasLastSourceY && math.Abs(curY-sync.lastSourceY) <= 0.5 {
									return
								}
								sync.lastSourceY = curY
								sync.hasLastSourceY = true
								sync.pendingSourceY = curY
								if !sync.sourcePostPending {
									sync.sourcePostPending = true
									ctx.Post(func() {
										sync.sourcePostPending = false
										if !sync.alive.Load() || sync.activeState != st || sync.activeSess != sess || m.ReadScroll == nil {
											return
										}
										viewH := st.ViewportHeight()
										if viewH <= 0 {
											return
										}
										if st.Buffer == nil {
											return
										}
										srcY := sync.pendingSourceY
										maxSrcY := st.LineTop(st.Buffer.LineCount()) - viewH
										maxPrevY := float64(m.ReadScroll.MaxY())
										curPY := m.ReadScroll.Y()
										if srcY <= 0.5 {
											sync.lastSourceSyncedBlock = 0
											if curPY <= 1.0 {
												return
											}
											if sync.isLarge && sync.listEl != nil {
												sync.suppressPreviewFromGT64 = true
												sync.suppressPreviewTargetBlk = 0
												sync.suppressPreviewSetAt = time.Now()
												sync.listEl.ScrollTo(0, style.Start)
												return
											}
											sync.suppressPreviewOn = true
											sync.suppressPreviewY = 0
											sync.lastPreviewY = 0
											sync.hasLastPreviewY = true
											m.ReadScroll.ScrollTo(0, 0)
											return
										}
										if maxSrcY > 0.5 && srcY >= maxSrcY-1.0 {
											if spans := sess.BlockSpans(); len(spans) > 0 {
												sync.lastSourceSyncedBlock = len(spans) - 1
											}
											if sync.isLarge && sync.listEl != nil {
												sync.suppressPreviewFromGT64 = true
												sync.suppressPreviewTargetBlk = max(0, sess.BlockCount()-1)
												sync.suppressPreviewSetAt = time.Now()
												sync.listEl.ScrollToEnd()
												return
											}
											if maxPrevY > 0.5 && math.Abs(maxPrevY-float64(curPY)) > 1.0 {
												target := float32(maxPrevY)
												sync.suppressPreviewOn = true
												sync.suppressPreviewY = target
												sync.lastPreviewY = target
												sync.hasLastPreviewY = true
												m.ReadScroll.ScrollTo(0, target)
											}
											return
										}

										bi, frac, hasBlock := sourceBlockAndFracAtY(sess, st, srcY)
										if sync.isLarge && sync.listEl != nil && hasBlock {
											firstVis, _ := sync.listEl.Visible()
											if bi != sync.lastSourceSyncedBlock || firstVis != bi {
												sync.lastSourceSyncedBlock = bi
												sync.suppressPreviewFromGT64 = true
												sync.suppressPreviewTargetBlk = bi
												sync.suppressPreviewSetAt = time.Now()
												sync.listEl.ScrollTo(bi, style.Start)
											}
											return
										}
										if maxPrevY <= 0.5 {
											return
										}
										var targetPrevY float32
										computedByAnchor := false
										if hasBlock && !sync.isLarge && sync.scrollCol.Valid() && len(sync.blockEls) > 0 {
											if el, ok := sync.blockEls[bi]; ok && el.Valid() {
												eb := el.Bounds()
												sb := sync.scrollCol.Bounds()
												if eb.W > 0 || eb.H > 0 {
													elContentY := (eb.Y - sb.Y) + curPY
													targetPrevY = elContentY + float32(frac)*eb.H
													if targetPrevY < 0 {
														targetPrevY = 0
													} else if float64(targetPrevY) > maxPrevY {
														targetPrevY = float32(maxPrevY)
													}
													computedByAnchor = true
												}
											}
										}
										if !computedByAnchor {
											if maxSrcY > 0.5 {
												ratio := math.Max(0, math.Min(1, srcY/maxSrcY))
												targetPrevY = float32(ratio * maxPrevY)
											} else {
												return
											}
										}
										if math.Abs(float64(targetPrevY-curPY)) <= 1.0 {
											return
										}
										sync.suppressPreviewOn = true
										sync.suppressPreviewY = targetPrevY
										sync.lastPreviewY = targetPrevY
										sync.hasLastPreviewY = true
										m.ReadScroll.ScrollTo(0, targetPrevY)
									})
								}
							}).
							Style(
								style.Grow(1),
								style.MinHeight(0),
								style.Width(style.Fill),
								style.Height(style.Fill),
							)
						focusTok := m.SetFocusEditorCallback(func() bool {
							if !edEl.Valid() {
								return false
							}
							edEl.Focus()
							return true
						})
						ui.OnCleanup(func() {
							sourceOutlineSync.Stop()
							m.ClearFocusEditorCallback(focusTok)
						})
						edEl.AutoFocus()
					})
				})

			// Keep the outer region non-scrolling (Overflow Clip) so ui.List on large docs
			// has a bounded viewport instead of mounting all rows into GTK4 AT-SPI.
			ui.Column().
				Key(automation.SemanticEditorPreviewPane).
				Role(ui.RoleRegion).
				Label("Preview Pane").
				Style(
					style.Grow(1),
					style.Basis(0),
					style.MinWidth(0),
					style.MinHeight(0),
					style.Height(style.Fill),
					style.Overflow(style.Clip),
					style.Background(th.CanvasBg),
					style.TextColor(th.TextColor),
				).
				Children(func() {
					ui.DynamicOn(func() string {
						var path string
						if m.DocPathSig != nil {
							path = m.DocPathSig.Get()
						}
						var assetRev uint64
						if m.AssetRevSig != nil {
							assetRev = m.AssetRevSig.Get()
						}
						large := false
						if m.LargeDocSig != nil {
							large = m.LargeDocSig.Get()
						} else if sess := m.ActiveSession(); sess != nil {
							large = sess.BlockCount() > splitPerBlockThreshold
						}
						return formatPreviewPaneKey(path, assetRev, large)
					}, func(k string) {
						var mdOpts *markdown.Options
						if m.Bridge != nil {
							mdOpts = m.Bridge.MarkdownOptions(ctx)
						}

						if strings.HasPrefix(k, "1|") {
							m.SetMarkdownView(nil)
							blockOpts := &markdown.Options{ShareSelection: true}
							if m.Bridge != nil {
								blockOpts = m.Bridge.MarkdownOptions(ctx)
								blockOpts.ShareSelection = true
							}

							listEl := ui.List(func() []previewBlockItem {
								raw := m.ContentSig.Get()
								if strings.Contains(raw, "[[") && m.BacklinksRevSig != nil {
									_ = m.BacklinksRevSig.Get()
								}
								return m.PreviewBlockItems(m.ActiveSession(), raw)
							}, func(it previewBlockItem) int {
								return it.Index
							}, func(it previewBlockItem, _ ui.ListRow) {
								idx := it.Index
								rowCol := ui.Column().
									Key(fmt.Sprintf("editor.preview.block.%d", idx)).
									Label(fmt.Sprintf("Preview Block %d", idx)).
									Style(
										style.Width(style.Fill),
										style.Padding(4, 16, 4, 16),
										style.Radius(4),
										style.Cursor(style.CursorPointer),
										style.Dynamic(func() style.Attr {
											if m.PreviewSyncBlockSig.Get() == idx {
												return activeBlockStyle
											}
											return inactiveBlockStyle
										}),
									).
									OnClick(func() {
										dispatch(fmt.Sprintf("%s%d", ActionEditorActivateBlockPrefix, idx))
									}).
									Children(func() {
										markdown.View(it.Text, blockOpts)
									})
								sync.gtBlockEls[idx] = rowCol
								ui.OnCleanup(func() {
									if sync.gtBlockEls[idx] == rowCol {
										delete(sync.gtBlockEls, idx)
									}
								})
							}).
								EstimatedRowHeight(56).
								Overscan(1).
								RowStyle(style.Of(style.Padding(0), style.Background(style.Transparent))).
								Style(
									style.Grow(1),
									style.MinHeight(0),
									style.Width(style.Fill),
									style.Height(style.Fill),
								)
							if m.ReadScroll != nil {
								listEl.TrackScroll(m.ReadScroll)
							}
							sync.isLarge = true
							sync.listEl = listEl
							sync.scrollCol = ui.Element{}
							sync.blockEls = nil
							clear(sync.gtBlockEls)
							ui.OnCleanup(func() {
								if sync.listEl == listEl {
									sync.listEl = nil
								}
								clear(sync.gtBlockEls)
							})
							sync.previewOutlineSync = func(y, maxY float32) {
								first, last := listEl.Visible()
								if last > first {
									m.SyncActiveHeadingForVisibleBlocks(first, last, maxY > 0 && y >= maxY-2)
								}
							}
							ui.Effect(func() {
								idx := m.PreviewSyncBlockSig.Get()
								if idx < 0 || idx == sync.lastSyncedBlock {
									return
								}
								sync.lastSyncedBlock = idx
								sync.suppressBlockSync = true
								listEl.ScrollTo(idx, style.Center)
								ctx.Post(func() {
									sync.suppressBlockSync = false
								})
							})
							return
						}

						blockEls := make(map[int]ui.Element)
						scrollCol := ui.Column().
							Style(
								style.Grow(1),
								style.MinHeight(0),
								style.Width(style.Fill),
								style.Height(style.Fill),
								style.Overflow(style.Scroll),
							)
						if m.ReadScroll != nil {
							scrollCol = scrollCol.TrackScroll(m.ReadScroll)
						}
						sync.isLarge = false
						sync.listEl = nil
						sync.scrollCol = scrollCol
						sync.blockEls = blockEls
						clear(sync.gtBlockEls)
						ui.OnCleanup(func() {
							if sync.scrollCol == scrollCol {
								sync.scrollCol = ui.Element{}
								sync.blockEls = nil
							}
						})
						sync.previewOutlineSync = func(y, maxY float32) {
							m.SyncActiveHeadingForScrollRatio(y, maxY)
						}
						scrollCol.Children(func() {
							ui.Column().
								Style(
									style.Width(style.Fill),
									style.Padding(16, 20, 24, 20),
								).
								Children(func() {
									ui.Dynamic(func() {
										rawContent := m.ContentSig.Get()
										docPath := m.DocPathSig.Get()
										_ = m.AssetRevSig.Get()
										if strings.Contains(rawContent, "[[") && m.BacklinksRevSig != nil {
											_ = m.BacklinksRevSig.Get()
										}
										sess := m.ActiveSession()

										var spans []doc.BlockSpan
										if sess != nil {
											spans = sess.BlockSpans()
										}
										if sess != nil && len(spans) > 0 && len(spans) <= splitPerBlockThreshold {
											m.SetMarkdownView(nil)
											blockOpts := &markdown.Options{ShareSelection: true}
											if m.Bridge != nil {
												blockOpts = m.Bridge.MarkdownOptions(ctx)
												blockOpts.ShareSelection = true
											}
											src := sess.NormalizedSource()
											if src == "" {
												src = rawContent
											}
											refDefs, refLabels := extractLinkRefDefsAndLabels(sess, src)
											clear(blockEls)

											ui.Column().
												Style(
													style.Width(style.Fill),
													style.Gap(4),
												).
												Children(func() {
													for _, span := range spans {
														idx := span.Index
														blockSrc := appendLinkRefDefsWithLabels(sess.BlockSource(span), refDefs, refLabels, span.Kind)
														blockSrc = m.ExpandMarkdownForPreview(docPath, blockSrc)

														blockEl := ui.Column().
															Key(fmt.Sprintf("editor.preview.block.%d", idx)).
															Label(fmt.Sprintf("Preview Block %d", idx)).
															Style(
																style.Width(style.Fill),
																style.Padding(4, 8, 4, 10),
																style.Radius(4),
																style.Cursor(style.CursorPointer),
																style.Dynamic(func() style.Attr {
																	if m.PreviewSyncBlockSig.Get() == idx {
																		return activeBlockStyle
																	}
																	return inactiveBlockStyle
																}),
															).
															OnClick(func() {
																dispatch(fmt.Sprintf("%s%d", ActionEditorActivateBlockPrefix, idx))
															}).
															Children(func() {
																markdown.View(blockSrc, blockOpts)
															})
														blockEls[idx] = blockEl
													}
												})
											return
										}

										clear(blockEls)
										mv := markdown.View(m.ContentSig, mdOpts)
										m.SetMarkdownView(mv)
									})
								})
						})
						ui.Effect(func() {
							idx := m.PreviewSyncBlockSig.Get()
							if idx < 0 || idx == sync.lastSyncedBlock {
								return
							}
							sync.lastSyncedBlock = idx
							if el, ok := blockEls[idx]; ok && el.Valid() {
								sync.suppressBlockSync = true
								el.ScrollIntoView(ui.ScrollIntoViewOptions{Align: style.Center})
								ctx.Post(func() {
									sync.suppressBlockSync = false
								})
							}
						})
					})
				})
		})
}
