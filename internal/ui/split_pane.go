package ui

import (
	"context"
	"fmt"
	"slices"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/egoist/mygo/ui/markdown"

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
	out := make([]previewBlockItem, 0, len(spans))
	for _, span := range spans {
		start := max(0, min(span.Start, len(src)))
		end := max(start, min(span.End, len(src)))
		out = append(out, previewBlockItem{Index: span.Index, Text: src[start:end]})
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

	if m.ReadScroll != nil {
		ui.Effect(func() {
			m.SetScrollOffsetY(m.ReadScroll.Y())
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

						edEl := editor.View(st).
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
						sess := m.ActiveSession()
						return splitPreviewModeKey{
							path:     path,
							assetRev: assetRev,
							large:    sess != nil && sess.BlockCount() > splitPerBlockThreshold,
						}
					}, func(k splitPreviewModeKey) {
						var mdOpts *markdown.Options
						if m.Bridge != nil {
							mdOpts = m.Bridge.MarkdownOptions(ctx)
						}

						if k.large {
							m.SetMarkdownView(nil)
							blockOpts := mdOpts
							if blockOpts == nil {
								blockOpts = &markdown.Options{}
							}
							blockOpts.ShareSelection = true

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
							ui.Effect(func() {
								if idx := m.PreviewSyncBlockSig.Get(); idx >= 0 {
									listEl.ScrollTo(idx, style.Center)
								}
							})
							return
						}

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
											blockOpts := mdOpts
											if blockOpts == nil {
												blockOpts = &markdown.Options{}
											}
											blockOpts.ShareSelection = true
											// BlockSpan byte offsets index into the LF-normalized AST source, not CRLF serialized bytes.
											src := rawContent
											if sess.AST != nil {
												src = sess.AST.Source()
											} else if sess.Buffer != nil {
												src = sess.Buffer.String()
											}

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
														blockSrc := src[start:end]

														ui.Column().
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
													}
												})
											return
										}

										mv := markdown.View(m.ContentSig, mdOpts)
										m.SetMarkdownView(mv)
									})
								})
						})
					})
				})
		})
}
