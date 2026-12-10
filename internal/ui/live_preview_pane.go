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
	ver        uint64
	sels       []editor.Selection
	assetRev   uint64
	winEnabled bool
	winStart   int
	winEnd     int
	cursorLine int
}

func equalLivePreviewWatchKey(a, b livePreviewWatchKey) bool {
	return a.ver == b.ver &&
		a.assetRev == b.assetRev &&
		a.winEnabled == b.winEnabled &&
		a.winStart == b.winStart &&
		a.winEnd == b.winEnd &&
		slices.Equal(a.sels, b.sels)
}

func sameLineStyles(a, b []editor.LineStyle) bool {
	return slices.Equal(a, b)
}

func sameEditorBlocks(a, b []editor.Block) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].Line != b[i].Line ||
			a[i].Above != b[i].Above ||
			a[i].Height != b[i].Height ||
			a[i].Interactive != b[i].Interactive ||
			a[i].Label != b[i].Label {
			return false
		}
	}
	return true
}

func sameEditorReplacements(a, b []editor.Replacement) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].Start != b[i].Start ||
			a[i].End != b[i].End ||
			a[i].Text != b[i].Text ||
			a[i].Color != b[i].Color ||
			a[i].Width != b[i].Width ||
			a[i].Interactive != b[i].Interactive ||
			a[i].Label != b[i].Label ||
			(a[i].Content == nil) != (b[i].Content == nil) {
			return false
		}
	}
	return true
}

func livePreviewProjectionWindow(st *editor.State, blockCount int, lineH float32, lastCursorLine int, hasPrev bool) (enabled bool, startLine, endLine, cursorLine int) {
	if st == nil || blockCount <= splitPerBlockThreshold {
		if st != nil {
			cursorLine = st.CursorPos().Line
		}
		return false, 0, 0, cursorLine
	}
	cursorLine = st.CursorPos().Line
	centerLine := cursorLine
	if hasPrev && cursorLine == lastCursorLine && st.ViewportHeight() > 0 {
		if lineH <= 0 {
			lineH = 20
		}
		viewMid := int((st.ScrollY() + st.ViewportHeight()*0.5) / float64(lineH))
		if diff := cursorLine - viewMid; diff > 36 || diff < -36 {
			centerLine = viewMid
		}
	}
	bucket := (centerLine / 16) * 16
	return true, max(0, bucket-16), bucket + 40, cursorLine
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
		lineH := max(float32(20), m.Theme.Typography.CodeFontSize*1.5)
		var (
			hasPrevDecor   bool
			lastCursorLine = -1
			prevStyles     []editor.LineStyle
			prevRepls      []editor.Replacement
			prevBlocks     []editor.Block
		)

		// WatchFunc keeps signal/bound writes in apply (outside owned reactive scope)
		// while reactively tracking editor version, selections, asset revisions, and
		// quantized viewport/caret windows for large documents.
		ui.WatchFunc(func() livePreviewWatchKey {
			var assetRev uint64
			if m.AssetRevSig != nil {
				assetRev = m.AssetRevSig.Get()
			}
			if m.FrameTickSig != nil {
				_ = m.FrameTickSig.Get()
			}
			winOn, winStart, winEnd, cursorLine := livePreviewProjectionWindow(st, sess.BlockCount(), lineH, lastCursorLine, hasPrevDecor)
			return livePreviewWatchKey{
				ver:        st.Version(),
				sels:       st.Selections(),
				assetRev:   assetRev,
				winEnabled: winOn,
				winStart:   winStart,
				winEnd:     winEnd,
				cursorLine: cursorLine,
			}
		}, func(v, prev livePreviewWatchKey) {
			if proj == nil {
				return
			}
			lastCursorLine = v.cursorLine
			hooks := m.LivePreviewRenderHooks(ctx, 760)
			hooks.WindowEnabled = v.winEnabled
			hooks.WindowStartLine = v.winStart
			hooks.WindowEndLine = v.winEnd
			res := proj.Project(sess, v.sels, hooks)
			st.LineBackgrounds = res.LineBackgrounds
			if !hasPrevDecor || !sameLineStyles(prevStyles, res.LineStyles) {
				st.SetLineStyles(res.LineStyles)
				prevStyles = res.LineStyles
			}
			if !hasPrevDecor || v.assetRev != prev.assetRev || !sameEditorReplacements(prevRepls, res.Replacements) {
				st.SetReplacements(res.Replacements)
				prevRepls = res.Replacements
			}
			if !hasPrevDecor || v.assetRev != prev.assetRev || !sameEditorBlocks(prevBlocks, res.Blocks) {
				st.SetBlocks(res.Blocks)
				prevBlocks = res.Blocks
			}
			hasPrevDecor = true
			m.SyncFromEditor()
			if v.assetRev != prev.assetRev {
				ctx.Post(func() {
					st.Refresh()
				})
			}

			spans := sess.BlockSpans()
			boundsSpans := spans
			if v.winEnabled || len(spans) > splitPerBlockThreshold {
				active := max(0, res.ActiveBlockIndex)
				lo := max(0, active-8)
				hi := min(len(spans), active+16)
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
				inRectWindow := !v.winEnabled || (span.EndLine >= v.winStart && span.StartLine <= v.winEnd &&
					span.StartLine >= res.ActiveBlockStartLine-28 && span.StartLine <= res.ActiveBlockEndLine+28)
				if inRectWindow {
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
					}
				}
				if bounds.Width <= 0 || bounds.Height <= 0 {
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
