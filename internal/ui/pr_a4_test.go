package ui

import (
	"context"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"

	"spanmd/internal/automation"
	"spanmd/internal/doc"
	spanfs "spanmd/internal/fs"
	"spanmd/internal/render"
)

func TestPRA4_LivePreviewTableDragTSVClearAndActions(t *testing.T) {
	svc, err := render.NewEngineService()
	if err != nil {
		t.Fatalf("NewEngineService: %v", err)
	}
	defer func() { _ = svc.Close() }()

	tmp := t.TempDir()
	docPath := filepath.Join(tmp, "pr-a4-table.md")
	initialMD := strings.Join([]string{
		"# PR-A4 Table",
		"",
		"| Name | Status | Description |",
		"| :--- | :---: | ---: |",
		"| Alpha | Ready | First row |",
		"| Beta | Wait | Second row |",
		"",
	}, "\n")
	if err := os.WriteFile(docPath, []byte(initialMD), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	reg := automation.NewRegistry()
	model := NewWorkspaceModel(spanfs.NewDefaultFs(), svc, reg)
	memClip := NewMemoryClipboardProvider()
	model.SetClipboardProvider(memClip)
	drainMain := attachTesterMainQueue(model)
	if err := model.OpenPath(context.Background(), docPath); err != nil {
		t.Fatalf("OpenPath: %v", err)
	}
	model.SetMode(doc.ModeLivePreview)

	shell := NewShell(model, nil)
	tt := ui.NewTesterWith(shell.Build, 1100, 740, ui.TesterOptions{Dark: true})
	defer func() {
		model.StopWatching()
		drainMain()
		tt.Close()
	}()
	tt.Frame()
	tt.Advance(25 * time.Millisecond)
	tt.Frame()

	rName, ok := tt.Find("Name")
	if !ok {
		t.Fatalf("missing Name header, texts=%v", tt.Texts())
	}
	rReady, ok := tt.Find("Ready")
	if !ok {
		t.Fatalf("missing Ready cell, texts=%v", tt.Texts())
	}
	rAlpha, ok := tt.Find("Alpha")
	if !ok {
		t.Fatalf("missing Alpha cell, texts=%v", tt.Texts())
	}
	rWait, ok := tt.Find("Wait")
	if !ok {
		t.Fatalf("missing Wait cell, texts=%v", tt.Texts())
	}

	// 1) View-only column width drag & reset leave document clean and purely GFM.
	sess := model.ActiveSession()
	colW := doc.TableColumnWidths(
		[]string{"Name", "Status", "Description"},
		[][]string{{"Alpha", "Ready", "First row"}, {"Beta", "Wait", "Second row"}},
		760,
	)
	if len(colW) != 3 {
		t.Fatalf("expected 3-col widths, got %v", colW)
	}
	seamX := rName.X - 8 + colW[0] - 2
	seamY := rName.Y + rName.H*0.5
	tt.Drag(ui.Point{X: seamX, Y: seamY}, ui.Point{X: seamX + 56, Y: seamY})
	tt.Frame()
	drainMain()
	tt.Frame()

	rReadyMoved, ok := tt.Find("Ready")
	if !ok || rReadyMoved.X <= rReady.X+35 {
		t.Fatalf("expected column 1 to shift right during drag: before=%.1f after=%.1f", rReady.X, rReadyMoved.X)
	}
	if reg.Snapshot().Dirty || sess.Buffer.CanUndo() || strings.Contains(sess.SerializedString(), "<table") {
		t.Fatalf("expected I2 invariant preserved after resize drag: dirty=%v undo=%v", reg.Snapshot().Dirty, sess.Buffer.CanUndo())
	}
	if _, err := model.Dispatch(context.Background(), ActionTableResetColWidths); err != nil {
		t.Fatalf("ActionTableResetColWidths: %v", err)
	}
	tt.Frame()
	drainMain()
	tt.Frame()
	rReadyReset, _ := tt.Find("Ready")
	rDescReset, _ := tt.Find("Description")
	col0Left := rName.X - 8
	tableSpan := (rDescReset.X + rDescReset.W + 8) - col0Left
	col1Center := (rReadyReset.X + rReadyReset.W*0.5) - col0Left
	if math.Abs(float64(col1Center-tableSpan*0.5)) > 16 {
		t.Fatalf("expected ResetColWidths to equalize columns so col 1 center matches 50%% table span: col1Center=%.1f halfSpan=%.1f (Name.X=%.1f Ready.X=%.1f Desc.X=%.1f)", col1Center, tableSpan*0.5, rName.X, rReadyReset.X, rDescReset.X)
	}
	if reg.Snapshot().Dirty {
		t.Fatalf("expected clean doc after ResetColWidths")
	}

	// Refresh coords after reset, drag 2x2 cell range Alpha -> Wait, Cmd+C TSV, Backspace clear, Cmd+Z undo.
	rAlpha, _ = tt.Find("Alpha")
	rWait, _ = tt.Find("Wait")
	tt.Drag(
		ui.Point{X: rAlpha.X + rAlpha.W*0.5, Y: rAlpha.Y + rAlpha.H*0.5},
		ui.Point{X: rWait.X + rWait.W*0.5, Y: rWait.Y + rWait.H*0.5},
	)
	tt.Frame()
	drainMain()
	tt.Frame()

	tt.Key(ui.Cmd, ui.KeyC)
	tt.Frame()
	tsvBytes, clipErr := memClip.ReadFormat(transfer.Text)
	if clipErr != nil || string(tsvBytes) != "Alpha\tReady\nBeta\tWait" {
		t.Fatalf("expected TSV 'Alpha\\tReady\\nBeta\\tWait', got %q err=%v", string(tsvBytes), clipErr)
	}

	tt.Key(0, ui.KeyBackspace)
	tt.Frame()
	drainMain()
	tt.Frame()
	afterClear := sess.NormalizedSource()
	if strings.Contains(afterClear, "Alpha") || strings.Contains(afterClear, "Ready") ||
		strings.Contains(afterClear, "Beta") || strings.Contains(afterClear, "Wait") {
		t.Fatalf("expected 2x2 range cleared, got:\n%s", afterClear)
	}
	if !strings.Contains(afterClear, "First row") || !strings.Contains(afterClear, "| :--- | :---: | ---: |") {
		t.Fatalf("expected untouched column & delimiter preserved:\n%s", afterClear)
	}

	tt.Key(ui.Cmd, ui.KeyZ)
	tt.Frame()
	drainMain()
	tt.Frame()
	if sess.NormalizedSource() != initialMD {
		t.Fatalf("expected Cmd+Z on table range to restore initial document in 1 step:\ngot:\n%s\nwant:\n%s", sess.NormalizedSource(), initialMD)
	}

	// Activate Alpha cell and exercise InsertRowBelow, InsertColRight, DeleteCol, DeleteRow via Dispatch.
	rAlpha, ok = tt.Find("Alpha")
	if !ok {
		t.Fatalf("expected Alpha restored: %v", tt.Texts())
	}
	tt.ClickAt(ui.Point{X: rAlpha.X + rAlpha.W*0.5, Y: rAlpha.Y + rAlpha.H*0.5})
	tt.Frame()
	drainMain()
	tt.Frame()

	for _, action := range []string{ActionTableInsertRowBelow, ActionTableInsertColRight} {
		if _, err := model.Dispatch(context.Background(), action); err != nil {
			t.Fatalf("Dispatch(%s): %v", action, err)
		}
		tt.Frame()
		drainMain()
		tt.Frame()
	}
	postInsSnap, _, ok := doc.FindTableSnapshotAtLine(sess, 2)
	if !ok || len(postInsSnap.Rows) != 4 || len(postInsSnap.ColWidths) != 4 {
		t.Fatalf("expected 4x4 table after InsertRowBelow + InsertColRight, ok=%v rows=%d cols=%d\n%s", ok, len(postInsSnap.Rows), len(postInsSnap.ColWidths), sess.NormalizedSource())
	}

	for _, action := range []string{ActionTableDeleteCol, ActionTableDeleteRow} {
		if _, err := model.Dispatch(context.Background(), action); err != nil {
			t.Fatalf("Dispatch(%s): %v", action, err)
		}
		tt.Frame()
		drainMain()
		tt.Frame()
	}
	postDelSnap, _, ok := doc.FindTableSnapshotAtLine(sess, 2)
	if !ok || len(postDelSnap.Rows) != 3 || len(postDelSnap.ColWidths) != 3 {
		t.Fatalf("expected 3x3 table after DeleteCol + DeleteRow, ok=%v rows=%d cols=%d\n%s", ok, len(postDelSnap.Rows), len(postDelSnap.ColWidths), sess.NormalizedSource())
	}

	// ModeRead blocks mutating table actions while allowing view-only ResetColWidths.
	model.SetMode(doc.ModeRead)
	tt.Frame()
	for _, roAction := range []string{ActionTableInsertRowBelow, ActionTableDeleteRow, ActionTableInsertColRight, ActionTableDeleteCol} {
		if _, err := model.Dispatch(context.Background(), roAction); err == nil {
			t.Fatalf("expected ModeRead to reject %s", roAction)
		}
	}
	if _, err := model.Dispatch(context.Background(), ActionTableResetColWidths); err != nil {
		t.Fatalf("expected ModeRead to allow view-only ActionTableResetColWidths: %v", err)
	}

	// Switch back to LivePreview and verify Shift+Down from cell transitions into 2D range + engaged toolbar +Row button.
	model.SetMode(doc.ModeLivePreview)
	tt.Frame()
	drainMain()
	tt.Frame()
	rAlpha, ok = tt.Find("Alpha")
	if !ok {
		t.Fatalf("missing Alpha back in LivePreview: %v", tt.Texts())
	}
	tt.ClickAt(ui.Point{X: rAlpha.X + rAlpha.W*0.5, Y: rAlpha.Y + rAlpha.H*0.5})
	tt.Frame()
	drainMain()
	tt.Frame()

	tt.Key(ui.Shift, ui.KeyDown)
	tt.Frame()
	drainMain()
	tt.Frame()
	tt.Key(ui.Cmd, ui.KeyC)
	tt.Frame()
	if shiftTSV, err := memClip.ReadFormat(transfer.Text); err != nil || string(shiftTSV) != "Alpha\nBeta" {
		t.Fatalf("expected Shift+Down from active cell to create 2x1 range 'Alpha\\nBeta', got %q err=%v", string(shiftTSV), err)
	}

	rAddRow, ok := tt.Find("+Row")
	if !ok {
		t.Fatalf("expected engaged table toolbar button '+Row' visible, texts=%v", tt.Texts())
	}
	tt.ClickAt(ui.Point{X: rAddRow.X + rAddRow.W*0.5, Y: rAddRow.Y + rAddRow.H*0.5})
	tt.Frame()
	drainMain()
	tt.Frame()
	postToolbarSnap, _, ok := doc.FindTableSnapshotAtLine(sess, 2)
	if !ok || len(postToolbarSnap.Rows) != 4 {
		t.Fatalf("expected 4 rows after clicking '+Row' toolbar button, ok=%v rows=%d\n%s", ok, len(postToolbarSnap.Rows), sess.NormalizedSource())
	}
}
