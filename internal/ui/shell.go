package ui

import (
	"context"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"spanmd/internal/automation"
	"spanmd/internal/doc"
)

// Shell renders the top header bar, main Read canvas, and statusbar of SpanMD M1.
type Shell struct {
	Model    *WorkspaceModel
	Dispatch func(action string)
}

// NewShell constructs a Shell around model and an optional custom dispatcher
// (defaulting to synchronous model.Dispatch).
func NewShell(model *WorkspaceModel, dispatch func(action string)) *Shell {
	if dispatch == nil {
		dispatch = func(action string) {
			_, _ = model.Dispatch(context.Background(), action)
		}
	}
	return &Shell{
		Model:    model,
		Dispatch: dispatch,
	}
}

// Build constructs the reactive MyGo widget hierarchy for ui.View / ui.NewTesterWith.
func (s *Shell) Build() {
	ctx := ui.Current()
	m := s.Model
	th := m.Theme
	ctx.SetTheme(th.UI)

	RegisterRootShortcuts(s.Dispatch)

	root := ui.Column().
		Focusable().
		Style(
			style.Width(style.Fill),
			style.Height(style.Fill),
			style.Background(th.CanvasBg),
			style.TextColor(th.TextColor),
			style.Dynamic(func() style.Attr {
				_ = m.FrameTickSig.Get()
				return style.Attr{}
			}),
		)

	root.Children(func() {
		// Compact header bar with window title label + clickable mode badge.
		ui.Row().
			Style(
				style.Width(style.Fill),
				style.Height(36),
				style.Background(th.HeaderBg),
				style.BorderWidth(0, 0, 1, 0),
				style.BorderColor(th.CardBorder),
				style.Padding(0, 14, 0, 14),
				style.Align(style.Center),
				style.Justify(style.SpaceBetween),
				style.Shrink(0),
			).Children(func() {
			ui.Text(m.TitleSig).
				Style(
					style.Font(th.Typography.ProseFont),
					style.FontSize(13),
					style.FontWeight(style.Semibold),
					style.TextColor(th.TextColor),
				)

			ui.Button(func() string {
				return "[" + m.ModeSig.Get().String() + "]"
			}).
				Key(automation.SemanticEditorModeBadge).
				Role(ui.RoleButton).
				Style(
					style.Background(th.AccentBg),
					style.TextColor(th.AccentText),
					style.Radius(6),
					style.Padding(3, 10, 3, 10),
					style.Font(th.Typography.MonoFont),
					style.FontSize(12),
					style.Cursor(style.CursorPointer),
				).
				OnClick(func() {
					s.Dispatch(ActionCycleMode)
				})
		})

		// Primary editor canvas container.
		ui.Column().
			Key(automation.SemanticEditorCanvas).
			Role(ui.RoleRegion).
			Label("Editor Canvas").
			Style(
				style.Grow(1),
				style.MinHeight(0),
				style.Width(style.Fill),
				style.Background(th.CanvasBg),
			).Children(func() {
			ui.Show(func() bool {
				return m.ModeSig.Get() != doc.ModeRead
			}, func() {
				ui.Row().Style(
					style.Width(style.Fill),
					style.Background(th.PillBg),
					style.BorderWidth(0, 0, 1, 0),
					style.BorderColor(th.PillBorder),
					style.Padding(4, 14, 4, 14),
					style.Shrink(0),
				).Children(func() {
					ui.Text(func() string {
						return m.ModeSig.Get().String() + " view selected · Full editing panes land in PR-10"
					}).Style(style.TextColor(th.PillText), style.FontSize(12))
				})
			})
			BuildReadPane(ctx, m)
		})

		// Bottom statusbar.
		ui.Row().
			Key(automation.SemanticStatusbarRoot).
			Role(ui.RoleStatus).
			Style(
				style.Width(style.Fill),
				style.Height(28),
				style.Background(th.StatusBg),
				style.BorderWidth(1, 0, 0, 0),
				style.BorderColor(th.CardBorder),
				style.Padding(0, 14, 0, 14),
				style.Align(style.Center),
				style.Justify(style.SpaceBetween),
				style.Shrink(0),
			).Children(func() {
			ui.Text(m.StatusSig).
				Style(
					style.Font(th.Typography.MonoFont),
					style.FontSize(12),
					style.TextColor(th.MutedText),
				)
			ui.Show(func() bool {
				return m.ErrorSig.Get() != ""
			}, func() {
				ui.Text(m.ErrorSig).
					Style(
						style.Font(th.Typography.MonoFont),
						style.FontSize(11),
						style.TextColor(th.ErrorText),
					)
			})
		})
	})

	root.Focus()
}
