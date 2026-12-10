package ui

import (
	"context"
	"strings"
	"testing"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"spanmd/internal/automation"
	spanfs "spanmd/internal/fs"
	"spanmd/internal/render"
)

func mountOutlineTester(t *testing.T, model *WorkspaceModel) *ui.Tester {
	t.Helper()
	dispatch := func(action string) {
		_, _ = model.Dispatch(context.Background(), action)
	}
	tt := ui.NewTesterWith(func() {
		ctx := ui.Current()
		ctx.SetTheme(model.Theme.UI)
		RegisterRootShortcuts(dispatch)

		root := ui.Row().
			Focusable().
			Style(
				style.Width(style.Fill),
				style.Height(style.Fill),
				style.Background(model.Theme.CanvasBg),
				style.Justify(style.End),
			)
		root.Children(func() {
			BuildOutlinePanel(model, dispatch)
		})
		root.Focus()
	}, 640, 480, ui.TesterOptions{Dark: true})
	t.Cleanup(tt.Close)
	tt.Frame()
	return tt
}

func TestOutlinePanelExtractionJumpWrapAndToggle(t *testing.T) {
	svc, err := render.NewEngineService()
	if err != nil {
		t.Fatalf("NewEngineService: %v", err)
	}
	defer func() { _ = svc.Close() }()

	reg := automation.NewRegistry()
	model := NewWorkspaceModel(spanfs.NewDefaultFs(), svc, reg)

	markdownDoc := strings.Join([]string{
		"# Top Overview",
		"Intro paragraph line.",
		"",
		"## Architecture",
		"Details on architecture.",
		"",
		"### Render Pipeline",
		"Details on render pipeline.",
		"",
		"## Conclusion",
		"Final summary line.",
	}, "\n")
	model.ApplyLoadedDocument(LoadedDocument{
		Path:       "/virtual/outline.md",
		RawContent: markdownDoc,
		Ending:     spanfs.LineEndingLF,
	})

	headings := model.OutlineSig.Peek()
	if len(headings) != 4 {
		t.Fatalf("expected 4 extracted headings, got %d (%+v)", len(headings), headings)
	}
	wantTitles := []string{"Top Overview", "Architecture", "Render Pipeline", "Conclusion"}
	wantLevels := []int{1, 2, 3, 2}
	for i := range wantTitles {
		if headings[i].Title != wantTitles[i] || headings[i].Level != wantLevels[i] {
			t.Fatalf("heading[%d] = %+v, want title=%q level=%d", i, headings[i], wantTitles[i], wantLevels[i])
		}
	}

	tt := mountOutlineTester(t, model)

	if len(tt.Untracked()) != 0 {
		t.Fatalf("unexpected untracked signal reads after mount: %v", tt.Untracked())
	}
	if !tt.HasText("Outline") || !tt.HasText("4") {
		t.Fatalf("expected Outline header and count 4, got texts=%v", tt.Texts())
	}
	for _, title := range wantTitles {
		if !tt.HasText(title) {
			t.Fatalf("missing heading %q in rendered outline panel: %v", title, tt.Texts())
		}
	}
	if _, ok := tt.AccessByRole(ui.RoleNavigation, "Document Outline"); !ok {
		t.Fatalf("expected RoleNavigation Document Outline in accessibility tree")
	}
	for _, title := range wantTitles {
		if _, ok := tt.AccessByRole(ui.RoleButton, title); !ok {
			t.Fatalf("expected RoleButton %q in accessibility tree", title)
		}
	}

	// Click heading 2 ("Render Pipeline") -> dispatches outline.jump:2.
	if err := tt.Click("Render Pipeline"); err != nil {
		t.Fatalf("Click Render Pipeline: %v", err)
	}
	tt.Frame()
	if got := model.ActiveHeadingIdxSig.Peek(); got != 2 {
		t.Fatalf("after clicking Render Pipeline: ActiveHeadingIdxSig=%d, want 2", got)
	}
	if snap := reg.Snapshot(); snap.CursorLine != headings[2].Line {
		t.Fatalf("after clicking Render Pipeline: CursorLine=%d, want %d", snap.CursorLine, headings[2].Line)
	}

	// Click heading 0 ("Top Overview") -> dispatches outline.jump:0.
	if err := tt.Click("Top Overview"); err != nil {
		t.Fatalf("Click Top Overview: %v", err)
	}
	tt.Frame()
	if got := model.ActiveHeadingIdxSig.Peek(); got != 0 {
		t.Fatalf("after clicking Top Overview: ActiveHeadingIdxSig=%d, want 0", got)
	}
	if snap := reg.Snapshot(); snap.CursorLine != headings[0].Line {
		t.Fatalf("after clicking Top Overview: CursorLine=%d, want %d", snap.CursorLine, headings[0].Line)
	}

	// Alt+Down steps through 1 -> 2 -> 3 -> wraps to 0.
	for _, wantIdx := range []int{1, 2, 3, 0} {
		tt.Key(ui.Alt, ui.KeyDown)
		tt.Frame()
		if got := model.ActiveHeadingIdxSig.Peek(); got != wantIdx {
			t.Fatalf("Alt+Down: ActiveHeadingIdxSig=%d, want %d", got, wantIdx)
		}
		if snap := reg.Snapshot(); snap.CursorLine != headings[wantIdx].Line {
			t.Fatalf("Alt+Down idx=%d: CursorLine=%d, want %d", wantIdx, snap.CursorLine, headings[wantIdx].Line)
		}
	}

	// Alt+Up from 0 wraps around to 3, then steps back to 2.
	for _, wantIdx := range []int{3, 2} {
		tt.Key(ui.Alt, ui.KeyUp)
		tt.Frame()
		if got := model.ActiveHeadingIdxSig.Peek(); got != wantIdx {
			t.Fatalf("Alt+Up: ActiveHeadingIdxSig=%d, want %d", got, wantIdx)
		}
		if snap := reg.Snapshot(); snap.CursorLine != headings[wantIdx].Line {
			t.Fatalf("Alt+Up idx=%d: CursorLine=%d, want %d", wantIdx, snap.CursorLine, headings[wantIdx].Line)
		}
	}

	// Ctrl+Shift+O toggles outline closed (pruning it) and open again.
	tt.Key(ui.Cmd|ui.Shift, ui.KeyO)
	tt.Frame()
	if model.OutlineOpenSig.Peek() {
		t.Fatalf("expected OutlineOpenSig=false after Ctrl+Shift+O")
	}
	if tt.HasText("Outline") {
		t.Fatalf("expected outline panel pruned when closed, texts=%v", tt.Texts())
	}
	if _, ok := tt.AccessByRole(ui.RoleNavigation, "Document Outline"); ok {
		t.Fatalf("expected Document Outline removed from accessibility tree when closed")
	}

	tt.Key(ui.Cmd|ui.Shift, ui.KeyO)
	tt.Frame()
	if !model.OutlineOpenSig.Peek() {
		t.Fatalf("expected OutlineOpenSig=true after second Ctrl+Shift+O")
	}
	if !tt.HasText("Outline") || !tt.HasText("Render Pipeline") {
		t.Fatalf("expected outline panel restored after second Ctrl+Shift+O, texts=%v", tt.Texts())
	}
	if _, ok := tt.AccessByRole(ui.RoleNavigation, "Document Outline"); !ok {
		t.Fatalf("expected Document Outline restored in accessibility tree")
	}

	if len(tt.Untracked()) != 0 {
		t.Fatalf("unexpected untracked signal reads at end of test: %v", tt.Untracked())
	}
}
