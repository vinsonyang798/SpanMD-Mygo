package ui

import (
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	"spanmd/internal/automation"
)

// BuildReadPane mounts the scrollable Markdown viewer with RenderBridge math,
// Mermaid, and WorkspaceFs image integration under SemanticEditorPreviewPane.
func BuildReadPane(ctx *ui.Context, m *WorkspaceModel) {
	th := m.Theme
	ui.Column().
		Key(automation.SemanticEditorPreviewPane).
		Role(ui.RoleRegion).
		Label("Preview Pane").
		Style(
			style.Grow(1),
			style.MinHeight(0),
			style.MinWidth(0),
			style.Width(style.Percent(100)),
			style.Overflow(style.Scroll),
			style.Background(th.CanvasBg),
			style.Align(style.Center),
			style.Padding(20, 24, 28, 24),
		).Children(func() {
		ui.Column().Style(
			style.Width(style.Percent(100)),
			style.MaxWidth(920),
			style.TextColor(th.TextColor),
		).Children(func() {
			ui.DynamicOn(func() string {
				return m.DocPathSig.Get()
			}, func(_ string) {
				markdown.View(m.ContentSig, m.Bridge.MarkdownOptions(ctx))
			})
		})
	})
}
