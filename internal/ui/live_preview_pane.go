package ui

import (
	"fmt"
	"slices"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"spanmd/internal/automation"
)

type livePreviewWatchKey struct {
	ver      uint64
	sels     []editor.Selection
	assetRev uint64
}

func equalLivePreviewWatchKey(a, b livePreviewWatchKey) bool {
	return a.ver == b.ver && a.assetRev == b.assetRev && slices.Equal(a.sels, b.sels)
}

// BuildLivePreviewPane mounts the LivePreview mode editor pane under
// automation.SemanticEditorActiveBlock, driving Obsidian-style LivePreview
// projection and publishing non-active block bounds (editor.preview.block.<n>).
func BuildLivePreviewPane(ctx *ui.Context, m *WorkspaceModel, dispatch func(string)) {
	if ctx == nil {
		ctx = ui.Current()
	}
	if m == nil {
		renderEmptyLivePreviewBox()
		return
	}

	ui.DynamicOn(func() string {
		if m.DocPathSig == nil {
			return ""
		}
		return m.DocPathSig.Get()
	}, func(_ string) {
		sess := m.ActiveSession()
		if sess == nil || sess.State == nil {
			renderEmptyLivePreviewBox()
			return
		}

		m.ConfigureEditorState(sess, dispatch)
		st := sess.State
		proj := m.Projector()

		// WatchFunc keeps signal/bound writes in apply (outside owned reactive scope)
		// while reactively tracking editor version, selections, and asset revisions.
		ui.WatchFunc(func() livePreviewWatchKey {
			var assetRev uint64
			if m.AssetRevSig != nil {
				assetRev = m.AssetRevSig.Get()
			}
			return livePreviewWatchKey{
				ver:      st.Version(),
				sels:     st.Selections(),
				assetRev: assetRev,
			}
		}, func(v, prev livePreviewWatchKey) {
			if proj == nil {
				return
			}
			res := proj.Project(sess, v.sels, m.LivePreviewRenderHooks(ctx, 760))
			st.LineBackgrounds = res.LineBackgrounds
			st.SetLineStyles(res.LineStyles)
			st.SetReplacements(res.Replacements)
			st.SetBlocks(res.Blocks)
			m.SyncFromEditor()
			if v.assetRev != prev.assetRev {
				ctx.Post(func() {
					st.Refresh()
				})
			}

			spans := sess.BlockSpans()
			boundsSpans := spans
			if len(spans) > 128 {
				active := max(0, res.ActiveBlockIndex)
				lo := max(0, active-32)
				hi := min(len(spans), active+96)
				boundsSpans = spans[lo:hi]
			}
			recs := make([]automation.ElementRecord, 0, len(boundsSpans))
			lineH := max(float32(20), m.Theme.Typography.CodeFontSize*1.5)
			const minBlockWidth float32 = 120
			const defaultBlockWidth float32 = 640
			for _, span := range boundsSpans {
				if span.Index == res.ActiveBlockIndex {
					continue
				}
				var bounds automation.LogicalBounds
				if rStart, ok := st.Rect(span.Start); ok && rStart.H > 0 {
					endOff := span.End
					if endOff > span.Start {
						endOff = sess.ClampByte(endOff - 1)
					}
					w := defaultBlockWidth
					h := max(rStart.H, lineH)
					if rEnd, okEnd := st.Rect(endOff); okEnd && rEnd.H > 0 {
						if rEnd.Y > rStart.Y {
							h = max(h, (rEnd.Y+rEnd.H)-rStart.Y)
						} else if dx := rEnd.X - rStart.X; dx > 0 {
							w = max(minBlockWidth, dx+rEnd.W)
						}
					}
					bounds = automation.LogicalBounds{
						X:      rStart.X,
						Y:      rStart.Y,
						Width:  w,
						Height: h,
					}
				} else {
					bounds = automation.LogicalBounds{
						X:      0,
						Y:      float32(span.StartLine) * lineH,
						Width:  defaultBlockWidth,
						Height: max(lineH, float32(max(1, span.EndLine-span.StartLine))*lineH),
					}
				}
				recs = append(recs, automation.ElementRecord{
					SemanticID: fmt.Sprintf("editor.preview.block.%d", span.Index),
					Role:       string(ui.RoleRegion),
					Bounds:     bounds,
				})
			}
			m.RecordPreviewBlockBounds(recs)
		}, equalLivePreviewWatchKey)

		ui.OnCleanup(func() {
			m.ClearPreviewBlockBounds()
		})

		th := m.Theme
		ui.Column().
			Key(automation.SemanticEditorActiveBlock).
			Role(ui.RoleRegion).
			Label("LivePreview Active Block").
			Style(
				style.Grow(1),
				style.MinWidth(0),
				style.MinHeight(0),
				style.Width(style.Fill),
				style.Height(style.Fill),
				style.Background(th.CanvasBg),
			).
			Children(func() {
				if m.IMEMarkedTextSig != nil {
					ui.Show(func() bool {
						return m.IMEMarkedTextSig.Get() != ""
					}, func() {
						ui.Row().
							Style(
								style.Width(style.Fill),
								style.Background(th.PillBg),
								style.BorderWidth(0, 0, 1, 0),
								style.BorderColor(th.PillBorder),
								style.Padding(4, 12, 4, 12),
								style.Shrink(0),
							).
							Children(func() {
								ui.Text(func() string {
									return "IME: " + m.IMEMarkedTextSig.Get()
								}).Style(
									style.Font(th.Typography.ProseFont),
									style.FontSize(12),
									style.TextColor(th.PillText),
								)
							})
					})
				}

				editor.View(st).
					Style(
						style.Grow(1),
						style.MinWidth(0),
						style.MinHeight(0),
						style.Width(style.Fill),
						style.Height(style.Fill),
					).
					AutoFocus()
			})
	})
}

func renderEmptyLivePreviewBox() {
	ui.Column().
		Key(automation.SemanticEditorActiveBlock).
		Role(ui.RoleRegion).
		Label("LivePreview Active Block").
		Style(
			style.Grow(1),
			style.MinWidth(0),
			style.MinHeight(0),
			style.Width(style.Fill),
			style.Height(style.Fill),
		)
}
