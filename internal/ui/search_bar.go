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
		ui.Column().
			Key(automation.SemanticSearchBar).
			Role(ui.RoleSearch).
			Label("Search Bar").
			Style(
				style.Width(style.Fill),
				style.Shrink(0),
			).Children(func() {
			ui.Row().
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
				).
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
						AutoFocus().
						OnChange(func() {
							m.UpdateSearchQuery(m.SearchQuerySig.Peek())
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

			ui.Show(func() bool {
				return m.ModeSig != nil && m.ModeSig.Get().IsEditable()
			}, func() {
				inlineBarRow("search.replace_bar", ui.RoleToolbar, "Replace Bar", th).
					Children(func() {
						if m.SearchReplaceSig != nil {
							repInp := ui.TextInput(m.SearchReplaceSig).
								Placeholder("Replace with...").
								OnTextKey(func(k ui.TextKey) bool {
									switch {
									case k.Key == ui.KeyEscape && k.Mods == 0:
										dispatch(ActionSearchClose)
										return true
									case k.Key == ui.KeyEnter && k.Mods == 0:
										dispatch(ActionSearchReplace)
										return true
									case k.Key == ui.KeyEnter && k.Mods == ui.Shift:
										dispatch(ActionSearchReplaceAll)
										return true
									default:
										return false
									}
								})
							repInp.Key("search.replace.input").
								Label("Replace text").
								Style(inlineBarInputStyle(th, th.Typography.ProseFont, 13, 280, 360)).
								OnChange(func() {
									m.UpdateSearchReplaceText(m.SearchReplaceSig.Peek())
								})
						}
						buildInlineBarButton(th, "Replace", "search.replace", ActionSearchReplace, dispatch)
						buildInlineBarButton(th, "All", "search.replace_all", ActionSearchReplaceAll, dispatch)
					})
			})
		})
	})
}
