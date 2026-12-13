package doc

import (
	"math"
	"strings"
	"testing"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/egoist/mygo/ui/markdown/parser"
)

func TestPRA4_ColumnResizeConservationSnapAndReset(t *testing.T) {
	start := []float32{200, 200, 280}
	totalStart := start[0] + start[1] + start[2]

	// Drag seam 0 right by 48px: adjacent pair sum stays constant, col 2 stays untouched.
	next, ratios := ResizeAdjacentTableCols(start, 0, 48)
	if math.Abs(float64(next[0]-248)) > 0.01 || math.Abs(float64(next[1]-152)) > 0.01 {
		t.Fatalf("expected [248, 152, 280], got %v", next)
	}
	if math.Abs(float64(next[2]-280)) > 0.01 {
		t.Fatalf("expected non-adjacent col 2 unchanged (280), got %v", next[2])
	}
	if math.Abs(float64((next[0]+next[1])-(start[0]+start[1]))) > 0.01 {
		t.Fatalf("adjacent sum not conserved: before=%.2f after=%.2f", start[0]+start[1], next[0]+next[1])
	}

	resolved := ResolveTableColWidths(start, ratios)
	var sumResolved float32
	for _, w := range resolved {
		sumResolved += w
	}
	if math.Abs(float64(sumResolved-totalStart)) > 0.5 {
		t.Fatalf("ResolveTableColWidths sum=%.2f, want %.2f", sumResolved, totalStart)
	}

	// Extreme negative/positive deltas clamp strictly at MinTableColResizePx.
	clampedLeft, _ := ResizeAdjacentTableCols(start, 0, -500)
	if clampedLeft[0] < MinTableColResizePx-0.01 || math.Abs(float64((clampedLeft[0]+clampedLeft[1])-400)) > 0.01 {
		t.Fatalf("expected min clamp >= %.1f preserving pair sum, got %v", MinTableColResizePx, clampedLeft)
	}
	clampedRight, _ := ResizeAdjacentTableCols(start, 0, 500)
	if clampedRight[1] < MinTableColResizePx-0.01 || math.Abs(float64((clampedRight[0]+clampedRight[1])-400)) > 0.01 {
		t.Fatalf("expected right min clamp >= %.1f preserving pair sum, got %v", MinTableColResizePx, clampedRight)
	}

	// Snap within <= TableResizeSnapPx (6px) to exact 50/50 split of the pair.
	uneven := []float32{160, 240, 200}
	snapped, _ := ResizeAdjacentTableCols(uneven, 0, 36) // 160 + 36 = 196, within 4px of midpoint 200
	if math.Abs(float64(snapped[0]-200)) > 0.01 || math.Abs(float64(snapped[1]-200)) > 0.01 {
		t.Fatalf("expected 50/50 snap [200, 200, 200], got %v", snapped)
	}

	eq := ResolveTableColWidths(start, EqualTableColRatios(len(start)))
	if math.Abs(float64(eq[0]-eq[1])) > 0.5 || math.Abs(float64(eq[1]-eq[2])) > 0.5 {
		t.Fatalf("expected equal column distribution, got %v", eq)
	}
}

func mountDocTableTester(t *testing.T, initialMD string, extraCB func(sess *DocumentSession, st *editor.State, ctrl **TableEditController, cb *TableEditCallbacks)) (*DocumentSession, *editor.State, *TableEditController, *ui.Tester, *[]string) {
	t.Helper()
	sess := NewDocumentSession("/tmp/pr_a4_doc_table.md", initialMD, ModeLivePreview)
	edTheme := editor.DefaultTheme(ui.DarkTheme())
	edTheme.Background = style.Hex("#0D1117")
	edTheme.Text = style.Hex("#E6EDF3")
	st := &editor.State{
		Buffer:          sess.Buffer,
		Label:           "PR-A4 Doc Table Test",
		Font:            editor.Font{Size: 14},
		LineHeight:      1.5,
		Theme:           edTheme,
		NoScrollPastEnd: true,
	}
	proj := NewLivePreviewProjector()

	var copied []string
	var edEl ui.Element
	var ctrl *TableEditController

	cb := TableEditCallbacks{
		ApplyCellEdit: func(tableLine, rowIdx, colIdx int, newRaw string) (uint64, int, bool) {
			return ApplyTableCellEdit(sess, tableLine, rowIdx, colIdx, newRaw)
		},
		ClearCellRangeAt: func(tableLine int, rng TableCellRange) (uint64, bool) {
			return ClearTableCellRange(sess, tableLine, rng)
		},
		CopyText: func(text string) error {
			copied = append(copied, text)
			return nil
		},
		AppendRowAt: func(tableLine int) (uint64, int, bool) {
			return AppendTableRow(sess, tableLine)
		},
		InsertRowAt: func(tableLine, afterRowIdx int) (uint64, int, bool) {
			return InsertTableRow(sess, tableLine, afterRowIdx)
		},
		DeleteRowAt: func(tableLine, rowIdx int) (uint64, int, bool) {
			return DeleteTableRow(sess, tableLine, rowIdx)
		},
		InsertColAt: func(tableLine, afterColIdx int) (uint64, int, bool) {
			return InsertTableColumn(sess, tableLine, afterColIdx)
		},
		DeleteColAt: func(tableLine, colIdx int) (uint64, int, bool) {
			return DeleteTableColumn(sess, tableLine, colIdx)
		},
		SyncCaretByte: func(off int) {
			off = sess.ClampByte(off)
			st.Select(off, off)
		},
		FocusEditorAt: func(off int) {
			off = sess.ClampByte(off)
			st.Select(off, off)
			st.Refresh()
			if edEl.Valid() {
				edEl.Focus()
			}
		},
		RefreshView: func() {
			st.Refresh()
		},
		Undo: func() bool {
			ok := sess.Undo()
			if ok {
				st.Refresh()
			}
			return ok
		},
		Redo: func() bool {
			ok := sess.Redo()
			if ok {
				st.Refresh()
			}
			return ok
		},
	}
	if extraCB != nil {
		extraCB(sess, st, &ctrl, &cb)
	}
	ctrl = NewTableEditController(cb)

	var hasPrev bool
	var prevStyles []editor.LineStyle
	var prevRepls []editor.Replacement
	var prevBlocks []editor.Block
	var prevVer uint64

	tt := ui.NewTesterWith(func() {
		ui.WatchFunc(func() struct {
			ver  uint64
			sels []editor.Selection
			act  TableCellRef
			rng  TableCellRange
		} {
			return struct {
				ver  uint64
				sels []editor.Selection
				act  TableCellRef
				rng  TableCellRange
			}{
				ver:  st.Version(),
				sels: st.Selections(),
				act:  ctrl.ActiveSig.Get(),
				rng:  ctrl.RangeSig.Get(),
			}
		}, func(v, _ struct {
			ver  uint64
			sels []editor.Selection
			act  TableCellRef
			rng  TableCellRange
		}) {
			hooks := RenderHooks{
				BaseFontSize: 14,
				TableWidthPx: 660,
				Dark:         true,
				TableEditor:  ctrl,
			}
			res := proj.Project(sess, v.sels, hooks)
			st.LineBackgrounds = res.LineBackgrounds
			if !hasPrev || len(prevStyles) != len(res.LineStyles) {
				st.SetLineStyles(res.LineStyles)
				prevStyles = res.LineStyles
			}
			if !hasPrev || v.ver != prevVer || len(prevRepls) != len(res.Replacements) {
				st.SetReplacements(res.Replacements)
				prevRepls = res.Replacements
			}
			keepTable := ctrl.EngagedTableLine() >= 0 &&
				len(prevBlocks) == len(res.Blocks) &&
				ctrl.LastSyncPreservedStructure()
			if !keepTable {
				st.SetBlocks(res.Blocks)
				prevBlocks = res.Blocks
			}
			hasPrev = true
			prevVer = v.ver
		}, func(a, b struct {
			ver  uint64
			sels []editor.Selection
			act  TableCellRef
			rng  TableCellRange
		}) bool {
			return a.ver == b.ver && a.act == b.act && a.rng == b.rng && len(a.sels) == len(b.sels) &&
				(len(a.sels) == 0 || a.sels[0] == b.sels[0])
		})

		edEl = editor.View(st).Style(style.Width(style.Fill), style.Height(style.Fill))
	}, 900, 640, ui.TesterOptions{Dark: true})

	tt.Frame()
	tt.Frame()
	return sess, st, ctrl, tt, &copied
}

func TestPRA4_ColumnDragPureViewNoBufferMutation(t *testing.T) {
	initialMD := strings.Join([]string{
		"# Title",
		"",
		"| Name | Status | Notes |",
		"| :--- | :---: | ---: |",
		"| Alpha | Ready | Row 1 |",
		"| Beta | Wait | Row 2 |",
		"",
	}, "\n")
	sess, _, ctrl, tt, _ := mountDocTableTester(t, initialMD, nil)
	defer tt.Close()

	initVer := sess.Buffer.Version()
	beforeW := ctrl.ColumnWidths(2)
	if len(beforeW) != 3 {
		t.Fatalf("expected 3 columns, got %v", beforeW)
	}
	rName, ok := tt.Find("Name")
	if !ok {
		t.Fatalf("missing header Name: %v", tt.Texts())
	}
	rReady, ok := tt.Find("Ready")
	if !ok {
		t.Fatalf("missing cell Ready: %v", tt.Texts())
	}

	// Column 0 is AlignStart with PaddingLeft=8; its right edge grip sits at (rName.X - 8 + beforeW[0]).
	seamX := rName.X - 8 + beforeW[0] - 2
	seamY := rName.Y + rName.H*0.5
	tt.Drag(ui.Point{X: seamX, Y: seamY}, ui.Point{X: seamX + 64, Y: seamY})
	tt.Frame()
	tt.Frame()

	afterW := ctrl.ColumnWidths(2)
	if afterW[0] <= beforeW[0]+50 || afterW[1] >= beforeW[1]-50 {
		t.Fatalf("expected col 0 widened and col 1 narrowed by drag, before=%v after=%v", beforeW, afterW)
	}
	if math.Abs(float64((afterW[0]+afterW[1])-(beforeW[0]+beforeW[1]))) > 0.1 {
		t.Fatalf("adjacent pair sum not conserved: before=%v after=%v", beforeW, afterW)
	}
	rReadyMoved, ok := tt.Find("Ready")
	if !ok || rReadyMoved.X <= rReady.X+40 {
		t.Fatalf("expected col 1 text X to reflow rightward after drag: before=%.1f after=%.1f", rReady.X, rReadyMoved.X)
	}

	// Double-click the moved divider to reset columns evenly.
	newSeamX := rName.X - 8 + afterW[0] - 2
	tt.ClickCount(ui.Point{X: newSeamX, Y: seamY}, 2)
	tt.Frame()
	tt.Frame()

	resetW := ctrl.ColumnWidths(2)
	if math.Abs(float64(resetW[0]-resetW[1])) > 1.0 || math.Abs(float64(resetW[1]-resetW[2])) > 1.0 {
		t.Fatalf("expected double-click seam reset to equalize column widths, got %v", resetW)
	}

	// Invariant I2: ZERO document mutation, ZERO Dirty, ZERO Undo, ZERO HTML <table>.
	if sess.Buffer.Version() != initVer || sess.Dirty || sess.Buffer.CanUndo() {
		t.Fatalf("I2 violated on view-only col resize: initVer=%d curVer=%d dirty=%v canUndo=%v", initVer, sess.Buffer.Version(), sess.Dirty, sess.Buffer.CanUndo())
	}
	if strings.Contains(sess.SerializedString(), "<table") {
		t.Fatalf("I2 violated: unexpected HTML table markup in buffer:\n%s", sess.SerializedString())
	}
}

func TestPRA4_CellRangeDragShiftClickTSVAndAtomicClear(t *testing.T) {
	initialMD := strings.Join([]string{
		"| Name | Status | Note |",
		"| :--- | :---: | :--- |",
		"| Alpha | Ready | First \\| ok |",
		"| Beta | Wait | Second |",
	}, "\n")
	sess, _, ctrl, tt, copied := mountDocTableTester(t, initialMD, nil)
	defer tt.Close()

	rAlpha, ok := tt.Find("Alpha")
	if !ok {
		t.Fatalf("missing Alpha: %v", tt.Texts())
	}
	rFirst, ok := tt.Find("First | ok")
	if !ok {
		t.Fatalf("missing First | ok: %v", tt.Texts())
	}
	rWait, ok := tt.Find("Wait")
	if !ok {
		t.Fatalf("missing Wait: %v", tt.Texts())
	}

	// Drag across 2x2 cells: (row 1, col 0) -> (row 2, col 1).
	tt.Drag(
		ui.Point{X: rAlpha.X + rAlpha.W*0.5, Y: rAlpha.Y + rAlpha.H*0.5},
		ui.Point{X: rWait.X + rWait.W*0.5, Y: rWait.Y + rWait.H*0.5},
	)
	tt.Frame()
	tt.Frame()

	rng := ctrl.ActiveRange()
	minR, maxR, minC, maxC := rng.Bounds()
	if rng.TableLine != 0 || minR != 1 || maxR != 2 || minC != 0 || maxC != 1 {
		t.Fatalf("unexpected drag range: %+v", rng)
	}
	if ctrl.ActiveTableLine() >= 0 {
		t.Fatalf("expected single-cell editor deactivated during multi-cell range, active=%+v", ctrl.ActiveSig.Peek())
	}

	// Shift+Right extends range to col 2 ("First | ok" and "Second").
	tt.Key(ui.Shift, ui.KeyRight)
	tt.Frame()
	rng2 := ctrl.ActiveRange()
	_, _, _, maxC2 := rng2.Bounds()
	if maxC2 != 2 {
		t.Fatalf("expected Shift+Right to extend range to col 2, got %+v", rng2)
	}

	// Shift+Click back onto col 1 narrows focus back cleanly.
	tt.Press(ui.Point{X: rWait.X + rWait.W*0.5, Y: rWait.Y + rWait.H*0.5}, ui.Shift)
	tt.Release(ui.Point{X: rWait.X + rWait.W*0.5, Y: rWait.Y + rWait.H*0.5})
	tt.Frame()

	// Also verify Shift+Click onto (1,2) "First | ok" extends TSV copy to include escaped pipe as plain "|".
	tt.Press(ui.Point{X: rFirst.X + rFirst.W*0.5, Y: rFirst.Y + rFirst.H*0.5}, ui.Shift)
	tt.Release(ui.Point{X: rFirst.X + rFirst.W*0.5, Y: rFirst.Y + rFirst.H*0.5})
	tt.Frame()

	tt.Key(ui.Cmd, ui.KeyC)
	tt.Frame()
	if len(*copied) != 1 || (*copied)[0] != "Alpha\tReady\tFirst | ok" {
		t.Fatalf("unexpected TSV clipboard output: %#v", *copied)
	}

	// Re-drag (1,0)->(2,1) and batch-clear with Backspace.
	tt.Drag(
		ui.Point{X: rAlpha.X + rAlpha.W*0.5, Y: rAlpha.Y + rAlpha.H*0.5},
		ui.Point{X: rWait.X + rWait.W*0.5, Y: rWait.Y + rWait.H*0.5},
	)
	tt.Frame()
	tt.Key(0, ui.KeyBackspace)
	tt.Frame()

	cleared := sess.NormalizedSource()
	if strings.Contains(cleared, "Alpha") || strings.Contains(cleared, "Ready") ||
		strings.Contains(cleared, "Beta") || strings.Contains(cleared, "Wait") {
		t.Fatalf("expected 2x2 cells cleared, got:\n%s", cleared)
	}
	if !strings.Contains(cleared, "| :--- | :---: | :--- |") || !strings.Contains(cleared, "First \\| ok") || !strings.Contains(cleared, "Second") {
		t.Fatalf("delimiter or untouched column corrupted on clear:\n%s", cleared)
	}

	// Single-step Undo restores ALL 4 cleared cells simultaneously.
	if !sess.Undo() {
		t.Fatalf("expected Undo after batch clear")
	}
	if sess.NormalizedSource() != initialMD {
		t.Fatalf("expected single-step Undo to restore full table:\ngot:\n%s\nwant:\n%s", sess.NormalizedSource(), initialMD)
	}

	// Also test ClearTableCellRange line-ending preservation on MIXED endings.
	mixedMD := "| H1 | H2 |\r\n| :--- | ---: |\n| A1 | B1 |\r\n| A2 | B2 |\n"
	mixedSess := NewDocumentSession("/tmp/mixed_clear.md", mixedMD, ModeLivePreview)
	if mixedSess.LineEnding != LineEndingMixed {
		t.Fatalf("expected LineEndingMixed setup, got %s", mixedSess.LineEnding)
	}
	_, ok = ClearTableCellRange(mixedSess, 0, TableCellRange{TableLine: 0, AnchorRow: 1, AnchorCol: 0, FocusRow: 2, FocusCol: 0})
	if !ok {
		t.Fatalf("ClearTableCellRange on mixed endings failed")
	}
	gotMixed := mixedSess.SerializedString()
	wantMixed := "| H1 | H2 |\r\n| :--- | ---: |\n| | B1 |\r\n| | B2 |\n"
	if gotMixed != wantMixed {
		t.Fatalf("mixed line endings drifted on range clear:\ngot:  %q\nwant: %q", gotMixed, wantMixed)
	}
	if !mixedSess.Undo() || mixedSess.SerializedString() != mixedMD {
		t.Fatalf("single-step Undo did not restore exact mixed-ending bytes:\ngot:  %q\nwant: %q", mixedSess.SerializedString(), mixedMD)
	}
}

func TestPRA4_PureGFMRowAndColInsertDelete(t *testing.T) {
	baseMixed := "# Heading\r\n\r\n| Col1 | Col2 |\r\n| :--- | ---: |\n| A | B |\r\n| C\r\n"
	_ = baseMixed

	crlfTable := "| Col1 | Col2 |\r\n| :--- | ---: |\r\n| A | B |\r\n| C\r\n"
	sess := NewDocumentSession("/tmp/rowcol_crlf.md", crlfTable, ModeLivePreview)
	if sess.LineEnding != LineEndingCRLF {
		t.Fatalf("expected CRLF ending, got %s", sess.LineEnding)
	}

	// InsertRow after header (afterRowIdx == 0) MUST insert below the delimiter row at rowIdx=1.
	_, newRowIdx, ok := InsertTableRow(sess, 0, 0)
	if !ok || newRowIdx != 1 {
		t.Fatalf("InsertTableRow(0) failed: ok=%v newRowIdx=%d", ok, newRowIdx)
	}
	snap, _, found := FindTableSnapshotAtLine(sess, 0)
	if !found || len(snap.Rows) != 4 {
		t.Fatalf("expected valid 4-row table after inserting row below delimiter, found=%v rows=%d\nsrc=%q", found, len(snap.Rows), sess.NormalizedSource())
	}

	// Header row (0) MUST be protected from DeleteTableRow.
	if _, _, delHdr := DeleteTableRow(sess, 0, 0); delHdr {
		t.Fatalf("expected DeleteTableRow to protect header row 0")
	}
	// Delete inserted row 1 cleanly.
	if _, _, delOK := DeleteTableRow(sess, 0, 1); !delOK {
		t.Fatalf("expected DeleteTableRow(1) to succeed")
	}

	// InsertColumn right after Col1 preserves alignments and ragged row padding in ONE Undo step.
	_, newColIdx, ok := InsertTableColumn(sess, 0, 0)
	if !ok || newColIdx != 1 {
		t.Fatalf("InsertTableColumn failed: ok=%v newColIdx=%d", ok, newColIdx)
	}
	afterIns := sess.NormalizedSource()
	if !strings.Contains(afterIns, "| Col1 |  | Col2 |") || !strings.Contains(afterIns, "| :--- | --- | ---: |") {
		t.Fatalf("unexpected GFM structure after InsertTableColumn:\n%s", afterIns)
	}
	if sess.LineEnding != LineEndingCRLF {
		t.Fatalf("expected CRLF preserved after InsertTableColumn, got %s (%q)", sess.LineEnding, sess.SerializedString())
	}
	// 1-step Undo reverts entire multi-row column insertion.
	if !sess.Undo() || sess.NormalizedSource() != strings.ReplaceAll(crlfTable, "\r\n", "\n") {
		t.Fatalf("expected 1-step Undo for InsertTableColumn, got:\n%q", sess.SerializedString())
	}

	// DeleteColumn on col 0 leaves only Col2 with its right alignment and preserves ragged row handling.
	if _, nextCol, ok := DeleteTableColumn(sess, 0, 0); !ok || nextCol != 0 {
		t.Fatalf("DeleteTableColumn(0) failed: ok=%v nextCol=%d", ok, nextCol)
	}
	if !strings.Contains(sess.NormalizedSource(), "| ---: |") {
		t.Fatalf("expected remaining alignment ---: preserved, got:\n%s", sess.NormalizedSource())
	}
	// Deleting the sole remaining column MUST be refused.
	if _, _, soleOK := DeleteTableColumn(sess, 0, 0); soleOK {
		t.Fatalf("expected DeleteTableColumn to refuse deleting sole remaining column")
	}
	// Verify AST still parses cleanly as Table.
	sess.SyncASTIfNeeded()
	hasTable := false
	for i := range sess.AST.Children(0) {
		if sess.AST.Block(i).Kind == parser.Table {
			hasTable = true
		}
	}
	if !hasTable {
		t.Fatalf("expected valid parser.Table after row/col mutations:\n%s", sess.NormalizedSource())
	}
}
