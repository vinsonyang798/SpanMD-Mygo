package ui

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"spanmd/internal/automation"
	spanfs "spanmd/internal/fs"
	"spanmd/internal/render"
)

func TestTabsBarDedupDirtySwitchAndClose(t *testing.T) {
	svc, err := render.NewEngineService()
	if err != nil {
		t.Fatalf("NewEngineService: %v", err)
	}
	defer func() { _ = svc.Close() }()

	tmp := t.TempDir()
	firstRaw := filepath.Join(tmp, "first.md")
	secondRaw := filepath.Join(tmp, "second.md")
	thirdRaw := filepath.Join(tmp, "third.md")
	for _, p := range []string{firstRaw, secondRaw, thirdRaw} {
		if err := os.WriteFile(p, []byte("# "+filepath.Base(p)+"\n\nBody.\n"), 0o644); err != nil {
			t.Fatalf("WriteFile(%s): %v", p, err)
		}
	}
	linkPath := filepath.Join(tmp, "second-link.md")
	symlinkCreated := os.Symlink(secondRaw, linkPath) == nil

	workspaceFS := spanfs.NewDefaultFs()
	reg := automation.NewRegistry()
	model := NewWorkspaceModel(workspaceFS, svc, reg)
	defer model.StopWatching()

	ctx := context.Background()
	firstNorm := workspaceFS.NormalizePath(ctx, firstRaw)
	secondNorm := workspaceFS.NormalizePath(ctx, secondRaw)
	thirdNorm := workspaceFS.NormalizePath(ctx, thirdRaw)

	if err := model.OpenPath(ctx, firstRaw); err != nil {
		t.Fatalf("OpenPath first: %v", err)
	}
	if err := model.OpenPath(ctx, secondRaw); err != nil {
		t.Fatalf("OpenPath second: %v", err)
	}
	if err := model.OpenPath(ctx, thirdRaw); err != nil {
		t.Fatalf("OpenPath third: %v", err)
	}

	dispatch := func(action string) {
		_, _ = model.Dispatch(ctx, action)
	}

	tt := ui.NewTesterWith(func() {
		ctx := ui.Current()
		ctx.SetTheme(model.Theme.UI)
		RegisterRootShortcuts(dispatch)

		root := ui.Column().
			Focusable().
			Style(
				style.Width(style.Fill),
				style.Height(style.Fill),
				style.Background(model.Theme.CanvasBg),
			)
		root.Children(func() {
			BuildTabsBar(model, dispatch)
		})
		root.Focus()
	}, 900, 180, ui.TesterOptions{Dark: true})
	defer tt.Close()
	tt.Frame()

	if len(tt.Untracked()) != 0 {
		t.Fatalf("initial untracked signal reads: %v", tt.Untracked())
	}
	for _, name := range []string{"first.md", "second.md", "third.md"} {
		if !tt.HasText(name) {
			t.Fatalf("expected tab %q in %v", name, tt.Texts())
		}
	}

	// Dirty indicator on second.md, preserved across path-dedup re-open.
	model.mu.Lock()
	secondSess := model.tabs.sessions[secondNorm]
	if secondSess == nil || !secondSess.ApplyEdit(0, 0, "edited ") {
		model.mu.Unlock()
		t.Fatalf("failed to edit second.md session")
	}
	sigSnap, _, _ := model.collectSignalsAndSnapshotLocked()
	model.mu.Unlock()
	model.applySignals(sigSnap)
	tt.Frame()

	if !tt.HasText("second.md*") {
		t.Fatalf("expected dirty indicator second.md*, got texts=%v", tt.Texts())
	}

	// Re-opening via relative "./second.md" and symlink must deduplicate to the existing tab.
	dotSecond := filepath.Join(tmp, ".", "second.md")
	if err := model.OpenPath(ctx, dotSecond); err != nil {
		t.Fatalf("OpenPath(./second.md): %v", err)
	}
	if symlinkCreated {
		if err := model.OpenPath(ctx, linkPath); err != nil {
			t.Fatalf("OpenPath(second-link.md): %v", err)
		}
	}
	tt.Frame()

	wantOrder := []string{firstNorm, secondNorm, thirdNorm}
	if got := reg.Snapshot().OpenTabs; !slices.Equal(got, wantOrder) {
		t.Fatalf("tab dedup failed: got %v, want %v", got, wantOrder)
	}
	if got := model.DocPathSig.Peek(); got != secondNorm {
		t.Fatalf("expected active tab %q after dedup open, got %q", secondNorm, got)
	}
	if !reg.Snapshot().Dirty || !reg.Snapshot().CanUndo || !tt.HasText("second.md*") {
		t.Fatalf("dedup open lost dirty/undo state: snap=%+v texts=%v", reg.Snapshot(), tt.Texts())
	}

	// Click tab button to switch to first.md.
	if err := tt.Click("first.md"); err != nil {
		t.Fatalf("Click first.md tab: %v", err)
	}
	tt.Frame()
	if got := model.DocPathSig.Peek(); got != firstNorm {
		t.Fatalf("click first.md active = %q, want %q", got, firstNorm)
	}

	// Ctrl+Tab cycles forward with wrap-around.
	tt.Key(ui.Ctrl, ui.KeyTab)
	tt.Frame()
	if got := model.DocPathSig.Peek(); got != secondNorm {
		t.Fatalf("Ctrl+Tab #1 active = %q, want %q", got, secondNorm)
	}
	tt.Key(ui.Ctrl, ui.KeyTab)
	tt.Frame()
	if got := model.DocPathSig.Peek(); got != thirdNorm {
		t.Fatalf("Ctrl+Tab #2 active = %q, want %q", got, thirdNorm)
	}
	tt.Key(ui.Ctrl, ui.KeyTab)
	tt.Frame()
	if got := model.DocPathSig.Peek(); got != firstNorm {
		t.Fatalf("Ctrl+Tab wrap active = %q, want %q", got, firstNorm)
	}

	// Ctrl+Shift+Tab cycles backward with wrap-around.
	tt.Key(ui.Ctrl|ui.Shift, ui.KeyTab)
	tt.Frame()
	if got := model.DocPathSig.Peek(); got != thirdNorm {
		t.Fatalf("Ctrl+Shift+Tab wrap active = %q, want %q", got, thirdNorm)
	}
	tt.Key(ui.Ctrl|ui.Shift, ui.KeyTab)
	tt.Frame()
	if got := model.DocPathSig.Peek(); got != secondNorm {
		t.Fatalf("Ctrl+Shift+Tab #2 active = %q, want %q", got, secondNorm)
	}

	// Ctrl+W closes active middle tab (second.md) -> right neighbor fallback (third.md).
	tt.Key(ui.Cmd, ui.KeyW)
	tt.Frame()
	if got := reg.Snapshot().OpenTabs; !slices.Equal(got, []string{firstNorm, thirdNorm}) {
		t.Fatalf("after Ctrl+W tabs = %v, want [%s %s]", got, firstNorm, thirdNorm)
	}
	if got := model.DocPathSig.Peek(); got != thirdNorm {
		t.Fatalf("Ctrl+W neighbor fallback = %q, want %q", got, thirdNorm)
	}
	if tt.HasText("second.md") || tt.HasText("second.md*") {
		t.Fatalf("closed second.md still visible in %v", tt.Texts())
	}

	// Close button on trailing tab (third.md) -> left neighbor fallback (first.md).
	if err := tt.Click("Close tab third.md"); err != nil {
		t.Fatalf("Click Close tab third.md: %v", err)
	}
	tt.Frame()
	if got := reg.Snapshot().OpenTabs; !slices.Equal(got, []string{firstNorm}) {
		t.Fatalf("after close third.md tabs = %v, want [%s]", got, firstNorm)
	}
	if got := model.DocPathSig.Peek(); got != firstNorm {
		t.Fatalf("close trailing tab neighbor fallback = %q, want %q", got, firstNorm)
	}

	// Closing last open tab resets cleanly to Welcome.md.
	if err := tt.Click("Close tab first.md"); err != nil {
		t.Fatalf("Click Close tab first.md: %v", err)
	}
	tt.Frame()
	if got := reg.Snapshot().OpenTabs; !slices.Equal(got, []string{WelcomeFileName}) {
		t.Fatalf("after closing last tab = %v, want [%s]", got, WelcomeFileName)
	}
	if got := model.DocPathSig.Peek(); got != WelcomeFileName {
		t.Fatalf("final fallback active = %q, want %q", got, WelcomeFileName)
	}
	if !tt.HasText(WelcomeFileName) {
		t.Fatalf("expected %s tab after closing last tab, texts=%v", WelcomeFileName, tt.Texts())
	}

	if len(tt.Untracked()) != 0 {
		t.Fatalf("untracked signal reads detected: %v", tt.Untracked())
	}
}
