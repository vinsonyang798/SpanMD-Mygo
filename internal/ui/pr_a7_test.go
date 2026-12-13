package ui

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"spanmd/internal/automation"
	"spanmd/internal/doc"
	spanfs "spanmd/internal/fs"
	"spanmd/internal/render"
)

func TestPR_A7_SidecarBookmarkToggleNeverMutatesMarkdownAndPersists(t *testing.T) {
	ctx := context.Background()
	svc, err := render.NewEngineService()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = svc.Close() }()

	tmp := t.TempDir()
	docPath := filepath.Join(tmp, "note.md")
	bmStore := filepath.Join(tmp, "cfg", "bookmarks.json")
	original := "# Title\n\nSecond paragraph\nFourth line bookmark target here.\nFifth line\n"
	if err := os.WriteFile(docPath, []byte(original), 0o644); err != nil {
		t.Fatal(err)
	}

	m1 := NewWorkspaceModel(spanfs.NewDefaultFs(), svc, automation.NewRegistry())
	defer m1.StopWatching()
	m1.SetBookmarkStorePath(bmStore)
	if err := m1.OpenPath(ctx, docPath); err != nil {
		t.Fatal(err)
	}
	// Toggle bookmark while in Read mode (never mutates markdown buffer or disk!).
	if !m1.JumpToLine(3) { // 0-based line 3 -> 1-based line 4
		t.Fatalf("JumpToLine(3) failed")
	}
	res, err := m1.Dispatch(ctx, ActionBookmarkToggle)
	if err != nil {
		t.Fatalf("Dispatch(bookmark.toggle): %v", err)
	}
	resMap, _ := res.(map[string]any)
	if added, _ := resMap["added"].(bool); !added {
		t.Fatalf("expected bookmark added=true, got %+v", resMap)
	}
	if sess := m1.ActiveSession(); sess == nil || sess.Dirty {
		t.Fatalf("bookmark toggle must NOT mark markdown dirty: sess=%+v", sess)
	}
	diskMD, err := os.ReadFile(docPath)
	if err != nil || string(diskMD) != original {
		t.Fatalf("bookmark toggle modified .md on disk (violates I2): got=%q", string(diskMD))
	}

	rawBM, err := os.ReadFile(bmStore)
	if err != nil {
		t.Fatalf("bookmarks sidecar not persisted: %v", err)
	}
	var store BookmarkStore
	if err := json.Unmarshal(rawBM, &store); err != nil {
		t.Fatalf("unmarshal bookmarks sidecar: %v", err)
	}
	if store.Version != BookmarkStoreVersion || len(store.Bookmarks) != 1 || store.Bookmarks[0].Line != 4 {
		t.Fatalf("unexpected persisted sidecar store: %+v", store)
	}

	// Reload into a fresh WorkspaceModel and verify JumpToBookmark jumps straight to line 4.
	m2 := NewWorkspaceModel(spanfs.NewDefaultFs(), svc, automation.NewRegistry())
	defer m2.StopWatching()
	m2.SetBookmarkStorePath(bmStore)
	if err := m2.LoadBookmarks(ctx); err != nil {
		t.Fatalf("LoadBookmarks: %v", err)
	}
	bmID := store.Bookmarks[0].ID
	if _, err := m2.Dispatch(ctx, ActionBookmarkJumpPrefix+bmID); err != nil {
		t.Fatalf("Dispatch(bookmark.jump): %v", err)
	}
	if got := m2.activeDocPath(); got != spanfs.NormalizePathSync(docPath) {
		t.Fatalf("JumpToBookmark opened %q, want %q", got, docPath)
	}
	if line1 := m2.SyncSnapshot().CursorLine + 1; line1 != 4 {
		t.Fatalf("JumpToBookmark landed on line %d, want 4", line1)
	}
}

func TestPR_A7_BookmarkExcerptRebindAndRenameMigration(t *testing.T) {
	ctx := context.Background()
	svc, err := render.NewEngineService()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = svc.Close() }()

	tmp := t.TempDir()
	docPath := filepath.Join(tmp, "rebind.md")
	renamedPath := filepath.Join(tmp, "rebound_renamed.md")
	bmStore := filepath.Join(tmp, "cfg", "bookmarks.json")

	v1 := strings.Join([]string{
		"# Heading",
		"Line 2",
		"Line 3",
		"Line 4",
		"Unique Anchor Paragraph   with spacing.",
		"Line 6",
	}, "\n") + "\n"
	if err := os.WriteFile(docPath, []byte(v1), 0o644); err != nil {
		t.Fatal(err)
	}

	model := NewWorkspaceModel(spanfs.NewDefaultFs(), svc, automation.NewRegistry())
	defer model.StopWatching()
	model.SetBookmarkStorePath(bmStore)
	if err := model.OpenPath(ctx, docPath); err != nil {
		t.Fatal(err)
	}
	model.JumpToLine(4) // 1-based line 5
	bm, added, err := model.ToggleBookmarkAtCursor(ctx)
	if err != nil || !added || bm.Line != 5 {
		t.Fatalf("expected bookmark at line 5, got (%+v, added=%v, err=%v)", bm, added, err)
	}

	// Prepend 3 lines above the bookmarked line and reset cursor to top.
	model.SetMode(doc.ModeSource)
	sess := model.ActiveSession()
	if !sess.ApplyEdit(0, 0, "# Top Insert 1\nTop Insert 2\nTop Insert 3\n") {
		t.Fatalf("failed prepending lines")
	}
	model.JumpToLine(0)

	// Jumping to bookmark rebinds line 5 -> line 8 via normalized excerpt.
	if err := model.JumpToBookmark(ctx, bm.ID); err != nil {
		t.Fatalf("JumpToBookmark after line shift: %v", err)
	}
	if line1 := model.SyncSnapshot().CursorLine + 1; line1 != 8 {
		t.Fatalf("expected rebound jump to line 8, got %d", line1)
	}
	if bms := model.ActiveDocBookmarks(); len(bms) != 1 || bms[0].Line != 8 {
		t.Fatalf("bookmark line did not rebind to 8: %+v", bms)
	}

	// Rename document via RenameDocument: bookmark DocPath must migrate without losing line 8.
	if _, err := model.RenameDocument(ctx, docPath, renamedPath); err != nil {
		t.Fatalf("RenameDocument: %v", err)
	}
	bmsAfter := model.ActiveDocBookmarks()
	if len(bmsAfter) != 1 || bmsAfter[0].DocPath != spanfs.NormalizePathSync(renamedPath) || bmsAfter[0].Line != 8 {
		t.Fatalf("bookmark did not migrate across RenameDocument: %+v", bmsAfter)
	}
}

func TestPR_A7_OutlineBookmarksPanelStableClickAndRemove(t *testing.T) {
	ctx := context.Background()
	svc, err := render.NewEngineService()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = svc.Close() }()

	tmp := t.TempDir()
	docPath := filepath.Join(tmp, "panel.md")
	content := "# Header One\n\nParagraph 1\nTarget Bookmark Line\nBottom line\n"
	if err := os.WriteFile(docPath, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}

	model := NewWorkspaceModel(spanfs.NewDefaultFs(), svc, automation.NewRegistry())
	defer model.StopWatching()
	if err := model.OpenPath(ctx, docPath); err != nil {
		t.Fatal(err)
	}
	model.JumpToLine(3) // line 4: "Target Bookmark Line"

	shell := NewShell(model, nil)
	tt := ui.NewTester(func() {
		shell.Build()
	}, 1100, 720)
	tt.Frame()

	rToggle, ok := tt.Find("Toggle bookmark")
	if !ok {
		t.Fatalf("Toggle bookmark button not found in OutlinePanel; texts=%q", tt.Texts())
	}
	tt.ClickAt(ui.Point{X: rToggle.X + rToggle.W/2, Y: rToggle.Y + rToggle.H/2})
	bms := model.ActiveDocBookmarks()
	if len(bms) != 1 || bms[0].Line != 4 {
		t.Fatalf("expected 1 bookmark at line 4 after toggle click, got %+v", bms)
	}

	// Move cursor away to line 1, then click bookmark item row in OutlinePanel.
	model.JumpToLine(0)
	tt.Frame()
	label := "★ L4 · Target Bookmark Line"
	rRow, ok := tt.Find(label)
	if !ok {
		t.Fatalf("rendered bookmark row %q not found; texts=%q", label, tt.Texts())
	}
	tt.ClickAt(ui.Point{X: rRow.X + rRow.W/2, Y: rRow.Y + rRow.H/2})
	if line1 := model.SyncSnapshot().CursorLine + 1; line1 != 4 {
		t.Fatalf("clicking bookmark row jumped to line %d, want 4", line1)
	}

	// Remove bookmark via stable × button and verify .md stays clean.
	rRm, ok := tt.Find("Remove bookmark " + bms[0].ID)
	if !ok {
		t.Fatalf("Remove bookmark button not found")
	}
	tt.ClickAt(ui.Point{X: rRm.X + rRm.W/2, Y: rRm.Y + rRm.H/2})
	if len(model.ActiveDocBookmarks()) != 0 {
		t.Fatalf("expected 0 bookmarks after remove click, got %+v", model.ActiveDocBookmarks())
	}
	if sess := model.ActiveSession(); sess == nil || sess.Dirty {
		t.Fatalf("bookmark actions must leave session clean")
	}
}

func TestPR_A7_SearchReplaceAndReplaceAllSingleStepUndoMixedLineEndings(t *testing.T) {
	ctx := context.Background()
	svc, err := render.NewEngineService()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = svc.Close() }()

	tmp := t.TempDir()
	docPath := filepath.Join(tmp, "mixed_replace.md")
	initial := "# Replace Test\r\nfoo one\nfoo two\r\nfoo three\nfoo four\r\n"
	if err := os.WriteFile(docPath, []byte(initial), 0o644); err != nil {
		t.Fatal(err)
	}

	model := NewWorkspaceModel(spanfs.NewDefaultFs(), svc, automation.NewRegistry())
	defer model.StopWatching()
	if err := model.OpenPath(ctx, docPath); err != nil {
		t.Fatal(err)
	}

	// Read mode must block replace/replace_all cleanly.
	if _, err := model.Dispatch(ctx, ActionSearchReplace); err == nil {
		t.Fatalf("expected ActionSearchReplace rejected in Read mode")
	}
	if _, err := model.Dispatch(ctx, ActionSearchReplaceAll); err == nil {
		t.Fatalf("expected ActionSearchReplaceAll rejected in Read mode")
	}

	model.SetMode(doc.ModeSource)
	if _, err := model.Dispatch(ctx, ActionSearchQueryPrefix+"foo"); err != nil {
		t.Fatal(err)
	}
	if _, err := model.Dispatch(ctx, ActionSearchReplaceTextPrefix+"bar "); err != nil {
		t.Fatal(err)
	}

	// Single Replace changes 1st match with exact trailing space intact, reducing 4 -> 3 matches.
	repRes, err := model.Dispatch(ctx, ActionSearchReplace)
	if err != nil {
		t.Fatalf("ActionSearchReplace: %v", err)
	}
	repMap, _ := repRes.(map[string]any)
	if repMap["replaced"] != true || repMap["match_count"] != 3 {
		t.Fatalf("unexpected replace response: %+v", repMap)
	}

	sess := model.ActiveSession()
	afterOne := "# Replace Test\r\nbar  one\nfoo two\r\nfoo three\nfoo four\r\n"
	if got := sess.SerializedString(); got != afterOne {
		t.Fatalf("after single replace:\ngot:\n%q\nwant:\n%q", got, afterOne)
	}

	// ReplaceAll replaces all remaining 3 matches atomically in ONE Buffer.Transact preserving MIXED CRLF/LF.
	allRes, err := model.Dispatch(ctx, ActionSearchReplaceAll)
	if err != nil {
		t.Fatalf("ActionSearchReplaceAll: %v", err)
	}
	allMap, _ := allRes.(map[string]any)
	if allMap["replaced_count"] != 3 || allMap["match_count"] != 0 {
		t.Fatalf("unexpected replace_all response: %+v", allMap)
	}
	afterAll := "# Replace Test\r\nbar  one\nbar  two\r\nbar  three\nbar  four\r\n"
	if got := sess.SerializedString(); got != afterAll {
		t.Fatalf("after replace_all MIXED endings lost or text wrong:\ngot:\n%q\nwant:\n%q", got, afterAll)
	}
	if sess.LineEnding != doc.LineEndingMixed {
		t.Fatalf("LineEnding changed to %v, want MIXED", sess.LineEnding)
	}

	// Single Undo reverts all 3 ReplaceAll edits in one step while keeping bar  one + MIXED endings!
	if _, err := model.Dispatch(ctx, ActionEditorUndo); err != nil {
		t.Fatalf("ActionEditorUndo after ReplaceAll: %v", err)
	}
	if got := sess.SerializedString(); got != afterOne {
		t.Fatalf("single Undo after ReplaceAll did not restore all 3 matches:\ngot:\n%q\nwant:\n%q", got, afterOne)
	}
	if sess.LineEnding != doc.LineEndingMixed {
		t.Fatalf("LineEnding after Undo = %v, want MIXED", sess.LineEnding)
	}
}

func TestPR_A7_SearchBarReplaceControlsVisibilityByMode(t *testing.T) {
	ctx := context.Background()
	svc, err := render.NewEngineService()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = svc.Close() }()

	tmp := t.TempDir()
	docPath := filepath.Join(tmp, "vis.md")
	if err := os.WriteFile(docPath, []byte("# Vis\n\nalpha alpha\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	model := NewWorkspaceModel(spanfs.NewDefaultFs(), svc, automation.NewRegistry())
	defer model.StopWatching()
	if err := model.OpenPath(ctx, docPath); err != nil {
		t.Fatal(err)
	}
	model.OpenSearch()

	shell := NewShell(model, nil)
	tt := ui.NewTester(func() {
		shell.Build()
	}, 1100, 720)
	tt.Frame()

	// Hidden in Read mode.
	if _, ok := tt.Find("Replace"); ok {
		t.Fatalf("Replace button should be hidden in ModeRead")
	}

	// Visible & actionable in Source mode.
	model.SetMode(doc.ModeSource)
	tt.Frame()
	if _, ok := tt.Find("Replace"); !ok {
		t.Fatalf("Replace button missing in ModeSource; texts=%q", tt.Texts())
	}
	rAll, ok := tt.Find("All")
	if !ok {
		t.Fatalf("Replace All button missing in ModeSource; texts=%q", tt.Texts())
	}
	model.UpdateSearchQuery("alpha")
	model.UpdateSearchReplaceText("omega")
	tt.ClickAt(ui.Point{X: rAll.X + rAll.W/2, Y: rAll.Y + rAll.H/2})
	if !strings.Contains(model.ActiveSession().SerializedString(), "omega omega") {
		t.Fatalf("clicking Replace All in SearchBar did not replace matches: %q", model.ActiveSession().SerializedString())
	}
}
