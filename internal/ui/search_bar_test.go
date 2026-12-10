package ui

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"spanmd/internal/automation"
	spanfs "spanmd/internal/fs"
	"spanmd/internal/render"
)

func TestSearchBarLiveSearchAndKeyboard(t *testing.T) {
	svc, err := render.NewEngineService()
	if err != nil {
		t.Fatalf("NewEngineService: %v", err)
	}
	defer func() { _ = svc.Close() }()

	tmp := t.TempDir()
	docPath := filepath.Join(tmp, "search_fixture.md")
	docContent := "# Search Fixture\n\nFirst Mermaid diagram.\n\nSecond Mermaid paragraph.\n"
	if err := os.WriteFile(docPath, []byte(docContent), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	reg := automation.NewRegistry()
	model := NewWorkspaceModel(spanfs.NewDefaultFs(), svc, reg)
	if err := model.OpenPath(context.Background(), docPath); err != nil {
		t.Fatalf("OpenPath: %v", err)
	}

	dispatch := func(action string) {
		_, _ = model.Dispatch(context.Background(), action)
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
			BuildSearchBar(model, dispatch)
		})
		root.Focus()
	}, 800, 200, ui.TesterOptions{Dark: true})
	defer tt.Close()
	tt.Frame()

	// Closed initially: search.bar must be pruned from the DOM.
	if snap := reg.Snapshot(); snap.SearchOpen {
		t.Fatalf("expected initial SearchOpen=false, got true")
	}
	if _, ok := tt.Find("Search Bar"); ok {
		t.Fatalf("expected search.bar to be pruned while closed")
	}
	if _, ok := tt.AccessByRole(ui.RoleSearch, "Search Bar"); ok {
		t.Fatalf("expected RoleSearch Search Bar to be absent while closed")
	}

	// Ctrl+F opens search.bar and focuses the input.
	tt.Key(ui.Cmd, ui.KeyF)
	tt.Frame()
	if snap := reg.Snapshot(); !snap.SearchOpen {
		t.Fatalf("expected Ctrl+F to set SearchOpen=true")
	}
	if _, ok := tt.Find("Search Bar"); !ok {
		t.Fatalf("expected search.bar to be mounted after Ctrl+F")
	}
	if _, ok := tt.AccessByRole(ui.RoleSearch, "Search Bar"); !ok {
		t.Fatalf("expected RoleSearch Search Bar to be present after Ctrl+F")
	}

	// Typing a non-matching query reports 0 matches.
	tt.Type("Mermaidx")
	tt.Frame()
	snap := reg.Snapshot()
	if snap.SearchQuery != "Mermaidx" || snap.SearchMatchCount != 0 || snap.SearchActiveMatch != 0 {
		t.Fatalf("unexpected state after typing Mermaidx: %+v", snap)
	}
	if !tt.HasText("0 matches") {
		t.Fatalf("expected '0 matches' text, got %v", tt.Texts())
	}

	// Backspace trims to "Mermaid" -> >=2 matches, active index 0.
	tt.Key(0, ui.KeyBackspace)
	tt.Frame()
	snap = reg.Snapshot()
	if snap.SearchQuery != "Mermaid" || snap.SearchMatchCount < 2 || snap.SearchActiveMatch != 0 {
		t.Fatalf("unexpected state after Backspace: %+v", snap)
	}
	if !tt.HasText("1 / 2") {
		t.Fatalf("expected '1 / 2' count text, got %v", tt.Texts())
	}

	// Enter -> next match (1), Shift+Enter -> prev match (0).
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if snap = reg.Snapshot(); snap.SearchActiveMatch != 1 {
		t.Fatalf("expected KeyEnter to advance SearchActiveMatch to 1, got %d", snap.SearchActiveMatch)
	}
	if !tt.HasText("2 / 2") {
		t.Fatalf("expected '2 / 2' after KeyEnter, got %v", tt.Texts())
	}

	tt.Key(ui.Shift, ui.KeyEnter)
	tt.Frame()
	if snap = reg.Snapshot(); snap.SearchActiveMatch != 0 {
		t.Fatalf("expected Shift+KeyEnter to return SearchActiveMatch to 0, got %d", snap.SearchActiveMatch)
	}

	// F3 -> next match (1), Shift+F3 -> prev match (0).
	tt.Key(0, ui.KeyF3)
	tt.Frame()
	if snap = reg.Snapshot(); snap.SearchActiveMatch != 1 {
		t.Fatalf("expected KeyF3 to advance SearchActiveMatch to 1, got %d", snap.SearchActiveMatch)
	}

	tt.Key(ui.Shift, ui.KeyF3)
	tt.Frame()
	if snap = reg.Snapshot(); snap.SearchActiveMatch != 0 {
		t.Fatalf("expected Shift+KeyF3 to return SearchActiveMatch to 0, got %d", snap.SearchActiveMatch)
	}

	// Next / Prev buttons.
	if err := tt.Click("Next"); err != nil {
		t.Fatalf("Click Next: %v", err)
	}
	tt.Frame()
	if snap = reg.Snapshot(); snap.SearchActiveMatch != 1 {
		t.Fatalf("expected Click Next SearchActiveMatch=1, got %d", snap.SearchActiveMatch)
	}
	if err := tt.Click("Prev"); err != nil {
		t.Fatalf("Click Prev: %v", err)
	}
	tt.Frame()
	if snap = reg.Snapshot(); snap.SearchActiveMatch != 0 {
		t.Fatalf("expected Click Prev SearchActiveMatch=0, got %d", snap.SearchActiveMatch)
	}

	// Escape closes search, clears query, and prunes search.bar without bouncing back open.
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	snap = reg.Snapshot()
	if snap.SearchOpen || snap.SearchQuery != "" || snap.SearchMatchCount != 0 || snap.SearchActiveMatch != 0 {
		t.Fatalf("expected clean closed search state after Escape, got %+v", snap)
	}
	if _, ok := tt.Find("Search Bar"); ok {
		t.Fatalf("expected search.bar to be pruned after Escape")
	}
	if _, ok := tt.AccessByRole(ui.RoleSearch, "Search Bar"); ok {
		t.Fatalf("expected RoleSearch Search Bar to be pruned after Escape")
	}

	// Re-open with Ctrl+F, click Prev to move focus away from input, then press Ctrl+F to refocus.
	tt.Key(ui.Cmd, ui.KeyF)
	tt.Frame()
	tt.Type("Mermaid")
	tt.Frame()
	if snap = reg.Snapshot(); !snap.SearchOpen || snap.SearchMatchCount < 2 {
		t.Fatalf("expected reopened search to match Mermaid, got %+v", snap)
	}
	if err := tt.Focus("Next"); err != nil {
		t.Fatalf("Focus Next: %v", err)
	}
	tt.Frame()
	if tt.Focused("Find in document") {
		t.Fatalf("expected input to lose focus after focusing Next button")
	}
	tt.Key(ui.Cmd, ui.KeyF)
	tt.Frame()
	if !tt.Focused("Find in document") {
		t.Fatalf("expected second Ctrl+F to refocus search input via SearchFocusTickSig")
	}
	if err := tt.Click("Close"); err != nil {
		t.Fatalf("Click Close: %v", err)
	}
	tt.Frame()
	snap = reg.Snapshot()
	if snap.SearchOpen || snap.SearchQuery != "" {
		t.Fatalf("expected Close button to close search and clear query, got %+v", snap)
	}
	if _, ok := tt.Find("Search Bar"); ok {
		t.Fatalf("expected search.bar to be pruned after Close button")
	}

	if untracked := tt.Untracked(); len(untracked) != 0 {
		t.Fatalf("unexpected untracked signal reads: %v", untracked)
	}
	if ownedWrites := tt.OwnedWrites(); len(ownedWrites) != 0 {
		t.Fatalf("unexpected owned signal writes: %v", ownedWrites)
	}
	if staticEffects := tt.StaticEffects(); len(staticEffects) != 0 {
		t.Fatalf("unexpected static effects: %v", staticEffects)
	}
}
