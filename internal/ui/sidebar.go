package ui

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"spanmd/internal/automation"
)

// BuildSidebar mounts the collapsible workspace file-tree sidebar under
// automation.SemanticWorkspaceSidebar.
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
			// Workspace root header.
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
					root := strings.TrimSpace(m.WorkspaceRootSig.Get())
					if root == "" {
						return "Workspace"
					}
					base := filepath.Base(root)
					if base == "" || base == "." || base == string(filepath.Separator) {
						return root
					}
					return base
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

			// Scrollable directory tree body.
			ui.Column().
				Style(
					style.Grow(1),
					style.MinHeight(0),
					style.Width(style.Fill),
					style.Overflow(style.Scroll),
					style.Padding(4, 4, 4, 4),
					style.Gap(1),
				).Children(func() {
				ui.Dynamic(func() {
					rows := m.TreeSig.Get()
					activeDoc := m.DocPathSig.Get()
					if len(rows) == 0 {
						ui.Text("No files").Style(
							style.Font(th.Typography.ProseFont),
							style.FontSize(12),
							style.TextColor(th.MutedText),
							style.Padding(6, 10, 6, 10),
						)
						return
					}

					for i, row := range rows {
						row := row
						leftPad := float32(10 + row.Depth*14)
						label := row.Name
						bg := style.Transparent
						hoverBg := th.CardBg
						fg := th.TextColor
						action := ActionFileOpenPrefix + row.Path

						if row.IsDir {
							prefix := "▸ "
							if row.Expanded {
								prefix = "▾ "
							}
							label = prefix + row.Name
							action = ActionSidebarToggleDirPrefix + row.Path
						} else if row.Path == activeDoc {
							bg = th.AccentBg
							hoverBg = th.AccentBg
							fg = th.AccentText
						}

						ui.ButtonBase().
							Key(fmt.Sprintf("workspace.sidebar.item.%d", i)).
							Role(ui.RoleButton).
							Label(label).
							Style(
								style.Width(style.Fill),
								style.Justify(style.Start),
								style.Align(style.Center),
								style.Padding(4, 8, 4, leftPad),
								style.Radius(4),
								style.Background(bg),
								style.Hover(style.Background(hoverBg)),
								style.Cursor(style.CursorPointer),
							).
							OnClick(func() {
								dispatch(action)
							}).
							Children(func() {
								ui.Text(label).Style(
									style.Font(th.Typography.ProseFont),
									style.FontSize(12),
									style.TextColor(fg),
									style.NoWrap(true),
									style.MaxLines(1),
									style.Ellipsis("…"),
								)
							})
					}
				})
			})
		})
	})
}
