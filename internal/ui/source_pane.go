package ui

import (
	"slices"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"spanmd/internal/automation"
)

type sourceEditorSyncKey struct {
	version    uint64
	selections []editor.Selection
}

// BuildSourcePane mounts the editable Source mode pane under
// automation.SemanticEditorSourcePane, clearing any LivePreview decorations and
// syncing editor buffer/selection changes back to WorkspaceModel.
func BuildSourcePane(ctx *ui.Context, m *WorkspaceModel, dispatch func(string)) {
	if m == nil {
		ui.Column().
			Key(automation.SemanticEditorSourcePane).
			Role(ui.RoleRegion).
			Label("Source Pane").
			Style(
				style.Grow(1),
				style.MinHeight(0),
				style.MinWidth(0),
				style.Width(style.Fill),
				style.Height(style.Fill),
			)
		return
	}

	th := m.Theme
	ui.Column().
		Key(automation.SemanticEditorSourcePane).
		Role(ui.RoleRegion).
		Label("Source Pane").
		Style(
			style.Grow(1),
			style.MinHeight(0),
			style.MinWidth(0),
			style.Width(style.Fill),
			style.Height(style.Fill),
			style.Background(th.CanvasBg),
		).
		Children(func() {
			ui.DynamicOn(func() string {
				return m.DocPathSig.Get()
			}, func(_ string) {
				sess := m.ActiveSession()
				if sess == nil || sess.State == nil {
					ui.Box().Style(
						style.Grow(1),
						style.MinHeight(0),
						style.MinWidth(0),
						style.Width(style.Fill),
						style.Height(style.Fill),
					)
					return
				}

				st := sess.State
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
				m.ClearPreviewBlockBounds()
				m.ConfigureEditorState(sess, dispatch)

				ui.WatchFunc(func() sourceEditorSyncKey {
					return sourceEditorSyncKey{
						version:    st.Version(),
						selections: st.Selections(),
					}
				}, func(_, _ sourceEditorSyncKey) {
					m.SyncFromEditor()
				}, func(a, b sourceEditorSyncKey) bool {
					return a.version == b.version && slices.Equal(a.selections, b.selections)
				})

				ui.Show(func() bool {
					return m.IMEMarkedTextSig.Get() != ""
				}, func() {
					ui.Row().
						Key("editor.source_ime_banner").
						Style(
							style.Width(style.Fill),
							style.Shrink(0),
							style.Background(th.PillBg),
							style.BorderWidth(0, 0, 1, 0),
							style.BorderColor(th.PillBorder),
							style.Padding(4, 12, 4, 12),
						).
						Children(func() {
							ui.Text(func() string {
								return "IME: " + m.IMEMarkedTextSig.Get()
							}).Style(
								style.Font(th.Typography.MonoFont),
								style.FontSize(12),
								style.TextColor(th.PillText),
							)
						})
				})

				edEl := editor.View(st).Style(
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
}
