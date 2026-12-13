package ui

import (
	"context"
	"strings"
	"sync/atomic"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"spanmd/internal/automation"
	"spanmd/internal/doc"
)

type Shell struct {
	Model       *WorkspaceModel
	Dispatch    func(action string)
	fontsWarmed bool
}

// NewShell constructs a Shell around model and an optional custom dispatcher
// (defaulting to synchronous model.Dispatch).
func NewShell(model *WorkspaceModel, dispatch func(action string)) *Shell {
	if dispatch == nil {
		dispatch = func(action string) {
			if model != nil {
				_, _ = model.Dispatch(context.Background(), action)
			}
		}
	}
	return &Shell{
		Model:    model,
		Dispatch: dispatch,
	}
}

// warmEditorFonts pre-shapes monospace and prose font faces with CJK fallback
// during startup frame 1 so the first switch into Source/Split or tab open
// does not stall layout.
func warmEditorFonts(ctx *ui.Context, th SpanMDTheme) {
	if ctx == nil || (th.Typography.MonoFont == "" && th.Typography.ProseFont == "") {
		return
	}
	var faces []style.Attr
	if th.Typography.MonoFont != "" {
		base := style.Of(
			style.Font(th.Typography.MonoFont),
			style.FontSize(th.Typography.CodeFontSize),
		)
		m12 := style.Of(
			style.Font(th.Typography.MonoFont),
			style.FontSize(12),
		)
		faces = append(faces,
			base,
			m12,
			style.Of(base, style.FontWeight(style.Bold)),
			style.Of(base, style.Italic(true)),
			style.Of(base, style.FontWeight(style.Bold), style.Italic(true)),
		)
	}
	if th.Typography.ProseFont != "" {
		p12 := style.Of(style.Font(th.Typography.ProseFont), style.FontSize(12))
		p13 := style.Of(style.Font(th.Typography.ProseFont), style.FontSize(13))
		pImg := style.Of(style.Font(th.Typography.ProseFont), style.FontSize(th.Typography.BaseFontSize*0.875))
		p14 := style.Of(style.Font(th.Typography.ProseFont), style.FontSize(14))
		pBase := style.Of(style.Font(th.Typography.ProseFont), style.FontSize(th.Typography.BaseFontSize))
		faces = append(faces,
			p12,
			style.Of(p12, style.FontWeight(style.Semibold)),
			p13,
			style.Of(p13, style.FontWeight(style.Semibold)),
			pImg,
			p14,
			style.Of(p14, style.FontWeight(style.Bold)),
			pBase,
			style.Of(pBase, style.FontWeight(style.Bold)),
		)
	}
	for _, face := range faces {
		_ = ctx.ShapeText("0Aa中·×…▸▾", face, 0)
	}
}

func buildToolbarButton(label, semanticKey string, th SpanMDTheme, onClick func()) {
	ui.Button(label).
		Key(semanticKey).
		Role(ui.RoleButton).
		Style(
			style.Background(th.CardBg),
			style.BorderWidth(1),
			style.BorderColor(th.CardBorder),
			style.TextColor(th.TextColor),
			style.Radius(6),
			style.Padding(3, 8, 3, 8),
			style.Font(th.Typography.MonoFont),
			style.FontSize(11),
			style.Cursor(style.CursorPointer),
			style.Shrink(0),
		).
		OnClick(onClick)
}

func (s *Shell) Build() {
	ctx := ui.Current()
	if s == nil || s.Model == nil {
		ui.Text("SpanMD workspace unavailable")
		return
	}
	m := s.Model
	th := m.Theme
	ctx.SetTheme(th.UI)
	if !s.fontsWarmed {
		s.fontsWarmed = true
		warmEditorFonts(ctx, th)
	}
	m.SetFallbackClipboardProvider(NewContextClipboardProvider(ctx))
	var shellAlive atomic.Bool
	shellAlive.Store(true)
	mainRunTok := m.SetFallbackMainThreadRunner(func(fn func()) {
		if !shellAlive.Load() {
			return
		}
		ctx.Post(func() {
			if shellAlive.Load() {
				fn()
			}
		})
	})
	ui.OnCleanup(func() {
		shellAlive.Store(false)
		m.ClearFallbackMainThreadRunner(mainRunTok)
		m.SetNativeIMEComposing(false)
	})

	var canvasEl ui.Element
	RegisterRootShortcuts(
		s.Dispatch,
		func() bool { return m.Mode().IsEditable() },
		func() bool { return canvasEl.Valid() && canvasEl.FocusWithin() },
	)

	root := ui.Column().
		Focusable().
		OnFileDrop(func(paths []string) {
			_ = m.HandleFileDrop(context.Background(), paths)
		}).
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
				style.Gap(8),
				style.Shrink(0),
			).Children(func() {
			ui.Row().
				Style(
					style.Align(style.Center),
					style.Gap(10),
					style.MinWidth(0),
					style.Shrink(1),
				).Children(func() {
				buildToolbarButton("Sidebar", "toolbar.toggle_sidebar", th, func() {
					s.Dispatch(ActionToggleSidebar)
				})

				ui.Text(m.TitleSig).
					Style(
						style.Font(th.Typography.ProseFont),
						style.FontSize(13),
						style.FontWeight(style.Semibold),
						style.TextColor(th.TextColor),
					)
			})

			ui.Row().
				Style(
					style.Align(style.Center),
					style.Gap(6),
					style.Shrink(0),
				).Children(func() {
				buildToolbarButton("Find", "toolbar.search", th, func() {
					s.Dispatch(ActionSearchFind)
				})
				buildToolbarButton("Split", "toolbar.toggle_split", th, func() {
					s.Dispatch(ActionToggleSplitPane)
				})
				buildToolbarButton("Outline", "toolbar.toggle_outline", th, func() {
					s.Dispatch(ActionToggleOutline)
				})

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
						style.Shrink(0),
					).
					OnClick(func() {
						s.Dispatch(ActionCycleMode)
					})
			})
		})

		BuildTabsBar(m, s.Dispatch)
		BuildSearchBar(m, s.Dispatch)
		BuildOpenPathBar(m, s.Dispatch)

		ui.Row().
			Style(
				style.Grow(1),
				style.MinHeight(0),
				style.Width(style.Fill),
				style.Align(style.Stretch),
			).Children(func() {
			BuildSidebar(m, s.Dispatch)

			canvasEl = ui.Column().
				Key(automation.SemanticEditorCanvas).
				Role(ui.RoleRegion).
				Label("Editor Canvas").
				ObserveInput(func(ev ui.InputEvent) {
					switch ev.Kind {
					case ui.InputCompose:
						m.SetNativeIMEComposing(ev.Text != "")
					case ui.InputText, ui.InputPointerDown:
						m.SetNativeIMEComposing(false)
					}
				})
			canvasEl.Style(
				style.Grow(1),
				style.MinWidth(0),
				style.MinHeight(0),
				style.Height(style.Fill),
				style.Background(th.CanvasBg),
			).Children(func() {
				ui.DynamicOn(func() string {
					return m.ModeSig.Get().ID() + "\x00" + m.DocPathSig.Get()
				}, func(k string) {
					modeID, _, _ := strings.Cut(k, "\x00")
					mode, _ := doc.ParseEditorMode(modeID)
					switch mode {
					case doc.ModeSource:
						BuildSourcePane(ctx, m, s.Dispatch)
					case doc.ModeSplit:
						BuildSplitPane(ctx, m, s.Dispatch)
					case doc.ModeLivePreview:
						BuildLivePreviewPane(ctx, m, s.Dispatch)
					default:
						m.ClearPreviewBlockBounds()
						BuildReadPane(ctx, m)
					}
				})
			})

			BuildOutlinePanel(m, s.Dispatch)
		})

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

	m.SetFocusRootCallback(func() {
		if m.Mode() == doc.ModeRead && m.FocusReadPane() {
			return
		}
		root.Focus()
	})
	if m.Mode() != doc.ModeRead || !m.FocusReadPane() {
		root.Focus()
	}
}
