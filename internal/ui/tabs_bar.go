package ui

import (
	"fmt"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"spanmd/internal/automation"
)

// BuildTabsBar renders the multi-document open tab strip bound reactively to m.TabsSig.
func BuildTabsBar(m *WorkspaceModel, dispatch func(string)) {
	if m == nil {
		return
	}
	th := m.Theme

	ui.Row().
		Key(automation.SemanticTabsBar).
		Role(ui.RoleTabList).
		Label("Open Tabs").
		Style(
			style.Width(style.Fill),
			style.Height(34),
			style.Shrink(0),
			style.Overflow(style.ScrollX),
			style.Background(th.HeaderBg),
			style.BorderWidth(0, 0, 1, 0),
			style.BorderColor(th.CardBorder),
			style.Align(style.Center),
			style.Padding(0, 8, 0, 8),
			style.Gap(4),
		).
		Children(func() {
			ui.Dynamic(func() {
				tabs := m.TabsSig.Get()
				for i, tab := range tabs {
					idx := i
					item := tab
					bg := th.SurfaceBg
					borderColor := th.CardBorder
					textColor := th.MutedText
					weight := style.Regular
					if item.Active {
						bg = th.CanvasBg
						borderColor = th.AccentBg
						textColor = th.TextColor
						weight = style.Semibold
					}

					title := item.Title
					if item.Dirty {
						title += "*"
					}

					ui.Row().
						Key(fmt.Sprintf("tabs.item.%d", idx)).
						Role(ui.RoleTab).
						Style(
							style.Height(26),
							style.Shrink(0),
							style.Align(style.Center),
							style.Background(bg),
							style.BorderWidth(1),
							style.BorderColor(borderColor),
							style.Radius(6),
							style.Padding(0, 4, 0, 8),
							style.Gap(4),
						).
						Children(func() {
							ui.Button(title).
								Role(ui.RoleButton).
								Style(
									style.Background(style.Transparent),
									style.BorderWidth(0),
									style.TextColor(textColor),
									style.Font(th.Typography.ProseFont),
									style.FontSize(12),
									style.FontWeight(weight),
									style.Padding(2, 4, 2, 4),
									style.Cursor(style.CursorPointer),
								).
								OnClick(func() {
									if dispatch != nil {
										dispatch(fmt.Sprintf("%s%d", ActionTabsSelectPrefix, idx))
									}
								})

							ui.Button("×").
								Role(ui.RoleButton).
								Label(fmt.Sprintf("Close tab %s", item.Title)).
								Style(
									style.Background(style.Transparent),
									style.BorderWidth(0),
									style.TextColor(th.MutedText),
									style.Font(th.Typography.MonoFont),
									style.FontSize(12),
									style.Padding(2, 4, 2, 4),
									style.Cursor(style.CursorPointer),
								).
								OnClick(func() {
									if dispatch != nil {
										dispatch(fmt.Sprintf("%s%d", ActionTabsClosePrefix, idx))
									}
								})
						})
				}
			})
		})
}
