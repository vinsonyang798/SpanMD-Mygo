package ui

import (
	"context"
	"fmt"
	"strings"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"spanmd/internal/automation"
)

func BuildSidebar(m *WorkspaceModel, dispatch func(string)) {
	if m == nil {
		return
	}
	if dispatch == nil {
		dispatch = func(action string) {
			_, _ = m.Dispatch(context.Background(), action)
		}
	}
	th := m.Theme

	ui.Show(m.SidebarOpenSig, func() {
		ui.Column().
			Key(automation.SemanticWorkspaceSidebar).
			Role(ui.RoleNavigation).
			Label("Workspace Sidebar").
			Style(
				style.Width(240),
				style.Height(style.Fill),
				style.Shrink(0),
				style.Background(th.SurfaceBg),
				style.BorderWidth(0, 1, 0, 0),
				style.BorderColor(th.CardBorder),
			).Children(func() {
			ui.Show(func() bool {
				if m.SpacesRevSig != nil {
					_ = m.SpacesRevSig.Get()
				}
				return len(m.Spaces()) > 1 || m.ActiveSpaceID() == SpaceExternalID
			}, func() {
				ui.Row().
					Key("sidebar.spaces").
					Role(ui.RoleTabList).
					Label("Spaces").
					Style(
						style.Width(style.Fill),
						style.Shrink(0),
						style.Overflow(style.ScrollX),
						style.Padding(6, 8, 6, 8),
						style.Gap(4),
						style.Align(style.Center),
						style.BorderWidth(0, 0, 1, 0),
						style.BorderColor(th.CardBorder),
					).Children(func() {
					ui.Dynamic(func() {
						if m.SpacesRevSig != nil {
							_ = m.SpacesRevSig.Get()
						}
						for _, sp := range m.Spaces() {
							item := sp
							bg := th.CardBg
							border := th.CardBorder
							fg := th.MutedText
							weight := style.Regular
							if item.Active {
								bg = th.PillBg
								border = th.AccentBg
								fg = th.PillText
								weight = style.Semibold
							}
							ui.Row().
								Key(fmt.Sprintf("sidebar.space.%s", item.ID)).
								Role(ui.RoleTab).
								Style(
									style.Height(24),
									style.Shrink(0),
									style.Align(style.Center),
									style.Background(bg),
									style.BorderWidth(1),
									style.BorderColor(border),
									style.Radius(5),
									style.Padding(0, 4, 0, 6),
									style.Gap(2),
								).Children(func() {
								ui.Button(item.Name).
									Role(ui.RoleButton).
									Label(item.Name).
									Style(
										style.Background(style.Transparent),
										style.BorderWidth(0),
										style.TextColor(fg),
										style.Font(th.Typography.ProseFont),
										style.FontSize(11),
										style.FontWeight(weight),
										style.Padding(1, 3, 1, 3),
										style.Cursor(style.CursorPointer),
									).
									OnClick(func() {
										dispatch(ActionSpaceSwitchPrefix + item.ID)
									})
								if item.Kind == SpaceFolder {
									ui.Button("×").
										Role(ui.RoleButton).
										Label("Remove space " + item.Name).
										Style(
											style.Background(style.Transparent),
											style.BorderWidth(0),
											style.TextColor(th.MutedText),
											style.Font(th.Typography.MonoFont),
											style.FontSize(11),
											style.Padding(1, 3, 1, 3),
											style.Cursor(style.CursorPointer),
										).
										OnClick(func() {
											dispatch(ActionSpaceRemovePrefix + item.ID)
										})
								}
							})
						}
					})
				})
			})
			ui.Row().
				Style(
					style.Width(style.Fill),
					style.Shrink(0),
					style.Padding(8, 10, 8, 10),
					style.Align(style.Center),
					style.BorderWidth(0, 0, 1, 0),
					style.BorderColor(th.CardBorder),
				).Children(func() {
				ui.Text(func() string {
					if m.SpacesRevSig != nil {
						_ = m.SpacesRevSig.Get()
					}
					root := strings.TrimSpace(m.WorkspaceRootSig.Get())
					if m.ActiveSpaceID() == SpaceExternalID {
						return "External"
					}
					if root == "" {
						return "Workspace"
					}
					return m.ActiveSpaceDisplayName()
				}).Style(
					style.Font(th.Typography.ProseFont),
					style.FontSize(12),
					style.FontWeight(style.Semibold),
					style.TextColor(th.MutedText),
					style.NoWrap(true),
					style.MaxLines(1),
					style.Ellipsis("…"),
				)
			})

			activeRowAttr := style.Of(
				style.Background(th.AccentBg),
				style.Hover(style.Background(th.AccentBg)),
			)
			inactiveRowAttr := style.Of(
				style.Background(style.Transparent),
				style.Hover(style.Background(th.CardBg)),
			)
			activeTextAttr := style.Of(style.TextColor(th.AccentText))
			inactiveTextAttr := style.Of(style.TextColor(th.TextColor))

			ui.Column().
				Style(
					style.Grow(1),
					style.MinHeight(0),
					style.Width(style.Fill),
					style.Height(style.Fill),
					style.Overflow(style.Clip),
					style.Padding(4, 4, 4, 4),
				).Children(func() {
				ui.Show(func() bool {
					return len(m.TreeSig.Get()) == 0
				}, func() {
					ui.Text("No files").Style(
						style.Font(th.Typography.ProseFont),
						style.FontSize(12),
						style.TextColor(th.MutedText),
						style.Padding(6, 10, 6, 10),
					)
				})
				ui.Show(func() bool {
					return len(m.TreeSig.Get()) > 0
				}, func() {
					ui.List(func() []previewBlockItem {
						rows := m.TreeSig.Get()
						items := make([]previewBlockItem, 0, len(rows))
						for i, row := range rows {
							label := row.Name
							if row.IsDir {
								prefix := "▸ "
								if row.Expanded {
									prefix = "▾ "
								}
								label = prefix + row.Name
							}
							items = append(items, previewBlockItem{
								Index: i,
								Level: row.Depth,
								Text:  label,
								Path:  row.Path,
								IsDir: row.IsDir,
							})
						}
						return items
					}, func(it previewBlockItem) int {
						return it.Index
					}, func(it previewBlockItem, _ ui.ListRow) {
						leftPad := float32(10 + it.Level*14)
						action := ActionFileOpenPrefix + it.Path
						if it.IsDir {
							action = ActionSidebarToggleDirPrefix + it.Path
						}

						ui.ButtonBase().
							Key(fmt.Sprintf("workspace.sidebar.item.%d", it.Index)).
							Role(ui.RoleButton).
							Label(it.Text).
							Style(
								style.Width(style.Fill),
								style.Height(26),
								style.Justify(style.Start),
								style.Align(style.Center),
								style.Padding(4, 8, 4, leftPad),
								style.Radius(4),
								style.Cursor(style.CursorPointer),
								style.Dynamic(func() style.Attr {
									if !it.IsDir && m.DocPathSig.Get() == it.Path {
										return activeRowAttr
									}
									return inactiveRowAttr
								}),
							).
							OnClick(func() {
								dispatch(action)
							}).
							Children(func() {
								ui.Text(it.Text).Style(
									style.Grow(1),
									style.MinWidth(0),
									style.Font(th.Typography.ProseFont),
									style.FontSize(12),
									style.NoWrap(true),
									style.MaxLines(1),
									style.Ellipsis("…"),
									style.Dynamic(func() style.Attr {
										if !it.IsDir && m.DocPathSig.Get() == it.Path {
											return activeTextAttr
										}
										return inactiveTextAttr
									}),
								)
							})
					}).
						RowHeight(26).
						Overscan(8).
						RowStyle(style.Of(style.Padding(0), style.Background(style.Transparent))).
						Style(
							style.Grow(1),
							style.MinHeight(0),
							style.Width(style.Fill),
							style.Height(style.Fill),
						)
				})
			})
		})
	})
}
