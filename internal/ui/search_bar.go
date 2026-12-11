package ui

import (
	"context"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"spanmd/internal/automation"
)

func inlineBarInputStyle(th SpanMDTheme, font string, fontSize, minW, maxW float32) style.Attr {
	return style.Of(
		style.Width(minW),
		style.MinWidth(minW),
		style.MaxWidth(maxW),
		style.Font(font),
		style.FontSize(fontSize),
		style.TextColor(th.TextColor),
		style.Background(th.CanvasBg),
		style.BorderWidth(1),
		style.BorderColor(th.CardBorder),
		style.Radius(6),
		style.Padding(4, 8, 4, 8),
	)
}

func inlineBarRow(key string, role ui.AccessRole, label string, th SpanMDTheme) ui.Element {
	return ui.Row().
		Key(key).
		Role(role).
		Label(label).
		Style(
			style.Width(style.Fill),
			style.Height(40),
			style.Shrink(0),
			style.Background(th.SurfaceBg),
			style.BorderWidth(0, 0, 1, 0),
			style.BorderColor(th.CardBorder),
			style.Padding(4, 12, 4, 12),
			style.Gap(8),
			style.Align(style.Center),
		)
}

func buildInlineBarButton(th SpanMDTheme, label, key, action string, dispatch func(string)) {
	ui.Button(label).
		Key(key).
		Role(ui.RoleButton).
		Style(
			style.Background(th.CanvasBg),
			style.TextColor(th.TextColor),
			style.BorderWidth(1),
			style.BorderColor(th.CardBorder),
			style.Radius(6),
			style.Padding(4, 10, 4, 10),
			style.Font(th.Typography.ProseFont),
			style.FontSize(12),
			style.Shrink(0),
			style.Cursor(style.CursorPointer),
		).
		OnClick(func() {
			dispatch(action)
		})
}

// BuildSearchBar mounts the reactive in-document find bar wrapped in ui.Show
// so closing search prunes search.bar from the view tree.
func BuildSearchBar(m *WorkspaceModel, dispatch func(string)) {
	if m == nil {
		return
	}
	if dispatch == nil {
		dispatch = func(action string) {
			_, _ = m.Dispatch(context.Background(), action)
		}
	}
	th := m.Theme

	ui.Show(m.SearchOpenSig, func() {
		inlineBarRow(automation.SemanticSearchBar, ui.RoleSearch, "Search Bar", th).
			Children(func() {
				inp := ui.TextInput(m.SearchQuerySig).
					Placeholder("Find in document...").
					OnTextKey(func(k ui.TextKey) bool {
						switch {
						case k.Key == ui.KeyEscape && k.Mods == 0:
							dispatch(ActionSearchClose)
							return true
						case k.Key == ui.KeyEnter && k.Mods == 0:
							dispatch(ActionSearchNext)
							return true
						case k.Key == ui.KeyEnter && k.Mods == ui.Shift:
							dispatch(ActionSearchPrev)
							return true
						case k.Key == ui.KeyF3 && k.Mods == 0:
							dispatch(ActionSearchNext)
							return true
						case k.Key == ui.KeyF3 && k.Mods == ui.Shift:
							dispatch(ActionSearchPrev)
							return true
						default:
							return false
						}
					})
				inp.Key("search.input").
					Label("Find in document").
					Style(inlineBarInputStyle(th, th.Typography.ProseFont, 13, 280, 360)).
					AutoFocus()

				// Watch runs signal writes (SearchCountSig, snapshot) in apply rather than an Effect
				// while guarding CloseSearch's query reset with Peek so searchOpen cannot bounce back.
				ui.Watch(func() string {
					return m.SearchQuerySig.Get()
				}, func(q, _ string) {
					if m.SearchOpenSig.Peek() {
						m.UpdateSearchQuery(q)
					}
				})

				ui.Effect(func() {
					if m.SearchFocusTickSig.Get() > 0 && m.SearchOpenSig.Peek() {
						inp.Focus()
					}
				})

				ui.Text(m.SearchCountSig).
					Key("search.count").
					Style(
						style.Font(th.Typography.MonoFont),
						style.FontSize(12),
						style.TextColor(th.MutedText),
						style.Shrink(0),
					)

				buildInlineBarButton(th, "Prev", "search.prev", ActionSearchPrev, dispatch)
				buildInlineBarButton(th, "Next", "search.next", ActionSearchNext, dispatch)
				buildInlineBarButton(th, "Close", "search.close", ActionSearchClose, dispatch)
			})
	})
}
