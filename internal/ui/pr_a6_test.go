package ui

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/egoist/mygo/ui"

	"spanmd/internal/automation"
	"spanmd/internal/doc"
	spanfs "spanmd/internal/fs"
	"spanmd/internal/render"
)

type countingWorkspaceFs struct {
	inner spanfs.WorkspaceFs
	mu    sync.Mutex
	reads []string
	lists []string
}

func (c *countingWorkspaceFs) NormalizePath(ctx context.Context, path string) string {
	return c.inner.NormalizePath(ctx, path)
}

func (c *countingWorkspaceFs) Metadata(ctx context.Context, path string) (bool, int64, error) {
	return c.inner.Metadata(ctx, path)
}

func (c *countingWorkspaceFs) ReadDocument(ctx context.Context, path string) (string, spanfs.LineEnding, string, error) {
	c.mu.Lock()
	c.reads = append(c.reads, c.inner.NormalizePath(ctx, path))
	c.mu.Unlock()
	return c.inner.ReadDocument(ctx, path)
}

func (c *countingWorkspaceFs) WriteDocument(ctx context.Context, path string, content string, expectedEnding spanfs.LineEnding) error {
	return c.inner.WriteDocument(ctx, path, content, expectedEnding)
}

func (c *countingWorkspaceFs) ReadBytes(ctx context.Context, path string) ([]byte, error) {
	return c.inner.ReadBytes(ctx, path)
}

func (c *countingWorkspaceFs) WriteBytes(ctx context.Context, path string, data []byte) error {
	return c.inner.WriteBytes(ctx, path, data)
}

func (c *countingWorkspaceFs) SavePastedImage(ctx context.Context, docPath string, pngBytes []byte) (string, string, error) {
	return c.inner.SavePastedImage(ctx, docPath, pngBytes)
}

func (c *countingWorkspaceFs) ListDir(ctx context.Context, root string, opts spanfs.ListDirOptions) ([]spanfs.DirEntry, error) {
	c.mu.Lock()
	c.lists = append(c.lists, c.inner.NormalizePath(ctx, root))
	c.mu.Unlock()
	return c.inner.ListDir(ctx, root, opts)
}

func (c *countingWorkspaceFs) ResolveAsset(ctx context.Context, docPath string, rawLink string) (spanfs.ResolvedAsset, error) {
	return c.inner.ResolveAsset(ctx, docPath, rawLink)
}

func (c *countingWorkspaceFs) Rename(ctx context.Context, oldPath, newPath string) error {
	return c.inner.Rename(ctx, oldPath, newPath)
}

func (c *countingWorkspaceFs) Watch(ctx context.Context, path string) (<-chan spanfs.WatchEvent, func(), error) {
	return c.inner.Watch(ctx, path)
}

func TestPR_A6_MultiSpaceIsolationAndDirtyBufferPreservation(t *testing.T) {
	ctx := context.Background()
	svc, err := render.NewEngineService()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = svc.Close() }()

	reg := automation.NewRegistry()
	model := NewWorkspaceModel(spanfs.NewDefaultFs(), svc, reg)
	defer model.StopWatching()

	dirA := filepath.Join(t.TempDir(), "AlphaSpace")
	dirB := filepath.Join(t.TempDir(), "EmptyBeta")
	if err := os.MkdirAll(dirA, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dirB, 0o755); err != nil {
		t.Fatal(err)
	}
	alphaFile := filepath.Join(dirA, "alpha.md")
	if err := os.WriteFile(alphaFile, []byte("# Alpha Space\n\nSee [[alpha]].\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	sumA, err := model.AddSpace(ctx, dirA)
	if err != nil {
		t.Fatalf("AddSpace(dirA): %v", err)
	}
	model.SetMode(doc.ModeSource)
	if !model.InsertText("Dirty Space A line\n") {
		t.Fatalf("failed dirty insert in Space A")
	}

	sumB, err := model.AddSpace(ctx, dirB)
	if err != nil {
		t.Fatalf("AddSpace(dirB): %v", err)
	}

	// Folder-as-Space must NEVER materialize files inside an empty folder.
	entriesB, err := os.ReadDir(dirB)
	if err != nil || len(entriesB) != 0 {
		t.Fatalf("AddSpace wrote unexpected files into empty dirB: %+v (err=%v)", entriesB, err)
	}

	if model.ActiveSpaceID() != sumB.ID {
		t.Fatalf("ActiveSpaceID=%q, want %q", model.ActiveSpaceID(), sumB.ID)
	}
	if len(model.TreeSig.Peek()) != 0 {
		t.Fatalf("empty Space B should have empty TreeSig, got %+v", model.TreeSig.Peek())
	}
	for _, tab := range model.TabsSig.Peek() {
		if strings.Contains(tab.Path, "alpha.md") {
			t.Fatalf("Space A tab leaked into Space B tabs: %+v", model.TabsSig.Peek())
		}
	}
	model.mu.Lock()
	rootWatchB := model.rootWatch.target
	model.mu.Unlock()
	if rootWatchB != spanfs.NormalizePathSync(dirB) {
		t.Fatalf("rootWatch.target=%q, want active Space B root %q", rootWatchB, dirB)
	}

	// Switch back to Space A and verify dirty buffer, watcher, and single-step Undo survive.
	if err := model.SwitchSpace(ctx, sumA.ID); err != nil {
		t.Fatalf("SwitchSpace(sumA): %v", err)
	}
	if !strings.Contains(model.ContentSig.Peek(), "Dirty Space A line") {
		t.Fatalf("Space A dirty buffer lost across Space switch: %q", model.ContentSig.Peek())
	}
	model.mu.Lock()
	rootWatchA := model.rootWatch.target
	model.mu.Unlock()
	if rootWatchA != spanfs.NormalizePathSync(dirA) {
		t.Fatalf("rootWatch.target after switch back = %q, want %q", rootWatchA, dirA)
	}
	if !model.Undo() {
		t.Fatalf("expected Undo stack preserved across Space switch")
	}
	if strings.Contains(model.ContentSig.Peek(), "Dirty Space A line") {
		t.Fatalf("Undo did not revert Space A edit after Space switch")
	}
}

func TestPR_A6_DeepestSpaceFirstAndExplicitExternal(t *testing.T) {
	ctx := context.Background()
	svc, err := render.NewEngineService()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = svc.Close() }()

	model := NewWorkspaceModel(spanfs.NewDefaultFs(), svc, automation.NewRegistry())
	defer model.StopWatching()

	base := t.TempDir()
	parentDir := filepath.Join(base, "parent")
	childDir := filepath.Join(parentDir, "child")
	outsideDir := filepath.Join(base, "outside")
	for _, d := range []string{childDir, outsideDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	parentNote := filepath.Join(parentDir, "root.md")
	childNote := filepath.Join(childDir, "nested.md")
	strayNote := filepath.Join(outsideDir, "stray.md")
	secretNote := filepath.Join(outsideDir, "secret.md")
	for path, body := range map[string]string{
		parentNote: "# Parent\n",
		childNote:  "# Child Nested\n",
		strayNote:  "# Stray External\n",
		secretNote: "# Unrelated Secret Sibling\n",
	} {
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	sumParent, err := model.AddSpace(ctx, parentDir)
	if err != nil {
		t.Fatal(err)
	}
	sumChild, err := model.AddSpace(ctx, childDir)
	if err != nil {
		t.Fatal(err)
	}

	// Switch back to parent, then open a file inside /parent/child: deepest child Space wins.
	if err := model.SwitchSpace(ctx, sumParent.ID); err != nil {
		t.Fatal(err)
	}
	if err := model.OpenPath(ctx, childNote); err != nil {
		t.Fatal(err)
	}
	if model.ActiveSpaceID() != sumChild.ID {
		t.Fatalf("deepest Space routing got %q, want child %q", model.ActiveSpaceID(), sumChild.ID)
	}

	// Dropping an unrelated external file routes strictly to "external" and NEVER scans outsideDir.
	if err := model.HandleFileDrop(ctx, []string{strayNote}); err != nil {
		t.Fatalf("HandleFileDrop(strayNote): %v", err)
	}
	if model.ActiveSpaceID() != SpaceExternalID {
		t.Fatalf("expected ActiveSpaceID=%q, got %q", SpaceExternalID, model.ActiveSpaceID())
	}
	rows := model.TreeSig.Peek()
	if len(rows) != 1 || rows[0].Name != "stray.md" {
		t.Fatalf("External space leaked sibling files; rows=%+v", rows)
	}
	model.mu.Lock()
	extRootWatch := model.rootWatch.target
	extFileWatch := model.fileWatch.target
	model.mu.Unlock()
	if extRootWatch != "" {
		t.Fatalf("External space must NEVER directory-watch %q", extRootWatch)
	}
	if extFileWatch != spanfs.NormalizePathSync(strayNote) {
		t.Fatalf("External fileWatch.target=%q, want %q", extFileWatch, strayNote)
	}

	// Renaming inside External Space updates the explicit allowlist cleanly without scanning parent dir.
	renamedStray := filepath.Join(outsideDir, "renamed_stray.md")
	if _, err := model.RenameDocument(ctx, strayNote, renamedStray); err != nil {
		t.Fatalf("RenameDocument in External Space: %v", err)
	}
	rowsAfter := model.TreeSig.Peek()
	if len(rowsAfter) != 1 || rowsAfter[0].Name != "renamed_stray.md" {
		t.Fatalf("External tree after rename = %+v, want [renamed_stray.md]", rowsAfter)
	}
}

func TestPR_A6_RemoveSpaceUnbindsWithoutDeletingDisk(t *testing.T) {
	ctx := context.Background()
	svc, err := render.NewEngineService()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = svc.Close() }()

	model := NewWorkspaceModel(spanfs.NewDefaultFs(), svc, automation.NewRegistry())
	defer model.StopWatching()

	tmp := t.TempDir()
	dirA := filepath.Join(tmp, "SpaceOne")
	dirB := filepath.Join(tmp, "SpaceTwo")
	for _, d := range []string{dirA, dirB} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	keepFile := filepath.Join(dirA, "keep.md")
	if err := os.WriteFile(keepFile, []byte("# Keep On Disk\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dirB, "two.md"), []byte("# Two\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	sumA, err := model.AddSpace(ctx, dirA)
	if err != nil {
		t.Fatal(err)
	}
	sumB, err := model.AddSpace(ctx, dirB)
	if err != nil {
		t.Fatal(err)
	}

	// Remove active Space B via ActionSpaceRemovePrefix -> falls back to Space A cleanly, disk untouched.
	if _, err := model.Dispatch(ctx, ActionSpaceRemovePrefix+sumB.ID); err != nil {
		t.Fatalf("Dispatch(space.remove): %v", err)
	}
	if model.ActiveSpaceID() != sumA.ID {
		t.Fatalf("expected fallback ActiveSpaceID=%q, got %q", sumA.ID, model.ActiveSpaceID())
	}
	if raw, err := os.ReadFile(filepath.Join(dirB, "two.md")); err != nil || string(raw) != "# Two\n" {
		t.Fatalf("RemoveSpace touched disk file in dirB: err=%v raw=%q", err, string(raw))
	}

	// Also verify built-in external space cannot be removed.
	if err := model.RemoveSpace(ctx, SpaceExternalID); err == nil {
		t.Fatalf("expected error removing built-in external space")
	}

	// Remove last remaining Space A -> reverts to clean Welcome without touching keep.md.
	if err := model.RemoveSpace(ctx, sumA.ID); err != nil {
		t.Fatalf("RemoveSpace(sumA): %v", err)
	}
	if raw, err := os.ReadFile(keepFile); err != nil || string(raw) != "# Keep On Disk\n" {
		t.Fatalf("RemoveSpace deleted/modified keep.md: err=%v", err)
	}
	if len(model.Spaces()) != 0 {
		t.Fatalf("expected 0 remaining spaces, got %+v", model.Spaces())
	}
}

func TestPR_A6_SpacesConfigV1PersistenceAndLazyRestore(t *testing.T) {
	ctx := context.Background()
	svc, err := render.NewEngineService()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = svc.Close() }()

	tmp := t.TempDir()
	cfgPath := filepath.Join(tmp, "cfg", "spaces.json")
	dirA := filepath.Join(tmp, "SpaceA")
	dirB := filepath.Join(tmp, "SpaceB")
	for _, d := range []string{dirA, dirB} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	a1 := filepath.Join(dirA, "a1.md")
	b1 := filepath.Join(dirB, "b1.md")
	b2 := filepath.Join(dirB, "b2.md")
	for p, body := range map[string]string{
		a1: "# A1\n",
		b1: "# B1\n",
		b2: "# B2\n",
	} {
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	m1 := NewWorkspaceModel(spanfs.NewDefaultFs(), svc, automation.NewRegistry())
	defer m1.StopWatching()
	m1.SetSpaceStorePath(cfgPath)

	sumA, err := m1.AddSpace(ctx, dirA)
	if err != nil {
		t.Fatal(err)
	}
	sumB, err := m1.AddSpace(ctx, dirB)
	if err != nil {
		t.Fatal(err)
	}
	if err := m1.OpenPath(ctx, b2); err != nil {
		t.Fatal(err)
	}
	if err := m1.SwitchSpace(ctx, sumA.ID); err != nil {
		t.Fatal(err)
	}

	rawCfg, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatalf("spaces.json not persisted: %v", err)
	}
	var parsed SpaceConfig
	if err := json.Unmarshal(rawCfg, &parsed); err != nil {
		t.Fatalf("unmarshal spaces.json: %v", err)
	}
	if parsed.Version != SpaceConfigVersion || parsed.ActiveSpaceID != sumA.ID || len(parsed.Spaces) != 2 {
		t.Fatalf("unexpected persisted SpaceConfig: %+v", parsed)
	}

	// Reload into a fresh WorkspaceModel backed by countingWorkspaceFs: ONLY active Space A is hydrated.
	spyFS := &countingWorkspaceFs{inner: spanfs.NewDefaultFs()}
	m2 := NewWorkspaceModel(spyFS, svc, automation.NewRegistry())
	defer m2.StopWatching()
	m2.SetSpaceStorePath(cfgPath)
	if err := m2.LoadSpacesConfig(ctx); err != nil {
		t.Fatalf("LoadSpacesConfig: %v", err)
	}

	if m2.ActiveSpaceID() != sumA.ID {
		t.Fatalf("restored ActiveSpaceID=%q, want %q", m2.ActiveSpaceID(), sumA.ID)
	}
	for _, s := range m2.Spaces() {
		if s.ID == sumA.ID && !s.Hydrated {
			t.Fatalf("active Space A should be hydrated on startup")
		}
		if s.ID == sumB.ID && (s.Hydrated || s.TabCount != 2) {
			t.Fatalf("inactive Space B should stay lazy (Hydrated=false, TabCount=2), got %+v", s)
		}
	}
	spyFS.mu.Lock()
	readsBefore := append([]string(nil), spyFS.reads...)
	listsBefore := append([]string(nil), spyFS.lists...)
	spyFS.mu.Unlock()
	for _, r := range readsBefore {
		if strings.HasPrefix(r, spanfs.NormalizePathSync(dirB)) {
			t.Fatalf("lazy Space B file %q was eagerly read on startup!", r)
		}
	}
	for _, l := range listsBefore {
		if strings.HasPrefix(l, spanfs.NormalizePathSync(dirB)) {
			t.Fatalf("lazy Space B dir %q was eagerly listed on startup!", l)
		}
	}

	// Now switch to Space B and confirm its persisted tabs restore lazily.
	if err := m2.SwitchSpace(ctx, sumB.ID); err != nil {
		t.Fatalf("SwitchSpace(sumB) after lazy load: %v", err)
	}
	if tabs := m2.TabsSig.Peek(); len(tabs) != 2 {
		t.Fatalf("expected 2 lazily restored tabs in Space B, got %+v", tabs)
	}
	if got := m2.activeDocPath(); got != spanfs.NormalizePathSync(b2) {
		t.Fatalf("active tab after switching to Space B = %q, want %q", got, b2)
	}
}

func TestPR_A6_SidebarSpaceSwitcherUI(t *testing.T) {
	ctx := context.Background()
	svc, err := render.NewEngineService()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = svc.Close() }()

	model := NewWorkspaceModel(spanfs.NewDefaultFs(), svc, automation.NewRegistry())
	defer model.StopWatching()

	tmp := t.TempDir()
	dirAlpha := filepath.Join(tmp, "SpaceAlpha")
	dirBeta := filepath.Join(tmp, "SpaceBeta")
	for _, d := range []string{dirAlpha, dirBeta} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dirAlpha, "a.md"), []byte("# Alpha Content\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dirBeta, "b.md"), []byte("# Beta Content\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	sumAlpha, err := model.AddSpace(ctx, dirAlpha)
	if err != nil {
		t.Fatal(err)
	}
	sumBeta, err := model.AddSpace(ctx, dirBeta)
	if err != nil {
		t.Fatal(err)
	}

	shell := NewShell(model, nil)
	tt := ui.NewTester(func() {
		shell.Build()
	}, 1100, 720)
	tt.Frame()

	// Click SpaceAlpha pill in the Space switcher strip.
	rAlpha, ok := tt.Find("SpaceAlpha")
	if !ok {
		t.Fatalf("Space switcher pill 'SpaceAlpha' not found in UI; texts=%q", tt.Texts())
	}
	tt.ClickAt(ui.Point{X: rAlpha.X + rAlpha.W/2, Y: rAlpha.Y + rAlpha.H/2})
	if model.ActiveSpaceID() != sumAlpha.ID || !strings.Contains(model.ContentSig.Peek(), "Alpha Content") {
		t.Fatalf("clicking SpaceAlpha pill failed: active=%q content=%q", model.ActiveSpaceID(), model.ContentSig.Peek())
	}

	// Verify Dispatch(ActionSpaceList) reflects both spaces accurately.
	listRes, err := model.Dispatch(ctx, ActionSpaceList)
	if err != nil {
		t.Fatalf("Dispatch(space.list): %v", err)
	}
	resMap, _ := listRes.(map[string]any)
	if resMap["active_space_id"] != sumAlpha.ID {
		t.Fatalf("space.list active_space_id = %v, want %q", resMap["active_space_id"], sumAlpha.ID)
	}

	// Click unbind button "Remove space SpaceBeta" and confirm SpaceBeta unbinds cleanly without disk deletion.
	rRm, ok := tt.Find("Remove space SpaceBeta")
	if !ok {
		t.Fatalf("Remove button for SpaceBeta not found in UI")
	}
	tt.ClickAt(ui.Point{X: rRm.X + rRm.W/2, Y: rRm.Y + rRm.H/2})
	for _, sp := range model.Spaces() {
		if sp.ID == sumBeta.ID {
			t.Fatalf("SpaceBeta still present after UI remove click: %+v", model.Spaces())
		}
	}
	if _, err := os.Stat(filepath.Join(dirBeta, "b.md")); err != nil {
		t.Fatalf("UI space unbind deleted disk file: %v", err)
	}
}
