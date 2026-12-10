package ui

import (
	"context"
	"encoding/base64"
	"fmt"
	"image/color"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"spanmd/internal/automation"
	"spanmd/internal/doc"
	spanfs "spanmd/internal/fs"
	"spanmd/internal/render"
)

func TestBatch5_PR08_1_OpenDialogMenuShortcutAndEditorCut(t *testing.T) {
	timer := time.AfterFunc(15*time.Second, func() {
		panic("DEADLOCK DETECTED: TestBatch5_PR08_1_OpenDialogMenuShortcutAndEditorCut exceeded 15s")
	})
	defer timer.Stop()

	// 1. Native File menu MUST contain Open File... bound to CmdOrCtrl+O / file.open_dialog.
	var menuDispatched []string
	menu := BuildAppMenu(func(action string) {
		menuDispatched = append(menuDispatched, action)
	})
	openItem := menu.ItemByID("file.open_dialog")
	if openItem == nil {
		t.Fatalf("expected BuildAppMenu to contain ItemByID(%q)", "file.open_dialog")
	}
	if openItem.Accelerator != "CmdOrCtrl+O" {
		t.Fatalf("openItem.Accelerator = %q, want %q", openItem.Accelerator, "CmdOrCtrl+O")
	}
	if openItem.Click == nil {
		t.Fatalf("expected non-nil Click callback on file.open_dialog menu item")
	}
	openItem.Click(openItem, nil)
	if len(menuDispatched) != 1 || menuDispatched[0] != "file.open_dialog" {
		t.Fatalf("unexpected menu click dispatch log: %v", menuDispatched)
	}

	// 2. Ctrl+O root shortcut + ActionEditorCut / Ctrl+X wiring.
	svc, err := render.NewEngineService()
	if err != nil {
		t.Fatalf("NewEngineService: %v", err)
	}
	defer func() { _ = svc.Close() }()

	tmp := t.TempDir()
	docA := filepath.Join(tmp, "a.md")
	docB := filepath.Join(tmp, "b.md")
	if err := os.WriteFile(docA, []byte("alpha beta gamma\n"), 0o644); err != nil {
		t.Fatalf("write a.md: %v", err)
	}
	if err := os.WriteFile(docB, []byte("# Document B\n"), 0o644); err != nil {
		t.Fatalf("write b.md: %v", err)
	}

	reg := automation.NewRegistry()
	model := NewWorkspaceModel(spanfs.NewDefaultFs(), svc, reg)
	defer model.StopWatching()

	clip := NewMemoryClipboardProvider()
	model.SetClipboardProvider(clip)

	ctx := context.Background()
	if err := model.OpenPath(ctx, docA); err != nil {
		t.Fatalf("OpenPath a.md: %v", err)
	}

	var shortcutDispatched []string
	shell := NewShell(model, func(action string) {
		shortcutDispatched = append(shortcutDispatched, action)
		_, _ = model.Dispatch(ctx, action)
	})
	tt := ui.NewTesterWith(shell.Build, 960, 640, ui.TesterOptions{Dark: true})
	defer tt.Close()
	tt.Frame()

	// Read mode: Ctrl+O dispatches ActionFileOpenDialog and invokes OpenFileDialogFunc; editor.cut is rejected without Dirty.
	var seenDefaultDir string
	model.SetOpenFileDialogFunc(func(_ context.Context, defaultDir string) (string, error) {
		seenDefaultDir = defaultDir
		return docB, nil
	})
	tt.Key(ui.Cmd, ui.KeyO)
	tt.Frame()
	foundOpen := false
	for _, a := range shortcutDispatched {
		if a == ActionFileOpenDialog {
			foundOpen = true
			break
		}
	}
	if !foundOpen {
		t.Fatalf("expected Ctrl+O to dispatch %q, got %v", ActionFileOpenDialog, shortcutDispatched)
	}
	if seenDefaultDir != tmp || !strings.HasSuffix(model.DocPathSig.Peek(), "b.md") {
		t.Fatalf("expected Ctrl+O OpenFileDialogFunc defaultDir=%q and open b.md, got defaultDir=%q active=%q",
			tmp, seenDefaultDir, model.DocPathSig.Peek())
	}

	// Cancel returns opened=false without error and preserves active docB.
	model.SetOpenFileDialogFunc(func(_ context.Context, _ string) (string, error) {
		return "", nil
	})
	resCancel, err := model.Dispatch(ctx, ActionFileOpenDialog)
	if err != nil {
		t.Fatalf("ActionFileOpenDialog cancel errored: %v", err)
	}
	if rm, ok := resCancel.(map[string]any); !ok || rm["cancelled"] != true || rm["opened"] != false {
		t.Fatalf("unexpected cancel payload: %#v", resCancel)
	}
	if !strings.HasSuffix(model.DocPathSig.Peek(), "b.md") {
		t.Fatalf("cancel altered active document: %q", model.DocPathSig.Peek())
	}

	// Dialog error records ErrorSig cleanly.
	model.SetOpenFileDialogFunc(func(_ context.Context, _ string) (string, error) {
		return "", fmt.Errorf("dialog aborted")
	})
	if _, err := model.Dispatch(ctx, ActionFileOpenDialog); err == nil || !strings.Contains(model.ErrorSig.Peek(), "dialog aborted") {
		t.Fatalf("expected dialog error recorded in ErrorSig, err=%v errSig=%q", err, model.ErrorSig.Peek())
	}

	// Return to docA for ActionEditorCut checks.
	if err := model.OpenPath(ctx, docA); err != nil {
		t.Fatalf("OpenPath a.md: %v", err)
	}
	tt.Frame()
	if _, err := model.Dispatch(ctx, ActionEditorCut); err == nil {
		t.Fatalf("expected Read mode to reject %q", ActionEditorCut)
	}

	// Source mode: ActionEditorCut cuts selection to clipboard, marks dirty, supports Undo and Ctrl+X/Ctrl+V.
	model.SetMode(doc.ModeSource)
	tt.Frame()

	start := strings.Index("alpha beta gamma\n", "beta")
	end := start + len("beta")
	if !model.SelectByteRange(start, end) {
		t.Fatalf("SelectByteRange failed")
	}
	res, err := model.Dispatch(ctx, ActionEditorCut)
	if err != nil {
		t.Fatalf("Dispatch ActionEditorCut failed: %v", err)
	}
	resMap, ok := res.(map[string]any)
	if !ok || resMap["changed"] != true {
		t.Fatalf("unexpected cut dispatch payload: %#v", res)
	}
	if gotBuf := model.ActiveSession().SerializedString(); gotBuf != "alpha  gamma\n" {
		t.Fatalf("buffer after cut = %q, want %q", gotBuf, "alpha  gamma\n")
	}
	gotClip, clipErr := clip.ReadFormat(transfer.Text)
	if clipErr != nil || string(gotClip) != "beta" {
		t.Fatalf("clipboard after cut = %q (err=%v), want %q", string(gotClip), clipErr, "beta")
	}
	if !reg.Snapshot().Dirty || !reg.Snapshot().CanUndo {
		t.Fatalf("expected Dirty=true and CanUndo=true after cut: %+v", reg.Snapshot())
	}

	// Paste cut text back via ActionEditorPaste, then verify Ctrl+X keybinding.
	if _, err := model.Dispatch(ctx, ActionEditorPaste); err != nil {
		t.Fatalf("ActionEditorPaste after cut: %v", err)
	}
	if gotBuf := model.ActiveSession().SerializedString(); gotBuf != "alpha beta gamma\n" {
		t.Fatalf("buffer after paste = %q, want %q", gotBuf, "alpha beta gamma\n")
	}
	if !model.SelectByteRange(start, end) {
		t.Fatalf("SelectByteRange before Ctrl+X failed")
	}
	tt.Frame()
	tt.Key(ui.Cmd, ui.KeyX)
	tt.Frame()
	if gotBuf := model.ActiveSession().SerializedString(); gotBuf != "alpha  gamma\n" {
		t.Fatalf("buffer after Ctrl+X = %q, want %q", gotBuf, "alpha  gamma\n")
	}
	if gotClip, clipErr := clip.ReadFormat(transfer.Text); clipErr != nil || string(gotClip) != "beta" {
		t.Fatalf("clipboard after Ctrl+X = %q (err=%v), want %q", string(gotClip), clipErr, "beta")
	}

	// Undo restores prior text; empty selection cut is a safe no-op.
	if !model.Undo() {
		t.Fatalf("expected Undo() to restore Ctrl+X cut")
	}
	if gotBuf := model.ActiveSession().SerializedString(); gotBuf != "alpha beta gamma\n" {
		t.Fatalf("buffer after Undo = %q, want %q", gotBuf, "alpha beta gamma\n")
	}
	model.SelectByteRange(0, 0)
	resNoOp, err := model.Dispatch(ctx, ActionEditorCut)
	if err != nil {
		t.Fatalf("empty-selection ActionEditorCut errored: %v", err)
	}
	if rm, ok := resNoOp.(map[string]any); !ok || rm["changed"] != false {
		t.Fatalf("expected empty cut changed=false, got %#v", resNoOp)
	}
}

func TestBatch5_PR08_3_SelectAndRefreshAlignsUTF8Boundaries(t *testing.T) {
	buf := editor.NewBuffer("中文测试🚀abc")
	st := &editor.State{
		Buffer:     buf,
		LineHeight: 1.5,
	}
	ctrl := NewEditorController(st)

	tt := ui.NewTesterWith(func() {
		ui.Column().Style(style.Width(500), style.Height(300)).Children(func() {
			editor.View(st).Style(style.Grow(1), style.MinHeight(0))
		})
	}, 500, 300, ui.TesterOptions{Dark: true})
	defer tt.Close()
	tt.Frame()

	// 1. Mid-rune CJK offsets (1, 4): "中" is bytes [0..3), "文" is [3..6).
	ctrl.SelectAndRefresh(1, 4)
	tt.Frame()
	sel := ctrl.Selection()
	raw := buf.String()
	if !utf8.RuneStart(raw[sel.Start()]) || !utf8.RuneStart(raw[sel.End()]) {
		t.Fatalf("SelectAndRefresh(1, 4) split UTF-8 rune: sel=%+v raw=%q", sel, raw)
	}
	if sel.Start() != 0 || sel.End() != 3 {
		t.Fatalf("SelectAndRefresh(1, 4) = [%d,%d), want [0,3)", sel.Start(), sel.End())
	}

	ctrl.InsertAtSelectionAndRefresh("X")
	tt.Frame()
	if !utf8.ValidString(buf.String()) {
		t.Fatalf("buffer corrupted into invalid UTF-8 after insert: %x", []byte(buf.String()))
	}

	// 2. 4-byte emoji mid-rune + reversed bounds.
	buf2 := editor.NewBuffer("中文测试🚀abc")
	st2 := &editor.State{Buffer: buf2, LineHeight: 1.5}
	ctrl2 := NewEditorController(st2)
	ctrl2.SelectAndRefresh(15, 13) // "🚀" occupies bytes [12..16)
	sel2 := ctrl2.Selection()
	if sel2.Anchor != 12 || sel2.Head != 12 {
		t.Fatalf("reversed emoji mid-byte SelectAndRefresh(15, 13) = %+v, want {12, 12}", sel2)
	}
	ctrl2.InsertAtSelectionAndRefresh("Y")
	if !utf8.ValidString(buf2.String()) {
		t.Fatalf("buffer corrupted into invalid UTF-8 after emoji insert: %x", []byte(buf2.String()))
	}

	// 3. Out-of-bounds negative / overflow clamping.
	ctrl2.SelectAndRefresh(-5, 9999)
	sel3 := ctrl2.Selection()
	if sel3.Start() != 0 || sel3.End() != buf2.Len() {
		t.Fatalf("SelectAndRefresh(-5, 9999) = %+v, want [0,%d)", sel3, buf2.Len())
	}
}

func TestBatch5_PR08_4_DecodeDataURIImageUppercaseScheme(t *testing.T) {
	svc, err := render.NewEngineService()
	if err != nil {
		t.Fatalf("NewEngineService: %v", err)
	}
	defer func() { _ = svc.Close() }()

	tmp := t.TempDir()
	docPath := filepath.Join(tmp, "doc.md")
	bridge := NewRenderBridge(svc, spanfs.NewDefaultFs(), NewSpanMDTheme(true, DefaultTypography()), 32)
	bridge.SetDocPath(docPath)

	pngBytes := makeSolidPNG(t, 4, 4, color.RGBA{R: 12, G: 200, B: 80, A: 255})
	upperPNGURI := "DATA:image/png;base64," + base64.StdEncoding.EncodeToString(pngBytes)
	srcPNG, err := bridge.LoadMarkdownImage(upperPNGURI)
	if err != nil {
		t.Fatalf("LoadMarkdownImage uppercase DATA: PNG failed: %v", err)
	}
	if w, h := ui.ImageSize(srcPNG); w <= 0 || h <= 0 {
		t.Fatalf("unexpected PNG ImageSize(%f, %f)", w, h)
	}

	svgRaw := `<svg xmlns="http://www.w3.org/2000/svg" width="16" height="16"><rect width="16" height="16" fill="currentColor"/></svg>`
	mixedSVGURI := "DaTa:IMAGE/SVG+XML;base64," + base64.StdEncoding.EncodeToString([]byte(svgRaw))
	srcSVG, err := bridge.LoadMarkdownImage(mixedSVGURI)
	if err != nil {
		t.Fatalf("LoadMarkdownImage mixed DaTa: SVG failed: %v", err)
	}
	if srcSVG == nil {
		t.Fatalf("expected non-nil SVG ImageSource")
	}
}

func TestBatch5_PR09_1_ReadModeSearchScrollsPreview(t *testing.T) {
	timer := time.AfterFunc(15*time.Second, func() {
		panic("DEADLOCK DETECTED: TestBatch5_PR09_1_ReadModeSearchScrollsPreview exceeded 15s")
	})
	defer timer.Stop()

	svc, err := render.NewEngineService()
	if err != nil {
		t.Fatalf("NewEngineService: %v", err)
	}
	defer func() { _ = svc.Close() }()

	buildDoc := func(paragraphs int, lineEnding string) string {
		var sb strings.Builder
		sb.WriteString("# Top Section" + lineEnding + lineEnding)
		sb.WriteString("Early match NEEDLE_BOTH here." + lineEnding + lineEnding)
		for i := 1; i <= paragraphs; i++ {
			sb.WriteString(fmt.Sprintf("Filler paragraph %02d with enough prose to advance the vertical scroll container well past one viewport.", i))
			sb.WriteString(lineEnding + lineEnding)
		}
		sb.WriteString("Bottom match NEEDLE_TAIL and NEEDLE_BOTH here." + lineEnding)
		return sb.String()
	}

	cases := []struct {
		name       string
		paragraphs int
		lineEnding string
	}{
		{"SmallDoc_CRLF", 35, "\r\n"},
		{"LargeDoc_Virtualized_LF", 85, "\n"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tmp := t.TempDir()
			p := filepath.Join(tmp, tc.name+".md")
			if err := os.WriteFile(p, []byte(buildDoc(tc.paragraphs, tc.lineEnding)), 0o644); err != nil {
				t.Fatalf("write doc: %v", err)
			}

			reg := automation.NewRegistry()
			model := NewWorkspaceModel(spanfs.NewDefaultFs(), svc, reg)
			defer model.StopWatching()
			if err := model.OpenPath(context.Background(), p); err != nil {
				t.Fatalf("OpenPath: %v", err)
			}

			shell := NewShell(model, nil)
			tt := ui.NewTesterWith(shell.Build, 960, 460, ui.TesterOptions{Dark: true})
			defer tt.Close()
			tt.Frame()

			if model.ReadScroll.Y() != 0 {
				t.Fatalf("expected initial ReadScroll.Y == 0, got %.2f", model.ReadScroll.Y())
			}

			model.UpdateSearchQuery("NEEDLE_TAIL")
			tt.Frame()
			tt.Frame()

			yTail := model.ReadScroll.Y()
			snap := reg.Snapshot()
			if yTail <= 0 || snap.ScrollOffsetY <= 0 {
				t.Fatalf("%s: expected Read search to scroll preview > 0, got ReadScroll.Y=%.2f ScrollOffsetY=%.2f",
					tc.name, yTail, snap.ScrollOffsetY)
			}

			// SearchNext / SearchPrev across top and bottom matches must update preview scroll accordingly.
			model.UpdateSearchQuery("NEEDLE_BOTH")
			tt.Frame()
			tt.Frame()
			yFirst := model.ReadScroll.Y()

			model.SearchNext()
			tt.Frame()
			tt.Frame()
			ySecond := model.ReadScroll.Y()
			if ySecond <= yFirst || ySecond <= 0 {
				t.Fatalf("%s: expected SearchNext to jump down to bottom match (yFirst=%.2f ySecond=%.2f)", tc.name, yFirst, ySecond)
			}

			model.SearchPrev()
			tt.Frame()
			tt.Frame()
			yBack := model.ReadScroll.Y()
			if yBack >= ySecond {
				t.Fatalf("%s: expected SearchPrev to scroll back toward first match (yBack=%.2f ySecond=%.2f)", tc.name, yBack, ySecond)
			}

			if len(tt.Untracked()) != 0 {
				t.Fatalf("unexpected untracked reads: %v", tt.Untracked())
			}
		})
	}
}

func TestBatch5_PR09_2_OutlineJumpScrollsUnderscoreAndEmDashHeadings(t *testing.T) {
	timer := time.AfterFunc(15*time.Second, func() {
		panic("DEADLOCK DETECTED: TestBatch5_PR09_2_OutlineJumpScrollsUnderscoreAndEmDashHeadings exceeded 15s")
	})
	defer timer.Stop()

	svc, err := render.NewEngineService()
	if err != nil {
		t.Fatalf("NewEngineService: %v", err)
	}
	defer func() { _ = svc.Close() }()

	var sb strings.Builder
	sb.WriteString("# Overview\n\n")
	for i := 1; i <= 28; i++ {
		sb.WriteString(fmt.Sprintf("Lead paragraph %02d for scrolling past the fold cleanly in Read mode.\n\n", i))
	}
	sb.WriteString("## editor.paste_image_b64\n\nBody A.\n\n")
	sb.WriteString("## Phase 1 — Setup\n\nBody B.\n\n")
	sb.WriteString("## A/B Testing - v2\n\nBody C.\n\n")
	sb.WriteString("## 中文_标题 — 末尾\n\nBody D.\n")

	tmp := t.TempDir()
	docPath := filepath.Join(tmp, "headings.md")
	if err := os.WriteFile(docPath, []byte(sb.String()), 0o644); err != nil {
		t.Fatalf("write headings.md: %v", err)
	}

	reg := automation.NewRegistry()
	model := NewWorkspaceModel(spanfs.NewDefaultFs(), svc, reg)
	defer model.StopWatching()
	if err := model.OpenPath(context.Background(), docPath); err != nil {
		t.Fatalf("OpenPath: %v", err)
	}

	shell := NewShell(model, nil)
	tt := ui.NewTesterWith(shell.Build, 960, 440, ui.TesterOptions{Dark: true})
	defer tt.Close()
	tt.Frame()

	mv := model.markdownView.Load()
	if mv == nil {
		t.Fatalf("expected non-nil mounted markdownView in Read mode")
	}

	outline := model.OutlineSig.Peek()
	if len(outline) != 5 {
		t.Fatalf("expected 5 outline headings, got %d: %+v", len(outline), outline)
	}
	for idx := 1; idx < len(outline); idx++ {
		h := outline[idx]
		model.ReadScroll.ScrollTo(0, 0)
		tt.Frame()

		if !mv.ScrollToAnchor(h.AnchorID) {
			t.Fatalf("heading %d (%q): mv.ScrollToAnchor(%q) returned false", idx, h.Title, h.AnchorID)
		}

		model.ReadScroll.ScrollTo(0, 0)
		tt.Frame()
		if err := model.OutlineJump(idx); err != nil {
			t.Fatalf("OutlineJump(%d) failed: %v", idx, err)
		}
		tt.Frame()
		tt.Frame()
		if y := model.ReadScroll.Y(); y <= 0 {
			t.Fatalf("OutlineJump(%d) (%q anchor=%q) left ReadScroll.Y=%.2f, want > 0", idx, h.Title, h.AnchorID, y)
		}
	}
}

func TestBatch5_PR09_3_WatchCoordinatorWatchesExternalFileOutsideWorkspaceRoot(t *testing.T) {
	timer := time.AfterFunc(15*time.Second, func() {
		panic("DEADLOCK DETECTED: TestBatch5_PR09_3_WatchCoordinatorWatchesExternalFileOutsideWorkspaceRoot exceeded 15s")
	})
	defer timer.Stop()

	svc, err := render.NewEngineService()
	if err != nil {
		t.Fatalf("NewEngineService: %v", err)
	}
	defer func() { _ = svc.Close() }()

	rootA := t.TempDir()
	extDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(rootA, "README.md"), []byte("# Workspace A\n"), 0o644); err != nil {
		t.Fatalf("write rootA README.md: %v", err)
	}
	otherPath := filepath.Join(extDir, "other.md")
	if err := os.WriteFile(otherPath, []byte("# External Initial\n\nline one\n"), 0o644); err != nil {
		t.Fatalf("write other.md: %v", err)
	}

	reg := automation.NewRegistry()
	model := NewWorkspaceModel(spanfs.NewDefaultFs(), svc, reg)
	defer model.StopWatching()

	mainQ := make(chan func(), 128)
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
	if err := model.OpenPath(ctx, rootA); err != nil {
		t.Fatalf("OpenPath rootA: %v", err)
	}
	if err := model.OpenPath(ctx, otherPath); err != nil {
		t.Fatalf("OpenPath other.md: %v", err)
	}

	shell := NewShell(model, nil)
	tt := ui.NewTesterWith(shell.Build, 960, 640, ui.TesterOptions{Dark: true})
	defer tt.Close()
	tt.Frame()

	// Allow watcher initialization to settle before external modifications.
	time.Sleep(150 * time.Millisecond)
	drainMain()
	tt.Frame()

	// 1. Clean external file outside workspaceRoot MUST hot-reload on disk change.
	if err := os.WriteFile(otherPath, []byte("# External Reloaded\n\nline two\n"), 0o644); err != nil {
		t.Fatalf("external overwrite other.md: %v", err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		drainMain()
		tt.Advance(25 * time.Millisecond)
		tt.Frame()
		if strings.Contains(model.ContentSig.Peek(), "# External Reloaded") {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !strings.Contains(model.ContentSig.Peek(), "# External Reloaded") {
		t.Fatalf("expected external file outside workspaceRoot to hot-reload, got %q", model.ContentSig.Peek())
	}
	if sess := model.ActiveSession(); sess == nil || sess.Dirty {
		t.Fatalf("expected clean reloaded external session, sess=%+v", sess)
	}

	// 2. Dirty external file MUST surface unsaved conflict warning without losing local edit.
	model.SetMode(doc.ModeSource)
	sess := model.ActiveSession()
	if sess == nil || !sess.ApplyEdit(len(sess.SerializedString()), len(sess.SerializedString()), "local unsaved edit\n") {
		t.Fatalf("failed to dirty external session")
	}
	model.SyncFromEditor()
	tt.Frame()

	if err := os.WriteFile(otherPath, []byte("# External Clobber Attempt\n"), 0o644); err != nil {
		t.Fatalf("external overwrite dirty other.md: %v", err)
	}
	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		drainMain()
		tt.Advance(25 * time.Millisecond)
		tt.Frame()
		if strings.Contains(model.ErrorSig.Peek(), "unsaved changes") {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !strings.Contains(model.ErrorSig.Peek(), "unsaved changes") {
		t.Fatalf("expected unsaved conflict error on external dirty file, got %q", model.ErrorSig.Peek())
	}
	if !strings.Contains(sess.SerializedString(), "local unsaved edit") {
		t.Fatalf("dirty local edit lost after external write: %q", sess.SerializedString())
	}

	// 3. Open folder rootA must STILL watch directory changes (sidebar tree refresh).
	if err := os.WriteFile(filepath.Join(rootA, "added.md"), []byte("# Added\n"), 0o644); err != nil {
		t.Fatalf("write rootA/added.md: %v", err)
	}
	foundAdded := false
	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		drainMain()
		tt.Advance(25 * time.Millisecond)
		tt.Frame()
		for _, row := range model.TreeSig.Peek() {
			if row.Name == "added.md" {
				foundAdded = true
				break
			}
		}
		if foundAdded {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !foundAdded {
		t.Fatalf("expected workspaceRoot watch to refresh TreeSig with added.md, rows=%+v", model.TreeSig.Peek())
	}
}

func TestBatch5_PR09_4_CloseSearchRestoresEditorFocus(t *testing.T) {
	timer := time.AfterFunc(15*time.Second, func() {
		panic("DEADLOCK DETECTED: TestBatch5_PR09_4_CloseSearchRestoresEditorFocus exceeded 15s")
	})
	defer timer.Stop()

	svc, err := render.NewEngineService()
	if err != nil {
		t.Fatalf("NewEngineService: %v", err)
	}
	defer func() { _ = svc.Close() }()

	tmp := t.TempDir()
	docPath := filepath.Join(tmp, "focus.md")
	initial := "# Focus\n\nAlpha beta\n"
	if err := os.WriteFile(docPath, []byte(initial), 0o644); err != nil {
		t.Fatalf("write focus.md: %v", err)
	}

	for _, mode := range []doc.EditorMode{doc.ModeSource, doc.ModeSplit, doc.ModeLivePreview} {
		t.Run(mode.String(), func(t *testing.T) {
			reg := automation.NewRegistry()
			model := NewWorkspaceModel(spanfs.NewDefaultFs(), svc, reg)
			defer model.StopWatching()
			if err := model.OpenPath(context.Background(), docPath); err != nil {
				t.Fatalf("OpenPath: %v", err)
			}
			model.SetMode(mode)

			shell := NewShell(model, nil)
			tt := ui.NewTesterWith(shell.Build, 1024, 680, ui.TesterOptions{Dark: true})
			defer tt.Close()
			tt.Frame()

			// Open Search -> type query -> press Esc to close SearchBar -> type into document.
			tt.Key(ui.Cmd, ui.KeyF)
			tt.Frame()
			if !model.SearchOpenSig.Peek() {
				t.Fatalf("expected SearchOpenSig true after Ctrl+F")
			}
			tt.Type("Alpha")
			tt.Frame()
			tt.Key(0, ui.KeyEscape)
			tt.Frame()
			if model.SearchOpenSig.Peek() {
				t.Fatalf("expected SearchOpenSig false after Esc")
			}

			tt.Type("ZZZ")
			tt.Frame()
			got := model.ActiveSession().SerializedString()
			if !strings.Contains(got, "ZZZ") {
				t.Fatalf("%s mode: expected typing after Ctrl+F -> Esc to reach active editor, content=%q", mode.String(), got)
			}
		})
	}

	// Read mode: Ctrl+F -> Esc returns focus to root so global Ctrl+2 shortcut works.
	reg := automation.NewRegistry()
	model := NewWorkspaceModel(spanfs.NewDefaultFs(), svc, reg)
	defer model.StopWatching()
	if err := model.OpenPath(context.Background(), docPath); err != nil {
		t.Fatalf("OpenPath Read: %v", err)
	}
	shell := NewShell(model, nil)
	tt := ui.NewTesterWith(shell.Build, 1024, 680, ui.TesterOptions{Dark: true})
	defer tt.Close()
	tt.Frame()

	tt.Key(ui.Cmd, ui.KeyF)
	tt.Frame()
	tt.Type("Alpha")
	tt.Frame()
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if model.SearchOpenSig.Peek() {
		t.Fatalf("expected SearchOpenSig false in Read mode")
	}
	tt.Key(ui.Cmd, ui.Key2)
	tt.Frame()
	if model.Mode() != doc.ModeSource {
		t.Fatalf("expected Ctrl+2 after Read mode CloseSearch to switch to Source, got %v", model.Mode())
	}
}

func TestBatch5_PR09_5_CloseInactiveTabPreservesActiveScroll(t *testing.T) {
	timer := time.AfterFunc(15*time.Second, func() {
		panic("DEADLOCK DETECTED: TestBatch5_PR09_5_CloseInactiveTabPreservesActiveScroll exceeded 15s")
	})
	defer timer.Stop()

	svc, err := render.NewEngineService()
	if err != nil {
		t.Fatalf("NewEngineService: %v", err)
	}
	defer func() { _ = svc.Close() }()

	tallBody := func(title string) string {
		var sb strings.Builder
		sb.WriteString("# " + title + "\n\n")
		for i := 1; i <= 45; i++ {
			sb.WriteString(fmt.Sprintf("%s paragraph %02d filler text for tall scroll range.\n\n", title, i))
		}
		return sb.String()
	}

	tmp := t.TempDir()
	pathA := filepath.Join(tmp, "a.md")
	pathB := filepath.Join(tmp, "b.md")
	pathC := filepath.Join(tmp, "c.md")
	for p, body := range map[string]string{
		pathA: tallBody("Doc A"),
		pathB: tallBody("Doc B"),
		pathC: tallBody("Doc C"),
	} {
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatalf("write %s: %v", p, err)
		}
	}

	reg := automation.NewRegistry()
	model := NewWorkspaceModel(spanfs.NewDefaultFs(), svc, reg)
	defer model.StopWatching()

	ctx := context.Background()
	if err := model.OpenPath(ctx, pathA); err != nil {
		t.Fatalf("OpenPath a.md: %v", err)
	}
	if err := model.OpenPath(ctx, pathB); err != nil {
		t.Fatalf("OpenPath b.md: %v", err)
	}

	shell := NewShell(model, nil)
	tt := ui.NewTesterWith(shell.Build, 960, 440, ui.TesterOptions{Dark: true})
	defer tt.Close()
	tt.Frame()

	// Scroll active tab b.md down to y=300.
	model.ReadScroll.ScrollTo(0, 300)
	tt.Frame()
	yBefore := model.ReadScroll.Y()
	if yBefore < 200 {
		t.Fatalf("expected active scroll >= 200 before closing inactive tab, got %.2f", yBefore)
	}

	// Closing inactive tab a.md (index 0) MUST preserve active tab b.md scroll.
	if !model.CloseTabIndex(0) {
		t.Fatalf("CloseTabIndex(0) returned false")
	}
	tt.Frame()
	if !strings.HasSuffix(model.DocPathSig.Peek(), "b.md") {
		t.Fatalf("expected active doc to remain b.md, got %q", model.DocPathSig.Peek())
	}
	yAfter := model.ReadScroll.Y()
	if yAfter < 200 || yAfter != yBefore {
		t.Fatalf("closing inactive tab disturbed active ReadScroll.Y: before=%.2f after=%.2f", yBefore, yAfter)
	}

	// Opening c.md, scrolling down, and closing the ACTIVE tab c.md MUST reset scroll to 0.
	if err := model.OpenPath(ctx, pathC); err != nil {
		t.Fatalf("OpenPath c.md: %v", err)
	}
	tt.Frame()
	model.ReadScroll.ScrollTo(0, 280)
	tt.Frame()
	if model.ReadScroll.Y() < 200 {
		t.Fatalf("expected c.md scroll >= 200, got %.2f", model.ReadScroll.Y())
	}
	if !model.CloseActiveTab() {
		t.Fatalf("CloseActiveTab returned false")
	}
	tt.Frame()
	if model.ReadScroll.Y() != 0 {
		t.Fatalf("expected closing active tab to reset ReadScroll.Y to 0, got %.2f", model.ReadScroll.Y())
	}
}
