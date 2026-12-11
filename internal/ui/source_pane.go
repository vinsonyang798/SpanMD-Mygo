package ui

import (
	"math"
	"slices"
	"sync/atomic"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"spanmd/internal/automation"
)

type editorOutlineScrollSync struct {
	alive         atomic.Bool
	lastJumpSeq   uint64
	lastScrollYMs int64
	hasScrollY    bool
	postPending   bool
	first         int
	last          int
	atBottom      bool
}

func newEditorOutlineScrollSync(m *WorkspaceModel) *editorOutlineScrollSync {
	var seq uint64
	if m != nil {
		seq = m.OutlineJumpSeq()
	}
	s := &editorOutlineScrollSync{lastJumpSeq: seq}
	s.alive.Store(true)
	return s
}

func (s *editorOutlineScrollSync) Stop() {
	if s != nil {
		s.alive.Store(false)
	}
}

func (s *editorOutlineScrollSync) AbsorbJump(m *WorkspaceModel, st *editor.State) {
	if s == nil || m == nil || st == nil {
		return
	}
	s.lastJumpSeq = m.OutlineJumpSeq()
	s.lastScrollYMs = int64(math.Round(st.ScrollY() * 1000))
	s.hasScrollY = true
}

func (s *editorOutlineScrollSync) Observe(ctx *ui.Context, m *WorkspaceModel, st *editor.State) {
	if s == nil || ctx == nil || m == nil || st == nil || !s.alive.Load() || st.ViewportHeight() <= 0 || st.Buffer == nil {
		return
	}
	curY := st.ScrollY()
	curMilli := int64(math.Round(curY * 1000))
	if seq := m.OutlineJumpSeq(); seq != s.lastJumpSeq {
		s.lastJumpSeq = seq
		s.lastScrollYMs = curMilli
		s.hasScrollY = true
		return
	}
	if !s.hasScrollY {
		s.hasScrollY = true
		s.lastScrollYMs = curMilli
		if curMilli == 0 {
			return
		}
	} else if curMilli == s.lastScrollYMs {
		return
	}
	s.lastScrollYMs = curMilli
	s.first, s.last = st.VisibleLines()
	lineCount := st.Buffer.LineCount()
	maxY := st.LineTop(lineCount) - st.ViewportHeight()
	s.atBottom = (maxY > 0 && curY >= maxY-2) || (lineCount > 1 && s.last >= lineCount-2)
	if !s.postPending {
		s.postPending = true
		ctx.Post(func() {
			s.postPending = false
			if s.alive.Load() {
				m.SyncActiveHeadingForVisibleLines(s.first, s.last, s.atBottom)
			}
		})
	}
}

// BuildSourcePane mounts the editable Source mode pane under
// automation.SemanticEditorSourcePane, clearing any LivePreview decorations and
// syncing editor buffer/selection changes back to WorkspaceModel.
func BuildSourcePane(ctx *ui.Context, m *WorkspaceModel, dispatch func(string)) {
	if m == nil {
		ui.Column().
			Key(automation.SemanticEditorSourcePane).
			Role(ui.RoleRegion).
			Label("Source Pane").
			Style(
				style.Grow(1),
				style.MinHeight(0),
				style.MinWidth(0),
				style.Width(style.Fill),
				style.Height(style.Fill),
			)
		return
	}

	th := m.Theme
	ui.Column().
		Key(automation.SemanticEditorSourcePane).
		Role(ui.RoleRegion).
		Label("Source Pane").
		Style(
			style.Grow(1),
			style.MinHeight(0),
			style.MinWidth(0),
			style.Width(style.Fill),
			style.Height(style.Fill),
			style.Background(th.CanvasBg),
		).
		Children(func() {
			ui.DynamicOn(func() string {
				return m.DocPathSig.Get()
			}, func(_ string) {
				sess := m.ActiveSession()
				if sess == nil || sess.State == nil {
					ui.Box().Style(
						style.Grow(1),
						style.MinHeight(0),
						style.MinWidth(0),
						style.Width(style.Fill),
						style.Height(style.Fill),
					)
					return
				}

				st := sess.State
				st.LineBackgrounds = nil
				if len(st.LineStyles()) > 0 {
					st.SetLineStyles(nil)
				}
				if len(st.Replacements()) > 0 {
					st.SetReplacements(nil)
				}
				if len(st.Blocks()) > 0 {
					st.SetBlocks(nil)
				}
				m.ClearPreviewBlockBounds()
				m.ConfigureEditorState(sess, dispatch)

				var (
					lastSyncVer  uint64
					lastSyncSels []editor.Selection
					hasSyncKey   bool
					syncRev      uint64
				)
				ui.Watch(func() uint64 {
					ver := st.Version()
					sels := st.Selections()
					if !hasSyncKey || ver != lastSyncVer || !slices.Equal(sels, lastSyncSels) {
						lastSyncVer = ver
						lastSyncSels = sels
						hasSyncKey = true
						syncRev++
					}
					return syncRev
				}, func(_, _ uint64) {
					m.SyncFromEditor()
				})

				ui.Show(func() bool {
					return m.IMEMarkedTextSig.Get() != ""
				}, func() {
					ui.Row().
						Key("editor.source_ime_banner").
						Style(
							style.Width(style.Fill),
							style.Shrink(0),
							style.Background(th.PillBg),
							style.BorderWidth(0, 0, 1, 0),
							style.BorderColor(th.PillBorder),
							style.Padding(4, 12, 4, 12),
						).
						Children(func() {
							ui.Text(func() string {
								return "IME: " + m.IMEMarkedTextSig.Get()
							}).Style(
								style.Font(th.Typography.MonoFont),
								style.FontSize(12),
								style.TextColor(th.PillText),
							)
						})
				})

				scrollSync := newEditorOutlineScrollSync(m)

				edEl := editor.View(st).
					DrawOver(func(_ *ui.Painter, _ ui.Rect) {
						scrollSync.Observe(ctx, m, st)
					}).
					Style(
						style.Grow(1),
						style.MinHeight(0),
						style.Width(style.Fill),
						style.Height(style.Fill),
					)
				focusTok := m.SetFocusEditorCallback(func() bool {
					if !edEl.Valid() {
						return false
					}
					edEl.Focus()
					return true
				})
				ui.OnCleanup(func() {
					scrollSync.Stop()
					m.ClearFocusEditorCallback(focusTok)
				})
				edEl.AutoFocus()
			})
		})
}
