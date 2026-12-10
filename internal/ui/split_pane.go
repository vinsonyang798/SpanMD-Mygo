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
						st.SetLineStyles(nil)
						st.SetReplacements(nil)
						st.SetBlocks(nil)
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

						editor.View(st).
							Style(
								style.Grow(1),
								style.MinHeight(0),
								style.Width(style.Fill),
								style.Height(style.Fill),
							).
							AutoFocus()
					})
				})

			// Right half: live-synchronized Markdown preview with per-block click-to-jump.
			rightCol := ui.Column().
				Key(automation.SemanticEditorPreviewPane).
				Role(ui.RoleRegion).
				Label("Preview Pane").
				Style(
					style.Grow(1),
					style.Basis(0),
					style.MinWidth(0),
					style.MinHeight(0),
					style.Height(style.Fill),
					style.Overflow(style.Scroll),
					style.Background(th.CanvasBg),
					style.TextColor(th.TextColor),
				)
			if m.ReadScroll != nil {
				rightCol = rightCol.TrackScroll(m.ReadScroll)
			}
			rightCol.Children(func() {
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

							var mdOpts *markdown.Options
							if m.Bridge != nil {
								mdOpts = m.Bridge.MarkdownOptions(ctx)
							}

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
}
