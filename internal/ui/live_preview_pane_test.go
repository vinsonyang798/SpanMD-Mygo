package ui

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"spanmd/internal/automation"
	"spanmd/internal/doc"
	spanfs "spanmd/internal/fs"
	"spanmd/internal/render"
)

func TestLivePreviewPaneInteractiveFlow(t *testing.T) {
	svc, err := render.NewEngineService()
	if err != nil {
		t.Fatalf("NewEngineService: %v", err)
	}
	defer func() { _ = svc.Close() }()

	tmp := t.TempDir()
	docPath := filepath.Join(tmp, "live_preview.md")
	initialDoc := strings.Join([]string{
		"# LivePreview Heading",
		"",
		"Paragraph with **bold**, `inline_code`, and math $E = mc^2$.",
		"",
		"| Module | Status |",
		"| :--- | :---: |",
		"| doc | Ready |",
		"| ui | PR-10 |",
		"",
		"$$",
		"x^2 + y^2 = 1",
		"$$",
		"",
		"```mermaid",
		"flowchart LR",
		"  A[Edit] --> B[Preview]",
		"```",
		"",
		"- [ ] todo",
		"",
	}, "\n")
	if err := os.WriteFile(docPath, []byte(initialDoc), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	reg := automation.NewRegistry()
	model := NewWorkspaceModel(spanfs.NewDefaultFs(), svc, reg)
	if err := model.OpenPath(context.Background(), docPath); err != nil {
		t.Fatalf("OpenPath: %v", err)
	}
	model.SetMode(doc.ModeLivePreview)

	dispatch := func(action string) {
		_, _ = model.Dispatch(context.Background(), action)
	}

	tt := ui.NewTesterWith(func() {
		ctx := ui.Current()
		ctx.SetTheme(model.Theme.UI)
		RegisterRootShortcutsWithMode(dispatch, func() bool {
			return model.Mode().IsEditable()
		})

		ui.Column().
			Style(
				style.Width(style.Fill),
				style.Height(style.Fill),
				style.Background(model.Theme.CanvasBg),
			).
			Children(func() {
				BuildLivePreviewPane(ctx, model, dispatch)
			})
	}, 960, 800, ui.TesterOptions{Dark: true})
	defer tt.Close()
	tt.Frame()
	tt.Frame()

	// Verify editor.active_block semantic container covers the LivePreview surface.
	activeRect, ok := tt.Find("LivePreview Active Block")
	if !ok || activeRect.W <= 100 || activeRect.H <= 20 {
		t.Fatalf("unexpected LivePreview Active Block bounds: ok=%v rect=%+v", ok, activeRect)
	}

	// Caret starts at byte 0 (block 0): ActiveBlockIndex == 0, non-active preview block bounds published.
	snap := reg.Snapshot()
	if snap.ActiveBlockIndex == nil || *snap.ActiveBlockIndex != 0 {
		t.Fatalf("expected initial ActiveBlockIndex=0, got %+v", snap.ActiveBlockIndex)
	}
	if _, hasB0 := reg.GetBounds("editor.preview.block.0"); hasB0 {
		t.Fatalf("expected active block 0 to be excluded from editor.preview.block.* bounds")
	}
	if b1, hasB1 := reg.GetBounds("editor.preview.block.1"); !hasB1 || !b1.Bounds.IsNonEmpty() {
		t.Fatalf("expected non-zero editor.preview.block.1 bounds when block 0 active, got ok=%v rec=%+v", hasB1, b1)
	}

	// End + Return inside block 0 creates a blank line while keeping ActiveBlockIndex stable at 0.
	tt.Key(0, ui.KeyEnd)
	tt.Key(0, ui.KeyEnter)
	tt.Frame()

	sess := model.ActiveSession()
	if sess == nil {
		t.Fatal("expected non-nil ActiveSession")
	}
	if !strings.HasPrefix(sess.Buffer.String(), "# LivePreview Heading\n\n\n") {
		t.Fatalf("expected End+Return to insert blank line after heading, got %q", sess.Buffer.String())
	}
	snap = reg.Snapshot()
	if !snap.Dirty || snap.ActiveBlockIndex == nil || *snap.ActiveBlockIndex != 0 {
		t.Fatalf("End+Return broke Dirty/ActiveBlockIndex stability: dirty=%v activeBlock=%v", snap.Dirty, snap.ActiveBlockIndex)
	}

	// Ctrl+Z reverts the newline and clears Dirty.
	tt.Key(ui.Cmd, ui.KeyZ)
	tt.Frame()
	if sess.Buffer.String() != initialDoc {
		t.Fatalf("Ctrl+Z did not revert newline: got %q", sess.Buffer.String())
	}
	snap = reg.Snapshot()
	if snap.Dirty {
		t.Fatalf("expected Dirty=false after Ctrl+Z, got true")
	}

	// Move to block 2 (table), verify editor.preview.block.0 is published with non-zero bounds,
	// then press KeyUp to step from block 2 -> block 1.
	if err := model.ActivateBlock(2); err != nil {
		t.Fatalf("ActivateBlock(2): %v", err)
	}
	tt.Frame()
	snap = reg.Snapshot()
	if snap.ActiveBlockIndex == nil || *snap.ActiveBlockIndex != 2 {
		t.Fatalf("expected ActiveBlockIndex=2, got %+v", snap.ActiveBlockIndex)
	}

	foundBlock0 := false
	for _, rec := range reg.ListBounds() {
		if rec.SemanticID == "editor.preview.block.0" {
			foundBlock0 = true
			if rec.Bounds.Width <= 50 || rec.Bounds.Height <= 10 {
				t.Fatalf("editor.preview.block.0 has too-small bounds: %+v", rec)
			}
			break
		}
	}
	if !foundBlock0 {
		t.Fatalf("expected editor.preview.block.0 in reg.ListBounds(), got %+v", reg.ListBounds())
	}

	tt.Key(0, ui.KeyUp)
	tt.Frame()
	snap = reg.Snapshot()
	if snap.ActiveBlockIndex == nil || *snap.ActiveBlockIndex != 1 {
		t.Fatalf("expected KeyUp from block 2 to land on block 1, got %+v (cursorLine=%d)", snap.ActiveBlockIndex, snap.CursorLine)
	}

	// Clicking "Task unchecked" toggles "- [ ]" -> "- [x]" and marks Dirty == true.
	if err := tt.Click("Task unchecked"); err != nil {
		t.Fatalf("Click Task unchecked: %v", err)
	}
	tt.Frame()
	if !strings.Contains(sess.Buffer.String(), "- [x] todo") {
		t.Fatalf("clicking Task unchecked did not toggle checkbox: %q", sess.Buffer.String())
	}
	if snap = reg.Snapshot(); !snap.Dirty {
		t.Fatalf("expected Dirty=true after clicking task checkbox")
	}

	// Verify IME preedit banner mounts/unmounts reactively.
	if _, err := model.Dispatch(context.Background(), ActionEditorIMEPreeditPrefix+"实时"); err != nil {
		t.Fatalf("ime_preedit dispatch: %v", err)
	}
	tt.Frame()
	if !tt.HasText("IME: 实时") {
		t.Fatalf("expected IME preedit banner in LivePreview, texts=%v", tt.Texts())
	}
	if _, err := model.Dispatch(context.Background(), ActionEditorIMECommitPrefix+""); err != nil {
		t.Fatalf("ime_commit dispatch: %v", err)
	}
	tt.Frame()
	if tt.HasText("IME: 实时") {
		t.Fatalf("expected IME preedit banner to unmount after commit")
	}

	if u := tt.Untracked(); len(u) != 0 {
		t.Fatalf("unexpected untracked reads: %v", u)
	}
	if w := tt.OwnedWrites(); len(w) != 0 {
		t.Fatalf("unexpected owned signal writes: %v", w)
	}
	if s := tt.StaticEffects(); len(s) != 0 {
		t.Fatalf("unexpected static effects: %v", s)
	}
}

func TestLivePreviewPaneNilSessionPlaceholder(t *testing.T) {
	tt := ui.NewTesterWith(func() {
		ctx := ui.Current()
		ui.Column().
			Style(style.Width(style.Fill), style.Height(style.Fill)).
			Children(func() {
				BuildLivePreviewPane(ctx, nil, nil)
			})
	}, 400, 200, ui.TesterOptions{Dark: true})
	defer tt.Close()
	tt.Frame()

	rect, ok := tt.Find("LivePreview Active Block")
	if !ok || rect.W <= 100 || rect.H <= 20 {
		t.Fatalf("expected non-empty placeholder bounds, got ok=%v rect=%+v", ok, rect)
	}
	if u := tt.Untracked(); len(u) != 0 {
		t.Fatalf("unexpected untracked reads: %v", u)
	}
}

