package ui

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"spanmd/internal/automation"
	"spanmd/internal/doc"
	spanfs "spanmd/internal/fs"
	"spanmd/internal/render"
)

func mountSourcePaneTester(t *testing.T, model *WorkspaceModel) *ui.Tester {
	t.Helper()
	dispatch := func(action string) {
		_, _ = model.Dispatch(context.Background(), action)
	}
	tt := ui.NewTesterWith(func() {
		ctx := ui.Current()
		ctx.SetTheme(model.Theme.UI)

		root := ui.Column().
			Focusable().
			Style(
				style.Width(style.Fill),
				style.Height(style.Fill),
				style.Background(model.Theme.CanvasBg),
			)
		root.Children(func() {
			BuildSourcePane(ctx, model, dispatch)
		})
		root.Focus()
	}, 900, 640, ui.TesterOptions{Dark: true})
	tt.Frame()
	return tt
}

func assertNoReactiveWarnings(t *testing.T, tt *ui.Tester) {
	t.Helper()
	if untracked := tt.Untracked(); len(untracked) != 0 {
		t.Fatalf("unexpected untracked signal reads: %v", untracked)
	}
	if staticEffects := tt.StaticEffects(); len(staticEffects) != 0 {
		t.Fatalf("unexpected static effects: %v", staticEffects)
	}
	if ownedWrites := tt.OwnedWrites(); len(ownedWrites) != 0 {
		t.Fatalf("unexpected owned signal writes: %v", ownedWrites)
	}
}

func TestSourcePaneEmptyPlaceholderAndClearedDecorations(t *testing.T) {
	timer := time.AfterFunc(15*time.Second, func() {
		panic("DEADLOCK DETECTED: TestSourcePaneEmptyPlaceholderAndClearedDecorations exceeded 15s")
	})
	defer timer.Stop()

	// Nil model / nil session placeholder renders Source Pane region cleanly.
	ttNil := ui.NewTesterWith(func() {
		ctx := ui.Current()
		ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
			BuildSourcePane(ctx, nil, nil)
		})
	}, 600, 400, ui.TesterOptions{Dark: true})
	ttNil.Frame()
	if _, ok := ttNil.Find("Source Pane"); !ok {
		ttNil.Close()
		t.Fatalf("expected Source Pane placeholder for nil model")
	}
	if _, ok := ttNil.AccessByRole(ui.RoleRegion, "Source Pane"); !ok {
		ttNil.Close()
		t.Fatalf("expected RoleRegion Source Pane for nil model")
	}
	assertNoReactiveWarnings(t, ttNil)
	ttNil.Close()

	// Pre-existing LivePreview decorations and block bounds are cleared upon mounting BuildSourcePane.
	svc, err := render.NewEngineService()
	if err != nil {
		t.Fatalf("NewEngineService: %v", err)
	}
	defer func() { _ = svc.Close() }()

	tmp := t.TempDir()
	docPath := filepath.Join(tmp, "cleanup.md")
	if err := os.WriteFile(docPath, []byte("# Heading\n\nBody line.\n"), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	reg := automation.NewRegistry()
	model := NewWorkspaceModel(spanfs.NewDefaultFs(), svc, reg)
	defer model.StopWatching()
	if err := model.OpenPath(context.Background(), docPath); err != nil {
		t.Fatalf("OpenPath: %v", err)
	}
	model.SetMode(doc.ModeSource)

	sess := model.ActiveSession()
	if sess == nil || sess.State == nil {
		t.Fatalf("expected active session")
	}
	sess.State.LineBackgrounds = []editor.LineBackground{{First: 0, Last: 0, Color: model.Theme.CardBg}}
	sess.State.SetLineStyles([]editor.LineStyle{{Line: 0, LineHeight: 1.5}})
	sess.State.SetReplacements([]editor.Replacement{{Start: 0, End: 1, Content: func(ui.Element, editor.Replacement) {}}})
	sess.State.SetBlocks([]editor.Block{{Line: 0, Content: func(ui.Element, editor.Block) {}}})
	model.RecordPreviewBlockBounds([]automation.ElementRecord{{
		SemanticID: automation.SemanticEditorActiveBlock,
		Role:       "region",
		Bounds:     automation.LogicalBounds{X: 1, Y: 2, Width: 10, Height: 10},
	}})

	tt := mountSourcePaneTester(t, model)
	defer tt.Close()

	if len(sess.State.LineBackgrounds) != 0 {
		t.Fatalf("expected LineBackgrounds cleared, got %d", len(sess.State.LineBackgrounds))
	}
	if len(sess.State.LineStyles()) != 0 {
		t.Fatalf("expected LineStyles cleared, got %d", len(sess.State.LineStyles()))
	}
	if len(sess.State.Replacements()) != 0 {
		t.Fatalf("expected Replacements cleared, got %d", len(sess.State.Replacements()))
	}
	if len(sess.State.Blocks()) != 0 {
		t.Fatalf("expected Blocks cleared, got %d", len(sess.State.Blocks()))
	}
	if bounds := reg.ListBounds(); len(bounds) != 0 {
		t.Fatalf("expected preview block bounds cleared, got %v", bounds)
	}
	if _, ok := tt.AccessByRole(ui.RoleRegion, "Source Pane"); !ok {
		t.Fatalf("expected RoleRegion Source Pane")
	}
	assertNoReactiveWarnings(t, tt)
}

func TestSourcePaneTypingFormattingUndoRedoSaveLF(t *testing.T) {
	timer := time.AfterFunc(15*time.Second, func() {
		panic("DEADLOCK DETECTED: TestSourcePaneTypingFormattingUndoRedoSaveLF exceeded 15s")
	})
	defer timer.Stop()

	svc, err := render.NewEngineService()
	if err != nil {
		t.Fatalf("NewEngineService: %v", err)
	}
	defer func() { _ = svc.Close() }()

	tmp := t.TempDir()
	docPath := filepath.Join(tmp, "lf_note.md")
	initial := "# Title\nuntouched line 1\ntarget word here\nuntouched line 2\n"
	if err := os.WriteFile(docPath, []byte(initial), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	reg := automation.NewRegistry()
	model := NewWorkspaceModel(spanfs.NewDefaultFs(), svc, reg)
	defer model.StopWatching()
	if err := model.OpenPath(context.Background(), docPath); err != nil {
		t.Fatalf("OpenPath: %v", err)
	}
	model.SetMode(doc.ModeSource)

	tt := mountSourcePaneTester(t, model)
	defer tt.Close()

	// Real typing via tt.Type at caret 0 (editor auto-focused on mount).
	tt.Type("Prefix ")
	tt.Frame()

	sess := model.ActiveSession()
	if got := sess.SerializedString(); got != "Prefix "+initial {
		t.Fatalf("after tt.Type got %q, want %q", got, "Prefix "+initial)
	}
	if snap := reg.Snapshot(); !snap.Dirty || snap.CanUndo == false || snap.CursorLine != 0 || snap.CursorCol != len("Prefix ") || snap.WindowTitle != "lf_note.md* [Source] - SpanMD" {
		t.Fatalf("expected Dirty=true, CanUndo=true, Cursor=(0,%d), dirty title after tt.Type, got %+v", len("Prefix "), snap)
	}

	// Undo via Ctrl+Z and Redo via Ctrl+Shift+Z through editor key handling.
	tt.Key(ui.Cmd, ui.KeyZ)
	tt.Frame()
	if got := sess.SerializedString(); got != initial {
		t.Fatalf("after Ctrl+Z Undo got %q, want %q", got, initial)
	}
	if snap := reg.Snapshot(); snap.Dirty || !snap.CanRedo {
		t.Fatalf("expected Dirty=false and CanRedo=true after Undo, got %+v", snap)
	}

	tt.Key(ui.Cmd|ui.Shift, ui.KeyZ)
	tt.Frame()
	if got := sess.SerializedString(); got != "Prefix "+initial {
		t.Fatalf("after Ctrl+Shift+Z Redo got %q, want %q", got, "Prefix "+initial)
	}
	if snap := reg.Snapshot(); !snap.Dirty || !snap.CanUndo {
		t.Fatalf("expected Dirty=true and CanUndo=true after Redo, got %+v", snap)
	}

	// Undo back to clean baseline before testing Ctrl+B / Ctrl+I / Ctrl+E formatting.
	tt.Key(ui.Cmd, ui.KeyZ)
	tt.Frame()

	wordStart := strings.Index(initial, "word")
	wordEnd := wordStart + len("word")
	model.Controller.SelectAndRefresh(wordStart, wordEnd)
	tt.Frame()

	// Ctrl+B -> bold (**word**).
	tt.Key(ui.Cmd, ui.KeyB)
	tt.Frame()
	if !strings.Contains(sess.SerializedString(), "target **word** here") {
		t.Fatalf("expected Ctrl+B bold wrap, got %q", sess.SerializedString())
	}

	// Ctrl+I on selected "word" inside **word** -> ***word***.
	tt.Key(ui.Cmd, ui.KeyI)
	tt.Frame()
	if !strings.Contains(sess.SerializedString(), "target ***word*** here") {
		t.Fatalf("expected Ctrl+I italic wrap, got %q", sess.SerializedString())
	}

	// Ctrl+E on selected "word" -> ***`word`***, then Undo restores ***word***.
	tt.Key(ui.Cmd, ui.KeyE)
	tt.Frame()
	if !strings.Contains(sess.SerializedString(), "target ***`word`*** here") {
		t.Fatalf("expected Ctrl+E inline code wrap, got %q", sess.SerializedString())
	}

	tt.Key(ui.Cmd, ui.KeyZ)
	tt.Frame()
	if !strings.Contains(sess.SerializedString(), "target ***word*** here") {
		t.Fatalf("expected Ctrl+Z to undo inline code wrap, got %q", sess.SerializedString())
	}

	// IME preedit banner appears and clears cleanly.
	if _, err := model.Dispatch(context.Background(), ActionEditorIMEPreeditPrefix+"拼音"); err != nil {
		t.Fatalf("Dispatch IME preedit: %v", err)
	}
	tt.Frame()
	if !tt.HasText("IME: 拼音") {
		t.Fatalf("expected IME preedit banner, texts=%v", tt.Texts())
	}
	if _, err := model.Dispatch(context.Background(), ActionEditorIMECommitPrefix+""); err != nil {
		t.Fatalf("Dispatch IME commit: %v", err)
	}
	tt.Frame()
	if tt.HasText("IME:") {
		t.Fatalf("expected IME preedit banner hidden after commit, texts=%v", tt.Texts())
	}

	// Ctrl+S saves byte-clean LF without introducing \r\n.
	tt.Key(ui.Cmd, ui.KeyS)
	tt.Frame()
	savedBytes, err := os.ReadFile(docPath)
	if err != nil {
		t.Fatalf("ReadFile after Ctrl+S: %v", err)
	}
	if bytes.Contains(savedBytes, []byte("\r\n")) || bytes.Contains(savedBytes, []byte("\r")) {
		t.Fatalf("LF document acquired CR bytes on save: %q", string(savedBytes))
	}
	wantSaved := "# Title\nuntouched line 1\ntarget ***word*** here\nuntouched line 2\n"
	if string(savedBytes) != wantSaved {
		t.Fatalf("saved LF bytes mismatch:\ngot:  %q\nwant: %q", string(savedBytes), wantSaved)
	}
	if snap := reg.Snapshot(); snap.Dirty || snap.LineEnding != "LF" || snap.WindowTitle != "lf_note.md [Source] - SpanMD" {
		t.Fatalf("expected clean LF snapshot after save, got %+v", snap)
	}

	assertNoReactiveWarnings(t, tt)
}

func TestSourcePaneTypingFormattingSaveCRLF(t *testing.T) {
	timer := time.AfterFunc(15*time.Second, func() {
		panic("DEADLOCK DETECTED: TestSourcePaneTypingFormattingSaveCRLF exceeded 15s")
	})
	defer timer.Stop()

	svc, err := render.NewEngineService()
	if err != nil {
		t.Fatalf("NewEngineService: %v", err)
	}
	defer func() { _ = svc.Close() }()

	tmp := t.TempDir()
	docPath := filepath.Join(tmp, "crlf_note.md")
	initial := "# CRLF Header\r\nuntouched alpha\r\nchange beta here\r\nuntouched omega\r\n"
	if err := os.WriteFile(docPath, []byte(initial), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	reg := automation.NewRegistry()
	model := NewWorkspaceModel(spanfs.NewDefaultFs(), svc, reg)
	defer model.StopWatching()
	if err := model.OpenPath(context.Background(), docPath); err != nil {
		t.Fatalf("OpenPath: %v", err)
	}
	model.SetMode(doc.ModeSource)

	tt := mountSourcePaneTester(t, model)
	defer tt.Close()

	// Move caret to end of "untouched alpha" and insert a newline + text via typing.
	sess := model.ActiveSession()
	bufStr := sess.Buffer.String()
	alphaEnd := strings.Index(bufStr, "untouched alpha") + len("untouched alpha")
	model.Controller.MoveCaretAndRefresh(alphaEnd)
	tt.Frame()
	tt.Key(0, ui.KeyEnter)
	tt.Type("inserted line")
	tt.Frame()

	// Select "beta" in buffer coordinates and apply Ctrl+B bold.
	bufStr = sess.Buffer.String()
	betaStart := strings.Index(bufStr, "beta")
	betaEnd := betaStart + len("beta")
	model.Controller.SelectAndRefresh(betaStart, betaEnd)
	tt.Frame()
	tt.Key(ui.Cmd, ui.KeyB)
	tt.Frame()

	// Save via Ctrl+S and verify every line uses \r\n and untouched lines remain verbatim.
	tt.Key(ui.Cmd, ui.KeyS)
	tt.Frame()

	savedBytes, err := os.ReadFile(docPath)
	if err != nil {
		t.Fatalf("ReadFile after Ctrl+S: %v", err)
	}
	wantSaved := "# CRLF Header\r\nuntouched alpha\r\ninserted line\r\nchange **beta** here\r\nuntouched omega\r\n"
	if string(savedBytes) != wantSaved {
		t.Fatalf("saved CRLF bytes mismatch:\ngot:  %q\nwant: %q", string(savedBytes), wantSaved)
	}
	// Ensure no bare LF exists anywhere in the CRLF file.
	withoutCRLF := bytes.ReplaceAll(savedBytes, []byte("\r\n"), nil)
	if bytes.Contains(withoutCRLF, []byte("\n")) {
		t.Fatalf("found bare LF in CRLF saved file: %q", string(savedBytes))
	}
	if snap := reg.Snapshot(); snap.Dirty || snap.LineEnding != "CRLF" {
		t.Fatalf("expected clean CRLF snapshot after save, got %+v", snap)
	}

	assertNoReactiveWarnings(t, tt)
}
