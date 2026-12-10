package ui

import (
	"context"
	"fmt"
	"image/color"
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

func countBlueOrangePixels(tt *ui.Tester) (bluePx, orangePx int) {
	img := tt.Image()
	b := img.Bounds()
	minX, minY, maxX, maxY := b.Min.X, b.Min.Y, b.Max.X, b.Max.Y
	if r, ok := tt.Find("Preview Pane"); ok {
		minX = max(minX, int(r.X))
		minY = max(minY, int(r.Y))
		maxX = min(maxX, int(r.X+r.W))
		maxY = min(maxY, int(r.Y+r.H))
	}
	for y := minY; y < maxY; y++ {
		for x := minX; x < maxX; x++ {
			c := img.RGBAAt(x, y)
			if c.B > 180 && c.R < 90 && int(c.B)-int(c.R) > 100 {
				bluePx++
			}
			if c.R > 180 && c.G > 80 && c.G < 160 && int(c.R)-int(c.B) > 100 {
				orangePx++
			}
		}
	}
	return bluePx, orangePx
}

func TestM2ShellToolbarShortcutsAndWorkspace(t *testing.T) {
	timer := time.AfterFunc(15*time.Second, func() {
		panic("DEADLOCK DETECTED: TestM2ShellToolbarShortcutsAndWorkspace exceeded 15s")
	})
	defer timer.Stop()

	svc, err := render.NewEngineService()
	if err != nil {
		t.Fatalf("NewEngineService: %v", err)
	}
	defer func() { _ = svc.Close() }()

	tmp := t.TempDir()
	if err := os.WriteFile(filepath.Join(tmp, ".gitignore"), []byte("node_modules/\n"), 0o644); err != nil {
		t.Fatalf("write .gitignore: %v", err)
	}
	if err := os.WriteFile(filepath.Join(tmp, "README.md"), []byte("# Workspace Home\n\nWelcome body.\n"), 0o644); err != nil {
		t.Fatalf("write README.md: %v", err)
	}
	notesPath := filepath.Join(tmp, "notes.md")
	if err := os.WriteFile(notesPath, []byte("# Second Note\n\nNotes content alpha.\n"), 0o644); err != nil {
		t.Fatalf("write notes.md: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(tmp, "docs"), 0o755); err != nil {
		t.Fatalf("mkdir docs: %v", err)
	}
	if err := os.WriteFile(filepath.Join(tmp, "docs", "guide.md"), []byte("# Guide\n"), 0o644); err != nil {
		t.Fatalf("write guide.md: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(tmp, "node_modules", "pkg"), 0o755); err != nil {
		t.Fatalf("mkdir node_modules: %v", err)
	}
	if err := os.WriteFile(filepath.Join(tmp, "node_modules", "pkg", "ignored.md"), []byte("# Ignored\n"), 0o644); err != nil {
		t.Fatalf("write ignored.md: %v", err)
	}

	reg := automation.NewRegistry()
	model := NewWorkspaceModel(spanfs.NewDefaultFs(), svc, reg)
	defer model.StopWatching()

	ctx := context.Background()
	if err := model.OpenPath(ctx, tmp); err != nil {
		t.Fatalf("OpenPath workspace: %v", err)
	}

	shell := NewShell(model, nil)
	tt := ui.NewTesterWith(shell.Build, 1024, 720, ui.TesterOptions{Dark: true})
	defer tt.Close()
	tt.Frame()

	if len(tt.Untracked()) != 0 {
		t.Fatalf("unexpected untracked reads: %v", tt.Untracked())
	}

	for _, label := range []string{"Sidebar", "Find", "Split", "Outline", "[Read]"} {
		if !tt.HasText(label) {
			t.Fatalf("missing toolbar button %q, texts=%v", label, tt.Texts())
		}
	}
	if !tt.HasText("Workspace Home") {
		t.Fatalf("expected README.md content rendered in ReadPane, texts=%v", tt.Texts())
	}
	for _, row := range model.TreeSig.Peek() {
		if strings.Contains(row.Path, "node_modules") {
			t.Fatalf("ignored node_modules leaked into TreeSig: %+v", row)
		}
	}

	// Toggle sidebar via toolbar click and Ctrl+Shift+B.
	if !model.SidebarOpenSig.Peek() {
		t.Fatalf("expected SidebarOpenSig initially true")
	}
	if err := tt.Click("Sidebar"); err != nil {
		t.Fatalf("click Sidebar: %v", err)
	}
	tt.Frame()
	if model.SidebarOpenSig.Peek() {
		t.Fatalf("expected SidebarOpenSig false after clicking Sidebar")
	}
	tt.Key(ui.Cmd|ui.Shift, ui.KeyB)
	tt.Frame()
	if !model.SidebarOpenSig.Peek() {
		t.Fatalf("expected SidebarOpenSig true after Ctrl+Shift+B")
	}

	// Toggle outline via toolbar click and Ctrl+Shift+O.
	if !model.OutlineOpenSig.Peek() {
		t.Fatalf("expected OutlineOpenSig initially true")
	}
	if err := tt.Click("Outline"); err != nil {
		t.Fatalf("click Outline: %v", err)
	}
	tt.Frame()
	if model.OutlineOpenSig.Peek() {
		t.Fatalf("expected OutlineOpenSig false after clicking Outline")
	}
	tt.Key(ui.Cmd|ui.Shift, ui.KeyO)
	tt.Frame()
	if !model.OutlineOpenSig.Peek() {
		t.Fatalf("expected OutlineOpenSig true after Ctrl+Shift+O")
	}

	// Toggle split mode via Split toolbar button and verify mode badge updates.
	if err := tt.Click("Split"); err != nil {
		t.Fatalf("click Split: %v", err)
	}
	tt.Frame()
	if model.Mode() != doc.ModeSplit || !tt.HasText("[Split]") {
		t.Fatalf("expected Split mode after clicking Split, mode=%v texts=%v", model.Mode(), tt.Texts())
	}
	if err := tt.Click("Split"); err != nil {
		t.Fatalf("click Split second time: %v", err)
	}
	tt.Frame()
	if model.Mode() != doc.ModeRead || !tt.HasText("[Read]") {
		t.Fatalf("expected Read mode after toggling Split off, mode=%v", model.Mode())
	}

	// Open search via Find toolbar button and close via Escape.
	if err := tt.Click("Find"); err != nil {
		t.Fatalf("click Find: %v", err)
	}
	tt.Frame()
	if !model.SearchOpenSig.Peek() || !reg.Snapshot().SearchOpen {
		t.Fatalf("expected SearchOpen true after clicking Find")
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if model.SearchOpenSig.Peek() || reg.Snapshot().SearchOpen {
		t.Fatalf("expected SearchOpen false after Escape")
	}

	// Open second file in workspace, switch tabs, and close tab.
	if err := model.OpenPath(ctx, notesPath); err != nil {
		t.Fatalf("OpenPath notes.md: %v", err)
	}
	tt.Frame()
	if tabs := model.TabsSig.Peek(); len(tabs) != 2 {
		t.Fatalf("expected 2 open tabs, got %d", len(tabs))
	}
	if model.TitleSig.Peek() != "notes.md [Read] - SpanMD" {
		t.Fatalf("unexpected title for notes.md: %q", model.TitleSig.Peek())
	}
	if !tt.HasText("Second Note") {
		t.Fatalf("expected notes.md content rendered after OpenPath, texts=%v", tt.Texts())
	}

	tt.Key(ui.Ctrl, ui.KeyTab)
	tt.Frame()
	if !strings.HasSuffix(model.DocPathSig.Peek(), "README.md") {
		t.Fatalf("expected Ctrl+Tab to switch to README.md, got %q", model.DocPathSig.Peek())
	}
	tt.Key(ui.Ctrl|ui.Shift, ui.KeyTab)
	tt.Frame()
	if !strings.HasSuffix(model.DocPathSig.Peek(), "notes.md") {
		t.Fatalf("expected Ctrl+Shift+Tab to switch back to notes.md, got %q", model.DocPathSig.Peek())
	}
	tt.Key(ui.Cmd, ui.KeyW)
	tt.Frame()
	if tabs := model.TabsSig.Peek(); len(tabs) != 1 || !strings.HasSuffix(model.DocPathSig.Peek(), "README.md") {
		t.Fatalf("expected Ctrl+W to close notes.md and return to README.md, tabs=%+v active=%q", tabs, model.DocPathSig.Peek())
	}

	if len(tt.Untracked()) != 0 {
		t.Fatalf("unexpected untracked reads: %v", tt.Untracked())
	}
}

func TestM2WatchExternalReloadPreservesUndoAndGuardsDirty(t *testing.T) {
	timer := time.AfterFunc(15*time.Second, func() {
		panic("DEADLOCK DETECTED: TestM2WatchExternalReloadPreservesUndoAndGuardsDirty exceeded 15s")
	})
	defer timer.Stop()

	svc, err := render.NewEngineService()
	if err != nil {
		t.Fatalf("NewEngineService: %v", err)
	}
	defer func() { _ = svc.Close() }()

	tmp := t.TempDir()
	cleanPath := filepath.Join(tmp, "clean.md")
	dirtyPath := filepath.Join(tmp, "dirty.md")
	if err := os.WriteFile(cleanPath, []byte("# Header\n\nline one\n\nfooter\n"), 0o644); err != nil {
		t.Fatalf("write clean.md: %v", err)
	}
	if err := os.WriteFile(dirtyPath, []byte("# Dirty Doc\n\noriginal content\n"), 0o644); err != nil {
		t.Fatalf("write dirty.md: %v", err)
	}

	reg := automation.NewRegistry()
	model := NewWorkspaceModel(spanfs.NewDefaultFs(), svc, reg)
	defer model.StopWatching()

	mainQ := make(chan func(), 64)
	model.SetMainThreadRunner(func(fn func()) {
		mainQ <- fn
	})
	drainMain := func() {
		for {
			select {
			case fn := <-mainQ:
				fn()
			default:
				return
			}
		}
	}

	ctx := context.Background()
	if err := model.OpenPath(ctx, cleanPath); err != nil {
		t.Fatalf("OpenPath clean.md: %v", err)
	}

	shell := NewShell(model, nil)
	tt := ui.NewTesterWith(shell.Build, 960, 640, ui.TesterOptions{Dark: true})
	defer tt.Close()
	tt.Frame()

	// Make a local edit, persist & MarkSaved so buffer is clean while CanUndo() == true.
	model.SetMode(doc.ModeSource)
	model.mu.Lock()
	cleanSess := model.activeSessionLocked()
	model.mu.Unlock()
	if cleanSess == nil {
		t.Fatalf("expected active session")
	}
	if !cleanSess.ApplyEdit(0, len("# Header"), "# Local Header") {
		t.Fatalf("ApplyEdit failed")
	}
	savedText := cleanSess.SerializedString()
	if err := os.WriteFile(cleanPath, []byte(savedText), 0o644); err != nil {
		t.Fatalf("save clean.md: %v", err)
	}
	cleanSess.MarkSaved()
	model.SyncSnapshot()

	// Let watcher settle any event from our own save.
	time.Sleep(150 * time.Millisecond)
	drainMain()
	tt.Frame()

	if cleanSess.Dirty || !cleanSess.CanUndo() {
		t.Fatalf("expected clean buffer with CanUndo=true, dirty=%v canUndo=%v", cleanSess.Dirty, cleanSess.CanUndo())
	}

	// External non-overlapping append on disk -> Watch triggers EditRemote reload preserving CanUndo.
	externalText := savedText + "\n## Appended Externally\n"
	if err := os.WriteFile(cleanPath, []byte(externalText), 0o644); err != nil {
		t.Fatalf("external write clean.md: %v", err)
	}

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		drainMain()
		tt.Advance(25 * time.Millisecond)
		tt.Frame()
		if strings.Contains(model.ContentSig.Peek(), "## Appended Externally") {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !strings.Contains(model.ContentSig.Peek(), "## Appended Externally") {
		t.Fatalf("expected hot-reloaded external append, got %q", model.ContentSig.Peek())
	}
	if !strings.Contains(model.ContentSig.Peek(), "# Local Header") {
		t.Fatalf("expected local header preserved, got %q", model.ContentSig.Peek())
	}
	if cleanSess.Dirty {
		t.Fatalf("expected clean buffer after external reload")
	}
	if !cleanSess.CanUndo() {
		t.Fatalf("expected CanUndo() preserved across EditRemote hot reload")
	}
	if !cleanSess.Undo() {
		t.Fatalf("expected Undo() to revert local edit after EditRemote reload")
	}
	afterUndo := cleanSess.SerializedString()
	if !strings.HasPrefix(afterUndo, "# Header") || !strings.Contains(afterUndo, "## Appended Externally") {
		t.Fatalf("expected Undo() to revert only local header while keeping external append, got %q", afterUndo)
	}

	// Dirty buffer external modification -> warning without clobbering local edits.
	if err := model.OpenPath(ctx, dirtyPath); err != nil {
		t.Fatalf("OpenPath dirty.md: %v", err)
	}
	model.mu.Lock()
	dirtySess := model.activeSessionLocked()
	model.mu.Unlock()
	if !dirtySess.ApplyEdit(len(dirtySess.SerializedString()), len(dirtySess.SerializedString()), "unsaved local tail\n") {
		t.Fatalf("ApplyEdit dirty.md failed")
	}
	model.SyncSnapshot()
	tt.Frame()

	if err := os.WriteFile(dirtyPath, []byte("# Clobbered Externally\n"), 0o644); err != nil {
		t.Fatalf("external overwrite dirty.md: %v", err)
	}

	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		drainMain()
		tt.Advance(25 * time.Millisecond)
		tt.Frame()
		if model.ErrorSig.Peek() != "" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !strings.Contains(model.ErrorSig.Peek(), "unsaved changes") {
		t.Fatalf("expected dirty external change warning, got %q", model.ErrorSig.Peek())
	}
	if !dirtySess.Dirty || !strings.Contains(dirtySess.SerializedString(), "unsaved local tail") {
		t.Fatalf("dirty buffer was clobbered or lost Dirty flag: dirty=%v content=%q",
			dirtySess.Dirty, dirtySess.SerializedString())
	}
	if strings.Contains(dirtySess.SerializedString(), "Clobbered Externally") {
		t.Fatalf("dirty buffer unexpectedly replaced by disk content")
	}

	if len(tt.Untracked()) != 0 {
		t.Fatalf("unexpected untracked reads: %v", tt.Untracked())
	}
}

func TestM2AssetWatcherReloadsLocalImageOnDisk(t *testing.T) {
	timer := time.AfterFunc(15*time.Second, func() {
		panic("DEADLOCK DETECTED: TestM2AssetWatcherReloadsLocalImageOnDisk exceeded 15s")
	})
	defer timer.Stop()

	svc, err := render.NewEngineService()
	if err != nil {
		t.Fatalf("NewEngineService: %v", err)
	}
	defer func() { _ = svc.Close() }()

	tmp := t.TempDir()
	assetsDir := filepath.Join(tmp, "assets")
	if err := os.MkdirAll(assetsDir, 0o755); err != nil {
		t.Fatalf("MkdirAll assets: %v", err)
	}
	samplePath := filepath.Join(assetsDir, "sample.png")
	bluePNG := makeSolidPNG(t, 64, 48, color.RGBA{R: 25, G: 90, B: 235, A: 255})
	if err := os.WriteFile(samplePath, bluePNG, 0o644); err != nil {
		t.Fatalf("write blue sample.png: %v", err)
	}
	docPath := filepath.Join(tmp, "doc.md")
	if err := os.WriteFile(docPath, []byte("# Asset Watch\n\n![Sample](./assets/sample.png)\n"), 0o644); err != nil {
		t.Fatalf("write doc.md: %v", err)
	}

	reg := automation.NewRegistry()
	model := NewWorkspaceModel(spanfs.NewDefaultFs(), svc, reg)
	defer model.StopWatching()

	mainQ := make(chan func(), 64)
	model.SetMainThreadRunner(func(fn func()) {
		mainQ <- fn
	})
	drainMain := func() {
		for {
			select {
			case fn := <-mainQ:
				fn()
			default:
				return
			}
		}
	}

	if err := model.OpenPath(context.Background(), tmp); err != nil {
		t.Fatalf("OpenPath workspace: %v", err)
	}

	shell := NewShell(model, nil)
	tt := ui.NewTesterWith(shell.Build, 960, 720, ui.TesterOptions{Dark: true})
	defer tt.Close()

	var bluePx, orangePx int
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		drainMain()
		tt.Advance(25 * time.Millisecond)
		tt.Frame()
		bluePx, orangePx = countBlueOrangePixels(tt)
		if bluePx > 200 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if bluePx <= 200 || orangePx > 20 {
		t.Fatalf("expected initial blue sample.png pixels (>200 blue, <=20 orange), got blue=%d orange=%d", bluePx, orangePx)
	}

	revBefore := model.AssetRevSig.Peek()
	orangePNG := makeSolidPNG(t, 64, 48, color.RGBA{R: 235, G: 120, B: 25, A: 255})
	if err := os.WriteFile(samplePath, orangePNG, 0o644); err != nil {
		t.Fatalf("overwrite sample.png with orange: %v", err)
	}

	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		drainMain()
		tt.Advance(25 * time.Millisecond)
		tt.Frame()
		bluePx, orangePx = countBlueOrangePixels(tt)
		if model.AssetRevSig.Peek() > revBefore && orangePx > 200 && bluePx < 20 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}

	if model.AssetRevSig.Peek() <= revBefore {
		t.Fatalf("expected AssetRevSig to bump (%d -> %d)", revBefore, model.AssetRevSig.Peek())
	}
	if orangePx <= 200 || bluePx >= 20 {
		t.Fatalf("expected sample.png pixels to switch from blue to orange, got blue=%d orange=%d", bluePx, orangePx)
	}
	if len(tt.Untracked()) != 0 {
		t.Fatalf("unexpected untracked reads: %v", tt.Untracked())
	}
}

func countTreeMarkdownFiles(entries []spanfs.DirEntry) (mdCount int, hasIgnored bool) {
	for _, e := range entries {
		if strings.Contains(e.Path, "node_modules") || e.Name == "node_modules" {
			hasIgnored = true
		}
		if !e.IsDir && strings.HasSuffix(strings.ToLower(e.Name), ".md") {
			mdCount++
		}
		if len(e.Children) > 0 {
			subMD, subIgn := countTreeMarkdownFiles(e.Children)
			mdCount += subMD
			if subIgn {
				hasIgnored = true
			}
		}
	}
	return mdCount, hasIgnored
}

func BenchmarkOpenWorkspace500Files(b *testing.B) {
	root := b.TempDir()
	if err := os.WriteFile(filepath.Join(root, ".gitignore"), []byte("node_modules/\n"), 0o644); err != nil {
		b.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "README.md"), []byte("# Workspace Root\n\nOverview.\n"), 0o644); err != nil {
		b.Fatal(err)
	}

	// Create 499 more visible .md files across 10 directories (500 total .md files).
	created := 1
	for d := 0; d < 10; d++ {
		dir := filepath.Join(root, fmt.Sprintf("section_%02d", d))
		if err := os.MkdirAll(dir, 0o755); err != nil {
			b.Fatal(err)
		}
		limit := 50
		if d == 9 {
			limit = 49
		}
		for f := 0; f < limit; f++ {
			p := filepath.Join(dir, fmt.Sprintf("doc_%03d.md", f))
			if err := os.WriteFile(p, []byte("# Doc\n\nBody.\n"), 0o644); err != nil {
				b.Fatal(err)
			}
			created++
		}
	}
	if created != 500 {
		b.Fatalf("expected 500 visible .md files, created %d", created)
	}

	// Create 10,000 ignored files in node_modules/.
	for i := 0; i < 100; i++ {
		nmDir := filepath.Join(root, "node_modules", fmt.Sprintf("pkg_%03d", i))
		if err := os.MkdirAll(nmDir, 0o755); err != nil {
			b.Fatal(err)
		}
		for j := 0; j < 100; j++ {
			if err := os.WriteFile(filepath.Join(nmDir, fmt.Sprintf("file_%02d.js", j)), []byte("x"), 0o644); err != nil {
				b.Fatal(err)
			}
		}
	}

	svc, err := render.NewEngineService()
	if err != nil {
		b.Fatalf("NewEngineService: %v", err)
	}
	defer func() { _ = svc.Close() }()

	fsys := spanfs.NewDefaultFs()
	reg := automation.NewRegistry()
	ctx := context.Background()

	// Warm check: verify 500 visible .md files and zero ignored entries.
	warmModel := NewWorkspaceModel(fsys, svc, reg)
	warmLoaded, err := warmModel.LoadFromPath(ctx, root)
	if err != nil {
		b.Fatalf("warm LoadFromPath: %v", err)
	}
	warmModel.ApplyLoadedDocument(warmLoaded)
	mdCount, hasIgnored := countTreeMarkdownFiles(warmLoaded.Tree)
	warmModel.StopWatching()
	if mdCount != 500 || hasIgnored {
		b.Fatalf("unexpected workspace tree mdCount=%d hasIgnored=%v", mdCount, hasIgnored)
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		m := NewWorkspaceModel(fsys, svc, reg)
		loaded, err := m.LoadFromPath(ctx, root)
		if err != nil {
			b.Fatal(err)
		}
		m.ApplyLoadedDocument(loaded)
		b.StopTimer()
		m.StopWatching()
		b.StartTimer()
	}
}

func BenchmarkSearchUpdate200KB(b *testing.B) {
	svc, err := render.NewEngineService()
	if err != nil {
		b.Fatalf("NewEngineService: %v", err)
	}
	defer func() { _ = svc.Close() }()

	var sb strings.Builder
	sb.Grow(220 * 1024)
	chunk := "# Benchmark Section\n\nSpanMD searches AlphaMermaidToken and BetaKaTeXToken inside large markdown documents.\n\n"
	for sb.Len() < 200*1024 {
		sb.WriteString(chunk)
	}

	docPath := filepath.Join(b.TempDir(), "bench_200kb.md")
	if err := os.WriteFile(docPath, []byte(sb.String()), 0o644); err != nil {
		b.Fatal(err)
	}

	reg := automation.NewRegistry()
	model := NewWorkspaceModel(spanfs.NewDefaultFs(), svc, reg)
	defer model.StopWatching()

	if err := model.OpenPath(context.Background(), docPath); err != nil {
		b.Fatalf("OpenPath 200KB: %v", err)
	}

	queries := []string{"AlphaMermaidToken", "BetaKaTeXToken"}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; b.Loop(); i++ {
		q := queries[i&1]
		model.UpdateSearchQuery(q)
		if reg.Snapshot().SearchMatchCount == 0 {
			b.Fatalf("expected search matches > 0 for %q", q)
		}
	}
}
