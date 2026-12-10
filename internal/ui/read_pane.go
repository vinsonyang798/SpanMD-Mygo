package ui

import (
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	"spanmd/internal/automation"
)

type readPaneKey struct {
	path     string
	assetRev uint64
	large    bool
}

// BuildReadPane mounts the scrollable Markdown viewer with RenderBridge math,
// Mermaid, and WorkspaceFs image integration under SemanticEditorPreviewPane.
func BuildReadPane(ctx *ui.Context, m *WorkspaceModel) {
	th := m.Theme
	if m.ReadScroll != nil {
		ui.Effect(func() {
			m.SetScrollOffsetY(m.ReadScroll.Y())
		})
	}

	// Keep the outer region bounded (Overflow Clip) so large documents (> splitPerBlockThreshold
	// blocks) can mount a virtualized ui.List without inflating to full document height.
	ui.Column().
		Key(automation.SemanticEditorPreviewPane).
		Role(ui.RoleRegion).
		Label("Preview Pane").
		Style(
			style.Grow(1),
			style.MinHeight(0),
			style.MinWidth(0),
			style.Width(style.Percent(100)),
			style.Height(style.Fill),
			style.Overflow(style.Clip),
			style.Background(th.CanvasBg),
		).Children(func() {
		ui.DynamicOn(func() readPaneKey {
			large := false
			if m.LargeDocSig != nil {
				large = m.LargeDocSig.Get()
			} else if sess := m.ActiveSession(); sess != nil {
				large = sess.BlockCount() > splitPerBlockThreshold
			}
			return readPaneKey{
				path:     m.DocPathSig.Get(),
				assetRev: m.AssetRevSig.Get(),
				large:    large,
			}
		}, func(k readPaneKey) {
			mdOpts := m.Bridge.MarkdownOptions(ctx)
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
					ui.Column().
						Style(
							style.Width(style.Fill),
							style.Align(style.Center),
							style.Padding(4, 24, 4, 24),
						).
						Children(func() {
							ui.Column().
								Style(
									style.Width(style.Fill),
									style.MaxWidth(920),
									style.TextColor(th.TextColor),
								).
								Children(func() {
									markdown.View(it.Text, blockOpts)
								})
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
					if m.ReadScrollTargetSig == nil {
						return
					}
					if target := m.ReadScrollTargetSig.Get(); target.Block >= 0 {
						listEl.ScrollTo(target.Block, style.Center)
					}
				})
				return
			}

			col := ui.Column().
				Style(
					style.Grow(1),
					style.MinHeight(0),
					style.MinWidth(0),
					style.Width(style.Percent(100)),
					style.Height(style.Fill),
					style.Overflow(style.Scroll),
					style.Align(style.Center),
					style.Padding(20, 24, 28, 24),
				)
			if m.ReadScroll != nil {
				col = col.TrackScroll(m.ReadScroll)
			}
			col.Children(func() {
				ui.Column().Style(
					style.Width(style.Percent(100)),
					style.MaxWidth(920),
					style.TextColor(th.TextColor),
				).Children(func() {
					mv := markdown.View(m.ContentSig, mdOpts)
					m.SetMarkdownView(mv)
				})
			})
		})
	})
}
