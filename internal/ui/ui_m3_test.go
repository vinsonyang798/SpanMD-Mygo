package ui

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"spanmd/internal/automation"
	"spanmd/internal/doc"
	spanfs "spanmd/internal/fs"
	"spanmd/internal/render"
)

func makeM3LargeMarkdownFixture(minBytes int) string {
	var sb strings.Builder
	sb.Grow(minBytes + 4096)
	sec := 0
	for sb.Len() < minBytes {
		sec++
		fmt.Fprintf(&sb, "## Section %d\n\n", sec)
		sb.WriteString("SpanMD bench paragraph with **bold**, `code`, and inline math $E = mc^2$ across lines.\n\n")
		sb.WriteString("- [ ] Task item alpha\n- [x] Task item beta\n\n")
		sb.WriteString("| Col A | Col B |\n| --- | --- |\n| SpanMD | LivePreview |\n\n")
	}
	return sb.String()
}

func TestM3ModeCyclingContextShortcutsAndSaveFidelity(t *testing.T) {
	timer := time.AfterFunc(15*time.Second, func() {
		panic("DEADLOCK DETECTED: TestM3ModeCyclingContextShortcutsAndSaveFidelity exceeded 15s")
	})
	defer timer.Stop()

	svc, err := render.NewEngineService()
	if err != nil {
		t.Fatalf("NewEngineService: %v", err)
	}
	defer func() { _ = svc.Close() }()

	tmp := t.TempDir()
	lfPath := filepath.Join(tmp, "lf.md")
	crlfPath := filepath.Join(tmp, "crlf.md")
	lfInit := "# LF Document\n\nalpha beta gamma\n\n{{directive:keep_verbatim}}\n"
	crlfInit := "# CRLF Document\r\n\r\nalpha delta gamma\r\n\r\n{{directive:keep_verbatim}}\r\n"

	if err := os.WriteFile(lfPath, []byte(lfInit), 0o644); err != nil {
		t.Fatalf("write lf.md: %v", err)
	}
	if err := os.WriteFile(crlfPath, []byte(crlfInit), 0o644); err != nil {
		t.Fatalf("write crlf.md: %v", err)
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
	if err := model.OpenPath(ctx, lfPath); err != nil {
		t.Fatalf("OpenPath lf.md: %v", err)
	}

	shell := NewShell(model, nil)
	tt := ui.NewTesterWith(shell.Build, 1024, 720, ui.TesterOptions{Dark: true})
	defer tt.Close()
	tt.Frame()

	if len(tt.Untracked()) != 0 {
		t.Fatalf("unexpected untracked reads after initial Build: %v", tt.Untracked())
	}

	// 1. Read mode rejects mutations without setting Dirty.
	for _, blocked := range []string{
		"editor.insert:blocked",
		ActionEditorUndo,
		ActionEditorRedo,
		ActionEditorBold,
		ActionEditorItalic,
		ActionEditorCode,
		ActionEditorCut,
		ActionEditorPaste,
	} {
		if _, err := model.Dispatch(ctx, blocked); err == nil {
			t.Fatalf("expected Read mode to reject %q", blocked)
		}
		if sess := model.ActiveSession(); sess == nil || sess.Dirty {
			t.Fatalf("Read rejection set Dirty on session for %q", blocked)
		}
		if snap := reg.Snapshot(); snap.Dirty || snap.EditorMode != "read" {
			t.Fatalf("Read rejection corrupted snapshot for %q: %+v", blocked, snap)
		}
		if model.ContentSig.Peek() != lfInit {
			t.Fatalf("Read rejection modified buffer content for %q", blocked)
		}
	}

	// 2. Ctrl+B in Read mode toggles SidebarOpenSig; Ctrl+B in editable modes runs FormatBold without closing sidebar.
	if !model.SidebarOpenSig.Peek() {
		t.Fatalf("expected SidebarOpenSig initially true")
	}
	tt.Key(ui.Cmd, ui.KeyB)
	tt.Frame()
	if model.SidebarOpenSig.Peek() {
		t.Fatalf("expected Ctrl+B in Read mode to close sidebar")
	}
	tt.Key(ui.Cmd, ui.KeyB)
	tt.Frame()
	if !model.SidebarOpenSig.Peek() {
		t.Fatalf("expected second Ctrl+B in Read mode to reopen sidebar")
	}

	betaStart := strings.Index(lfInit, "beta")
	if betaStart < 0 {
		t.Fatalf("missing beta anchor in lfInit")
	}
	if !model.SelectByteRange(betaStart, betaStart+len("beta")) {
		t.Fatalf("SelectByteRange failed")
	}

	editableModes := []struct {
		key  ui.Key
		mode doc.EditorMode
	}{
		{ui.Key2, doc.ModeSource},
		{ui.Key3, doc.ModeSplit},
		{ui.Key4, doc.ModeLivePreview},
	}
	for _, em := range editableModes {
		tt.Key(ui.Cmd, em.key)
		tt.Frame()
		if model.Mode() != em.mode {
			t.Fatalf("expected mode %v, got %v", em.mode, model.Mode())
		}
		if !model.SidebarOpenSig.Peek() {
			t.Fatalf("expected sidebar open before Ctrl+B in %v", em.mode)
		}
		tt.Key(ui.Cmd, ui.KeyB)
		tt.Frame()
		if !model.SidebarOpenSig.Peek() {
			t.Fatalf("Ctrl+B in %v unexpectedly toggled sidebar", em.mode)
		}
		if !strings.Contains(model.ContentSig.Peek(), "alpha **beta** gamma") {
			t.Fatalf("Ctrl+B in %v did not apply FormatBold, content=%q", em.mode, model.ContentSig.Peek())
		}
		tt.Key(ui.Cmd, ui.KeyB)
		tt.Frame()
		if !model.SidebarOpenSig.Peek() {
			t.Fatalf("second Ctrl+B in %v unexpectedly toggled sidebar", em.mode)
		}
		if !strings.Contains(model.ContentSig.Peek(), "alpha beta gamma") {
			t.Fatalf("second Ctrl+B in %v did not toggle bold off, content=%q", em.mode, model.ContentSig.Peek())
		}
	}

	// 3. Ctrl+Shift+E continuous cycling Read -> Source -> Split -> LivePreview -> Read, plus Ctrl+1..4 and Ctrl+\.
	tt.Key(ui.Cmd, ui.Key1)
	tt.Frame()
	if model.Mode() != doc.ModeRead {
		t.Fatalf("Ctrl+1 expected ModeRead, got %v", model.Mode())
	}

	cycleExpect := []doc.EditorMode{
		doc.ModeSource,
		doc.ModeSplit,
		doc.ModeLivePreview,
		doc.ModeRead,
		doc.ModeSource,
		doc.ModeSplit,
		doc.ModeLivePreview,
		doc.ModeRead,
	}
	for step, want := range cycleExpect {
		tt.Key(ui.Cmd|ui.Shift, ui.KeyE)
		tt.Frame()
		if model.Mode() != want {
			t.Fatalf("Ctrl+Shift+E step %d: got %v, want %v", step, model.Mode(), want)
		}
		badge := "[" + want.String() + "]"
		if !tt.HasText(badge) {
			t.Fatalf("Ctrl+Shift+E step %d: missing badge %q, texts=%v", step, badge, tt.Texts())
		}
		if gotID := reg.Snapshot().EditorMode; gotID != want.ID() {
			t.Fatalf("Ctrl+Shift+E step %d: snapshot editor_mode=%q, want %q", step, gotID, want.ID())
		}
	}

	for _, tc := range []struct {
		key  ui.Key
		want doc.EditorMode
	}{
		{ui.Key4, doc.ModeLivePreview},
		{ui.Key3, doc.ModeSplit},
		{ui.Key2, doc.ModeSource},
		{ui.Key1, doc.ModeRead},
	} {
		tt.Key(ui.Cmd, tc.key)
		tt.Frame()
		if model.Mode() != tc.want {
			t.Fatalf("Ctrl+%v expected %v, got %v", tc.key, tc.want, model.Mode())
		}
	}

	// Ctrl+\ toggles Split <-> previous mode cleanly.
	tt.Key(ui.Cmd, ui.KeyBackslash)
	tt.Frame()
	if model.Mode() != doc.ModeSplit {
		t.Fatalf("Ctrl+\\ from Read expected Split, got %v", model.Mode())
	}
	tt.Key(ui.Cmd, ui.KeyBackslash)
	tt.Frame()
	if model.Mode() != doc.ModeRead {
		t.Fatalf("Ctrl+\\ back expected Read, got %v", model.Mode())
	}
	tt.Key(ui.Cmd, ui.Key2)
	tt.Frame()
	tt.Key(ui.Cmd, ui.KeyBackslash)
	tt.Frame()
	if model.Mode() != doc.ModeSplit {
		t.Fatalf("Ctrl+\\ from Source expected Split, got %v", model.Mode())
	}
	tt.Key(ui.Cmd, ui.KeyBackslash)
	tt.Frame()
	if model.Mode() != doc.ModeSource {
		t.Fatalf("Ctrl+\\ back expected Source, got %v", model.Mode())
	}

	if len(tt.Untracked()) != 0 {
		t.Fatalf("unexpected untracked reads after mode cycling: %v", tt.Untracked())
	}

	// 4. SaveCurrent / ActionEditorSave preserves LF bytes, CRLF bytes, and untouched syntax lines.
	if !model.SelectByteRange(betaStart, betaStart+len("beta")) {
		t.Fatalf("SelectByteRange before LF save failed")
	}
	tt.Key(ui.Cmd, ui.KeyB)
	tt.Frame()
	if sess := model.ActiveSession(); sess == nil || !sess.Dirty {
		t.Fatalf("expected lf.md Dirty before SaveCurrent")
	}
	if err := model.SaveCurrent(ctx); err != nil {
		t.Fatalf("SaveCurrent lf.md: %v", err)
	}
	if sess := model.ActiveSession(); sess == nil || sess.Dirty {
		t.Fatalf("expected lf.md clean after SaveCurrent")
	}
	if gotLE := reg.Snapshot().LineEnding; gotLE != "LF" {
		t.Fatalf("expected LF line ending in snapshot, got %q", gotLE)
	}
	lfDisk, err := os.ReadFile(lfPath)
	if err != nil {
		t.Fatalf("read lf.md: %v", err)
	}
	if bytes.Contains(lfDisk, []byte("\r\n")) {
		t.Fatalf("lf.md contains CRLF bytes after save: %q", string(lfDisk))
	}
	if !bytes.Contains(lfDisk, []byte("alpha **beta** gamma\n")) || !bytes.Contains(lfDisk, []byte("{{directive:keep_verbatim}}\n")) {
		t.Fatalf("lf.md lost bold edit or untouched directive line: %q", string(lfDisk))
	}

	// Open CRLF document, bold "delta", and save via ActionEditorSave.
	if err := model.OpenPath(ctx, crlfPath); err != nil {
		t.Fatalf("OpenPath crlf.md: %v", err)
	}
	tt.Frame()
	tt.Key(ui.Cmd, ui.Key2) // ModeSource
	tt.Frame()

	crlfSess := model.ActiveSession()
	if crlfSess == nil {
		t.Fatalf("expected active session for crlf.md")
	}
	deltaStart := strings.Index(crlfSess.Buffer.String(), "delta")
	if deltaStart < 0 {
		t.Fatalf("missing delta anchor in crlf.md")
	}
	if !model.SelectByteRange(deltaStart, deltaStart+len("delta")) {
		t.Fatalf("SelectByteRange delta failed")
	}
	tt.Key(ui.Cmd, ui.KeyB)
	tt.Frame()
	if sess := model.ActiveSession(); sess == nil || !sess.Dirty {
		t.Fatalf("expected crlf.md Dirty before ActionEditorSave")
	}
	if _, err := model.Dispatch(ctx, ActionEditorSave); err != nil {
		t.Fatalf("Dispatch ActionEditorSave crlf.md: %v", err)
	}
	if sess := model.ActiveSession(); sess == nil || sess.Dirty {
		t.Fatalf("expected crlf.md clean after ActionEditorSave")
	}
	if gotLE := reg.Snapshot().LineEnding; gotLE != "CRLF" {
		t.Fatalf("expected CRLF line ending in snapshot, got %q", gotLE)
	}
	crlfDisk, err := os.ReadFile(crlfPath)
	if err != nil {
		t.Fatalf("read crlf.md: %v", err)
	}
	if !bytes.Contains(crlfDisk, []byte("\r\n")) {
		t.Fatalf("crlf.md missing CRLF bytes after save: %q", string(crlfDisk))
	}
	if bytes.Contains(bytes.ReplaceAll(crlfDisk, []byte("\r\n"), nil), []byte("\n")) {
		t.Fatalf("crlf.md contains bare LF byte after save: %q", string(crlfDisk))
	}
	if !bytes.Contains(crlfDisk, []byte("alpha **delta** gamma\r\n")) || !bytes.Contains(crlfDisk, []byte("{{directive:keep_verbatim}}\r\n")) {
		t.Fatalf("crlf.md lost bold edit or untouched directive line: %q", string(crlfDisk))
	}

	// 5. Dirty-buffer external disk modification records "unsaved changes" in last_error without clobbering Dirty buffer.
	time.Sleep(150 * time.Millisecond)
	drainMain()
	tt.Frame()

	dirtySess := model.ActiveSession()
	if dirtySess == nil {
		t.Fatalf("expected active session for crlf.md")
	}
	tailPos := len(dirtySess.SerializedString())
	if !dirtySess.ApplyEdit(tailPos, tailPos, "local unsaved tail\r\n") {
		t.Fatalf("ApplyEdit dirty tail failed")
	}
	model.SyncFromEditor()
	tt.Frame()

	if err := os.WriteFile(crlfPath, []byte("# External Overwrite\r\n"), 0o644); err != nil {
		t.Fatalf("external overwrite crlf.md: %v", err)
	}

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		drainMain()
		tt.Advance(25 * time.Millisecond)
		tt.Frame()
		if snap := reg.Snapshot(); snap.LastError != nil && strings.Contains(*snap.LastError, "unsaved changes") {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}

	snap := reg.Snapshot()
	if snap.LastError == nil || !strings.Contains(*snap.LastError, "unsaved changes") {
		t.Fatalf("expected last_error to contain 'unsaved changes', got %v", snap.LastError)
	}
	if !dirtySess.Dirty || !strings.Contains(dirtySess.SerializedString(), "local unsaved tail") {
		t.Fatalf("dirty buffer lost local edit or Dirty flag: dirty=%v content=%q", dirtySess.Dirty, dirtySess.SerializedString())
	}
	if strings.Contains(dirtySess.SerializedString(), "External Overwrite") {
		t.Fatalf("dirty buffer was clobbered by external disk write")
	}

	if len(tt.Untracked()) != 0 {
		t.Fatalf("unexpected untracked reads at end of test: %v", tt.Untracked())
	}
}

func BenchmarkModeCycleAndEdit200KB(b *testing.B) {
	svc, err := render.NewEngineService()
	if err != nil {
		b.Fatalf("NewEngineService: %v", err)
	}
	defer func() { _ = svc.Close() }()

	src := makeM3LargeMarkdownFixture(200 * 1024)
	docPath := filepath.Join(b.TempDir(), "bench_m3_200kb.md")
	if err := os.WriteFile(docPath, []byte(src), 0o644); err != nil {
		b.Fatal(err)
	}

	reg := automation.NewRegistry()
	model := NewWorkspaceModel(spanfs.NewDefaultFs(), svc, reg)
	defer model.StopWatching()

	if err := model.OpenPath(context.Background(), docPath); err != nil {
		b.Fatalf("OpenPath 200KB: %v", err)
	}
	model.SetMode(doc.ModeLivePreview)

	sess := model.ActiveSession()
	if sess == nil {
		b.Fatal("expected active session")
	}
	proj := model.Projector()
	hooks := model.LivePreviewRenderHooks(nil, 0)

	midAnchor := strings.Index(src[len(src)/2:], "SpanMD bench paragraph")
	if midAnchor < 0 {
		b.Fatal("mid-document anchor not found")
	}
	editPos := len(src)/2 + midAnchor
	sels := []editor.Selection{{Anchor: editPos, Head: editPos}}

	// Warm initial projection and inline AST caches before timing.
	if res := proj.Project(sess, sels, hooks); res.BlockCount == 0 {
		b.Fatalf("empty warm projection: %+v", res)
	}

	toggle := true
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if toggle {
			if !sess.ApplyEdit(editPos, editPos, "x") {
				b.Fatal("insert edit failed")
			}
		} else {
			if !sess.ApplyEdit(editPos, editPos+1, "") {
				b.Fatal("delete edit failed")
			}
		}
		model.SyncFromEditor()
		res := proj.Project(sess, sels, hooks)
		if res.BlockCount == 0 || len(res.Blocks) == 0 {
			b.Fatalf("empty projection: %+v", res)
		}
		toggle = !toggle
	}
}

func TestM3PanesFillCanvasHeightTopAligned(t *testing.T) {
	svc, err := render.NewEngineService()
	if err != nil {
		t.Fatalf("NewEngineService: %v", err)
	}
	defer func() { _ = svc.Close() }()

	dir := t.TempDir()
	docPath := filepath.Join(dir, "layout.md")
	src := "# Heading\n\nAlpha paragraph.\n\n## Second\n\n$x^2$\n"
	if err := os.WriteFile(docPath, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}

	reg := automation.NewRegistry()
	model := NewWorkspaceModel(spanfs.NewDefaultFs(), svc, reg)
	defer model.StopWatching()

	if err := model.OpenPath(context.Background(), docPath); err != nil {
		t.Fatalf("OpenPath: %v", err)
	}

	shell := NewShell(model, nil)
	tt := ui.NewTesterWith(shell.Build, 1200, 800, ui.TesterOptions{Dark: true})
	defer tt.Close()
	tt.Frame()

	checkRegion := func(modeLabel, regionName string) {
		t.Helper()
		info, ok := tt.AccessByRole(ui.RoleRegion, regionName)
		if !ok {
			t.Fatalf("%s: region %q not found in accessibility tree", modeLabel, regionName)
		}
		if info.Bounds.H < 500 || info.Bounds.Y > 120 {
			t.Fatalf("%s: region %q collapsed or misaligned: bounds=%+v (want H>=500, Y<=120)", modeLabel, regionName, info.Bounds)
		}
	}

	model.SetMode(doc.ModeSource)
	tt.Frame()
	checkRegion("ModeSource", "Source Pane")

	model.SetMode(doc.ModeSplit)
	tt.Frame()
	checkRegion("ModeSplit", "Source Pane")
	checkRegion("ModeSplit", "Preview Pane")

	model.SetMode(doc.ModeLivePreview)
	tt.Frame()
	checkRegion("ModeLivePreview", "LivePreview Active Block")
}
