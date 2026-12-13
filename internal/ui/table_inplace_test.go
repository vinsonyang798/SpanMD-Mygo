package ui

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"spanmd/internal/automation"
	"spanmd/internal/doc"
	spanfs "spanmd/internal/fs"
	"spanmd/internal/render"
)

func TestLivePreview_TableInPlaceEditSaveAndUndo(t *testing.T) {
	svc, err := render.NewEngineService()
	if err != nil {
		t.Fatalf("NewEngineService: %v", err)
	}
	defer func() { _ = svc.Close() }()

	tmp := t.TempDir()
	docPath := filepath.Join(tmp, "table-edit.md")
	initialMD := strings.Join([]string{
		"# LivePreview Table",
		"",
		"| Name | Status | Description |",
		"| :--- | :---: | ---: |",
		"| Alpha | Ready | First row |",
		"| Beta | Wait | Second row |",
		"",
		"Below table.",
		"",
	}, "\n")
	if err := os.WriteFile(docPath, []byte(initialMD), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	reg := automation.NewRegistry()
	model := NewWorkspaceModel(spanfs.NewDefaultFs(), svc, reg)
	drainMain := attachTesterMainQueue(model)
	if err := model.OpenPath(context.Background(), docPath); err != nil {
		t.Fatalf("OpenPath: %v", err)
	}
	model.SetMode(doc.ModeLivePreview)

	shell := NewShell(model, nil)
	tt := ui.NewTesterWith(shell.Build, 1080, 720, ui.TesterOptions{Dark: true})
	defer func() {
		model.StopWatching()
		drainMain()
		tt.Close()
	}()
	tt.Frame()
	tt.Advance(25 * time.Millisecond)
	tt.Frame()

	rReady, ok := tt.Find("Ready")
	if !ok {
		t.Fatalf("expected rendered cell 'Ready', texts=%v", tt.Texts())
	}
	tt.ClickAt(ui.Point{X: rReady.X + rReady.W*0.5, Y: rReady.Y + rReady.H*0.5})
	tt.Frame()
	drainMain()
	tt.Frame()

	if tt.HasText("| :--- | :---: | ---: |") {
		t.Fatalf("table unexpectedly flipped to raw source on click")
	}
	if reg.Snapshot().Dirty {
		t.Fatalf("expected clean document before typing")
	}

	tt.Type("OK!")
	tt.Frame()
	tt.Key(0, ui.KeyBackspace)
	tt.Frame()
	drainMain()
	tt.Frame()

	sess := model.ActiveSession()
	if sess == nil {
		t.Fatal("nil session")
	}
	editedBuf := sess.Buffer.String()
	if !reg.Snapshot().Dirty {
		t.Fatalf("expected Dirty=true after editing cell, buf=%q", editedBuf)
	}
	if !strings.Contains(editedBuf, "OK") || !strings.Contains(editedBuf, "| :--- | :---: | ---: |") {
		t.Fatalf("expected real-time buffer update preserving alignment row, got:\n%s", editedBuf)
	}

	tt.Key(0, ui.KeyTab)
	tt.Frame()
	drainMain()
	tt.Frame()
	tt.Type("_NEW")
	tt.Frame()
	drainMain()
	tt.Frame()

	if _, err := model.Dispatch(context.Background(), ActionEditorSave); err != nil {
		t.Fatalf("ActionEditorSave: %v", err)
	}
	diskBytes, err := os.ReadFile(docPath)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	diskStr := string(diskBytes)
	if !strings.Contains(diskStr, "| :--- | :---: | ---: |\n") || !strings.Contains(diskStr, "OK") || !strings.Contains(diskStr, "_NEW") {
		t.Fatalf("saved Markdown invalid or corrupted alignment row:\n%s", diskStr)
	}

	if _, err := model.Dispatch(context.Background(), ActionEditorUndo); err != nil {
		t.Fatalf("ActionEditorUndo: %v", err)
	}
	drainMain()
	tt.Frame()
	if strings.Contains(sess.Buffer.String(), "_NEW") {
		t.Fatalf("expected Undo to revert _NEW cell edit, got:\n%s", sess.Buffer.String())
	}

	if _, err := model.Dispatch(context.Background(), ActionToggleTableSource); err != nil {
		t.Fatalf("ActionToggleTableSource enter: %v", err)
	}
	drainMain()
	tt.Frame()
	if tt.HasText("Alpha") {
		t.Fatalf("expected rendered Table block unmounted during source toggle, texts=%v", tt.Texts())
	}
	if _, err := model.Dispatch(context.Background(), ActionToggleTableSource); err != nil {
		t.Fatalf("ActionToggleTableSource exit: %v", err)
	}
	drainMain()
	tt.Frame()
	if !tt.HasText("Alpha") {
		t.Fatalf("expected rendered Table block restored after toggling source back, texts=%v", tt.Texts())
	}
}

func TestLivePreview_TableEnterAppendRowDoubleEnterAndEOFDownExit(t *testing.T) {
	svc, err := render.NewEngineService()
	if err != nil {
		t.Fatalf("NewEngineService: %v", err)
	}
	defer func() { _ = svc.Close() }()

	tmp := t.TempDir()
	docPath := filepath.Join(tmp, "table-eof.md")
	initialMD := strings.Join([]string{
		"# EOF Table",
		"",
		"| Name | Status |",
		"| :--- | :---: |",
		"| Alpha | Ready |",
	}, "\n")
	if err := os.WriteFile(docPath, []byte(initialMD), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	reg := automation.NewRegistry()
	model := NewWorkspaceModel(spanfs.NewDefaultFs(), svc, reg)
	drainMain := attachTesterMainQueue(model)
	if err := model.OpenPath(context.Background(), docPath); err != nil {
		t.Fatalf("OpenPath: %v", err)
	}
	model.SetMode(doc.ModeLivePreview)

	shell := NewShell(model, nil)
	tt := ui.NewTesterWith(shell.Build, 1080, 720, ui.TesterOptions{Dark: true})
	defer func() {
		model.StopWatching()
		drainMain()
		tt.Close()
	}()
	tt.Frame()
	tt.Advance(25 * time.Millisecond)
	tt.Frame()

	rAlpha, ok := tt.Find("Alpha")
	if !ok {
		t.Fatalf("expected rendered cell 'Alpha', texts=%v", tt.Texts())
	}
	tt.ClickAt(ui.Point{X: rAlpha.X + rAlpha.W*0.5, Y: rAlpha.Y + rAlpha.H*0.5})
	tt.Frame()
	drainMain()
	tt.Frame()

	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	drainMain()
	tt.Frame()
	drainMain()
	tt.Frame()

	if tt.HasText("| :--- | :---: |") {
		t.Fatalf("Enter append-row flipped table to raw source")
	}
	sess := model.ActiveSession()
	if !strings.Contains(sess.Buffer.String(), "|  |  |") {
		t.Fatalf("expected appended empty GFM row in buffer, got:\n%q", sess.Buffer.String())
	}

	tt.Type("Gamma")
	tt.Frame()
	drainMain()
	tt.Frame()
	if !strings.Contains(sess.Buffer.String(), "| Gamma |") {
		t.Fatalf("expected typing after Enter row-append to populate new row col 0, got:\n%q", sess.Buffer.String())
	}

	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	drainMain()
	tt.Frame()
	drainMain()
	tt.Frame()
	if !strings.Contains(sess.Buffer.String(), "| Gamma |") || !strings.Contains(sess.Buffer.String(), "|  |  |") {
		t.Fatalf("expected 1st Enter to append blank trailing row, got:\n%q", sess.Buffer.String())
	}
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	drainMain()
	tt.Frame()
	drainMain()
	tt.Frame()
	if strings.Contains(sess.Buffer.String(), "|  |  |") {
		t.Fatalf("expected 2nd Enter on blank trailing row to remove blank row, got:\n%q", sess.Buffer.String())
	}
	if !strings.HasSuffix(sess.Buffer.String(), "\n") {
		t.Fatalf("expected trailing newline below EOF table after double-Enter exit, got:\n%q", sess.Buffer.String())
	}

	rGamma, ok := tt.Find("Gamma")
	if !ok {
		t.Fatalf("expected 'Gamma' cell to remain rendered after exit, texts=%v", tt.Texts())
	}
	tt.ClickAt(ui.Point{X: rGamma.X + rGamma.W*0.5, Y: rGamma.Y + rGamma.H*0.5})
	tt.Frame()
	drainMain()
	tt.Frame()
	tt.Key(0, ui.KeyDown)
	tt.Frame()
	drainMain()
	tt.Frame()
	if tt.HasText("| :--- | :---: |") {
		t.Fatalf("KeyDown exit unexpectedly flipped table to raw source")
	}
}
