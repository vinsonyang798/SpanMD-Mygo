package ui

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"spanmd/internal/automation"
	"spanmd/internal/wiki"
)

func BuildOutlinePanel(m *WorkspaceModel, dispatch func(string)) {
	if m == nil || m.OutlineOpenSig == nil {
		return
	}
	th := m.Theme
	activeRowAttr := style.Of(
		style.Background(th.PillBg),
		style.TextColor(th.PillText),
	)
	inactiveRowAttr := style.Of(
		style.Background(th.SurfaceBg),
		style.TextColor(th.TextColor),
		style.Hover(style.Background(th.CardBg)),
	)
	activeTextAttr := style.Of(
		style.FontWeight(style.Semibold),
		style.TextColor(th.PillText),
	)
	inactiveTextAttr := style.Of(
		style.FontWeight(style.Regular),
		style.TextColor(th.TextColor),
	)

	ui.Show(m.OutlineOpenSig, func() {
		ui.Column().
			Key(automation.SemanticWorkspaceOutline).
			Role(ui.RoleNavigation).
			Label("Document Outline").
			Style(
				style.Width(220),
				style.Height(style.Fill),
				style.Shrink(0),
				style.Background(th.SurfaceBg),
				style.BorderWidth(0, 0, 0, 1),
				style.BorderColor(th.CardBorder),
			).Children(func() {
			ui.Row().
				Style(
					style.Width(style.Fill),
					style.Height(32),
					style.Padding(0, 10, 0, 10),
					style.Align(style.Center),
					style.Justify(style.SpaceBetween),
					style.BorderWidth(0, 0, 1, 0),
					style.BorderColor(th.CardBorder),
					style.Shrink(0),
				).Children(func() {
				ui.Text("Outline").
					Style(
						style.Font(th.Typography.ProseFont),
						style.FontSize(12),
						style.FontWeight(style.Semibold),
						style.TextColor(th.TextColor),
					)
				ui.Text(func() string {
					if m.OutlineSig == nil {
						return "0"
					}
					return fmt.Sprintf("%d", len(m.OutlineSig.Get()))
				}).
					Style(
						style.Font(th.Typography.MonoFont),
						style.FontSize(11),
						style.TextColor(th.MutedText),
					)
			})

			ui.Column().
				Style(
					style.Grow(1),
					style.MinHeight(0),
					style.Width(style.Fill),
					style.Height(style.Fill),
					style.Overflow(style.Clip),
					style.Padding(4, 0, 8, 0),
				).Children(func() {
				ui.Show(func() bool {
					return m.OutlineSig == nil || len(m.OutlineSig.Get()) == 0
				}, func() {
					ui.Text("No headings").
						Style(
							style.Padding(8, 12, 8, 12),
							style.Font(th.Typography.ProseFont),
							style.FontSize(12),
							style.TextColor(th.MutedText),
						)
				})
				ui.Show(func() bool {
					return m.OutlineSig != nil && len(m.OutlineSig.Get()) > 0
				}, func() {
					listEl := ui.List(func() []previewBlockItem {
						if m.OutlineSig == nil {
							return nil
						}
						items := m.OutlineSig.Get()
						out := make([]previewBlockItem, 0, len(items))
						for i, h := range items {
							title := strings.TrimSpace(h.Title)
							if title == "" {
								title = "(untitled)"
							}
							out = append(out, previewBlockItem{
								Index: i,
								Level: h.Level,
								Text:  title,
							})
						}
						return out
					}, func(it previewBlockItem) int {
						return it.Index
					}, func(it previewBlockItem, _ ui.ListRow) {
						idx := it.Index
						leftPad := float32(10 + max(0, it.Level-1)*12)
						title := it.Text

						ui.ButtonBase().
							Key(fmt.Sprintf("workspace.outline.item.%d", idx)).
							Role(ui.RoleButton).
							Label(title).
							Style(
								style.Width(style.Fill),
								style.Height(28),
								style.Padding(4, 10, 4, leftPad),
								style.Justify(style.Start),
								style.Align(style.Center),
								style.Cursor(style.CursorPointer),
								style.Dynamic(func() style.Attr {
									if m.ActiveHeadingIdxSig != nil && idx == m.ActiveHeadingIdxSig.Get() {
										return activeRowAttr
									}
									return inactiveRowAttr
								}),
							).
							OnClick(func() {
								if dispatch != nil {
									dispatch(fmt.Sprintf("%s%d", ActionOutlineJumpPrefix, idx))
								}
							}).
							Children(func() {
								ui.Text(title).
									Style(
										style.Grow(1),
										style.MinWidth(0),
										style.NoWrap(true),
										style.MaxLines(1),
										style.Font(th.Typography.ProseFont),
										style.FontSize(12),
										style.Dynamic(func() style.Attr {
											if m.ActiveHeadingIdxSig != nil && idx == m.ActiveHeadingIdxSig.Get() {
												return activeTextAttr
											}
											return inactiveTextAttr
										}),
									)
							})
					}).
						RowHeight(28).
						Overscan(6).
						RowStyle(style.Of(style.Padding(0), style.Background(style.Transparent))).
						Style(
							style.Grow(1),
							style.MinHeight(0),
							style.Width(style.Fill),
							style.Height(style.Fill),
						)
					ui.Effect(func() {
						if m.ActiveHeadingIdxSig == nil {
							return
						}
						idx := m.ActiveHeadingIdxSig.Get()
						if idx < 0 {
							return
						}
						first, last := listEl.Visible()
						if first == 0 && last == 0 {
							listEl.ScrollTo(idx, style.Center)
							return
						}
						if (idx <= first && first > 0) || idx >= max(first+1, last-1) {
							listEl.ScrollTo(idx, style.Center)
						}
					})
				})
			})

			ui.Column().
				Style(
					style.Width(style.Fill),
					style.Shrink(0),
					style.BorderWidth(1, 0, 0, 0),
					style.BorderColor(th.CardBorder),
				).Children(func() {
				ui.Row().
					Style(
						style.Width(style.Fill),
						style.Height(28),
						style.Padding(0, 10, 0, 10),
						style.Align(style.Center),
						style.Justify(style.SpaceBetween),
					).Children(func() {
					ui.Row().
						Style(
							style.Align(style.Center),
							style.Gap(6),
						).Children(func() {
						ui.Text("Bookmarks").
							Style(
								style.Font(th.Typography.ProseFont),
								style.FontSize(12),
								style.FontWeight(style.Semibold),
								style.TextColor(th.TextColor),
							)
						ui.Text(func() string {
							_ = m.DocPathSig.Get()
							if m.BookmarksRevSig != nil {
								_ = m.BookmarksRevSig.Get()
							}
							return fmt.Sprintf("%d", len(m.ActiveDocBookmarks()))
						}).
							Style(
								style.Font(th.Typography.MonoFont),
								style.FontSize(11),
								style.TextColor(th.MutedText),
							)
					})
					ui.Button("★").
						Key("outline.bookmark.toggle").
						Role(ui.RoleButton).
						Label("Toggle bookmark").
						TabStop(false).
						FocusRing(false).
						Style(
							style.Background(style.Transparent),
							style.BorderWidth(0),
							style.Font(th.Typography.ProseFont),
							style.FontSize(12),
							style.TextColor(th.AccentBg),
							style.Padding(1, 4, 1, 4),
							style.Cursor(style.CursorPointer),
						).
						OnClick(func() {
							if dispatch != nil {
								dispatch(ActionBookmarkToggle)
							}
						})
				})
				ui.Show(func() bool {
					_ = m.DocPathSig.Get()
					if m.BookmarksRevSig != nil {
						_ = m.BookmarksRevSig.Get()
					}
					return len(m.ActiveDocBookmarks()) > 0
				}, func() {
					ui.Column().
						Key("outline.bookmarks").
						Role(ui.RoleList).
						Label("Bookmarks").
						Style(
							style.Width(style.Fill),
							style.Height(104),
							style.Overflow(style.Clip),
							style.Padding(0, 0, 6, 0),
						).Children(func() {
						ui.List(func() []previewBlockItem {
							_ = m.DocPathSig.Get()
							if m.BookmarksRevSig != nil {
								_ = m.BookmarksRevSig.Get()
							}
							return m.BookmarkListItems()
						}, func(it previewBlockItem) int {
							return it.Index
						}, func(it previewBlockItem, _ ui.ListRow) {
							bmID := it.Path
							ui.Row().
								Key(fmt.Sprintf("outline.bookmark.%s", bmID)).
								Style(
									style.Width(style.Fill),
									style.Height(26),
									style.Padding(0, 6, 0, 8),
									style.Align(style.Center),
									style.Radius(4),
									inactiveRowAttr,
								).
								Children(func() {
									ui.Button(it.Text).
										Role(ui.RoleButton).
										Label(it.Text).
										TabStop(false).
										FocusRing(false).
										Style(
											style.Grow(1),
											style.MinWidth(0),
											style.Background(style.Transparent),
											style.BorderWidth(0),
											style.Font(th.Typography.ProseFont),
											style.FontSize(11),
											inactiveTextAttr,
											style.Cursor(style.CursorPointer),
										).
										OnClick(func() {
											if dispatch != nil {
												dispatch(ActionBookmarkJumpPrefix + bmID)
											}
										})
									ui.Button("×").
										Role(ui.RoleButton).
										Label("Remove bookmark "+bmID).
										TabStop(false).
										FocusRing(false).
										Style(
											style.Shrink(0),
											style.Background(style.Transparent),
											style.BorderWidth(0),
											style.Font(th.Typography.MonoFont),
											style.FontSize(11),
											style.TextColor(th.MutedText),
											style.Padding(1, 4, 1, 4),
											style.Cursor(style.CursorPointer),
										).
										OnClick(func() {
											if dispatch != nil {
												dispatch(ActionBookmarkRemovePrefix + bmID)
											}
										})
								})
						}).
							RowHeight(26).
							Overscan(4).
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

			ui.Column().
				Style(
					style.Width(style.Fill),
					style.Shrink(0),
					style.BorderWidth(1, 0, 0, 0),
					style.BorderColor(th.CardBorder),
				).Children(func() {
				ui.Row().
					Style(
						style.Width(style.Fill),
						style.Height(28),
						style.Padding(0, 10, 0, 10),
						style.Align(style.Center),
						style.Justify(style.SpaceBetween),
					).Children(func() {
					ui.Text("Backlinks").
						Style(
							style.Font(th.Typography.ProseFont),
							style.FontSize(12),
							style.FontWeight(style.Semibold),
							style.TextColor(th.TextColor),
						)
					ui.Text(func() string {
						if m.BacklinksRevSig != nil {
							_ = m.BacklinksRevSig.Get()
						}
						return fmt.Sprintf("%d", len(m.ActiveBacklinks()))
					}).
						Style(
							style.Font(th.Typography.MonoFont),
							style.FontSize(11),
							style.TextColor(th.MutedText),
						)
				})
				ui.Show(func() bool {
					if m.BacklinksRevSig != nil {
						_ = m.BacklinksRevSig.Get()
					}
					return len(m.ActiveBacklinks()) > 0
				}, func() {
					ui.Column().
						Key("outline.backlinks").
						Role(ui.RoleList).
						Label("Backlinks").
						Style(
							style.Width(style.Fill),
							style.Height(124),
							style.Overflow(style.Clip),
							style.Padding(0, 0, 6, 0),
						).Children(func() {
						ui.List(func() []previewBlockItem {
							if m.BacklinksRevSig != nil {
								_ = m.BacklinksRevSig.Get()
							}
							return m.BacklinkListItems()
						}, func(it previewBlockItem) int {
							return it.Index
						}, func(it previewBlockItem, _ ui.ListRow) {
							label := it.Text
							if it.IsDir {
								label = "⊞ " + label
							}
							ui.Row().
								Key(fmt.Sprintf("outline.backlink.%d", it.Index)).
								Role(ui.RoleButton).
								Label(label).
								TabStop(false).
								FocusRing(false).
								Style(
									style.Width(style.Fill),
									style.Height(26),
									style.Padding(0, 10, 0, 10),
									style.Align(style.Center),
									style.Radius(4),
									style.Cursor(style.CursorPointer),
									inactiveRowAttr,
								).
								OnClick(func() {
									if dispatch != nil {
										uri := wiki.EncodeWikiURIWithLine(m.activeDocPath(), it.Path, "", it.Level)
										dispatch(ActionOpenLinkPrefix + uri)
									}
								}).
								Children(func() {
									ui.Text(label).
										Style(
											style.Grow(1),
											style.MinWidth(0),
											style.NoWrap(true),
											style.MaxLines(1),
											style.Font(th.Typography.ProseFont),
											style.FontSize(11),
											inactiveTextAttr,
										)
								})
						}).
							RowHeight(26).
							Overscan(4).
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
	})
}
