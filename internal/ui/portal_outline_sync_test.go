package ui

import (
	"context"
	"fmt"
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

func TestFix_P1_CtrlOPortalErrorActivatesFallbackAndOpensPath(t *testing.T) {
	timer := time.AfterFunc(15*time.Second, func() {
		panic("DEADLOCK DETECTED: TestFix_P1_CtrlOPortalErrorActivatesFallbackAndOpensPath exceeded 15s")
	})
	defer timer.Stop()

	svc, err := render.NewEngineService()
	if err != nil {
		t.Fatalf("NewEngineService: %v", err)
	}
	defer func() { _ = svc.Close() }()

	tmp := t.TempDir()
	docA := filepath.Join(tmp, "alpha.md")
	docB := filepath.Join(tmp, "beta.md")
	if err := os.WriteFile(docA, []byte("# Alpha Doc\nFirst doc body.\n"), 0o644); err != nil {
		t.Fatalf("write alpha: %v", err)
	}
	if err := os.WriteFile(docB, []byte("# Beta Doc\nOpened via fallback path bar.\n"), 0o644); err != nil {
		t.Fatalf("write beta: %v", err)
	}

	reg := automation.NewRegistry()
	model := NewWorkspaceModel(spanfs.NewDefaultFs(), svc, reg)
	defer model.StopWatching()

	ctx := context.Background()
	if err := model.OpenPath(ctx, docA); err != nil {
		t.Fatalf("OpenPath alpha: %v", err)
	}

	// Simulate missing xdg-desktop-portal in isolated Wayland/D-Bus sessions.
	model.SetOpenFileDialogFunc(func(_ context.Context, _ string) (string, error) {
		return "", fmt.Errorf("native file dialog unavailable: xdg-desktop-portal is not running on this session bus")
	})

	shell := NewShell(model, nil)
	tt := ui.NewTesterWith(shell.Build, 960, 640, ui.TesterOptions{Dark: true})
	defer tt.Close()
	tt.Frame()

	// 1. Ctrl+O with unavailable portal must not block, must report visible error, and must open fallback bar.
	tt.Key(ui.Cmd, ui.KeyO)
	tt.Frame()

	errMsg := model.ErrorSig.Peek()
	snap := reg.Snapshot()
	if !strings.Contains(errMsg, "xdg-desktop-portal") || snap.LastError == nil || !strings.Contains(*snap.LastError, "xdg-desktop-portal") {
		t.Fatalf("expected portal error in ErrorSig and snapshot, errSig=%q snap.LastError=%v", errMsg, snap.LastError)
	}
	if !model.OpenPathOpenSig.Peek() {
		t.Fatalf("expected OpenPathOpenSig=true after portal error fallback")
	}
	if _, ok := tt.AccessByRole(ui.RoleRegion, "Open File Path Bar"); !ok {
		t.Fatalf("expected fallback Open File Path Bar in accessibility tree")
	}

	// 2. Submitting empty/directory-only path keeps fallback open with validation error.
	model.UpdateOpenPathValue(tmp + string(filepath.Separator))
	tt.Frame()
	if _, err := model.Dispatch(ctx, ActionFileOpenPathSubmit); err == nil {
		t.Fatalf("expected directory-only path submission to error")
	}
	tt.Frame()
	if !model.OpenPathOpenSig.Peek() || model.ErrorSig.Peek() == "" {
		t.Fatalf("expected fallback bar to remain open with error after invalid path")
	}

	// 3. Relative path inside workspace root resolves cleanly, opens beta.md, closes fallback, and clears error.
	model.UpdateOpenPathValue("beta.md")
	tt.Frame()
	if _, err := model.Dispatch(ctx, ActionFileOpenPathSubmit); err != nil {
		t.Fatalf("submit relative fallback path: %v", err)
	}
	tt.Frame()

	if !strings.HasSuffix(model.DocPathSig.Peek(), "beta.md") {
		t.Fatalf("expected active document to switch to beta.md, got %q", model.DocPathSig.Peek())
	}
	if model.OpenPathOpenSig.Peek() {
		t.Fatalf("expected fallback path bar to close after opening beta.md")
	}
	if model.ErrorSig.Peek() != "" || reg.Snapshot().LastError != nil {
		t.Fatalf("expected error cleared after successful open, errSig=%q snap=%v", model.ErrorSig.Peek(), reg.Snapshot().LastError)
	}

	// 4. Escape dismisses fallback bar without altering active doc.
	tt.Key(ui.Cmd, ui.KeyO)
	tt.Frame()
	if !model.OpenPathOpenSig.Peek() {
		t.Fatalf("expected fallback bar open on second Ctrl+O failure")
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if model.OpenPathOpenSig.Peek() {
		t.Fatalf("expected Escape to dismiss OpenPathBar")
	}

	// 5. Normal dialog cancel (no error) must keep fallback bar closed and ErrorSig empty.
	model.SetOpenFileDialogFunc(func(_ context.Context, _ string) (string, error) {
		return "", nil
	})
	res, err := model.Dispatch(ctx, ActionFileOpenDialog)
	if err != nil {
		t.Fatalf("normal cancel errored: %v", err)
	}
	tt.Frame()
	if rm, ok := res.(map[string]any); !ok || rm["cancelled"] != true || model.OpenPathOpenSig.Peek() {
		t.Fatalf("expected clean cancel without fallback bar, res=%#v open=%v", res, model.OpenPathOpenSig.Peek())
	}
}

func TestFix_P1_HungDialogRespectsContextDeadline(t *testing.T) {
	svc, err := render.NewEngineService()
	if err != nil {
		t.Fatalf("NewEngineService: %v", err)
	}
	defer func() { _ = svc.Close() }()

	reg := automation.NewRegistry()
	model := NewWorkspaceModel(spanfs.NewDefaultFs(), svc, reg)
	defer model.StopWatching()

	unblock := make(chan struct{})
	t.Cleanup(func() { close(unblock) })

	model.SetOpenFileDialogFunc(func(_ context.Context, _ string) (string, error) {
		<-unblock
		return "", nil
	})

	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Millisecond)
	defer cancel()

	start := time.Now()
	_, _, openErr := model.OpenFromDialog(ctx)
	elapsed := time.Since(start)
	if openErr == nil {
		t.Fatalf("expected OpenFromDialog to return error on hung dialog timeout")
	}
	if elapsed > 500*time.Millisecond {
		t.Fatalf("hung OpenFromDialog took %v (>500ms)", elapsed)
	}
	if !model.OpenPathOpenSig.Peek() || model.ErrorSig.Peek() == "" {
		t.Fatalf("expected fallback open and error recorded after hung dialog timeout, open=%v err=%q",
			model.OpenPathOpenSig.Peek(), model.ErrorSig.Peek())
	}
}

func buildMultiSectionTestDoc(sectionCount int) string {
	var b strings.Builder
	for i := 1; i <= sectionCount; i++ {
		fmt.Fprintf(&b, "# Section %02d\n\n", i)
		fmt.Fprintf(&b, "Paragraph A for section %02d ANCHOR_SEC_%02d.\n\n", i, i)
		fmt.Fprintf(&b, "Paragraph B for section %02d.\n\n", i)
		fmt.Fprintf(&b, "Paragraph C for section %02d.\n\n", i)
	}
	return b.String()
}

func TestFix_P3_OutlineSyncOnSearchAndCursorJump(t *testing.T) {
	svc, err := render.NewEngineService()
	if err != nil {
		t.Fatalf("NewEngineService: %v", err)
	}
	defer func() { _ = svc.Close() }()

	tmp := t.TempDir()
	docPath := filepath.Join(tmp, "sections.md")
	// 30 sections -> 120 top-level blocks (> splitPerBlockThreshold=64) so Read/Split exercise virtualized ui.List too.
	content := buildMultiSectionTestDoc(30)
	if err := os.WriteFile(docPath, []byte(content), 0o644); err != nil {
		t.Fatalf("write sections.md: %v", err)
	}

	reg := automation.NewRegistry()
	model := NewWorkspaceModel(spanfs.NewDefaultFs(), svc, reg)
	defer model.StopWatching()

	if err := model.OpenPath(context.Background(), docPath); err != nil {
		t.Fatalf("OpenPath: %v", err)
	}

	modes := []doc.EditorMode{doc.ModeRead, doc.ModeSource, doc.ModeSplit, doc.ModeLivePreview}
	for _, mode := range modes {
		model.SetMode(mode)

		// Search jump near end -> active heading must sync to index 29 ("Section 30").
		model.UpdateSearchQuery("ANCHOR_SEC_30")
		if got := model.ActiveHeadingIdxSig.Peek(); got != 29 {
			t.Fatalf("mode=%s after search ANCHOR_SEC_30: ActiveHeadingIdxSig=%d, want 29", mode, got)
		}

		// Search jump back near top -> active heading must sync to index 1 ("Section 02").
		model.UpdateSearchQuery("ANCHOR_SEC_02")
		if got := model.ActiveHeadingIdxSig.Peek(); got != 1 {
			t.Fatalf("mode=%s after search ANCHOR_SEC_02: ActiveHeadingIdxSig=%d, want 1", mode, got)
		}

		// SearchNext across prefix "ANCHOR_SEC_" steps section-by-section and keeps outline synced.
		model.UpdateSearchQuery("ANCHOR_SEC_1") // matches 10..19 (first = Section 10 -> idx 9)
		if got := model.ActiveHeadingIdxSig.Peek(); got != 9 {
			t.Fatalf("mode=%s first ANCHOR_SEC_1: ActiveHeadingIdxSig=%d, want 9", mode, got)
		}
		model.SearchNext() // Section 11 -> idx 10
		if got := model.ActiveHeadingIdxSig.Peek(); got != 10 {
			t.Fatalf("mode=%s SearchNext ANCHOR_SEC_1: ActiveHeadingIdxSig=%d, want 10", mode, got)
		}
		model.SearchPrev() // back to Section 10 -> idx 9
		if got := model.ActiveHeadingIdxSig.Peek(); got != 9 {
			t.Fatalf("mode=%s SearchPrev ANCHOR_SEC_1: ActiveHeadingIdxSig=%d, want 9", mode, got)
		}

		// Direct cursor jumps (simulating Ctrl+End and Ctrl+Home) sync ActiveHeadingIdxSig.
		model.Controller.MoveCaretAndRefresh(len(content))
		model.SyncFromEditor()
		if got := model.ActiveHeadingIdxSig.Peek(); got != 29 {
			t.Fatalf("mode=%s cursor EOF: ActiveHeadingIdxSig=%d, want 29", mode, got)
		}
		model.Controller.MoveCaretAndRefresh(0)
		model.SyncFromEditor()
		if got := model.ActiveHeadingIdxSig.Peek(); got != 0 {
			t.Fatalf("mode=%s cursor Home: ActiveHeadingIdxSig=%d, want 0", mode, got)
		}
	}
}

func TestFix_P3_OutlineSyncOnViewportScrollAndAutoScroll(t *testing.T) {
	timer := time.AfterFunc(15*time.Second, func() {
		panic("DEADLOCK DETECTED: TestFix_P3_OutlineSyncOnViewportScrollAndAutoScroll exceeded 15s")
	})
	defer timer.Stop()

	svc, err := render.NewEngineService()
	if err != nil {
		t.Fatalf("NewEngineService: %v", err)
	}
	defer func() { _ = svc.Close() }()

	tmp := t.TempDir()
	docPath := filepath.Join(tmp, "long_sections.md")
	// 56 headings (224 blocks) exceeds 20-inch viewport height in both main view and Outline panel.
	if err := os.WriteFile(docPath, []byte(buildMultiSectionTestDoc(56)), 0o644); err != nil {
		t.Fatalf("write long_sections.md: %v", err)
	}

	reg := automation.NewRegistry()
	model := NewWorkspaceModel(spanfs.NewDefaultFs(), svc, reg)
	defer model.StopWatching()

	if err := model.OpenPath(context.Background(), docPath); err != nil {
		t.Fatalf("OpenPath: %v", err)
	}

	shell := NewShell(model, nil)
	tt := ui.NewTesterWith(shell.Build, 1080, 520, ui.TesterOptions{Dark: true})
	defer tt.Close()
	tt.Frame()

	if len(tt.Untracked()) != 0 || len(tt.OwnedWrites()) != 0 || len(tt.StaticEffects()) != 0 {
		t.Fatalf("signal violations after mount: untracked=%v owned=%v static=%v",
			tt.Untracked(), tt.OwnedWrites(), tt.StaticEffects())
	}

	// 1. Read mode (virtualized >64 blocks): scroll down via ReadScroll without moving cursor -> outline updates + Outline list auto-scrolls.
	if got := model.ActiveHeadingIdxSig.Peek(); got != 0 {
		t.Fatalf("initial Read ActiveHeadingIdxSig=%d, want 0", got)
	}
	model.ReadScroll.ScrollTo(0, 1800)
	tt.Frame()
	tt.Frame()
	midIdx := model.ActiveHeadingIdxSig.Peek()
	if midIdx <= 2 || midIdx >= 55 {
		t.Fatalf("after ReadScroll down: ActiveHeadingIdxSig=%d, want mid-document section (2 < idx < 55)", midIdx)
	}

	// Scroll to bottom -> final heading (idx 55, "Section 56") highlighted & scrolled into Outline view.
	model.ReadScroll.ScrollTo(0, 1e6)
	tt.Frame()
	tt.Frame()
	if got := model.ActiveHeadingIdxSig.Peek(); got != 55 {
		t.Fatalf("after ReadScroll bottom: ActiveHeadingIdxSig=%d, want 55", got)
	}
	if !tt.HasText("Section 56") {
		t.Fatalf("expected Outline panel to auto-scroll 'Section 56' into view, texts=%v", tt.Texts())
	}

	// Scroll back to top -> heading 0 highlighted & visible in Outline.
	model.ReadScroll.ScrollTo(0, 0)
	tt.Frame()
	tt.Frame()
	if got := model.ActiveHeadingIdxSig.Peek(); got != 0 {
		t.Fatalf("after ReadScroll top: ActiveHeadingIdxSig=%d, want 0", got)
	}

	// 2. Programmatic OutlineJump(54) must keep ActiveHeadingIdxSig pinned at 54 despite centered ScrollTo.
	if err := model.OutlineJump(54); err != nil {
		t.Fatalf("OutlineJump(54): %v", err)
	}
	tt.Frame()
	tt.Frame()
	if got := model.ActiveHeadingIdxSig.Peek(); got != 54 {
		t.Fatalf("after OutlineJump(54): ActiveHeadingIdxSig=%d, want 54 (not snapped back)", got)
	}

	// 3. LivePreview & Source viewport scrolling without moving caret syncs outline heading.
	for _, mode := range []doc.EditorMode{doc.ModeLivePreview, doc.ModeSource} {
		model.SetMode(mode)
		tt.Frame()
		sess := model.ActiveSession()
		sess.State.SetScrollY(0)
		tt.Frame()
		tt.Frame()

		maxY := sess.State.LineTop(sess.Buffer.LineCount()) - sess.State.ViewportHeight()
		if maxY <= 0 {
			t.Fatalf("mode=%s expected positive scroll range, got maxY=%v", mode, maxY)
		}
		sess.State.SetScrollY(maxY * 0.5)
		tt.Frame()
		tt.Frame()
		gotMid := model.ActiveHeadingIdxSig.Peek()
		if gotMid <= 3 || gotMid >= 55 {
			t.Fatalf("mode=%s mid SetScrollY: ActiveHeadingIdxSig=%d, want mid-document (3..54)", mode, gotMid)
		}

		sess.State.SetScrollY(1e9)
		tt.Frame()
		tt.Frame()
		sess.State.SetScrollY(1e9)
		tt.Frame()
		tt.Frame()
		if gotEnd := model.ActiveHeadingIdxSig.Peek(); gotEnd != 55 {
			t.Fatalf("mode=%s bottom SetScrollY: ActiveHeadingIdxSig=%d, want 55", mode, gotEnd)
		}
	}

	if len(tt.Untracked()) != 0 || len(tt.OwnedWrites()) != 0 || len(tt.StaticEffects()) != 0 {
		t.Fatalf("signal violations at end of scroll sync test: untracked=%v owned=%v static=%v",
			tt.Untracked(), tt.OwnedWrites(), tt.StaticEffects())
	}
}
