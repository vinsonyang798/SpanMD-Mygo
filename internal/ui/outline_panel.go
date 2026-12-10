package ui

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"spanmd/internal/automation"
)

// BuildOutlinePanel mounts the document heading outline drawer under SemanticWorkspaceOutline.
// Visibility is controlled reactively by m.OutlineOpenSig via ui.Show.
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
					style.Overflow(style.Scroll),
					style.Padding(4, 0, 8, 0),
				).Children(func() {
				ui.Dynamic(func() {
					if m.OutlineSig == nil {
						return
					}
					items := m.OutlineSig.Get()
					if len(items) == 0 {
						ui.Text("No headings").
							Style(
								style.Padding(8, 12, 8, 12),
								style.Font(th.Typography.ProseFont),
								style.FontSize(12),
								style.TextColor(th.MutedText),
							)
						return
					}
					for i, h := range items {
						idx := i
						leftPad := float32(10 + max(0, h.Level-1)*12)
						title := strings.TrimSpace(h.Title)
						if title == "" {
							title = "(untitled)"
						}

						ui.ButtonBase().
							Key(fmt.Sprintf("workspace.outline.item.%d", idx)).
							Role(ui.RoleButton).
							Label(title).
							Style(
								style.Width(style.Fill),
								style.Padding(6, 10, 6, leftPad),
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
					}
				})
			})
		})
	})
}
