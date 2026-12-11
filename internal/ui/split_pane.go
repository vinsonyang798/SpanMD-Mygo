package ui

import (
	"context"
	"fmt"
	"math"
	"slices"
	"strings"
	"sync/atomic"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/egoist/mygo/ui/markdown"
	"github.com/egoist/mygo/ui/markdown/parser"

	"spanmd/internal/automation"
	"spanmd/internal/doc"
)

const splitPerBlockThreshold = 64

type splitEditorSyncKey struct {
	ver  uint64
	sels []editor.Selection
}

type splitPreviewModeKey struct {
	path     string
	assetRev uint64
	large    bool
}

type previewBlockItem struct {
	Index int
	Text  string
}

type splitScrollSync struct {
	alive              atomic.Bool
	activeSess         *doc.DocumentSession
	activeState        *editor.State
	lastSourceY        float64
	hasLastSourceY     bool
	lastPreviewY       float32
	hasLastPreviewY    bool
	lastSyncedBlock    int
	suppressSourceOn   bool
	suppressSourceY    float64
	suppressPreviewOn  bool
	suppressPreviewY   float32
	suppressBlockSync  bool
	sourcePostPending  bool
	pendingSourceY     float64
	previewPostPending bool
	pendingPreviewY    float32
	lastPreviewJumpSeq uint64
	previewOutlineSync func(y, maxY float32)
}

type refDefByteRange struct {
	start int
	end   int
}

func appendLinkRefDefsIfNeeded(blockSrc, refDefs string, kind parser.Kind) string {
	if refDefs == "" || !strings.Contains(blockSrc, "[") {
		return blockSrc
	}
	switch kind {
	case parser.CodeBlock, parser.MathBlock, parser.HTMLBlock, parser.Frontmatter:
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

// extractLinkRefDefsBlock scans src for CommonMark link reference definitions outside raw blocks
// (CodeBlock/MathBlock/HTMLBlock/Frontmatter), excluding footnote definitions ([^label]:).
func extractLinkRefDefsBlock(sess *doc.DocumentSession, src string) string {
	if !strings.Contains(src, "]:") {
		return ""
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

	type lineSlice struct {
		start int
		raw   string
	}
	var lines []lineSlice
	pos := 0
	for pos < len(src) {
		nl := strings.IndexByte(src[pos:], '\n')
		var lineEnd, nextPos int
		if nl < 0 {
			lineEnd = len(src)
			nextPos = len(src)
		} else {
			lineEnd = pos + nl
			nextPos = lineEnd + 1
		}
		raw := strings.TrimSuffix(src[pos:lineEnd], "\r")
		lines = append(lines, lineSlice{start: pos, raw: raw})
		pos = nextPos
	}

	exIdx := 0
	isExcluded := func(off int) bool {
		for exIdx < len(excluded) && off >= excluded[exIdx].end {
			exIdx++
		}
		return exIdx < len(excluded) && off >= excluded[exIdx].start && off < excluded[exIdx].end
	}

	var defs []string
	for i := 0; i < len(lines); i++ {
		if isExcluded(lines[i].start) {
			continue
		}
		raw := lines[i].raw
		trimmed := strings.TrimLeft(raw, " ")
		if len(raw)-len(trimmed) > 3 || !strings.HasPrefix(trimmed, "[") || strings.HasPrefix(trimmed, "[^") {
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
			continue
		}
		if strings.TrimSpace(trimmed[1:labelEnd]) == "" {
			continue
		}

		afterColon := strings.TrimSpace(trimmed[labelEnd+2:])
		lastLine := i
		hasDest := false
		hasTitle := false
		if afterColon != "" {
			hasDest, hasTitle = isValidRefDestAndOptTitle(afterColon)
		} else if i+1 < len(lines) && !isExcluded(lines[i+1].start) {
			nextTrimmed := strings.TrimSpace(lines[i+1].raw)
			if nextTrimmed != "" {
				hasDest, hasTitle = isValidRefDestAndOptTitle(nextTrimmed)
				if hasDest {
					lastLine = i + 1
				}
			}
		}
		if !hasDest {
			continue
		}
		if !hasTitle && lastLine+1 < len(lines) && !isExcluded(lines[lastLine+1].start) {
			candTitle := strings.TrimSpace(lines[lastLine+1].raw)
			if candTitle != "" && isSingleLineRefTitle(candTitle) {
				lastLine++
			}
		}
		var defBuf strings.Builder
		for k := i; k <= lastLine; k++ {
			if k > i {
				defBuf.WriteByte('\n')
			}
			defBuf.WriteString(lines[k].raw)
		}
		defs = append(defs, defBuf.String())
		i = lastLine
	}
	return strings.Join(defs, "\n")
}

func buildPreviewBlockItems(sess *doc.DocumentSession, rawContent string) []previewBlockItem {
	if sess == nil {
		return nil
	}
	spans := sess.BlockSpans()
	if len(spans) == 0 {
		return nil
	}
	src := rawContent
	if sess.AST != nil {
		src = sess.AST.Source()
	} else if sess.Buffer != nil {
		src = sess.Buffer.String()
	}
	refDefs := extractLinkRefDefsBlock(sess, src)
	out := make([]previewBlockItem, 0, len(spans))
	for _, span := range spans {
		start := max(0, min(span.Start, len(src)))
		end := max(start, min(span.End, len(src)))
		out = append(out, previewBlockItem{
			Index: span.Index,
			Text:  appendLinkRefDefsIfNeeded(src[start:end], refDefs, span.Kind),
		})
	}
	return out
}

// BuildSplitPane mounts the ModeSplit 50/50 horizontal editor + synchronized preview pane.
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
	sync := &splitScrollSync{lastSyncedBlock: -1, lastPreviewJumpSeq: m.OutlineJumpSeq()}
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
					var targetSrcY float64
					if curPY <= 0.5 {
						targetSrcY = 0
					} else if maxPrevY > 0.5 {
						ratio := float64(curPY) / maxPrevY
						if ratio < 0 {
							ratio = 0
						} else if ratio > 1 {
							ratio = 1
						}
						targetSrcY = ratio * maxSrcY
					} else {
						return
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
			// Left half: raw Markdown editor bound to the active DocumentSession.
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
						// Clear any LivePreview decorations before mounting Split source editor.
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

						// Watch runs sync via ctx.Post (off the reactive flush stack) so st.Selection()->ensure()
						// inside WorkspaceModel.syncEditorState never re-entrantly deadlocks on m.mu.
						ui.WatchFunc(func() splitEditorSyncKey {
							return splitEditorSyncKey{
								ver:  st.Version(),
								sels: st.Selections(),
							}
						}, func(_, _ splitEditorSyncKey) {
							ctx.Post(func() {
								m.SyncFromEditor()
							})
						}, func(a, b splitEditorSyncKey) bool {
							return a.ver == b.ver && slices.Equal(a.sels, b.sels)
						})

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
										if maxPrevY <= 0.5 {
											return
										}
										var targetPrevY float32
										if srcY <= 0.5 {
											targetPrevY = 0
										} else if maxSrcY > 0.5 {
											ratio := srcY / maxSrcY
											if ratio < 0 {
												ratio = 0
											} else if ratio > 1 {
												ratio = 1
											}
											targetPrevY = float32(ratio * maxPrevY)
										} else {
											return
										}
										if math.Abs(float64(targetPrevY-m.ReadScroll.Y())) <= 1.0 {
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

			// Right half: live-synchronized Markdown preview with per-block click-to-jump.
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
					ui.DynamicOn(func() splitPreviewModeKey {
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
						return splitPreviewModeKey{
							path:     path,
							assetRev: assetRev,
							large:    large,
						}
					}, func(k splitPreviewModeKey) {
						var mdOpts *markdown.Options
						if m.Bridge != nil {
							mdOpts = m.Bridge.MarkdownOptions(ctx)
						}

						if k.large {
							m.SetMarkdownView(nil)
							blockOpts := &markdown.Options{ShareSelection: true}
							if m.Bridge != nil {
								blockOpts = m.Bridge.MarkdownOptions(ctx)
								blockOpts.ShareSelection = true
							}

							listEl := ui.List(func() []previewBlockItem {
								raw := m.ContentSig.Get()
								return m.PreviewBlockItems(m.ActiveSession(), raw)
							}, func(it previewBlockItem) int {
								return it.Index
							}, func(it previewBlockItem, _ ui.ListRow) {
								idx := it.Index
								ui.Column().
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
										_ = m.DocPathSig.Get()
										_ = m.AssetRevSig.Get()
										sess := m.ActiveSession()

										var spans []doc.BlockSpan
										if sess != nil {
											spans = sess.BlockSpans()
										}
										if sess != nil && len(spans) > 0 && len(spans) <= splitPerBlockThreshold {
											m.SetMarkdownView(nil)
											// Leave root non-selectable on per-block views so clicks on rendered text
											// bubble to the block wrapper's OnClick (editor.activate_block:<idx>).
											blockOpts := &markdown.Options{ShareSelection: true}
											if m.Bridge != nil {
												blockOpts = m.Bridge.MarkdownOptions(ctx)
												blockOpts.ShareSelection = true
											}
											// BlockSpan byte offsets index into the LF-normalized AST source, not CRLF serialized bytes.
											src := rawContent
											if sess.AST != nil {
												src = sess.AST.Source()
											} else if sess.Buffer != nil {
												src = sess.Buffer.String()
											}
											refDefs := extractLinkRefDefsBlock(sess, src)
											clear(blockEls)

											ui.Column().
												Style(
													style.Width(style.Fill),
													style.Gap(4),
												).
												Children(func() {
													for _, span := range spans {
														idx := span.Index
														start := max(0, min(span.Start, len(src)))
														end := max(start, min(span.End, len(src)))
														blockSrc := appendLinkRefDefsIfNeeded(src[start:end], refDefs, span.Kind)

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
