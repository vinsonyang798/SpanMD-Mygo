package ui

import (
	"context"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// BuildOpenPathBar mounts the inline file-path fallback bar under file.open_path.bar,
// shown when the native OS file picker is unavailable or fails.
func BuildOpenPathBar(m *WorkspaceModel, dispatch func(string)) {
	if m == nil || m.OpenPathOpenSig == nil {
		return
	}
	if dispatch == nil {
		dispatch = func(action string) {
			_, _ = m.Dispatch(context.Background(), action)
		}
	}
	th := m.Theme

	ui.Show(m.OpenPathOpenSig, func() {
		inlineBarRow("file.open_path.bar", ui.RoleRegion, "Open File Path Bar", th).
			Children(func() {
				ui.Text("Open path:").
					Style(
						style.Font(th.Typography.ProseFont),
						style.FontSize(12),
						style.TextColor(th.MutedText),
						style.Shrink(0),
					)

				inp := ui.TextInput(m.OpenPathValueSig).
					Placeholder("Enter file path to open...").
					OnTextKey(func(k ui.TextKey) bool {
						switch {
						case k.Key == ui.KeyEscape && k.Mods == 0:
							dispatch(ActionFileOpenPathClose)
							return true
						case k.Key == ui.KeyEnter && k.Mods == 0:
							dispatch(ActionFileOpenPathSubmit)
							return true
						default:
							return false
						}
					})
				inp.Key("file.open_path.input").
					Label("Open file path").
					Style(
						inlineBarInputStyle(th, th.Typography.MonoFont, 12, 240, 640),
						style.Grow(1),
					).
					AutoFocus()

				ui.Effect(func() {
					if m.OpenPathFocusTickSig != nil && m.OpenPathFocusTickSig.Get() > 0 && m.OpenPathOpenSig.Peek() {
						inp.Focus()
					}
				})

				buildInlineBarButton(th, "Open", "file.open_path.submit", ActionFileOpenPathSubmit, dispatch)
				buildInlineBarButton(th, "Cancel", "file.open_path.close", ActionFileOpenPathClose, dispatch)
			})
	})
}
