package ui

import (
	"math"
	"strconv"
	"strings"
	"sync/atomic"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	"spanmd/internal/automation"
)

func formatPreviewPaneKey(path string, assetRev uint64, large bool) string {
	prefix := "0|"
	if large {
		prefix = "1|"
	}
	return prefix + strconv.FormatUint(assetRev, 16) + "|" + path
}

func watchReadScrollOutline(m *WorkspaceModel, onScroll func(y, maxY float32)) {
	if m == nil || m.ReadScroll == nil {
		return
	}
	lastJumpSeq := m.OutlineJumpSeq()
	ui.Watch(func() uint64 {
		return uint64(math.Float32bits(m.ReadScroll.Y()))<<32 | uint64(math.Float32bits(m.ReadScroll.MaxY()))
	}, func(cur, prev uint64) {
		y := math.Float32frombits(uint32(cur >> 32))
		maxY := math.Float32frombits(uint32(cur))
		if cur == prev && y == 0 {
			return
		}
		if seq := m.OutlineJumpSeq(); seq != lastJumpSeq {
			lastJumpSeq = seq
			return
		}
		onScroll(y, maxY)
	})
}

func BuildReadPane(ctx *ui.Context, m *WorkspaceModel) {
	th := m.Theme
	if m.ReadScroll != nil {
		ui.Effect(func() {
			m.SetScrollOffsetY(m.ReadScroll.Y())
		})
	}
	var alive atomic.Bool
	alive.Store(true)
	var focusScrollEl ui.Element
	focusTok := m.SetFocusReadCallback(func() bool {
		if !alive.Load() || !focusScrollEl.Valid() {
			return false
		}
		focusScrollEl.Focus(ui.FocusOptions{PreventScroll: true})
		return true
	})
	ui.OnCleanup(func() {
		alive.Store(false)
		m.ClearFocusReadCallback(focusTok)
	})

	ui.Column().
		Key(automation.SemanticEditorPreviewPane).
		Role(ui.RoleRegion).
		Label("Preview Pane").
		Style(
			style.Grow(1),
			style.MinHeight(0),
			style.MinWidth(0),
			style.Width(style.Percent(100)),
			style.Height(style.Fill),
			style.Overflow(style.Clip),
			style.Background(th.CanvasBg),
		).Children(func() {
		ui.DynamicOn(func() string {
			large := false
			if m.LargeDocSig != nil {
				large = m.LargeDocSig.Get()
			} else if sess := m.ActiveSession(); sess != nil {
				large = sess.BlockCount() > splitPerBlockThreshold
			}
			return formatPreviewPaneKey(m.DocPathSig.Get(), m.AssetRevSig.Get(), large)
		}, func(k string) {
			mdOpts := m.Bridge.MarkdownOptions(ctx)
			overlayOpen := (m.SearchOpenSig != nil && m.SearchOpenSig.Peek()) ||
				(m.OpenPathOpenSig != nil && m.OpenPathOpenSig.Peek())
			if strings.HasPrefix(k, "1|") {
				m.SetMarkdownView(nil)
				blockOpts := mdOpts
				if blockOpts == nil {
					blockOpts = &markdown.Options{}
				}
				blockOpts.ShareSelection = true

				listEl := ui.List(func() []previewBlockItem {
					raw := m.ContentSig.Get()
					if strings.Contains(raw, "[[") && m.BacklinksRevSig != nil {
						_ = m.BacklinksRevSig.Get()
					}
					return m.PreviewBlockItems(m.ActiveSession(), raw)
				}, func(it previewBlockItem) int {
					return it.Index
				}, func(it previewBlockItem, _ ui.ListRow) {
					ui.Column().
						Style(
							style.Width(style.Fill),
							style.Align(style.Center),
							style.Padding(4, 24, 4, 24),
						).
						Children(func() {
							ui.Column().
								Style(
									style.Width(style.Fill),
									style.MaxWidth(920),
									style.TextColor(th.TextColor),
								).
								Children(func() {
									markdown.View(it.Text, blockOpts)
								})
						})
				}).
					EstimatedRowHeight(56).
					Overscan(1).
					RowStyle(style.Of(style.Padding(0), style.Background(style.Transparent))).
					Style(
						style.Grow(1),
						style.MinHeight(0),
						style.Width(style.Fill),
						style.Height(style.Fill),
					)
				if m.ReadScroll != nil {
					listEl.TrackScroll(m.ReadScroll)
				}
				listEl.Element.TabStop(false).FocusRing(false)
				if !overlayOpen {
					listEl.Element.AutoFocus(ui.FocusOptions{PreventScroll: true})
				}
				focusScrollEl = listEl.Element
				ui.Effect(func() {
					if m.ReadScrollTargetSig == nil {
						return
					}
					if target := m.ReadScrollTargetSig.Get(); target.Block >= 0 {
						listEl.ScrollTo(target.Block, style.Center)
					}
				})
				watchReadScrollOutline(m, func(y, maxY float32) {
					first, last := listEl.Visible()
					if last <= first {
						return
					}
					m.SyncActiveHeadingForVisibleBlocks(first, last, maxY > 0 && y >= maxY-2)
				})
				return
			}

			col := ui.Column().
				Style(
					style.Grow(1),
					style.MinHeight(0),
					style.MinWidth(0),
					style.Width(style.Percent(100)),
					style.Height(style.Fill),
					style.Overflow(style.Scroll),
					style.Align(style.Center),
					style.Padding(20, 24, 28, 24),
				)
			if m.ReadScroll != nil {
				col = col.TrackScroll(m.ReadScroll)
				watchReadScrollOutline(m, m.SyncActiveHeadingForScrollRatio)
			}
			col = col.TabStop(false).FocusRing(false)
			if !overlayOpen {
				col = col.AutoFocus(ui.FocusOptions{PreventScroll: true})
			}
			focusScrollEl = col
			col.Children(func() {
				ui.Column().Style(
					style.Width(style.Percent(100)),
					style.MaxWidth(920),
					style.TextColor(th.TextColor),
				).Children(func() {
					srcVal := m.PreviewContentSig
					if srcVal == nil {
						srcVal = m.ContentSig
					}
					mv := markdown.View(srcVal, mdOpts)
					m.SetMarkdownView(mv)
				})
			})
		})
	})
}
