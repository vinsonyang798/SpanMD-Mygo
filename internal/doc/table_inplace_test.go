package doc

import (
	"slices"
	"strings"
	"testing"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/egoist/mygo/ui/markdown/parser"
)

func TestComputeTableCellEdit_PreservesDelimiterCRLFAndEscapes(t *testing.T) {
	crlfSrc := strings.Join([]string{
		"# Title",
		"",
		"| Name | Status | Note |",
		"| :--- | :---: | ---: |",
		"| Alpha | Ready | keep |",
		"| Beta | | missing-right",
		"",
	}, "\r\n")

	d := parser.New(DefaultMarkdownExtensions)
	d.Set(crlfSrc)
	tableIdx := -1
	for i := range d.Children(0) {
		if d.Block(i).Kind == parser.Table {
			tableIdx = i
			break
		}
	}
	if tableIdx <= 0 {
		t.Fatalf("expected table AST block")
	}
	snap, ok := ExtractTableSnapshot(d, tableIdx, 680)
	if !ok {
		t.Fatalf("ExtractTableSnapshot failed")
	}
	if len(snap.Rows) != 3 {
		t.Fatalf("expected 3 content rows, got %d", len(snap.Rows))
	}

	// 1. Edit body cell (1, 1) with escaped pipe content while preserving CRLF + delimiter row.
	row1 := snap.Rows[1]
	if row1.LineStart <= 0 || strings.ContainsAny(crlfSrc[row1.LineStart:row1.LineEnd], "\r\n") {
		t.Fatalf("row LineEnd should strip trailing CRLF: %q", crlfSrc[row1.LineStart:row1.LineEnd])
	}
	es, ee, repl, _, ok := ComputeTableCellEdit(crlfSrc, row1.LineStart, row1.LineEnd, 3, 1, EscapeTableCellText("A | B"))
	if !ok {
		t.Fatalf("ComputeTableCellEdit(1,1) failed")
	}
	edited := crlfSrc[:es] + repl + crlfSrc[ee:]
	if !strings.Contains(edited, "| :--- | :---: | ---: |\r\n") {
		t.Fatalf("alignment delimiter row altered or CRLF lost:\n%q", edited)
	}
	if !strings.Contains(edited, "| Alpha | A \\| B | keep |\r\n") {
		t.Fatalf("unexpected edited row:\n%q", edited)
	}

	// 2. Re-parse edited document and verify parser extracts unescaped pipe cleanly.
	d2 := parser.New(DefaultMarkdownExtensions)
	d2.Set(edited)
	table2 := -1
	for i := range d2.Children(0) {
		if d2.Block(i).Kind == parser.Table {
			table2 = i
			break
		}
	}
	snap2, ok := ExtractTableSnapshot(d2, table2, 680)
	if !ok {
		t.Fatalf("ExtractTableSnapshot after edit failed")
	}
	if len(snap2.Rows[1].Cells) < 2 || snap2.Rows[1].Cells[1] != "A | B" {
		t.Fatalf("re-parsed cell mismatch: got %+v", snap2.Rows[1].Cells)
	}

	// 3. Row with missing third column can edit col 2 without corrupting CRLF.
	row2 := snap.Rows[2]
	es2, ee2, repl2, _, ok := ComputeTableCellEdit(crlfSrc, row2.LineStart, row2.LineEnd, 3, 2, "filled")
	if !ok {
		t.Fatalf("ComputeTableCellEdit(2,2) failed")
	}
	edited2 := crlfSrc[:es2] + repl2 + crlfSrc[ee2:]
	if !strings.Contains(edited2, "| Beta | | filled |\r\n") && !strings.Contains(edited2, "| Beta |  | filled |\r\n") {
		t.Fatalf("unexpected col 2 expansion on ragged row:\n%q", edited2)
	}

	// 4. Empty cell edit inside middle column stays bounded by pipes.
	es3, ee3, repl3, _, ok := ComputeTableCellEdit(crlfSrc, row2.LineStart, row2.LineEnd, 3, 1, "Added")
	if !ok {
		t.Fatalf("ComputeTableCellEdit(2,1) failed")
	}
	edited3 := crlfSrc[:es3] + repl3 + crlfSrc[ee3:]
	if !strings.Contains(edited3, "| Beta | Added | missing-right\r\n") {
		t.Fatalf("empty cell edit broke row:\n%q", edited3)
	}

	if got := UnescapeTableCellText(`x \| y`); got != "x | y" {
		t.Fatalf("UnescapeTableCellText = %q, want %q", got, "x | y")
	}
}

func TestLivePreviewTableClickMapsCellAndOffsetAndEditsInPlace(t *testing.T) {
	initial := strings.Join([]string{
		"# Header",
		"",
		"| Name | Status | Note |",
		"| :--- | :---: | ---: |",
		"| Alpha | ReadyValue | First row |",
		"| Beta 表格 | Wait | Second row |",
		"",
		"$$",
		"x^2 + y^2 = 1",
		"$$",
		"",
		"Trailing paragraph.",
		"",
	}, "\n")

	sess := NewDocumentSession("table-inplace.md", initial, ModeLivePreview)
	proj := NewLivePreviewProjector()

	edTheme := editor.DefaultTheme(ui.DarkTheme())
	edTheme.Background = style.Hex("#0D1117")
	edTheme.Text = style.Hex("#E6EDF3")

	st := &editor.State{
		Buffer:          sess.Buffer,
		Label:           "LivePreview Inplace Test",
		Font:            editor.Font{Size: 14},
		LineHeight:      1.5,
		Theme:           edTheme,
		NoScrollPastEnd: true,
	}

	tableSourceActive := false
	tableSourceLine := -1
	var edEl ui.Element

	lineOf := func(src string, off int) int {
		if off > len(src) {
			off = len(src)
		}
		return strings.Count(src[:off], "\n")
	}

	var ctrl *TableEditController
	ctrl = NewTableEditController(TableEditCallbacks{
		ApplyCellEdit: func(tableLine, rowIdx, colIdx int, newRaw string) (uint64, int, bool) {
			sess.SyncASTIfNeeded()
			src := sess.Buffer.String()
			for i := range sess.AST.Children(0) {
				b := sess.AST.Block(i)
				if b.Kind != parser.Table {
					continue
				}
				if lineOf(src, b.Start) != tableLine {
					continue
				}
				snap, ok := ExtractTableSnapshot(sess.AST, i, 720)
				if !ok || rowIdx < 0 || rowIdx >= len(snap.Rows) {
					return 0, 0, false
				}
				r := snap.Rows[rowIdx]
				es, ee, repl, offInRepl, ok := ComputeTableCellEdit(src, r.LineStart, r.LineEnd, len(snap.ColWidths), colIdx, EscapeTableCellText(newRaw))
				if !ok {
					return 0, 0, false
				}
				sess.ApplyEdit(es, ee, repl)
				return sess.Buffer.Version(), es + offInRepl, true
			}
			return 0, 0, false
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
		ToggleSourceAt: func(tableLine int) {
			if tableSourceActive && tableSourceLine == tableLine {
				tableSourceActive = false
				tableSourceLine = -1
			} else {
				tableSourceActive = true
				tableSourceLine = tableLine
				ctrl.ClearActiveCell()
				snap := sess.Buffer.Snapshot()
				off := snap.LineStart(min(tableLine+1, max(0, snap.LineCount()-1)))
				st.Select(off, off)
				if edEl.Valid() {
					edEl.Focus()
				}
			}
			st.Refresh()
		},
	})

	var lastProj ProjectionResult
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
		} {
			var act TableCellRef
			if ctrl != nil {
				act = ctrl.ActiveSig.Get()
			}
			return struct {
				ver  uint64
				sels []editor.Selection
				act  TableCellRef
			}{
				ver:  st.Version(),
				sels: st.Selections(),
				act:  act,
			}
		}, func(v, _ struct {
			ver  uint64
			sels []editor.Selection
			act  TableCellRef
		}) {
			hooks := RenderHooks{
				BaseFontSize:      14,
				TableWidthPx:      720,
				Dark:              true,
				TableEditor:       ctrl,
				TableSourceActive: tableSourceActive,
				TableSourceLine:   tableSourceLine,
				RenderMath: func(tex string) {
					ui.Text("MATH:" + tex)
				},
			}
			res := proj.Project(sess, v.sels, hooks)
			st.LineBackgrounds = res.LineBackgrounds
			if !hasPrev || !slices.Equal(prevStyles, res.LineStyles) {
				st.SetLineStyles(res.LineStyles)
				prevStyles = res.LineStyles
			}
			if !hasPrev || v.ver != prevVer || len(prevRepls) != len(res.Replacements) {
				st.SetReplacements(res.Replacements)
				prevRepls = res.Replacements
			}
			keepTable := ctrl.ActiveTableLine() >= 0 && !tableSourceActive &&
				len(prevBlocks) == len(res.Blocks) &&
				ctrl.LastSyncPreservedStructure()
			if !keepTable {
				st.SetBlocks(res.Blocks)
				prevBlocks = res.Blocks
			}
			hasPrev = true
			prevVer = v.ver
			lastProj = res
		}, func(a, b struct {
			ver  uint64
			sels []editor.Selection
			act  TableCellRef
		}) bool {
			return a.ver == b.ver && slices.Equal(a.sels, b.sels) && a.act == b.act
		})

		edEl = editor.View(st).Style(style.Width(style.Fill), style.Height(style.Fill))
	}, 960, 720, ui.TesterOptions{Dark: true})
	defer tt.Close()

	tt.Frame()
	tt.Frame()

	// Locate inactive rendered cell text "ReadyValue" and click near character 5 inside it.
	rReady, ok := tt.Find("ReadyValue")
	if !ok {
		t.Fatalf("expected rendered cell 'ReadyValue' in LivePreview, texts=%v", tt.Texts())
	}
	tt.ClickAt(ui.Point{X: rReady.X + rReady.W*0.5, Y: rReady.Y + rReady.H*0.5})
	tt.Frame()
	tt.Frame()

	// Table must STAY rendered (never flipped to raw markdown delimiter row '| :--- |').
	if tt.HasText("| :--- | :---: | ---: |") {
		t.Fatalf("clicking table cell unexpectedly flipped table to raw source")
	}
	act := ctrl.ActiveSig.Peek()
	if act.TableLine != 2 || act.Row != 1 || act.Col != 1 {
		t.Fatalf("expected active cell (tableLine=2, row=1, col=1), got %+v", act)
	}
	if !strings.Contains(strings.Join(tt.Texts(), "\n"), "Alpha") {
		t.Fatalf("expected sibling rendered cells to remain visible")
	}

	// Verify a focused text field editing "ReadyValue" mounted in place.
	foundField := false
	for _, a := range tt.AccessAll() {
		if a.Role == ui.RoleTextField && a.Focused && a.Value == "ReadyValue" {
			foundField = true
			break
		}
	}
	if !foundField {
		t.Fatalf("expected focused text field with Value='ReadyValue', access=%+v", tt.AccessAll())
	}

	// Typing should insert into the cell near the clicked offset and update Buffer in place.
	tt.Type("_MID_")
	tt.Frame()
	tt.Frame()
	bufAfterType := sess.Buffer.String()
	if !strings.Contains(bufAfterType, "Re") || !strings.Contains(bufAfterType, "_MID_") || !strings.Contains(bufAfterType, "| :--- | :---: | ---: |") {
		t.Fatalf("expected in-place cell edit preserving delimiter row, got:\n%s", bufAfterType)
	}
	if strings.HasPrefix(ctrl.ActiveCellDraft(), "_MID_") {
		t.Fatalf("clicked middle of 'ReadyValue', expected caret inside word rather than offset 0; draft=%q", ctrl.ActiveCellDraft())
	}

	// Clicking another cell ("Second row") transfers focus in 1 click without flipping to raw source.
	rSecond, ok := tt.Find("Second row")
	if !ok {
		t.Fatalf("expected rendered cell 'Second row'")
	}
	tt.ClickAt(ui.Point{X: rSecond.X + rSecond.W*0.5, Y: rSecond.Y + rSecond.H*0.5})
	tt.Frame()
	tt.Frame()
	act = ctrl.ActiveSig.Peek()
	if act.Row != 2 || act.Col != 2 {
		t.Fatalf("expected click on 'Second row' to move to (2,2), got %+v", act)
	}
	if tt.HasText("| :--- | :---: | ---: |") {
		t.Fatalf("switching cells unexpectedly showed raw markdown source")
	}

	// Shift+Tab moves back to (2, 1) and Tab advances back to (2, 2).
	tt.Key(ui.Shift, ui.KeyTab)
	tt.Frame()
	tt.Frame()
	if got := ctrl.ActiveSig.Peek(); got.Row != 2 || got.Col != 1 {
		t.Fatalf("Shift+Tab expected (2,1), got %+v", got)
	}
	tt.Key(0, ui.KeyTab)
	tt.Frame()
	tt.Frame()
	if got := ctrl.ActiveSig.Peek(); got.Row != 2 || got.Col != 2 {
		t.Fatalf("Tab expected (2,2), got %+v", got)
	}

	// Enter must NOT insert newline into GFM table row; instead navigates cleanly.
	tt.Key(0, ui.KeyUp)
	tt.Frame()
	tt.Frame()
	if got := ctrl.ActiveSig.Peek(); got.Row != 1 || got.Col != 2 {
		t.Fatalf("KeyUp expected (1,2), got %+v", got)
	}
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	tt.Frame()
	if got := ctrl.ActiveSig.Peek(); got.Row != 2 || got.Col != 2 {
		t.Fatalf("KeyEnter expected move down to (2,2), got %+v", got)
	}

	// Explicit toggle shows raw source, and toggling back restores rendered table.
	ctrl.Callbacks().ToggleSourceAt(2)
	tt.Frame()
	tt.Frame()
	if ctrl.ActiveTableLine() != -1 || len(lastProj.Blocks) == 0 {
		t.Fatalf("expected active cell cleared on explicit source toggle")
	}
	// MathBlock remains unaffected: clicking math still expands math source when touched.
	mathOff := strings.Index(sess.Buffer.String(), "x^2 + y^2 = 1")
	st.Select(mathOff, mathOff)
	st.Refresh()
	tt.Frame()
	tt.Frame()
	for _, blk := range lastProj.Blocks {
		if blk.Label == "Display Math" {
			t.Fatalf("non-table MathBlock should still expand to source when cursor enters it")
		}
	}
}

func TestTableSnapshotAndExitBelow_EOFTrailingPipeNoNewline(t *testing.T) {
	for _, tc := range []struct {
		name string
		eol  string
	}{
		{name: "LF", eol: "\n"},
		{name: "CRLF", eol: "\r\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src := strings.Join([]string{
				"| A | B |",
				"| --- | ---: |",
				"| left | right |",
			}, tc.eol)

			// Direct parser test verifies TableEnd strips neither trailing pipe nor EOF row.
			direct := parser.New(DefaultMarkdownExtensions)
			direct.Set(src)
			directIdx := -1
			for i := range direct.Children(0) {
				if direct.Block(i).Kind == parser.Table {
					directIdx = i
					break
				}
			}
			if directIdx <= 0 {
				t.Fatalf("expected direct table AST block")
			}
			directSnap, ok := ExtractTableSnapshot(direct, directIdx, 680)
			if !ok || directSnap.TableEnd != len(src) {
				t.Fatalf("direct ExtractTableSnapshot ok=%v TableEnd=%d, want %d", ok, directSnap.TableEnd, len(src))
			}

			sess := NewDocumentSession("eof-pipe.md", src, ModeLivePreview)
			sess.SyncASTIfNeeded()
			bufSrc := sess.AST.Source()
			tableIdx := -1
			for i := range sess.AST.Children(0) {
				if sess.AST.Block(i).Kind == parser.Table {
					tableIdx = i
					break
				}
			}
			if tableIdx <= 0 {
				t.Fatalf("expected table AST block")
			}
			snap, ok := ExtractTableSnapshot(sess.AST, tableIdx, 680)
			if !ok {
				t.Fatalf("ExtractTableSnapshot failed")
			}
			if snap.TableEnd != len(bufSrc) {
				t.Fatalf("TableEnd = %d, want %d (trailing pipe must not be cut)", snap.TableEnd, len(bufSrc))
			}
			l0, l1, ok := TableLineRangeAt(sess, 2)
			if !ok || l0 != 0 || l1 != 2 {
				t.Fatalf("TableLineRangeAt(2) = (%d, %d, %v), want (0, 2, true)", l0, l1, ok)
			}

			proj := NewLivePreviewProjector()
			// Empty selection simulates untouched EOF table -> full hide range [0, len(bufSrc)].
			res := proj.Project(sess, nil, RenderHooks{BaseFontSize: 14, TableWidthPx: 680})
			var coveredEOF bool
			for _, rep := range res.Replacements {
				if rep.Start == 0 && rep.End == len(bufSrc) {
					coveredEOF = true
				}
			}
			if !coveredEOF {
				t.Fatalf("expected blockHideRange to cover [0,%d], got %+v", len(bufSrc), res.Replacements)
			}

			focusOff, ok := ExitBelowTable(sess, 0)
			if !ok {
				t.Fatalf("ExitBelowTable failed")
			}
			wantSerialized := src + tc.eol
			if sess.SerializedString() != wantSerialized {
				t.Fatalf("after ExitBelowTable: got %q, want %q", sess.SerializedString(), wantSerialized)
			}
			if focusOff != len(sess.Buffer.String()) {
				t.Fatalf("focusOff = %d, want %d", focusOff, len(sess.Buffer.String()))
			}
		})
	}
}

func TestTableRowAppendDoubleEnterAndCRLF(t *testing.T) {
	crlfSrc := strings.Join([]string{
		"| Col1 | Col2 |",
		"| :--- | ---: |",
		"| One | Two |",
	}, "\r\n")
	sess := NewDocumentSession("append-crlf.md", crlfSrc, ModeLivePreview)

	_, newRowIdx, ok := AppendTableRow(sess, 0)
	if !ok || newRowIdx != 2 {
		t.Fatalf("AppendTableRow = (row=%d, ok=%v), want (2, true)", newRowIdx, ok)
	}
	wantAppended := strings.Join([]string{
		"| Col1 | Col2 |",
		"| :--- | ---: |",
		"| One | Two |",
		"|  |  |",
	}, "\r\n")
	if got := sess.SerializedString(); got != wantAppended {
		t.Fatalf("after AppendTableRow:\ngot:  %q\nwant: %q", got, wantAppended)
	}

	_, focusOff, ok := DeleteTrailingEmptyTableRow(sess, 0)
	if !ok {
		t.Fatalf("DeleteTrailingEmptyTableRow failed")
	}
	wantExited := strings.Join([]string{
		"| Col1 | Col2 |",
		"| :--- | ---: |",
		"| One | Two |",
		"",
	}, "\r\n")
	if got := sess.SerializedString(); got != wantExited {
		t.Fatalf("after DeleteTrailingEmptyTableRow at EOF:\ngot:  %q\nwant: %q", got, wantExited)
	}
	if focusOff != len(sess.Buffer.String()) {
		t.Fatalf("focusOff = %d, want %d", focusOff, len(sess.Buffer.String()))
	}
}

func TestLivePreviewTable_WrappedCellNavigationPasteAndIME(t *testing.T) {
	src := strings.Join([]string{
		"| Long Col | B | C | D |",
		"| :--- | :--- | :--- | :--- |",
		"| Alpha Beta Gamma Delta Epsilon Zeta Theta | x | y | z |",
		"| Row2 | r2b | r2c | r2d |",
		"",
	}, "\n")
	sess := NewDocumentSession("wrap-ime-paste.md", src, ModeLivePreview)
	proj := NewLivePreviewProjector()
	st := &editor.State{
		Buffer:          sess.Buffer,
		Label:           "Wrap IME Paste",
		Font:            editor.Font{Size: 13},
		LineHeight:      1.5,
		Theme:           editor.DefaultTheme(ui.DarkTheme()),
		NoScrollPastEnd: true,
	}

	var ctrl *TableEditController
	var edEl ui.Element
	ctrl = NewTableEditController(TableEditCallbacks{
		ApplyCellEdit: func(tableLine, rowIdx, colIdx int, newRaw string) (uint64, int, bool) {
			return ApplyTableCellEdit(sess, tableLine, rowIdx, colIdx, newRaw)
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
	})

	tt := ui.NewTesterWith(func() {
		ui.WatchFunc(func() struct {
			ver  uint64
			sels []editor.Selection
			act  TableCellRef
		} {
			return struct {
				ver  uint64
				sels []editor.Selection
				act  TableCellRef
			}{ver: st.Version(), sels: st.Selections(), act: ctrl.ActiveSig.Get()}
		}, func(v, _ struct {
			ver  uint64
			sels []editor.Selection
			act  TableCellRef
		}) {
			res := proj.Project(sess, v.sels, RenderHooks{
				BaseFontSize: 13,
				TableWidthPx: 360,
				Dark:         true,
				TableEditor:  ctrl,
			})
			st.SetLineStyles(res.LineStyles)
			st.SetReplacements(res.Replacements)
			keepTable := ctrl.ActiveTableLine() >= 0 && ctrl.LastSyncPreservedStructure()
			if !keepTable {
				st.SetBlocks(res.Blocks)
			}
		}, func(a, b struct {
			ver  uint64
			sels []editor.Selection
			act  TableCellRef
		}) bool {
			return a.ver == b.ver && slices.Equal(a.sels, b.sels) && a.act == b.act
		})
		edEl = editor.View(st).Style(style.Width(style.Fill), style.Height(style.Fill))
	}, 960, 720, ui.TesterOptions{Dark: true})
	defer tt.Close()
	tt.Frame()
	tt.Frame()

	// 1. Click near top-left of wrapped cell (row 1, col 0) -> places caret on visual line 0.
	rLong, ok := tt.Find("Alpha Beta Gamma Delta Epsilon Zeta Theta")
	if !ok {
		t.Fatalf("expected wrapped cell 'Alpha Beta Gamma Delta Epsilon Zeta Theta', texts=%v", tt.Texts())
	}
	tt.ClickAt(ui.Point{X: rLong.X + 4, Y: rLong.Y + 4})
	tt.Frame()
	tt.Frame()
	if got := ctrl.ActiveSig.Peek(); got.Row != 1 || got.Col != 0 {
		t.Fatalf("expected active cell (1,0), got %+v", got)
	}

	// First KeyDown must move inside the wrapped cell instead of jumping immediately to row 2.
	tt.Key(0, ui.KeyDown)
	tt.Frame()
	tt.Frame()
	if got := ctrl.ActiveSig.Peek(); got.Row != 1 || got.Col != 0 {
		t.Fatalf("expected first KeyDown in wrapped multi-line cell to stay in (1,0), got %+v", got)
	}

	// Pressing KeyDown down past the last visual line transitions cleanly to (2, 0).
	for i := 0; i < 6 && ctrl.ActiveSig.Peek().Row == 1; i++ {
		tt.Key(0, ui.KeyDown)
		tt.Frame()
		tt.Frame()
	}
	if got := ctrl.ActiveSig.Peek(); got.Row != 2 || got.Col != 0 {
		t.Fatalf("expected KeyDown at bottom line of wrapped cell to advance to (2,0), got %+v", got)
	}

	// 2. IME composition preedit MUST NOT pollute sess.Buffer before commit.
	tt.Compose("zhong", 5)
	tt.Frame()
	if strings.Contains(sess.Buffer.String(), "zhong") {
		t.Fatalf("IME preedit leaked into Markdown buffer before commit:\n%s", sess.Buffer.String())
	}
	tt.Type("中")
	tt.Frame()
	tt.Frame()
	if !strings.Contains(sess.Buffer.String(), "Row2中") {
		t.Fatalf("expected committed IME text in Markdown buffer, got:\n%s", sess.Buffer.String())
	}

	// 3. Multi-line paste flattens newlines to spaces and escapes unescaped pipes cleanly.
	tt.Key(0, ui.KeyTab)
	tt.Frame()
	tt.Frame()
	tt.SetClipboard("hello\nworld\r\nfoo | bar")
	tt.Key(ui.Cmd, ui.KeyV)
	tt.Frame()
	tt.Frame()
	if !strings.Contains(sess.Buffer.String(), `hello world foo \| bar`) {
		t.Fatalf("expected sanitized single-line GFM cell paste with escaped pipe, got:\n%s", sess.Buffer.String())
	}
	if got := ctrl.ActiveCellDraft(); !strings.Contains(got, "hello world foo | bar") {
		t.Fatalf("expected unescaped flattened draft in cell, got %q", got)
	}
}
