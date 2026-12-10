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
	spanfs "spanmd/internal/fs"
	"spanmd/internal/render"
)

func TestSidebarGitignoreCollapseOpenAndShortcut(t *testing.T) {
	svc, err := render.NewEngineService()
	if err != nil {
		t.Fatalf("NewEngineService: %v", err)
	}
	defer func() { _ = svc.Close() }()

	tmp := t.TempDir()
	workspaceName := filepath.Base(tmp)

	mustWrite := func(rel, content string) string {
		t.Helper()
		p := filepath.Join(tmp, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatalf("MkdirAll %s: %v", rel, err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatalf("WriteFile %s: %v", rel, err)
		}
		return p
	}

	mustWrite(".gitignore", "ignored_dir/\n*.secret.md\n")
	readmePath := mustWrite("README.md", "# Root Readme\n\nInitial workspace document.\n")
	notesPath := mustWrite("notes.md", "# Notes\n\nSecond document body.\n")
	mustWrite("secret.secret.md", "# Secret\n\nMust be ignored.\n")
	mustWrite(filepath.Join("ignored_dir", "hidden.md"), "# Hidden\n\nMust be ignored.\n")
	mustWrite(filepath.Join("node_modules", "pkg", "readme.md"), "# NodeModules\n\nMust be pruned.\n")
	nestedPath := mustWrite(filepath.Join("sub", "nested.md"), "# Nested\n\nInside sub folder.\n")

	workspaceFS := spanfs.NewDefaultFs()
	reg := automation.NewRegistry()
	model := NewWorkspaceModel(workspaceFS, svc, reg)
	defer model.StopWatching()

	ctx := context.Background()
	dispatch := func(action string) {
		_, _ = model.Dispatch(ctx, action)
	}

	tt := ui.NewTesterWith(func() {
		RegisterRootShortcuts(dispatch)
		root := ui.Row().
			Focusable().
			Style(
				style.Width(style.Fill),
				style.Height(style.Fill),
			).Children(func() {
			BuildSidebar(model, dispatch)
			ui.Column().
				Style(
					style.Grow(1),
					style.Height(style.Fill),
				).Children(func() {
				ui.Text(model.DocPathSig)
				ui.Text(model.ContentSig)
			})
		})
		root.Focus()
	}, 900, 640, ui.TesterOptions{Dark: true})
	defer tt.Close()
	tt.Frame()

	// Empty workspace root displays "Workspace" header.
	if !tt.HasText("Workspace") {
		t.Fatalf("expected fallback header \"Workspace\" before opening folder, texts=%v", tt.Texts())
	}

	if err := model.OpenPath(ctx, tmp); err != nil {
		t.Fatalf("OpenPath(%q): %v", tmp, err)
	}
	tt.Frame()

	// Verify workspace header updates to folder basename and .gitignore/node_modules entries are excluded.
	if !tt.HasText(workspaceName) {
		t.Fatalf("expected workspace header %q, texts=%v", workspaceName, tt.Texts())
	}
	if !tt.HasText("README.md") || !tt.HasText("notes.md") || !tt.HasText("▾ sub") || !tt.HasText("nested.md") {
		t.Fatalf("missing expected workspace entries, texts=%v", tt.Texts())
	}
	for _, hidden := range []string{"ignored_dir", "hidden.md", "secret.secret.md", "node_modules"} {
		if tt.HasText(hidden) {
			t.Fatalf("expected %q to be filtered from sidebar, texts=%v", hidden, tt.Texts())
		}
	}
	for _, row := range model.TreeSig.Peek() {
		if strings.Contains(row.Path, "ignored_dir") || strings.Contains(row.Path, "secret.secret.md") || strings.Contains(row.Path, "node_modules") {
			t.Fatalf("unexpected filtered entry in TreeSig: %+v", row)
		}
	}

	// Verify RoleNavigation container exists.
	if _, ok := tt.AccessByRole(ui.RoleNavigation, "Workspace Sidebar"); !ok {
		t.Fatalf("expected Workspace Sidebar with RoleNavigation in access tree")
	}

	// Initial active document is README.md.
	normReadme := workspaceFS.NormalizePath(ctx, readmePath)
	if got := model.DocPathSig.Peek(); got != normReadme {
		t.Fatalf("initial DocPathSig = %q, want %q", got, normReadme)
	}

	// Collapse directory row "sub".
	if err := tt.Click("▾ sub"); err != nil {
		t.Fatalf("click directory row to collapse: %v", err)
	}
	tt.Frame()
	if !tt.HasText("▸ sub") || tt.HasText("▾ sub") {
		t.Fatalf("expected collapsed directory prefix \"▸ sub\", texts=%v", tt.Texts())
	}
	if tt.HasText("nested.md") {
		t.Fatalf("expected \"nested.md\" hidden while \"sub\" is collapsed, texts=%v", tt.Texts())
	}

	// Expand directory row "sub" again.
	if err := tt.Click("▸ sub"); err != nil {
		t.Fatalf("click directory row to expand: %v", err)
	}
	tt.Frame()
	if !tt.HasText("▾ sub") || !tt.HasText("nested.md") {
		t.Fatalf("expected expanded directory showing \"nested.md\", texts=%v", tt.Texts())
	}

	// Click file row "notes.md" -> updates DocPathSig & ContentSig.
	if err := tt.Click("notes.md"); err != nil {
		t.Fatalf("click notes.md: %v", err)
	}
	tt.Frame()
	normNotes := workspaceFS.NormalizePath(ctx, notesPath)
	if got := model.DocPathSig.Peek(); got != normNotes {
		t.Fatalf("after clicking notes.md: DocPathSig = %q, want %q", got, normNotes)
	}
	if !strings.Contains(model.ContentSig.Peek(), "Second document body.") {
		t.Fatalf("after clicking notes.md: ContentSig = %q", model.ContentSig.Peek())
	}

	// Click nested file row "nested.md" -> updates DocPathSig & ContentSig.
	if err := tt.Click("nested.md"); err != nil {
		t.Fatalf("click nested.md: %v", err)
	}
	tt.Frame()
	normNested := workspaceFS.NormalizePath(ctx, nestedPath)
	if got := model.DocPathSig.Peek(); got != normNested {
		t.Fatalf("after clicking nested.md: DocPathSig = %q, want %q", got, normNested)
	}
	if !strings.Contains(model.ContentSig.Peek(), "Inside sub folder.") {
		t.Fatalf("after clicking nested.md: ContentSig = %q", model.ContentSig.Peek())
	}

	// Toggle sidebar via Ctrl+Shift+B shortcut.
	if !model.SidebarOpenSig.Peek() {
		t.Fatalf("expected SidebarOpenSig initially true")
	}
	tt.Key(ui.Cmd|ui.Shift, ui.KeyB)
	tt.Frame()
	if model.SidebarOpenSig.Peek() {
		t.Fatalf("expected Ctrl+Shift+B to close sidebar")
	}
	if _, ok := tt.Find("Workspace Sidebar"); ok {
		t.Fatalf("expected Workspace Sidebar hidden after Ctrl+Shift+B")
	}

	tt.Key(ui.Cmd|ui.Shift, ui.KeyB)
	tt.Frame()
	if !model.SidebarOpenSig.Peek() {
		t.Fatalf("expected second Ctrl+Shift+B to reopen sidebar")
	}
	if _, ok := tt.Find("Workspace Sidebar"); !ok {
		t.Fatalf("expected Workspace Sidebar visible after second Ctrl+Shift+B")
	}

	// Ensure zero untracked signal reads across all frames and interactions.
	if u := tt.Untracked(); len(u) != 0 {
		t.Fatalf("unexpected untracked signal reads: %v", u)
	}
}
