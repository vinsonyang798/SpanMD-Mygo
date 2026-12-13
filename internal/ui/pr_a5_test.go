package ui

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"spanmd/internal/automation"
	"spanmd/internal/doc"
	spanfs "spanmd/internal/fs"
	"spanmd/internal/render"
	"spanmd/internal/wiki"
)

func newTestWorkspaceModelPR5(t *testing.T) (*WorkspaceModel, func()) {
	t.Helper()
	svc, err := render.NewEngineService()
	if err != nil {
		t.Fatal(err)
	}
	reg := automation.NewRegistry()
	model := NewWorkspaceModel(spanfs.NewDefaultFs(), svc, reg)
	return model, func() {
		model.StopWatching()
		_ = svc.Close()
	}
}

func TestPR_A5_WikiExpansionOnLinkReadAndSplit(t *testing.T) {
	ctx := context.Background()
	model, cleanup := newTestWorkspaceModelPR5(t)
	defer cleanup()

	vault := t.TempDir()
	alpha := filepath.Join(vault, "alpha.md")
	beta := filepath.Join(vault, "beta.md")
	gamma := filepath.Join(vault, "sub", "gamma.md")
	if err := os.MkdirAll(filepath.Dir(gamma), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(beta, []byte("# Beta Doc\n\n## Details\nEmbedded beta details.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(gamma, []byte("# Gamma Doc\n\n## Tail\nGamma tail line.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	alphaContent := strings.Join([]string{
		"# Alpha Home",
		"",
		"[[beta#Details|Beta Alias]] and [Gamma Link](sub/gamma.md#tail) and [Local](#local-sec).",
		"",
		"![[beta#Details]]",
		"",
		"## Local Sec",
		"Local body.",
	}, "\n")
	if err := os.WriteFile(alpha, []byte(alphaContent), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := model.OpenPath(ctx, alpha); err != nil {
		t.Fatalf("OpenPath(alpha): %v", err)
	}

	expanded := model.PreviewContentSig.Peek()
	if !strings.Contains(expanded, "[Beta Alias](spanmd-wiki:open?") {
		t.Fatalf("PreviewContentSig missing expanded wikilink:\n%s", expanded)
	}
	if !strings.Contains(expanded, "> Embedded beta details.") {
		t.Fatalf("PreviewContentSig missing expanded embed:\n%s", expanded)
	}

	// Verify Split mode block expansion also expands embeds/wikilinks.
	model.SetMode(doc.ModeSplit)
	items := model.PreviewBlockItems(model.ActiveSession(), alphaContent)
	foundSplitEmbed := false
	for _, it := range items {
		if strings.Contains(it.Text, "> Embedded beta details.") {
			foundSplitEmbed = true
			break
		}
	}
	if !foundSplitEmbed {
		t.Fatalf("Split PreviewBlockItems did not expand ![[beta#Details]]: %+v", items)
	}

	// Render Read mode via headless ui.Tester and verify clicking expanded link navigates to beta#Details.
	model.SetMode(doc.ModeRead)
	tt := ui.NewTester(func() {
		BuildReadPane(ui.Current(), model)
	}, 900, 600)
	if !tt.HasText("Beta Alias") {
		t.Fatalf("ReadPane missing rendered wikilink label; texts=%q", tt.Texts())
	}
	if !tt.HasText("Embedded beta details.") {
		t.Fatalf("ReadPane missing rendered section embed; texts=%q", tt.Texts())
	}
	r, ok := tt.Find("Beta Alias and Gamma Link and Local.")
	if !ok {
		t.Fatalf("could not find paragraph rect containing 'Beta Alias' in ReadPane; texts=%q", tt.Texts())
	}
	tt.ClickAt(ui.Point{X: r.X + 12, Y: r.Y + r.H/2})
	if got := model.SyncSnapshot().WindowTitle; !strings.Contains(got, "beta.md") {
		t.Fatalf("clicking [[beta#Details|Beta Alias]] left title %q, want beta.md", got)
	}
	if line := model.SyncSnapshot().CursorLine + 1; line != 3 {
		t.Fatalf("expected cursor on ## Details (line 3), got line %d", line)
	}

	// Relative markdown link click from alpha to sub/gamma.md#tail.
	if err := model.OpenPath(ctx, alpha); err != nil {
		t.Fatal(err)
	}
	if err := model.OpenLink(ctx, "sub/gamma.md#tail", nil); err != nil {
		t.Fatalf("OpenLink(sub/gamma.md#tail): %v", err)
	}
	if got := filepath.Base(model.activeDocPath()); got != "gamma.md" {
		t.Fatalf("active doc after relative link = %q, want gamma.md", got)
	}
	if line := model.SyncSnapshot().CursorLine + 1; line != 3 {
		t.Fatalf("expected cursor on ## Tail (line 3), got line %d", line)
	}

	// External link delegates to openExternal callback without failing.
	var extURL string
	if err := model.OpenLink(ctx, "https://example.com/docs", func(u string) { extURL = u }); err != nil {
		t.Fatalf("OpenLink(https): %v", err)
	}
	if extURL != "https://example.com/docs" {
		t.Fatalf("openExternal got %q, want https://example.com/docs", extURL)
	}
}

func TestPR_A5_OnFileDropShell(t *testing.T) {
	ctx := context.Background()
	model, cleanup := newTestWorkspaceModelPR5(t)
	defer cleanup()

	vault := t.TempDir()
	first := filepath.Join(vault, "first.md")
	dropped := filepath.Join(vault, "dropped.md")
	if err := os.WriteFile(first, []byte("# First\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dropped, []byte("# Dropped Note\n\nFrom Finder/Files.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := model.OpenPath(ctx, first); err != nil {
		t.Fatal(err)
	}

	shell := NewShell(model, nil)
	tt := ui.NewTester(func() {
		shell.Build()
	}, 1000, 700)

	if handled := tt.DropFiles(ui.Point{X: 500, Y: 350}, dropped); !handled {
		t.Fatalf("ui.Tester.DropFiles did not trigger Shell OnFileDrop")
	}
	if got := model.activeDocPath(); got != spanfs.NormalizePathSync(dropped) {
		t.Fatalf("active doc after DropFiles = %q, want %q", got, dropped)
	}

	// Missing path drop must fail cleanly with ErrorSig set and no panic.
	missing := filepath.Join(vault, "does-not-exist.md")
	tt.DropFiles(ui.Point{X: 500, Y: 350}, missing)
	if model.ErrorSig.Peek() == "" {
		t.Fatalf("expected ErrorSig populated when dropping missing file")
	}
}

func TestPR_A5_LiveBacklinksAndOutlineClick(t *testing.T) {
	ctx := context.Background()
	model, cleanup := newTestWorkspaceModelPR5(t)
	defer cleanup()

	vault := t.TempDir()
	alpha := filepath.Join(vault, "alpha.md")
	beta := filepath.Join(vault, "beta.md")
	if err := os.WriteFile(alpha, []byte("# Alpha Note\n\nNo links yet.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(beta, []byte("# Beta Target\n\nWaiting for links.\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := model.OpenPath(ctx, alpha); err != nil {
		t.Fatal(err)
	}
	if err := model.OpenPath(ctx, beta); err != nil {
		t.Fatal(err)
	}
	if bl := model.ActiveBacklinks(); len(bl) != 0 {
		t.Fatalf("expected 0 initial backlinks to beta, got %+v", bl)
	}

	// Switch back to alpha, make an UNSAVED live edit adding [[beta]], then switch to beta.
	if err := model.OpenPath(ctx, alpha); err != nil {
		t.Fatal(err)
	}
	model.SetMode(doc.ModeSource)
	sess := model.ActiveSession()
	rawAlpha := sess.EditSource()
	if !sess.ApplyEdit(len(rawAlpha), len(rawAlpha), "Live ref to [[beta]] here.\n") {
		t.Fatalf("failed live edit to alpha")
	}
	model.SyncFromEditor()

	if err := model.OpenPath(ctx, beta); err != nil {
		t.Fatal(err)
	}
	bl := model.ActiveBacklinks()
	if len(bl) != 1 || bl[0].FromPath != spanfs.NormalizePathSync(alpha) || bl[0].Line != 4 {
		t.Fatalf("expected 1 unsaved live backlink from alpha line 4, got %+v", bl)
	}

	// Mount Shell / OutlinePanel and click the rendered Backlink item.
	shell := NewShell(model, nil)
	tt := ui.NewTester(func() {
		shell.Build()
	}, 1100, 720)
	label := "Alpha Note · L4"
	r, ok := tt.Find(label)
	if !ok {
		t.Fatalf("Outline Backlinks panel missing %q; texts=%q", label, tt.Texts())
	}
	tt.ClickAt(ui.Point{X: r.X + r.W/2, Y: r.Y + r.H/2})
	if got := model.activeDocPath(); got != spanfs.NormalizePathSync(alpha) {
		t.Fatalf("clicking backlink row left activeDoc=%q, want %q", got, alpha)
	}
	if gotLine := model.SyncSnapshot().CursorLine + 1; gotLine != 4 {
		t.Fatalf("clicking backlink row jumped to line %d, want 4", gotLine)
	}
}

func TestPR_A5_LosslessRenameOpenMixedAndClosedCRLFAndUndo(t *testing.T) {
	ctx := context.Background()
	model, cleanup := newTestWorkspaceModelPR5(t)
	defer cleanup()

	vault := t.TempDir()
	target := filepath.Join(vault, "docs", "Target Note.md")
	renamed := filepath.Join(vault, "docs", "Renamed Goal.md")
	existing := filepath.Join(vault, "docs", "Existing.md")
	openDoc := filepath.Join(vault, "open_mixed.md")
	closedDoc := filepath.Join(vault, "closed_crlf.md")
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte("# Target Overview\n\n## Sec\nContent.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(existing, []byte("# Existing\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Mixed LF + CRLF open document with wikilink + fenced code sample.
	openBefore := "# Open Mixed\r\n" +
		"Ref: [[Target Note#Sec|Custom]]\n" +
		"```\r\n[[Target Note]]\r\n```\n"
	// Strict CRLF closed document with wikilink, embed, and relative markdown link.
	closedBefore := "# Closed CRLF\r\n" +
		"Wiki [[Target Note]] and ![[docs/Target Note#Sec]]\r\n" +
		"MD [Link](docs/Target%20Note.md#sec)\r\n" +
		"```\r\n[[Target Note]]\r\n```\r\n"
	if err := os.WriteFile(openDoc, []byte(openBefore), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(closedDoc, []byte(closedBefore), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := model.OpenPath(ctx, openDoc); err != nil {
		t.Fatal(err)
	}
	if err := model.OpenPath(ctx, target); err != nil {
		t.Fatal(err)
	}

	// Renaming onto distinct existing file must fail cleanly without touching anything.
	if _, err := model.RenameDocument(ctx, target, existing); err == nil || !errors.Is(err, os.ErrExist) {
		t.Fatalf("expected ErrExist when renaming onto existing target, got %v", err)
	}

	// Dispatch ActionWikiRenamePrefix while target is open.
	payload, _ := json.Marshal(WikiRenameRequest{OldPath: target, NewPath: renamed})
	res, err := model.Dispatch(ctx, ActionWikiRenamePrefix+string(payload))
	if err != nil {
		t.Fatalf("Dispatch(wiki.rename): %v", err)
	}
	resMap, _ := res.(map[string]any)
	if editsApplied, _ := resMap["edits_applied"].(int); editsApplied != 4 {
		t.Fatalf("edits_applied = %v, want 4 (1 open + 3 closed); full=%+v", resMap["edits_applied"], res)
	}

	if _, err := os.Lstat(target); !os.IsNotExist(err) {
		t.Fatalf("old target still exists on disk: %v", err)
	}
	if _, err := os.Lstat(renamed); err != nil {
		t.Fatalf("renamed target missing on disk: %v", err)
	}
	if got := model.activeDocPath(); got != spanfs.NormalizePathSync(renamed) {
		t.Fatalf("active open tab not remapped to renamed path: got %q, want %q", got, renamed)
	}

	// Closed CRLF file updated cleanly with CRLF preserved byte-for-byte outside target slices.
	closedDisk, err := os.ReadFile(closedDoc)
	if err != nil {
		t.Fatal(err)
	}
	wantClosed := "# Closed CRLF\r\n" +
		"Wiki [[Renamed Goal]] and ![[docs/Renamed Goal#Sec]]\r\n" +
		"MD [Link](docs/Renamed%20Goal.md#sec)\r\n" +
		"```\r\n[[Target Note]]\r\n```\r\n"
	if string(closedDisk) != wantClosed {
		t.Fatalf("closed_crlf.md mismatch:\ngot:\n%q\nwant:\n%q", string(closedDisk), wantClosed)
	}

	// Open MIXED file updated cleanly with MIXED line endings and single-step Undo restores verbatim.
	if err := model.OpenPath(ctx, openDoc); err != nil {
		t.Fatal(err)
	}
	openSess := model.ActiveSession()
	wantOpenAfter := "# Open Mixed\r\n" +
		"Ref: [[Renamed Goal#Sec|Custom]]\n" +
		"```\r\n[[Target Note]]\r\n```\n"
	if gotOpen := openSess.SerializedString(); gotOpen != wantOpenAfter {
		t.Fatalf("open_mixed.md after rename:\ngot:\n%q\nwant:\n%q", gotOpen, wantOpenAfter)
	}
	if openSess.LineEnding != doc.LineEndingMixed {
		t.Fatalf("LineEnding changed to %v, want MIXED", openSess.LineEnding)
	}

	model.SetMode(doc.ModeSource)
	if _, err := model.Dispatch(ctx, ActionEditorUndo); err != nil {
		t.Fatalf("Dispatch(editor.undo): %v", err)
	}
	if restored := openSess.SerializedString(); restored != openBefore {
		t.Fatalf("single-step Undo did not restore MIXED content verbatim:\ngot:\n%q\nwant:\n%q", restored, openBefore)
	}

	// Verify Dispatch(ActionWikiBacklinks) returns structured JSON fields cleanly.
	if err := model.OpenPath(ctx, renamed); err != nil {
		t.Fatal(err)
	}
	blRes, err := model.Dispatch(ctx, ActionWikiBacklinks)
	if err != nil {
		t.Fatalf("Dispatch(wiki.backlinks): %v", err)
	}
	blMap, _ := blRes.(map[string]any)
	if cnt, _ := blMap["count"].(int); cnt != 3 {
		t.Fatalf("wiki.backlinks count = %v, want 3 (closed_crlf 3 links after alpha undo)", cnt)
	}

	// Verify Dispatch(ActionOpenLinkPrefix) opens wikilink cleanly.
	uri := wiki.EncodeWikiURI(renamed, "closed_crlf", "")
	if _, err := model.Dispatch(ctx, ActionOpenLinkPrefix+uri); err != nil {
		t.Fatalf("Dispatch(wiki.open_link): %v", err)
	}
	if got := model.activeDocPath(); got != spanfs.NormalizePathSync(closedDoc) {
		t.Fatalf("ActionOpenLinkPrefix activeDoc=%q, want %q", got, closedDoc)
	}
}
