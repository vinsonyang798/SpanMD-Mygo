package ui

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"math"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"github.com/egoist/mygo/ui/markdown/parser"

	"spanmd/internal/doc"
	spanfs "spanmd/internal/fs"
	"spanmd/internal/render"
)

const DefaultHandleCacheCapacity = 256

const DefaultImageCacheCapacity = 64

const noLRUIdx int32 = -1

type svgCacheKey struct {
	hash    [32]byte
	display bool
	fgHex   string
}

type imageCacheKey struct {
	docPath  string
	rawLink  string
	assetRev uint64
}

type HandleCacheStats struct {
	Len       int    `json:"len"`
	Cap       int    `json:"cap"`
	HighWater int    `json:"high_water"`
	Hits      uint64 `json:"hits"`
	Misses    uint64 `json:"misses"`
	Evictions uint64 `json:"evictions"`
	ImageLen  int    `json:"image_len"`
	ImageCap  int    `json:"image_cap"`
}

type lruNode[K comparable, V any] struct {
	key  K
	val  V
	prev int32
	next int32
}

type boundedLRU[K comparable, V any] struct {
	mu        sync.Mutex
	cap       int
	nodes     []lruNode[K, V]
	index     map[K]int32
	head      int32
	tail      int32
	hits      uint64
	misses    uint64
	evictions uint64
	highWater int
}

func newBoundedLRU[K comparable, V any](capacity int) *boundedLRU[K, V] {
	if capacity <= 0 {
		capacity = 1
	}
	return &boundedLRU[K, V]{
		cap:   capacity,
		nodes: make([]lruNode[K, V], 0, min(capacity, 64)),
		index: make(map[K]int32, min(capacity, 64)),
		head:  noLRUIdx,
		tail:  noLRUIdx,
	}
}

func (c *boundedLRU[K, V]) get(key K) (V, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if idx, ok := c.index[key]; ok {
		c.moveToFront(idx)
		c.hits++
		return c.nodes[idx].val, true
	}
	c.misses++
	var zero V
	return zero, false
}

func (c *boundedLRU[K, V]) put(key K, val V) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if idx, ok := c.index[key]; ok {
		c.nodes[idx].val = val
		c.moveToFront(idx)
		return
	}
	if len(c.nodes) < c.cap {
		idx := int32(len(c.nodes))
		c.nodes = append(c.nodes, lruNode[K, V]{
			key:  key,
			val:  val,
			prev: noLRUIdx,
			next: noLRUIdx,
		})
		c.index[key] = idx
		c.pushFront(idx)
		if len(c.index) > c.highWater {
			c.highWater = len(c.index)
		}
		return
	}

	victimIdx := c.tail
	delete(c.index, c.nodes[victimIdx].key)
	c.nodes[victimIdx].key = key
	c.nodes[victimIdx].val = val
	c.index[key] = victimIdx
	c.moveToFront(victimIdx)
	c.evictions++
	if len(c.index) > c.highWater {
		c.highWater = len(c.index)
	}
}

func (c *boundedLRU[K, V]) pushFront(idx int32) {
	c.nodes[idx].prev = noLRUIdx
	c.nodes[idx].next = c.head
	if c.head != noLRUIdx {
		c.nodes[c.head].prev = idx
	} else {
		c.tail = idx
	}
	c.head = idx
}

func (c *boundedLRU[K, V]) moveToFront(idx int32) {
	if idx == c.head {
		return
	}
	p := c.nodes[idx].prev
	n := c.nodes[idx].next
	if p != noLRUIdx {
		c.nodes[p].next = n
	}
	if n != noLRUIdx {
		c.nodes[n].prev = p
	} else {
		c.tail = p
	}
	c.pushFront(idx)
}

func (c *boundedLRU[K, V]) len() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.index)
}

func (c *boundedLRU[K, V]) evictionsCount() uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.evictions
}

func (c *boundedLRU[K, V]) statsSnapshot() (curLen, maxCap, highWater int, hits, misses, evictions uint64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.index), c.cap, c.highWater, c.hits, c.misses, c.evictions
}

func (c *boundedLRU[K, V]) clear() {
	c.mu.Lock()
	defer c.mu.Unlock()
	clear(c.nodes)
	c.nodes = c.nodes[:0]
	clear(c.index)
	c.head = noLRUIdx
	c.tail = noLRUIdx
}

type RenderBridge struct {
	engine render.RenderEngine
	fs     spanfs.WorkspaceFs

	mu         sync.RWMutex
	theme      SpanMDTheme
	docPath    string
	epoch      uint64
	imageEpoch uint64
	onLink     func(ctx *ui.Context, dest string)

	handles *boundedLRU[svgCacheKey, *ui.SVG]
	images  *boundedLRU[imageCacheKey, ui.ImageSource]
}

func NewRenderBridge(engine render.RenderEngine, workspaceFS spanfs.WorkspaceFs, theme SpanMDTheme, handleCap int) *RenderBridge {
	if handleCap <= 0 {
		handleCap = DefaultHandleCacheCapacity
	}
	return &RenderBridge{
		engine:  engine,
		fs:      workspaceFS,
		theme:   theme,
		epoch:   1,
		handles: newBoundedLRU[svgCacheKey, *ui.SVG](handleCap),
		images:  newBoundedLRU[imageCacheKey, ui.ImageSource](DefaultImageCacheCapacity),
	}
}

func (b *RenderBridge) SetDocPath(path string) {
	b.mu.Lock()
	b.docPath = path
	b.mu.Unlock()
}

func (b *RenderBridge) SetOnLink(fn func(ctx *ui.Context, dest string)) {
	b.mu.Lock()
	b.onLink = fn
	b.mu.Unlock()
}

func (b *RenderBridge) handleLink(ctx *ui.Context, dest string) {
	b.mu.RLock()
	fn := b.onLink
	b.mu.RUnlock()
	if fn != nil {
		fn(ctx, dest)
		return
	}
	if ctx != nil && ui.SafeToOpen(dest) {
		ctx.OpenURL(dest)
	}
}

func (b *RenderBridge) DocPath() string {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return b.docPath
}

func (b *RenderBridge) SetTheme(theme SpanMDTheme) {
	b.mu.Lock()
	if b.theme.Typography != theme.Typography || b.theme.Dark != theme.Dark {
		b.epoch++
	}
	b.theme = theme
	b.mu.Unlock()
}

func (b *RenderBridge) Theme() SpanMDTheme {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return b.theme
}

func (b *RenderBridge) themeAndEpoch() (SpanMDTheme, uint64) {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return b.theme, b.epoch
}

func (b *RenderBridge) docPathAndImageEpoch() (string, uint64) {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return b.docPath, b.imageEpoch
}

func (b *RenderBridge) imageEpochNow() uint64 {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return b.imageEpoch
}

func (b *RenderBridge) HandleCacheCap() int { return b.handles.cap }

func (b *RenderBridge) HandleCacheLen() int { return b.handles.len() }

func (b *RenderBridge) HandleCacheEvictions() uint64 { return b.handles.evictionsCount() }

func (b *RenderBridge) Stats() HandleCacheStats {
	curLen, maxCap, highWater, hits, misses, evictions := b.handles.statsSnapshot()
	imgLen, imgCap, _, _, _, _ := b.images.statsSnapshot()
	return HandleCacheStats{
		Len:       curLen,
		Cap:       maxCap,
		HighWater: highWater,
		Hits:      hits,
		Misses:    misses,
		Evictions: evictions,
		ImageLen:  imgLen,
		ImageCap:  imgCap,
	}
}

func (b *RenderBridge) clearHandleCache() { b.handles.clear() }

// ClearImageCache empties the cached LivePreview ui.ImageSource entries and bumps the image epoch
// so stale in-flight async loads cannot re-populate invalidated entries.
func (b *RenderBridge) ClearImageCache() {
	if b == nil {
		return
	}
	b.mu.Lock()
	b.imageEpoch++
	b.mu.Unlock()
	if b.images != nil {
		b.images.clear()
	}
}

func (b *RenderBridge) MeasureTextFunc(ctx *ui.Context, fontSizePx float32) render.TextMeasureFunc {
	if ctx == nil || fontSizePx <= 0 {
		return nil
	}
	typo := b.Theme().Typography
	return func(text string, bold, italic, mono bool) (float64, bool) {
		st := style.FontSize(fontSizePx)
		if mono && typo.MonoFont != "" {
			st = style.Of(st, style.Font(typo.MonoFont))
		} else if typo.ProseFont != "" {
			st = style.Of(st, style.Font(typo.ProseFont))
		}
		if bold {
			st = style.Of(st, style.FontWeight(style.Bold))
		}
		if italic {
			st = style.Of(st, style.Italic(true))
		}
		layout := ctx.ShapeText(text, st, 0)
		adv := layout.Width
		if len(layout.Lines) > 0 && layout.Lines[0].Width > adv {
			adv = layout.Lines[0].Width
		}
		if strings.HasSuffix(text, " ") {
			// mygo ShapeText trims trailing ASCII space (internal/text/layout.go hangs()).
			adv += 0.28 * fontSizePx
		}
		return float64(adv / fontSizePx), adv > 0
	}
}

type ExplicitSVG struct {
	doc *ui.SVG
}

func (s ExplicitSVG) Valid() bool { return s.doc != nil }

func (s ExplicitSVG) Size() (float32, float32) {
	if s.doc == nil {
		return 0, 0
	}
	return s.doc.Size()
}

// snapFittedSVGRect snaps the fitted SVG origin and size to whole device pixels so
// Painter.Image(*SVG) produces an identical integer pictureKey{doc, w, h} across
// fractional scroll positions instead of thrashing MyGo's e.pictures SVG cache.
func snapFittedSVGRect(r ui.Rect, sw, sh, scale float32, fit ui.Fit) ui.Rect {
	if r.W <= 0 || r.H <= 0 || sw <= 0 || sh <= 0 {
		return r
	}
	if scale <= 0 {
		scale = 1
	}
	dstW, dstH := r.W, r.H
	if fit != ui.FillBox {
		k := min(r.W/sw, r.H/sh)
		dstW = sw * k
		dstH = sh * k
	}
	if dstW <= 0 || dstH <= 0 {
		return r
	}
	pixW := float32(math.Max(1, math.Round(float64(dstW*scale))))
	pixH := float32(math.Max(1, math.Round(float64(dstH*scale))))
	snappedW := pixW / scale
	snappedH := pixH / scale
	snappedX := float32(math.Floor(float64((r.X+(r.W-snappedW)*0.5)*scale)+0.5)) / scale
	snappedY := float32(math.Floor(float64((r.Y+(r.H-snappedH)*0.5)*scale)+0.5)) / scale
	return ui.Rect{X: snappedX, Y: snappedY, W: snappedW, H: snappedH}
}

func (s ExplicitSVG) Draw(p *ui.Painter, r ui.Rect, fit ui.Fit) {
	if s.doc == nil || p == nil {
		return
	}
	sw, sh := s.doc.Size()
	if sw <= 0 || sh <= 0 {
		p.Image(s.doc, r, fit)
		return
	}
	snapped := snapFittedSVGRect(r, sw, sh, p.Scale(), fit)
	p.Image(s.doc, snapped, ui.FillBox)
}

func (s ExplicitSVG) Element(fit ui.Fit, attrs ...style.Attr) ui.Element {
	return ui.Box().
		Role(ui.RoleImage).
		Style(attrs...).
		Draw(func(p *ui.Painter, r ui.Rect) {
			s.Draw(p, r, fit)
		})
}

func (s ExplicitSVG) Image() *ui.ImageElement {
	return ui.Image(s.doc)
}

func (b *RenderBridge) ResolveExplicitSVG(svgBytes []byte, display bool, fgHex string) (ExplicitSVG, error) {
	if len(svgBytes) == 0 {
		return ExplicitSVG{}, errors.New("empty SVG bytes")
	}
	key := svgCacheKey{
		hash:    sha256.Sum256(svgBytes),
		display: display,
		fgHex:   fgHex,
	}
	if cached, ok := b.handles.get(key); ok {
		return ExplicitSVG{doc: cached}, nil
	}
	explicit := render.WithExplicitColor(svgBytes, fgHex)
	parsed, err := ui.ParseSVG(explicit)
	if err != nil {
		return ExplicitSVG{}, err
	}
	b.handles.put(key, parsed)
	return ExplicitSVG{doc: parsed}, nil
}

func (b *RenderBridge) RenderInlineMath(ctx *ui.Context, tex string, size float32) (markdown.InlineObject, bool) {
	if b.engine == nil {
		return markdown.InlineObject{}, false
	}
	th, epoch := b.themeAndEpoch()
	var measureFn render.TextMeasureFunc
	if render.Precheck(tex).Reason&render.ReasonNonASCII != 0 {
		measureFn = b.MeasureTextFunc(ctx, size)
	} else {
		epoch = 0
	}
	art, err := b.engine.RenderMath(context.Background(), render.MathRequest{
		LaTeX:        tex,
		Display:      false,
		FontSizePx:   size,
		MeasureText:  measureFn,
		MeasureEpoch: epoch,
	})
	if err != nil || art == nil || len(art.SVG) == 0 ||
		art.Tier == render.TierSourcePill || art.Tier == render.TierErrorCard {
		return markdown.InlineObject{}, false
	}
	svgDoc, err := b.ResolveExplicitSVG(art.SVG, false, th.ForegroundHex)
	if err != nil {
		return markdown.InlineObject{}, false
	}

	w := float32(art.Metrics.WidthEm) * size
	h := float32(art.Metrics.AscentEm) * size
	d := float32(art.Metrics.DescentEm) * size
	if w <= 0 || h <= 0 {
		sw, sh := svgDoc.Size()
		w, h = sw, sh
	}
	w = max(w, 4)
	h = max(h, size*0.5)
	d = max(d, 0)

	return markdown.InlineObject{
		Width:  w,
		Height: h,
		Depth:  d,
		Draw: func(p *ui.Painter, r ui.Rect) {
			svgDoc.Draw(p, r, ui.Contain)
		},
	}, true
}

func (b *RenderBridge) BuildDisplayMathBlock(ctx *ui.Context, tex string) {
	th, epoch := b.themeAndEpoch()
	if b.engine == nil {
		b.renderMathErrorCard(th, "NO_ENGINE", "render engine unavailable", tex)
		return
	}
	emPx := max(th.Typography.BaseFontSize, 14) * 1.1
	var measureFn render.TextMeasureFunc
	if render.Precheck(tex).Reason&render.ReasonNonASCII != 0 {
		measureFn = b.MeasureTextFunc(ctx, emPx)
	} else {
		epoch = 0
	}
	art, err := b.engine.RenderMath(context.Background(), render.MathRequest{
		LaTeX:        tex,
		Display:      true,
		FontSizePx:   emPx,
		MeasureText:  measureFn,
		MeasureEpoch: epoch,
	})
	if err != nil {
		b.renderMathErrorCard(th, "RENDER_ERR", err.Error(), tex)
		return
	}

	switch art.Tier {
	case render.TierSourcePill:
		b.renderSourcePillCard(th, tex)
		return
	case render.TierErrorCard:
		b.renderMathErrorCard(th, art.ErrorCode, art.ErrorDetail, tex)
		return
	}

	svgDoc, perr := b.ResolveExplicitSVG(art.SVG, true, th.ForegroundHex)
	if perr != nil {
		b.renderMathErrorCard(th, "SVG_PARSE", perr.Error(), tex)
		return
	}

	w := float32(art.Metrics.WidthEm) * emPx
	h := float32(art.Metrics.AscentEm+art.Metrics.DescentEm) * emPx
	if w <= 0 || h <= 0 {
		sw, sh := svgDoc.Size()
		w, h = sw, sh
	}
	w = max(w, 12)
	h = max(h, 24)

	ui.Column().Style(
		style.Background(th.CardBg),
		style.BorderWidth(1),
		style.BorderColor(th.CardBorder),
		style.Radius(8),
		style.Padding(10, 14, 10, 14),
		style.Gap(6),
		style.Width(style.Percent(100)),
	).Children(func() {
		ui.Row().Style(style.Width(style.Percent(100)), style.Align(style.Center)).Children(func() {
			ui.Box().Style(style.Grow(1), style.Basis(0))
			svgDoc.Element(ui.Contain,
				style.Width(w),
				style.Height(h),
				style.MaxWidth(style.Percent(100)),
			)
			if len(art.RowTags) > 0 {
				ui.Column().Style(
					style.Grow(1),
					style.Basis(0),
					style.Align(style.End),
					style.Justify(style.SpaceAround),
					style.Height(h),
				).Children(func() {
					for _, tag := range art.RowTags {
						lbl := tag
						if lbl == "" {
							lbl = " "
						}
						ui.Text(lbl).Style(style.TextColor(th.MutedText), style.FontSize(14))
					}
				})
			} else {
				ui.Box().Style(style.Grow(1), style.Basis(0))
			}
		})
		if len(art.DegradeNotes) > 0 {
			ui.Text("Note: "+strings.Join(art.DegradeNotes, " · ")).
				Style(style.TextColor(th.MutedText), style.FontSize(11))
		}
	})
}

func (b *RenderBridge) renderSourcePillCard(th SpanMDTheme, tex string) {
	ui.Column().Style(
		style.Background(th.PillBg),
		style.BorderWidth(1),
		style.BorderColor(th.PillBorder),
		style.Radius(8),
		style.Padding(8, 12, 8, 12),
		style.Gap(4),
		style.Width(style.Percent(100)),
	).Children(func() {
		ui.Text("[Extended Syntax · Source Retained]").
			Style(style.TextColor(th.PillText), style.FontSize(12), style.FontWeight(style.Semibold))
		ui.Text("$$ "+tex+" $$").
			Style(style.TextColor(th.TextColor), style.Font(th.Typography.MonoFont), style.FontSize(13))
	})
}

func (b *RenderBridge) renderMathErrorCard(th SpanMDTheme, code, detail, raw string) {
	title := "[Math Syntax Error]"
	if code != "" {
		title = fmt.Sprintf("[Math Error · %s]", code)
	}
	if detail != "" {
		title += " " + detail
	}
	ui.Column().Style(
		style.Background(th.ErrorBg),
		style.BorderWidth(1),
		style.BorderColor(th.ErrorBorder),
		style.Radius(8),
		style.Padding(8, 12, 8, 12),
		style.Gap(4),
		style.Width(style.Percent(100)),
	).Children(func() {
		ui.Text(title).Style(style.TextColor(th.ErrorText), style.FontSize(12), style.FontWeight(style.Semibold))
		ui.Text(raw).Style(style.TextColor(th.TextColor), style.Font(th.Typography.MonoFont), style.FontSize(13))
	})
}

func (b *RenderBridge) BuildMermaidBlock(src string) {
	th := b.Theme()
	if b.engine == nil {
		b.renderMermaidFallback(th, "render engine unavailable", src)
		return
	}
	art, err := b.engine.RenderMermaid(context.Background(), src, th.Dark)
	if err != nil {
		b.renderMermaidFallback(th, err.Error(), src)
		return
	}
	if art == nil || art.IsFallback || len(art.SVG) == 0 {
		msg := "diagram fallback"
		if art != nil && art.ErrorMsg != "" {
			msg = art.ErrorMsg
		}
		b.renderMermaidFallback(th, msg, src)
		return
	}

	svgDoc, perr := b.ResolveExplicitSVG(art.SVG, true, th.ForegroundHex)
	if perr != nil {
		b.renderMermaidFallback(th, perr.Error(), src)
		return
	}

	w, h := art.WidthPx, art.HeightPx
	if w <= 0 || h <= 0 {
		w, h = svgDoc.Size()
	}
	if w <= 0 || h <= 0 {
		w, h = 420, 180
	}
	const maxW, maxViewportH float32 = 820, 480
	const minReadableScale float32 = 0.55
	scale := float32(1.0)
	if scale*w > maxW {
		scale = max(minReadableScale, maxW/w)
	}
	drawW := w * scale
	drawH := h * scale
	if drawH < 80 {
		boost := min(80/drawH, maxW/max(drawW, 1))
		drawW *= boost
		drawH *= boost
	}
	needsScroll := drawH > maxViewportH || drawW > maxW+0.5
	headerLabel := "Mermaid Diagram"
	if needsScroll {
		headerLabel = "Mermaid Diagram (scroll)"
	}

	ui.Column().Style(
		style.Background(th.CardBg),
		style.BorderWidth(1),
		style.BorderColor(th.CardBorder),
		style.Radius(8),
		style.Padding(12, 16, 12, 16),
		style.Gap(8),
		style.Width(style.Percent(100)),
		style.Align(style.Center),
	).Children(func() {
		ui.Row().Style(style.Width(style.Percent(100)), style.Justify(style.SpaceBetween)).Children(func() {
			ui.Text(headerLabel).Style(style.TextColor(th.MutedText), style.FontSize(11), style.FontWeight(style.Semibold))
		})
		if needsScroll {
			scrollStyle := []style.Attr{
				style.Width(style.Percent(100)),
				style.MaxHeight(maxViewportH),
				style.Overflow(style.Scroll),
			}
			if drawW <= maxW+0.5 {
				scrollStyle = append(scrollStyle, style.Align(style.Center))
			}
			ui.Column().Style(scrollStyle...).Children(func() {
				svgDoc.Element(ui.Contain,
					style.Width(drawW),
					style.Height(drawH),
					style.Shrink(0),
				)
			})
		} else {
			svgDoc.Element(ui.Contain,
				style.Width(drawW),
				style.Height(drawH),
				style.MaxWidth(style.Percent(100)),
			)
		}
	})
}

func (b *RenderBridge) renderMermaidFallback(th SpanMDTheme, msg, src string) {
	ui.Column().Style(
		style.Background(th.ErrorBg),
		style.BorderWidth(1),
		style.BorderColor(th.ErrorBorder),
		style.Radius(8),
		style.Padding(8, 12, 8, 12),
		style.Gap(4),
		style.Width(style.Percent(100)),
	).Children(func() {
		ui.Text("[Mermaid Fallback] "+msg).Style(style.TextColor(th.ErrorText), style.FontSize(12), style.FontWeight(style.Semibold))
		ui.Text(strings.TrimSpace(src)).Style(style.TextColor(th.TextColor), style.Font(th.Typography.MonoFont), style.FontSize(12))
	})
}

func (b *RenderBridge) LoadMarkdownImage(rawLink string) (ui.ImageSource, error) {
	return b.LoadMarkdownImageForDoc(b.DocPath(), rawLink)
}

func (b *RenderBridge) LoadMarkdownImageForDoc(docPath, rawLink string) (ui.ImageSource, error) {
	if b.fs == nil {
		return nil, errors.New("workspace filesystem not configured")
	}
	ctx := context.Background()
	resolved, err := b.fs.ResolveAsset(ctx, docPath, rawLink)
	if err != nil {
		return nil, err
	}
	switch resolved.Kind {
	case spanfs.AssetDataURI:
		return decodeDataURIImage(resolved.RawURI, b.Theme().ForegroundHex)
	case spanfs.AssetLocal:
		data, err := b.fs.ReadBytes(ctx, resolved.LocalPath)
		if err != nil {
			return nil, err
		}
		if strings.EqualFold(filepath.Ext(resolved.LocalPath), ".svg") {
			return ui.ParseSVG(render.WithExplicitColor(data, b.Theme().ForegroundHex))
		}
		return decodeBoundedBitmap(data)
	case spanfs.AssetExternal:
		return nil, fmt.Errorf("external image fetch disabled offline: %s", resolved.RawURI)
	default:
		return nil, fmt.Errorf("unsupported asset kind for %q", rawLink)
	}
}

func decodeDataURIImage(rawURI, fgHex string) (ui.ImageSource, error) {
	const scheme = "data:"
	maxURILen := int(MaxImageFileBytes)*4/3 + 1024
	if len(rawURI) > maxURILen {
		return nil, fmt.Errorf("data URI exceeds max image size")
	}
	if len(rawURI) < len(scheme) || !strings.EqualFold(rawURI[:len(scheme)], scheme) {
		return nil, errors.New("not a data URI")
	}
	rest := rawURI[len(scheme):]
	meta, payload, ok := strings.Cut(rest, ",")
	if !ok {
		return nil, errors.New("malformed data URI")
	}
	isBase64 := false
	isSVG := false
	for _, part := range strings.Split(meta, ";") {
		p := strings.ToLower(strings.TrimSpace(part))
		switch p {
		case "base64":
			isBase64 = true
		case "image/svg+xml":
			isSVG = true
		}
	}
	var data []byte
	var err error
	if isBase64 {
		data, err = base64.StdEncoding.DecodeString(strings.TrimSpace(payload))
		if err != nil {
			data, err = base64.RawStdEncoding.DecodeString(strings.TrimSpace(payload))
		}
	} else {
		decoded, decErr := url.PathUnescape(payload)
		if decErr == nil {
			data = []byte(decoded)
		} else {
			err = decErr
		}
	}
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > MaxImageFileBytes {
		return nil, fmt.Errorf("image payload (%d bytes) exceeds max %d bytes", len(data), MaxImageFileBytes)
	}
	if isSVG {
		return ui.ParseSVG(render.WithExplicitColor(data, fgHex))
	}
	return decodeBoundedBitmap(data)
}

func (b *RenderBridge) BuildImageBlock(ctx *ui.Context, dest, alt string, onLoaded func()) {
	if ctx == nil {
		ctx = ui.Current()
	}
	th := b.Theme()
	if strings.TrimSpace(dest) == "" {
		return
	}
	capturedDocPath, capturedEpoch := b.docPathAndImageEpoch()
	key := imageCacheKey{
		docPath:  capturedDocPath,
		rawLink:  dest,
		assetRev: capturedEpoch,
	}
	if b.images != nil {
		if cached, ok := b.images.get(key); ok && cached != nil {
			renderImageCard(cached, alt, th)
			return
		}
	}

	placeholderLabel := alt
	if placeholderLabel == "" {
		placeholderLabel = dest
	}

	sig := ui.NewSignal[ui.ImageSource](nil)
	errSig := ui.NewSignal("")
	var alive atomic.Bool
	alive.Store(true)
	ui.OnCleanup(func() { alive.Store(false) })

	go func() {
		src, err := b.LoadMarkdownImageForDoc(capturedDocPath, dest)
		if err != nil {
			msg := err.Error()
			if ctx != nil {
				ctx.Post(func() {
					if alive.Load() {
						errSig.Set(msg)
						if onLoaded != nil {
							onLoaded()
						}
					}
				})
			}
			return
		}
		if src != nil && b.images != nil && b.imageEpochNow() == capturedEpoch {
			b.images.put(key, src)
		}
		if ctx != nil {
			ctx.Post(func() {
				if alive.Load() && b.imageEpochNow() == capturedEpoch {
					sig.Set(src)
					if onLoaded != nil {
						onLoaded()
					}
				}
			})
		}
	}()

	ui.Show(func() bool {
		return sig.Get() != nil
	}, func() {
		renderImageCard(sig.Peek(), alt, th)
	}, func() {
		ui.Row().
			Role(ui.RoleImage).
			Label(placeholderLabel).
			Style(
				style.Background(th.CardBg),
				style.BorderWidth(1),
				style.BorderColor(th.CardBorder),
				style.Radius(6),
				style.Padding(6, 10, 6, 10),
				style.Width(style.Percent(100)),
			).
			Children(func() {
				ui.Text(func() string {
					if e := errSig.Get(); e != "" {
						return "[Image error: " + e + "]"
					}
					return placeholderLabel
				}).Style(style.TextColor(th.MutedText), style.FontSize(12))
			})
	})
}

func renderImageCard(src ui.ImageSource, alt string, th SpanMDTheme) {
	if src == nil {
		return
	}
	w, h := ui.ImageSize(src)
	if w <= 0 || h <= 0 {
		w, h = 240, 120
	}
	const maxW, maxH float32 = 720, 440
	scale := float32(1.0)
	if w > maxW {
		scale = min(scale, maxW/w)
	}
	if h > maxH {
		scale = min(scale, maxH/h)
	}
	drawW := max(w*scale, 24)
	drawH := max(h*scale, 24)

	label := alt
	if label == "" {
		label = "Image"
	}

	ui.Column().Style(
		style.Background(th.CardBg),
		style.BorderWidth(1),
		style.BorderColor(th.CardBorder),
		style.Radius(6),
		style.Padding(8, 12, 8, 12),
		style.Gap(4),
		style.Width(style.Percent(100)),
		style.Align(style.Start),
	).Children(func() {
		if svgDoc, ok := src.(*ui.SVG); ok && svgDoc != nil {
			ExplicitSVG{doc: svgDoc}.Element(ui.Contain,
				style.Width(drawW),
				style.Height(drawH),
				style.MaxWidth(style.Percent(100)),
				style.Radius(4),
				style.Overflow(style.Clip),
			).Label(label)
		} else {
			ui.Image(func() ui.ImageSource { return src }).
				Fit(ui.Contain).
				Label(label).
				Style(
					style.Width(drawW),
					style.Height(drawH),
					style.MaxWidth(style.Percent(100)),
					style.Radius(4),
				)
		}
		if alt != "" {
			ui.Text(alt).Style(style.TextColor(th.MutedText), style.FontSize(11))
		}
	})
}

const searchLineAnchorPrefix = "__spanmd_line:"

func lineStartByteOffset(src string, line int) int {
	if line <= 0 {
		return 0
	}
	off := 0
	for i := 0; i < line && off < len(src); i++ {
		nl := strings.IndexByte(src[off:], '\n')
		if nl < 0 {
			return len(src)
		}
		off += nl + 1
	}
	return off
}

func resolveSpanMDAnchorBlock(d *parser.Document, name string) int {
	if d == nil || !strings.HasPrefix(name, searchLineAnchorPrefix) {
		return -1
	}
	lineStr := strings.TrimPrefix(name, searchLineAnchorPrefix)
	line, err := strconv.Atoi(lineStr)
	if err != nil || line < 0 {
		return -1
	}
	src := d.Source()
	off := lineStartByteOffset(src, line)
	lineEnd := len(src)
	if off < len(src) {
		if nl := strings.IndexByte(src[off:], '\n'); nl >= 0 {
			lineEnd = off + nl
		}
	}
	best := -1
	bestSpan := int(^uint(0) >> 1)
	lastBefore := -1
	for i := 1; i < d.Len(); i++ {
		b := d.Block(i)
		switch b.Kind {
		case parser.Root, parser.TableRow, parser.TableCell, parser.Frontmatter:
			continue
		}
		if b.Start <= lineEnd {
			lastBefore = i
			if off < b.End || (off == b.End && b.End > b.Start) {
				if span := b.End - b.Start; span < bestSpan {
					bestSpan = span
					best = i
				}
			}
		} else {
			break
		}
	}
	if best > 0 {
		return best
	}
	return lastBefore
}

func (b *RenderBridge) MarkdownOptions(ctx *ui.Context) *markdown.Options {
	th := b.Theme()
	return &markdown.Options{
		Theme:       th.MarkdownTheme(),
		Extensions:  doc.DefaultMarkdownExtensions,
		AnchorBlock: resolveSpanMDAnchorBlock,
		LoadImage:   b.LoadMarkdownImage,
		OnLink:      func(url string) { b.handleLink(ctx, url) },
		InlineMath: func(tex string, size float32) (markdown.InlineObject, bool) {
			return b.RenderInlineMath(ctx, tex, size)
		},
		Math: func(tex string) {
			b.BuildDisplayMathBlock(ctx, tex)
		},
		Code: map[string]func(cb *markdown.CodeBlockView){
			"mermaid": func(cb *markdown.CodeBlockView) {
				ui.Dynamic(func() {
					b.BuildMermaidBlock(cb.Code())
				})
			},
		},
	}
}
