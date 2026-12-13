package ui

import (
	"fmt"
	"math"
	"slices"
	"sync/atomic"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"spanmd/internal/automation"
	"spanmd/internal/doc"
)

type livePreviewBoundsFP struct {
	ver          uint64
	active       int
	scrollYMilli int64
	rect         ui.Rect
}

func publishLivePreviewBounds(
	m *WorkspaceModel,
	sess *doc.DocumentSession,
	st *editor.State,
	res doc.ProjectionResult,
	edEl, paneEl ui.Element,
	winEnabled bool,
	winStart, winEnd int,
) {
	if m == nil || sess == nil || st == nil {
		return
	}
	var rect ui.Rect
	if edEl.Valid() {
		rect = edEl.Bounds()
	}
	if (rect.W <= 0 || rect.H <= 0) && paneEl.Valid() {
		rect = paneEl.Bounds()
	}
	hasRect := rect.W > 0 && rect.H > 0

	spans := sess.BlockSpans()
	boundsSpans := spans
	if winEnabled || len(spans) > splitPerBlockThreshold {
		active := max(0, res.ActiveBlockIndex)
		lo := max(0, active-8)
		hi := min(len(spans), active+16)
		boundsSpans = spans[lo:hi]
	}

	lineCount := 0
	if st.Buffer != nil {
		lineCount = st.Buffer.LineCount()
	}
	scrollY := float32(st.ScrollY())
	viewH := float32(st.ViewportHeight())
	if viewH <= 0 && hasRect {
		viewH = rect.H
	}
	xLocal := max(float32(0), st.TextX())
	if hasRect && xLocal >= rect.W {
		xLocal = 0
	}

	recs := make([]automation.ElementRecord, 0, len(boundsSpans))
	lineH := max(float32(20), m.Theme.Typography.CodeFontSize*1.5)
	const defaultBlockWidth float32 = 640
	availW := defaultBlockWidth
	if hasRect {
		availW = max(float32(1), rect.W-xLocal)
	}
	w := min(defaultBlockWidth, availW)

	for _, span := range boundsSpans {
		if span.Index == res.ActiveBlockIndex {
			continue
		}
		inRectWindow := !winEnabled || (span.EndLineExcl >= winStart && span.StartLine <= winEnd &&
			span.StartLine >= res.ActiveBlockStartLine-28 && span.StartLine <= res.ActiveBlockEndLine+28)
		var topLocal, botLocal float32
		hasPos := false
		if inRectWindow && lineCount > 0 {
			startLine := max(0, min(span.StartLine, lineCount))
			endLine := min(lineCount, max(startLine+1, span.EndLineExcl))
			topY := float32(st.LineTop(startLine)) - scrollY
			botY := float32(st.LineTop(endLine)) - scrollY
			if botY > topY {
				topLocal = topY
				botLocal = botY
				hasPos = true
			} else if rStart, ok := st.Rect(span.Start); ok && rStart.H > 0 {
				topLocal = rStart.Y
				botLocal = rStart.Y + max(rStart.H, lineH)
				if span.End > span.Start {
					endOff := sess.ClampByte(span.End - 1)
					if rEnd, okEnd := st.Rect(endOff); okEnd && rEnd.H > 0 && rEnd.Y+rEnd.H > botLocal {
						botLocal = rEnd.Y + rEnd.H
					}
				}
				hasPos = true
			}
		}
		if !hasPos {
			topLocal = float32(span.StartLine)*lineH - scrollY
			botLocal = topLocal + max(lineH, float32(max(1, span.EndLineExcl-span.StartLine))*lineH)
		}

		if hasRect {
			if viewH > 0 && (botLocal <= 0 || topLocal >= viewH) {
				continue
			}
			clampedTop := max(float32(0), topLocal)
			clampedBot := botLocal
			if viewH > 0 {
				clampedBot = min(viewH, clampedBot)
			}
			h := clampedBot - clampedTop
			if h <= 0 {
				continue
			}
			recs = append(recs, automation.ElementRecord{
				SemanticID: fmt.Sprintf("editor.preview.block.%d", span.Index),
				Role:       string(ui.RoleRegion),
				Bounds: automation.LogicalBounds{
					X:      rect.X + xLocal,
					Y:      rect.Y + clampedTop,
					Width:  w,
					Height: h,
				},
			})
			continue
		}

		if botLocal <= 0 {
			continue
		}
		clampedTop := max(float32(0), topLocal)
		h := botLocal - clampedTop
		if h <= 0 {
			continue
		}
		recs = append(recs, automation.ElementRecord{
			SemanticID: fmt.Sprintf("editor.preview.block.%d", span.Index),
			Role:       string(ui.RoleRegion),
			Bounds: automation.LogicalBounds{
				X:      xLocal,
				Y:      clampedTop,
				Width:  w,
				Height: h,
			},
		})
	}
	m.RecordPreviewBlockBounds(recs)
}

type livePreviewViewport struct {
	valid bool
	first int
	last  int
}

func packLivePreviewViewport(v livePreviewViewport) uint64 {
	if !v.valid {
		return 0
	}
	f := uint32(max(0, v.first))
	l := uint32(max(0, v.last))
	return (uint64(1) << 63) | (uint64(f&0x7fffffff) << 31) | uint64(l&0x7fffffff)
}

func unpackLivePreviewViewport(u uint64) livePreviewViewport {
	if u&(uint64(1)<<63) == 0 {
		return livePreviewViewport{}
	}
	return livePreviewViewport{
		valid: true,
		first: int((u >> 31) & 0x7fffffff),
		last:  int(u & 0x7fffffff),
	}
}

type livePreviewWatchKey struct {
	ver             uint64
	sels            []editor.Selection
	assetRev        uint64
	winEnabled      bool
	winStart        int
	winEnd          int
	cursorLine      int
	tableAct        doc.TableCellRef
	tableRange      doc.TableCellRange
	tableSourceTick uint64
	modelToggleSeq  uint64
	tableActionSeq  uint64
}

func equalLivePreviewWatchKey(a, b livePreviewWatchKey) bool {
	return a.ver == b.ver &&
		a.assetRev == b.assetRev &&
		a.winEnabled == b.winEnabled &&
		a.winStart == b.winStart &&
		a.winEnd == b.winEnd &&
		a.tableAct == b.tableAct &&
		a.tableRange == b.tableRange &&
		a.tableSourceTick == b.tableSourceTick &&
		a.modelToggleSeq == b.modelToggleSeq &&
		a.tableActionSeq == b.tableActionSeq &&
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

func quantizedViewportWindow(first, last int) (startLine, endLine int) {
	if last < first {
		last = first
	}
	bucketStart := (max(0, first) / 16) * 16
	bucketEnd := ((max(0, last) / 16) + 1) * 16
	startLine = max(0, bucketStart-16)
	endLine = max(startLine+56, bucketEnd+24)
	return startLine, endLine
}

func livePreviewProjectionWindow(st *editor.State, blockCount int, vp livePreviewViewport, lastCursorLine int, hasPrev bool) (enabled bool, startLine, endLine, cursorLine int) {
	if st == nil || blockCount <= splitPerBlockThreshold {
		if st != nil {
			cursorLine = st.CursorPos().Line
		}
		return false, 0, 0, cursorLine
	}
	cursorLine = st.CursorPos().Line
	visFirst, visLast := st.VisibleLines()
	hasVis := st.ViewportHeight() > 0 && (visLast > visFirst || st.ScrollY() > 0)
	if !hasVis && vp.valid {
		visFirst, visLast, hasVis = vp.first, vp.last, true
	}

	if !hasPrev || !hasVis {
		bucket := (cursorLine / 16) * 16
		return true, max(0, bucket-16), bucket + 40, cursorLine
	}
	if cursorLine != lastCursorLine {
		if cursorLine >= visFirst && cursorLine <= visLast {
			startLine, endLine = quantizedViewportWindow(visFirst, visLast)
			return true, startLine, endLine, cursorLine
		}
		bucket := (cursorLine / 16) * 16
		return true, max(0, bucket-16), bucket + 40, cursorLine
	}
	startLine, endLine = quantizedViewportWindow(visFirst, visLast)
	return true, startLine, endLine, cursorLine
}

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
		viewportSig := ui.NewSignal[uint64](0)
		var (
			hasPrevDecor          bool
			lastCursorLine        = -1
			curWinEnabled         bool
			curWinStart           int
			curWinEnd             int
			lastPostedValid       bool
			lastPostedStart       int
			lastPostedEnd         int
			prevStyles            []editor.LineStyle
			prevRepls             []editor.Replacement
			prevBlocks            []editor.Block
			paneEl                ui.Element
			edEl                  ui.Element
			lastRes               doc.ProjectionResult
			hasLastRes            bool
			lastActiveBlock       = -1
			lastAssetRev          uint64
			needsPostLayoutBounds bool
			lastBoundsFP          livePreviewBoundsFP
			boundsPostPending     bool
			tableSourceActive     bool
			tableSourceLine       = -1
			tableSourceTickSig    = ui.NewSignal[uint64](0)
			lastModelToggleSeq    uint64
			lastTableActionSeq    uint64
			handledUndoVer        uint64
		)
		if m.TableSourceToggleSig != nil {
			lastModelToggleSeq = m.TableSourceToggleSig.Peek()
		}
		if m.TableActionSig != nil {
			lastTableActionSeq = m.TableActionSig.Peek()
		}
		var alive atomic.Bool
		alive.Store(true)
		liveTableToken := m.SetLiveTableMounted()
		outlineSync := newEditorOutlineScrollSync(m)

		var tableCtrl *doc.TableEditController
		toggleTableSource := func(tableLine int, curCursorLine int) {
			if tableSourceActive && tableSourceLine == tableLine {
				tableSourceActive = false
				tableSourceLine = -1
				return
			}
			tableSourceActive = true
			tableSourceLine = tableLine
			tableCtrl.ClearAllEngagement()
			tStart, tEndExcl, ok := doc.TableLineRangeAt(sess, tableLine)
			if curCursorLine < 0 || !ok || curCursorLine < tStart || curCursorLine >= tEndExcl {
				off := doc.SessionLineStartByte(sess, tableLine)
				if ok && tEndExcl > tStart+1 {
					off = doc.SessionLineStartByte(sess, tStart+1)
				}
				m.Controller.SelectAndRefresh(off, off)
			}
			ctx.Post(func() {
				if alive.Load() && edEl.Valid() {
					edEl.Focus()
				}
			})
		}

		tableCtrl = doc.NewTableEditController(doc.TableEditCallbacks{
			ApplyCellEdit:            m.ApplyTableCellEdit,
			ClearCellRangeAt:         m.ClearTableCellRangeAt,
			CopyText:                 m.CopyTextToClipboard,
			AppendRowAt:              m.AppendTableRowAt,
			InsertRowAt:              m.InsertTableRowAt,
			DeleteRowAt:              m.DeleteTableRowAt,
			InsertColAt:              m.InsertTableColumnAt,
			DeleteColAt:              m.DeleteTableColumnAt,
			DeleteTrailingEmptyRowAt: m.DeleteTrailingEmptyTableRowAt,
			ExitBelowTable:           m.ExitBelowTableAt,
			MoveRowAt:                m.MoveTableRowAt,
			SyncCaretByte: func(off int) {
				off = sess.ClampByte(off)
				m.Controller.SelectAndRefresh(off, off)
				m.SyncFromEditor()
			},
			FocusEditorAt: func(off int) {
				off = sess.ClampByte(off)
				m.Controller.SelectAndRefresh(off, off)
				m.SyncFromEditor()
				ctx.Post(func() {
					if alive.Load() && edEl.Valid() {
						edEl.Focus()
					}
				})
			},
			RefreshView: func() {
				if alive.Load() {
					st.Refresh()
				}
			},
			ToggleSourceAt: func(tableLine int) {
				toggleTableSource(tableLine, -1)
				tableSourceTickSig.Set(tableSourceTickSig.Peek() + 1)
				st.Refresh()
			},
			Undo: m.Undo,
			Redo: m.Redo,
		})

		var (
			curWatchKey  livePreviewWatchKey
			prevWatchKey livePreviewWatchKey
			hasWatchKey  bool
			watchRev     uint64
		)
		ui.Watch(func() uint64 {
			var assetRev uint64
			if m.AssetRevSig != nil {
				assetRev = m.AssetRevSig.Get()
			}
			if m.FrameTickSig != nil {
				_ = m.FrameTickSig.Get()
			}
			var modelToggleSeq uint64
			if m.TableSourceToggleSig != nil {
				modelToggleSeq = m.TableSourceToggleSig.Get()
			}
			var tableActionSeq uint64
			if m.TableActionSig != nil {
				tableActionSeq = m.TableActionSig.Get()
			}
			vp := unpackLivePreviewViewport(viewportSig.Get())
			winOn, winStart, winEnd, cursorLine := livePreviewProjectionWindow(st, sess.BlockCount(), vp, lastCursorLine, hasPrevDecor)
			cur := livePreviewWatchKey{
				ver:             st.Version(),
				sels:            st.Selections(),
				assetRev:        assetRev,
				winEnabled:      winOn,
				winStart:        winStart,
				winEnd:          winEnd,
				cursorLine:      cursorLine,
				tableAct:        tableCtrl.ActiveSig.Get(),
				tableRange:      tableCtrl.RangeSig.Get(),
				tableSourceTick: tableSourceTickSig.Get(),
				modelToggleSeq:  modelToggleSeq,
				tableActionSeq:  tableActionSeq,
			}
			if !hasWatchKey || !equalLivePreviewWatchKey(cur, curWatchKey) {
				prevWatchKey = curWatchKey
				curWatchKey = cur
				hasWatchKey = true
				watchRev++
			}
			return watchRev
		}, func(_, _ uint64) {
			v, prev := curWatchKey, prevWatchKey
			if proj == nil {
				return
			}
			toggledThisPass := false
			if v.modelToggleSeq != lastModelToggleSeq {
				lastModelToggleSeq = v.modelToggleSeq
				toggledThisPass = true
				targetLine := tableCtrl.EngagedTableLine()
				if targetLine < 0 {
					if tStart, _, ok := doc.TableLineRangeAt(sess, v.cursorLine); ok {
						targetLine = tStart
					}
				}
				if targetLine >= 0 {
					toggleTableSource(targetLine, v.cursorLine)
				}
			}
			if v.tableActionSeq != lastTableActionSeq {
				lastTableActionSeq = v.tableActionSeq
				if op := m.ConsumePendingTableAction(); op != "" {
					targetLine := tableCtrl.EngagedTableLine()
					if targetLine < 0 {
						if tStart, _, ok := doc.TableLineRangeAt(sess, v.cursorLine); ok {
							targetLine = tStart
						}
					}
					if targetLine < 0 && op == "reset_col_widths" {
						targetLine = tableCtrl.LastResizedTableLine()
					}
					if targetLine >= 0 {
						tableCtrl.PerformStructureOp(ctx, targetLine, op)
					}
				}
			}
			if tableSourceActive && tableSourceLine >= 0 {
				tStart, tEndExcl, ok := doc.TableLineRangeAt(sess, tableSourceLine)
				if !ok || v.cursorLine < tStart || v.cursorLine >= tEndExcl {
					tableSourceActive = false
					tableSourceLine = -1
				}
			}
			lastCursorLine = v.cursorLine
			curWinEnabled = v.winEnabled
			curWinStart = v.winStart
			curWinEnd = v.winEnd
			hooks := m.LivePreviewRenderHooks(ctx, 760)
			hooks.WindowEnabled = v.winEnabled
			hooks.WindowStartLine = v.winStart
			hooks.WindowEndLine = v.winEnd
			hooks.TableEditor = tableCtrl
			hooks.TableSourceActive = tableSourceActive
			hooks.TableSourceLine = tableSourceLine
			wasTableEngaged := tableCtrl.EngagedTableLine() >= 0
			res := proj.Project(sess, st.Selections(), hooks)
			if sess.LastUndoVer == 0 {
				handledUndoVer = 0
			} else if v.ver == sess.LastUndoVer && v.ver != handledUndoVer {
				handledUndoVer = v.ver
				if !wasTableEngaged && tableCtrl.EngagedTableLine() < 0 && !tableSourceActive && !toggledThisPass {
					if tStart, _, ok := doc.TableLineRangeAt(sess, v.cursorLine); ok {
						tableCtrl.ActivateRowAtLine(tStart, v.cursorLine)
					}
				}
			}
			st.LineBackgrounds = res.LineBackgrounds
			if !hasPrevDecor || !sameLineStyles(prevStyles, res.LineStyles) {
				st.SetLineStyles(res.LineStyles)
				prevStyles = res.LineStyles
			}
			if !hasPrevDecor || v.ver != prev.ver || v.assetRev != prev.assetRev || !sameEditorReplacements(prevRepls, res.Replacements) {
				st.SetReplacements(res.Replacements)
				prevRepls = res.Replacements
			}
			keepMountedTable := wasTableEngaged &&
				tableCtrl.EngagedTableLine() >= 0 &&
				!tableSourceActive &&
				hasPrevDecor &&
				v.assetRev == prev.assetRev &&
				sameEditorBlocks(prevBlocks, res.Blocks) &&
				tableCtrl.LastSyncPreservedStructure()
			if !keepMountedTable && (!hasPrevDecor || v.ver != prev.ver || v.assetRev != prev.assetRev || !sameEditorBlocks(prevBlocks, res.Blocks)) {
				st.SetBlocks(res.Blocks)
				prevBlocks = res.Blocks
			}
			if wasTableEngaged && tableCtrl.EngagedTableLine() < 0 {
				ctx.Post(func() {
					if alive.Load() && edEl.Valid() {
						edEl.Focus()
					}
				})
			}
			hasPrevDecor = true
			lastRes = res
			hasLastRes = true
			if res.ActiveBlockIndex != lastActiveBlock || v.assetRev != lastAssetRev {
				lastActiveBlock = res.ActiveBlockIndex
				lastAssetRev = v.assetRev
				needsPostLayoutBounds = true
			}
			m.SyncFromEditor()
			if v.assetRev != prev.assetRev {
				ctx.Post(func() {
					st.Refresh()
				})
			}
			publishLivePreviewBounds(m, sess, st, res, edEl, paneEl, v.winEnabled, v.winStart, v.winEnd)
			needsPostLayoutBounds = true
		})

		ui.OnCleanup(func() {
			alive.Store(false)
			m.ClearLiveTableMounted(liveTableToken)
			tableCtrl.ClearAllEngagement()
			outlineSync.Stop()
			m.ClearPreviewBlockBounds()
		})

		th := m.Theme
		paneEl = ui.Column().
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

				edEl = editor.View(st).
					DrawOver(func(_ *ui.Painter, _ ui.Rect) {
						if !alive.Load() {
							return
						}
						outlineSync.Observe(ctx, m, st)
						if hasLastRes && sess.Buffer != nil {
							var containerRect ui.Rect
							if edEl.Valid() {
								containerRect = edEl.Bounds()
							} else if paneEl.Valid() {
								containerRect = paneEl.Bounds()
							}
							curFP := livePreviewBoundsFP{
								ver:          sess.Buffer.Version(),
								active:       lastRes.ActiveBlockIndex,
								scrollYMilli: int64(math.Round(st.ScrollY() * 1000)),
								rect:         containerRect,
							}
							if needsPostLayoutBounds || curFP != lastBoundsFP {
								needsPostLayoutBounds = false
								lastBoundsFP = curFP
								if !boundsPostPending {
									boundsPostPending = true
									ctx.Post(func() {
										boundsPostPending = false
										if alive.Load() && hasLastRes {
											publishLivePreviewBounds(m, sess, st, lastRes, edEl, paneEl, curWinEnabled, curWinStart, curWinEnd)
										}
									})
								}
							}
						}
						if sess.BlockCount() <= splitPerBlockThreshold || st.ViewportHeight() <= 0 {
							return
						}
						first, last := st.VisibleLines()
						if last <= first && st.ScrollY() == 0 {
							return
						}
						need := !curWinEnabled ||
							(first > 0 && curWinStart > 0 && first < curWinStart+4) ||
							first < curWinStart ||
							last > curWinEnd-4
						if !need {
							return
						}
						wantStart, wantEnd := quantizedViewportWindow(first, last)
						if lastPostedValid && first >= lastPostedStart && last <= lastPostedEnd && wantStart == lastPostedStart && wantEnd == lastPostedEnd {
							return
						}
						lastPostedValid = true
						lastPostedStart = wantStart
						lastPostedEnd = wantEnd
						ctx.Post(func() {
							if alive.Load() {
								viewportSig.Set(packLivePreviewViewport(livePreviewViewport{valid: true, first: first, last: last}))
							}
						})
					}).
					Style(
						style.Grow(1),
						style.MinWidth(0),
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
					m.ClearFocusEditorCallback(focusTok)
				})
				edEl.AutoFocus()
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
