package ui

import (
	"context"
	"fmt"
	"image/color"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"spanmd/internal/automation"
	"spanmd/internal/doc"
	spanfs "spanmd/internal/fs"
	"spanmd/internal/render"
)

func TestBatch6_PR10_2_VirtualizedReadAndSplitResolveReferenceLinks(t *testing.T) {
	timer := time.AfterFunc(15*time.Second, func() {
		panic("DEADLOCK DETECTED: TestBatch6_PR10_2_VirtualizedReadAndSplitResolveReferenceLinks exceeded 15s")
	})
	defer timer.Stop()

	svc, err := render.NewEngineService()
	if err != nil {
		t.Fatalf("NewEngineService: %v", err)
	}
	defer func() { _ = svc.Close() }()

	var sb strings.Builder
	sb.WriteString("# Ref Links Doc\n\n")
	sb.WriteString("Top paragraph with [Click me][target] link.\n\n")
	sb.WriteString("```markdown\n[fake]: https://ignored.invalid\n```\n\n")
	for i := 1; i <= 70; i++ {
		fmt.Fprintf(&sb, "Filler paragraph %02d for crossing 64-block virtualization threshold.\n\n", i)
	}
	sb.WriteString("[target]: https://example.com \"Example Title\"\n")

	tmp := t.TempDir()
	docPath := filepath.Join(tmp, "refs.md")
	if err := os.WriteFile(docPath, []byte(sb.String()), 0o644); err != nil {
		t.Fatalf("write refs.md: %v", err)
	}

	for _, mode := range []doc.EditorMode{doc.ModeRead, doc.ModeSplit} {
		t.Run(mode.String(), func(t *testing.T) {
			reg := automation.NewRegistry()
			model := NewWorkspaceModel(spanfs.NewDefaultFs(), svc, reg)
			defer model.StopWatching()
			if err := model.OpenPath(context.Background(), docPath); err != nil {
				t.Fatalf("OpenPath: %v", err)
			}
			model.SetMode(mode)
			if sess := model.ActiveSession(); sess == nil || sess.BlockCount() <= splitPerBlockThreshold {
				t.Fatalf("expected > %d blocks, got %+v", splitPerBlockThreshold, sess)
			}

			shell := NewShell(model, nil)
			tt := ui.NewTesterWith(shell.Build, 1024, 680, ui.TesterOptions{Dark: true})
			defer tt.Close()
			tt.Frame()
			tt.Frame()

			joined := strings.Join(tt.Texts(), "\n")
			if strings.Contains(joined, "[Click me][target]") {
				t.Fatalf("%s mode: unresolved raw reference syntax rendered instead of link label:\n%s", mode.String(), joined)
			}
			if !strings.Contains(joined, "Click me") {
				t.Fatalf("%s mode: expected resolved link text \"Click me\", got:\n%s", mode.String(), joined)
			}
		})
	}
}

func TestBatch6_PR10_3_SaveCurrentPlusImmediateTypingNoSpuriousConflict(t *testing.T) {
	timer := time.AfterFunc(15*time.Second, func() {
		panic("DEADLOCK DETECTED: TestBatch6_PR10_3_SaveCurrentPlusImmediateTypingNoSpuriousConflict exceeded 15s")
	})
	defer timer.Stop()

	svc, err := render.NewEngineService()
	if err != nil {
		t.Fatalf("NewEngineService: %v", err)
	}
	defer func() { _ = svc.Close() }()

	tmp := t.TempDir()
	docPath := filepath.Join(tmp, "save_type.md")
	if err := os.WriteFile(docPath, []byte("# Initial\n\nbody\n"), 0o644); err != nil {
		t.Fatalf("write save_type.md: %v", err)
	}

	reg := automation.NewRegistry()
	model := NewWorkspaceModel(spanfs.NewDefaultFs(), svc, reg)
	defer model.StopWatching()
	drainMain := attachTesterMainQueue(model)

	ctx := context.Background()
	if err := model.OpenPath(ctx, docPath); err != nil {
		t.Fatalf("OpenPath: %v", err)
	}
	model.SetMode(doc.ModeSource)

	shell := NewShell(model, nil)
	tt := ui.NewTesterWith(shell.Build, 960, 640, ui.TesterOptions{Dark: true})
	defer tt.Close()
	tt.Frame()

	// Let initial watch settle.
	time.Sleep(150 * time.Millisecond)
	drainMain()
	tt.Frame()

	// Edit -> SaveCurrent -> IMMEDIATELY type again while fsnotify event for own write is in flight.
	sess := model.ActiveSession()
	if sess == nil || !sess.ApplyEdit(len(sess.SerializedString()), len(sess.SerializedString()), "saved line\n") {
		t.Fatalf("ApplyEdit before SaveCurrent failed")
	}
	model.SyncFromEditor()
	if err := model.SaveCurrent(ctx); err != nil {
		t.Fatalf("SaveCurrent: %v", err)
	}
	// Immediately append more unsaved text before watcher event arrives.
	if !sess.ApplyEdit(len(sess.SerializedString()), len(sess.SerializedString()), "extra typing\n") {
		t.Fatalf("ApplyEdit immediate typing failed")
	}
	model.SyncFromEditor()

	for i := 0; i < 16; i++ {
		time.Sleep(25 * time.Millisecond)
		drainMain()
		tt.Advance(25 * time.Millisecond)
		tt.Frame()
		if model.ErrorSig.Peek() != "" {
			t.Fatalf("spurious conflict error after own SaveCurrent + immediate typing: %q", model.ErrorSig.Peek())
		}
	}
	if !sess.Dirty || !strings.Contains(sess.SerializedString(), "extra typing") {
		t.Fatalf("expected Dirty=true keeping extra typing, dirty=%v content=%q", sess.Dirty, sess.SerializedString())
	}

	// Real external write on disk MUST still raise the dirty conflict warning.
	if err := os.WriteFile(docPath, []byte("# Truly External Modification\n"), 0o644); err != nil {
		t.Fatalf("external overwrite: %v", err)
	}
	deadline := time.Now().Add(3 * time.Second)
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
		t.Fatalf("expected real external write to trigger conflict warning, got %q", model.ErrorSig.Peek())
	}
	if !strings.Contains(sess.SerializedString(), "extra typing") {
		t.Fatalf("real conflict overwrote local edits: %q", sess.SerializedString())
	}
}

func TestBatch6_PR10_4_SplitPaneBidirectionalScrollSync(t *testing.T) {
	timer := time.AfterFunc(15*time.Second, func() {
		panic("DEADLOCK DETECTED: TestBatch6_PR10_4_SplitPaneBidirectionalScrollSync exceeded 15s")
	})
	defer timer.Stop()

	svc, err := render.NewEngineService()
	if err != nil {
		t.Fatalf("NewEngineService: %v", err)
	}
	defer func() { _ = svc.Close() }()

	reg := automation.NewRegistry()
	model := NewWorkspaceModel(spanfs.NewDefaultFs(), svc, reg)
	defer model.StopWatching()

	var sb strings.Builder
	for i := 0; i < 28; i++ {
		fmt.Fprintf(&sb, "## Section %02d\n\nTall split scroll body paragraph %02d line one.\nTall split scroll body paragraph %02d line two.\nTall split scroll body paragraph %02d line three.\n\n", i, i, i, i)
	}
	model.ApplyLoadedDocument(LoadedDocument{
		Path:       "/virtual/split-scroll.md",
		RawContent: sb.String(),
		Ending:     spanfs.LineEndingLF,
	})
	model.SetMode(doc.ModeSplit)

	sess := model.ActiveSession()
	if sess == nil || sess.BlockCount() > splitPerBlockThreshold {
		t.Fatalf("expected <= %d blocks for non-virtualized Split test, got %d", splitPerBlockThreshold, sess.BlockCount())
	}

	tt := mountSplitTester(t, model, 1000, 420)
	tt.Frame()

	// 1. Source -> Preview: ActivateBlock near bottom must scroll ReadScroll.Y > 100.
	if err := model.ActivateBlock(52); err != nil {
		t.Fatalf("ActivateBlock(52): %v", err)
	}
	tt.Frame()
	tt.Frame()
	tt.Frame()

	if y := model.ReadScroll.Y(); y <= 100 {
		t.Fatalf("Source ActivateBlock(52) did not scroll <=64 Split preview: ReadScroll.Y=%.2f", y)
	}
	if sy := sess.State.ScrollY(); sy <= 50 {
		t.Fatalf("expected Source ScrollY > 50 at block 52, got %.2f", sy)
	}

	// 2. Preview -> Source: scrolling Preview to 0 must bring Source ScrollY back near 0.
	model.ReadScroll.ScrollTo(0, 0)
	tt.Frame()
	tt.Frame()
	tt.Frame()
	if sy := sess.State.ScrollY(); sy >= 50 {
		t.Fatalf("scrolling Split Preview to top did not sync Source back up: Source.ScrollY=%.2f ReadScroll.Y=%.2f", sy, model.ReadScroll.Y())
	}

	// 3. Preview -> Source downward: scrolling Preview to bottom must scroll Source down.
	maxPY := model.ReadScroll.MaxY()
	if maxPY <= 100 {
		t.Fatalf("expected Preview MaxY > 100, got %.2f", maxPY)
	}
	model.ReadScroll.ScrollTo(0, maxPY)
	tt.Frame()
	tt.Frame()
	tt.Frame()
	if sy := sess.State.ScrollY(); sy <= 100 {
		t.Fatalf("scrolling Split Preview down did not scroll Source down: Source.ScrollY=%.2f", sy)
	}

	// 4. Source -> Preview via manual SetScrollY back to top.
	sess.State.SetScrollY(0)
	tt.Frame()
	tt.Frame()
	tt.Frame()
	if y := model.ReadScroll.Y(); y >= 50 {
		t.Fatalf("scrolling Source to top via SetScrollY(0) did not sync Preview back up: ReadScroll.Y=%.2f", y)
	}

	if len(tt.Untracked()) != 0 || len(tt.OwnedWrites()) != 0 || len(tt.StaticEffects()) != 0 {
		t.Fatalf("reactive violations untracked=%v owned=%v static=%v",
			tt.Untracked(), tt.OwnedWrites(), tt.StaticEffects())
	}
}

func TestBatch6_PR10_5_Crossing64BlocksDynamicallyTogglesVirtualization(t *testing.T) {
	timer := time.AfterFunc(15*time.Second, func() {
		panic("DEADLOCK DETECTED: TestBatch6_PR10_5_Crossing64BlocksDynamicallyTogglesVirtualization exceeded 15s")
	})
	defer timer.Stop()

	svc, err := render.NewEngineService()
	if err != nil {
		t.Fatalf("NewEngineService: %v", err)
	}
	defer func() { _ = svc.Close() }()

	buildParas := func(n int) string {
		var sb strings.Builder
		for i := 1; i <= n; i++ {
			fmt.Fprintf(&sb, "Paragraph %02d content line.\n\n", i)
		}
		return sb.String()
	}

	tmp := t.TempDir()
	docPath := filepath.Join(tmp, "grow.md")
	if err := os.WriteFile(docPath, []byte(buildParas(50)), 0o644); err != nil {
		t.Fatalf("write grow.md: %v", err)
	}

	reg := automation.NewRegistry()
	model := NewWorkspaceModel(spanfs.NewDefaultFs(), svc, reg)
	defer model.StopWatching()
	if err := model.OpenPath(context.Background(), docPath); err != nil {
		t.Fatalf("OpenPath: %v", err)
	}

	shell := NewShell(model, nil)
	tt := ui.NewTesterWith(shell.Build, 960, 600, ui.TesterOptions{Dark: true})
	defer tt.Close()
	tt.Frame()

	// Starts <= 64 blocks: ReadPane mounts unvirtualized markdownView.
	if model.markdownView.Load() == nil {
		t.Fatalf("expected unvirtualized markdownView for <=64 blocks")
	}

	// Grow beyond 64 blocks via Session edit -> MUST flip ReadPane to virtualized ui.List (markdownView == nil).
	sess := model.ActiveSession()
	extra := buildParas(25)
	if !sess.ApplyEdit(sess.Buffer.Len(), sess.Buffer.Len(), extra) {
		t.Fatalf("ApplyEdit grow failed")
	}
	model.SyncFromEditor()
	tt.Frame()
	tt.Frame()

	if sess.BlockCount() <= splitPerBlockThreshold {
		t.Fatalf("expected BlockCount > %d after growth, got %d", splitPerBlockThreshold, sess.BlockCount())
	}
	if mv := model.markdownView.Load(); mv != nil {
		t.Fatalf("ReadPane stayed unvirtualized after crossing >64 blocks (markdownView=%p != nil)", mv)
	}

	// Undo back <= 64 blocks -> MUST flip ReadPane back to unvirtualized markdownView (!= nil).
	if !sess.Undo() {
		t.Fatalf("expected Undo to shrink back <=64 blocks")
	}
	model.SyncFromEditor()
	tt.Frame()
	tt.Frame()
	if mv := model.markdownView.Load(); mv == nil {
		t.Fatalf("expected ReadPane to switch back to unvirtualized markdownView when <=64 blocks")
	}
}

func TestBatch6_PR10_6_SearchBarShortcutsDoNotMutateDocument(t *testing.T) {
	timer := time.AfterFunc(15*time.Second, func() {
		panic("DEADLOCK DETECTED: TestBatch6_PR10_6_SearchBarShortcutsDoNotMutateDocument exceeded 15s")
	})
	defer timer.Stop()

	svc, err := render.NewEngineService()
	if err != nil {
		t.Fatalf("NewEngineService: %v", err)
	}
	defer func() { _ = svc.Close() }()

	tmp := t.TempDir()
	docPath := filepath.Join(tmp, "focus_guard.md")
	initial := "# Focus\n\nAlpha beta\n"
	if err := os.WriteFile(docPath, []byte(initial), 0o644); err != nil {
		t.Fatalf("write focus_guard.md: %v", err)
	}

	reg := automation.NewRegistry()
	model := NewWorkspaceModel(spanfs.NewDefaultFs(), svc, reg)
	defer model.StopWatching()
	if err := model.OpenPath(context.Background(), docPath); err != nil {
		t.Fatalf("OpenPath: %v", err)
	}
	model.SetMode(doc.ModeSource)

	shell := NewShell(model, nil)
	tt := ui.NewTesterWith(shell.Build, 1024, 680, ui.TesterOptions{Dark: true})
	defer tt.Close()
	tt.Frame()

	alphaStart := strings.Index(initial, "Alpha")
	model.SelectByteRange(alphaStart, alphaStart+len("Alpha"))
	tt.Frame()

	// Open SearchBar -> search.input now owns focus.
	tt.Key(ui.Cmd, ui.KeyF)
	tt.Frame()
	if !model.SearchOpenSig.Peek() {
		t.Fatalf("expected SearchOpenSig true after Ctrl+F")
	}

	for _, key := range []ui.Key{ui.KeyB, ui.KeyI, ui.KeyE, ui.KeyZ, ui.KeyY, ui.KeyX} {
		tt.Key(ui.Cmd, key)
		tt.Frame()
		if got := model.ActiveSession().SerializedString(); got != initial {
			t.Fatalf("Cmd+%v while SearchBar focused mutated document to %q", key, got)
		}
		if model.ActiveSession().Dirty {
			t.Fatalf("Cmd+%v while SearchBar focused set Dirty=true", key)
		}
	}

	// Closing SearchBar restores editor focus, after which Ctrl+B MUST bold selection cleanly.
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	model.SelectByteRange(alphaStart, alphaStart+len("Alpha"))
	tt.Frame()
	tt.Key(ui.Cmd, ui.KeyB)
	tt.Frame()
	if !strings.Contains(model.ActiveSession().SerializedString(), "**Alpha**") {
		t.Fatalf("expected Ctrl+B after returning focus to editor to bold Alpha, got %q", model.ActiveSession().SerializedString())
	}
}

func TestBatch6_PR11_1_AsyncImagePasteUsesInvocationSelection(t *testing.T) {
	timer := time.AfterFunc(15*time.Second, func() {
		panic("DEADLOCK DETECTED: TestBatch6_PR11_1_AsyncImagePasteUsesInvocationSelection exceeded 15s")
	})
	defer timer.Stop()

	svc, err := render.NewEngineService()
	if err != nil {
		t.Fatalf("NewEngineService: %v", err)
	}
	defer func() { _ = svc.Close() }()

	tmp := t.TempDir()
	docPath := filepath.Join(tmp, "async_paste.md")
	initial := "Line A\n\nLine B OLD_IMG end\n"
	if err := os.WriteFile(docPath, []byte(initial), 0o644); err != nil {
		t.Fatalf("write doc: %v", err)
	}

	reg := automation.NewRegistry()
	model := NewWorkspaceModel(spanfs.NewDefaultFs(), svc, reg)
	defer model.StopWatching()
	if err := model.OpenPath(context.Background(), docPath); err != nil {
		t.Fatalf("OpenPath: %v", err)
	}
	model.SetMode(doc.ModeSource)

	shell := NewShell(model, nil)
	tt := ui.NewTesterWith(shell.Build, 960, 640, ui.TesterOptions{Dark: true})
	defer tt.Close()
	tt.Frame()

	// Case 1: invocation caret at end of "Line A"; user moves caret to end of document while PNG writes.
	lineAEnd := len("Line A")
	model.SetCursorByte(lineAEnd)
	target, err := model.PreparePasteImage()
	if err != nil {
		t.Fatalf("PreparePasteImage: %v", err)
	}

	// Move caret away while save is in flight.
	model.SetCursorByte(model.ActiveSession().Buffer.Len())

	res, err := model.CompletePasteImage(target, filepath.Join(tmp, "assets", "p1.png"), "./assets/p1.png", nil)
	if err != nil {
		t.Fatalf("CompletePasteImage: %v", err)
	}
	if !res.Changed {
		t.Fatalf("expected CompletePasteImage Changed=true")
	}
	got := model.ActiveSession().SerializedString()
	idxImg := strings.Index(got, "./assets/p1.png")
	idxLineB := strings.Index(got, "Line B")
	if idxImg < 0 || idxImg > idxLineB {
		t.Fatalf("async image paste landed at moved caret instead of invocation caret (idxImg=%d idxLineB=%d): %q", idxImg, idxLineB, got)
	}

	// Case 2: non-empty invocation selection "OLD_IMG" replaced even after moving cursor away.
	cur := model.ActiveSession().SerializedString()
	oldStart := strings.Index(cur, "OLD_IMG")
	oldEnd := oldStart + len("OLD_IMG")
	model.SelectByteRange(oldStart, oldEnd)
	target2, err := model.PreparePasteImage()
	if err != nil {
		t.Fatalf("PreparePasteImage 2: %v", err)
	}
	model.SetCursorByte(0)
	if _, err := model.CompletePasteImage(target2, filepath.Join(tmp, "assets", "p2.png"), "./assets/p2.png", nil); err != nil {
		t.Fatalf("CompletePasteImage 2: %v", err)
	}
	got2 := model.ActiveSession().SerializedString()
	if strings.Contains(got2, "OLD_IMG") || !strings.Contains(got2, "./assets/p2.png") {
		t.Fatalf("expected invocation selection OLD_IMG to be replaced by p2.png, got %q", got2)
	}
}

func TestBatch6_PR11_2_FormatPastedImageOnBlankLineBeforeParagraph(t *testing.T) {
	// 1. Direct unit checks across blank-line-before-paragraph scenarios.
	inserted := FormatPastedImageMarkdown("Para 1\n\n", "\nPara 2\n", "./assets/p.png")
	fullDoc := "Para 1\n\n" + inserted + "\nPara 2\n"
	wantDoc := "Para 1\n\n![](./assets/p.png)\n\nPara 2\n"
	if fullDoc != wantDoc {
		t.Fatalf("FormatPastedImageMarkdown blank-line-before-para = %q (full=%q), want full=%q", inserted, fullDoc, wantDoc)
	}
	if got := FormatPastedImageMarkdown("Para 1\n\n", "\n\nPara 2\n", "./assets/p.png"); got != "![](./assets/p.png)" {
		t.Fatalf("already-separated para should not add extra newlines, got %q", got)
	}
	if got := FormatPastedImageMarkdown("Para 1\n\n", "\n![](./assets/other.png)\n", "./assets/p.png"); got != "![](./assets/p.png)" {
		t.Fatalf("adjacent image line should stay grouped without blank line, got %q", got)
	}

	// 2. End-to-end Split & LivePreview pixel verification when pasting on blank line before "Para 2".
	svc, err := render.NewEngineService()
	if err != nil {
		t.Fatalf("NewEngineService: %v", err)
	}
	defer func() { _ = svc.Close() }()

	tmp := t.TempDir()
	docPath := filepath.Join(tmp, "blank_line_paste.md")
	initMD := "Para 1\n\n\nPara 2\n"
	if err := os.WriteFile(docPath, []byte(initMD), 0o644); err != nil {
		t.Fatalf("write doc: %v", err)
	}
	tealPNG := makeClipboardTestPNG(120, 48, color.NRGBA{R: 35, G: 195, B: 175, A: 255})

	for _, mode := range []doc.EditorMode{doc.ModeSplit, doc.ModeLivePreview} {
		t.Run(mode.String(), func(t *testing.T) {
			if err := os.WriteFile(docPath, []byte(initMD), 0o644); err != nil {
				t.Fatalf("reset doc: %v", err)
			}
			reg := automation.NewRegistry()
			model := NewWorkspaceModel(spanfs.NewDefaultFs(), svc, reg)
			drainMain := attachTesterMainQueue(model)
			defer model.StopWatching()

			if err := model.OpenPath(context.Background(), docPath); err != nil {
				t.Fatalf("OpenPath: %v", err)
			}
			model.SetMode(mode)
			model.SetCursorByte(len("Para 1\n\n"))

			shell := NewShell(model, nil)
			tt := ui.NewTesterWith(shell.Build, 1024, 720, ui.TesterOptions{Dark: true})
			defer func() {
				model.StopWatching()
				drainMain()
				tt.Close()
			}()
			tt.Frame()

			if _, err := model.PasteImageBytes(context.Background(), tealPNG); err != nil {
				t.Fatalf("PasteImageBytes: %v", err)
			}
			tt.Frame()
			tt.Frame()
			tealPx := waitForTealPixels(tt, drainMain, 200, 3*time.Second)
			if tealPx < 200 {
				t.Fatalf("%s mode: expected >=200 teal pixels when pasting on blank line before Para 2, got %d (content=%q)",
					mode.String(), tealPx, model.ContentSig.Peek())
			}
		})
	}
}

type blockingReadFs struct {
	spanfs.WorkspaceFs
	mu        sync.Mutex
	gatePath  string
	startedCh chan struct{}
	releaseCh chan struct{}
	onceStart sync.Once
}

func (f *blockingReadFs) setGate(targetPath string) (started <-chan struct{}, release func()) {
	f.mu.Lock()
	f.gatePath = filepath.Clean(targetPath)
	sCh := make(chan struct{})
	rCh := make(chan struct{})
	f.startedCh = sCh
	f.releaseCh = rCh
	f.onceStart = sync.Once{}
	f.mu.Unlock()
	return sCh, func() { close(rCh) }
}

func (f *blockingReadFs) ReadBytes(ctx context.Context, path string) ([]byte, error) {
	f.mu.Lock()
	gp := f.gatePath
	sCh := f.startedCh
	rCh := f.releaseCh
	clean := filepath.Clean(path)
	match := gp != "" && clean == gp
	if match {
		f.gatePath = ""
	}
	f.mu.Unlock()
	data, err := f.WorkspaceFs.ReadBytes(ctx, path)
	if match && rCh != nil {
		if sCh != nil {
			f.onceStart.Do(func() { close(sCh) })
		}
		<-rCh
	}
	return data, err
}

func countOrangePixelsBatch6(tt *ui.Tester) int {
	img := tt.Image()
	if img == nil {
		return 0
	}
	b := img.Bounds()
	n := 0
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			c := img.RGBAAt(x, y)
			if c.R > 180 && c.G > 80 && c.G < 180 && c.B < 80 {
				n++
			}
		}
	}
	return n
}

func countBluePixelsBatch6(tt *ui.Tester) int {
	img := tt.Image()
	if img == nil {
		return 0
	}
	b := img.Bounds()
	n := 0
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			c := img.RGBAAt(x, y)
			if c.B > 180 && c.R < 90 && int(c.B)-int(c.R) > 100 {
				n++
			}
		}
	}
	return n
}

func TestBatch6_PR11_3_BuildImageBlockNoCrossTabPoisonAndInvalidatesOnAssetEdit(t *testing.T) {
	timer := time.AfterFunc(15*time.Second, func() {
		panic("DEADLOCK DETECTED: TestBatch6_PR11_3_BuildImageBlockNoCrossTabPoisonAndInvalidatesOnAssetEdit exceeded 15s")
	})
	defer timer.Stop()

	svc, err := render.NewEngineService()
	if err != nil {
		t.Fatalf("NewEngineService: %v", err)
	}
	defer func() { _ = svc.Close() }()

	tmp := t.TempDir()
	dirA := filepath.Join(tmp, "dirA")
	dirB := filepath.Join(tmp, "dirB")
	for _, d := range []string{filepath.Join(dirA, "assets"), filepath.Join(dirB, "assets")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
	}
	docA := filepath.Join(dirA, "a.md")
	docB := filepath.Join(dirB, "b.md")
	figA := filepath.Join(dirA, "assets", "fig.png")
	figB := filepath.Join(dirB, "assets", "fig.png")
	bluePNG := makeSolidPNG(t, 48, 36, color.RGBA{R: 25, G: 90, B: 235, A: 255})
	orangePNG := makeSolidPNG(t, 90, 30, color.RGBA{R: 235, G: 120, B: 25, A: 255})
	if err := os.WriteFile(figA, bluePNG, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(figB, orangePNG, 0o644); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(docA, []byte("# A\n"), 0o644)
	_ = os.WriteFile(docB, []byte("# B\n"), 0o644)

	gatedFs := &blockingReadFs{WorkspaceFs: spanfs.NewDefaultFs()}
	bridge := NewRenderBridge(svc, gatedFs, NewSpanMDTheme(true, DefaultTypography()), 32)
	bridge.SetDocPath(docA)

	// 1. Concurrent cross-tab SetDocPath switching MUST NOT poison dirA's cache with dirB's 90x30 orange image.
	for attempt := 0; attempt < 150; attempt++ {
		bridge.ClearImageCache()
		bridge.SetDocPath(docA)
		ttAttempt := ui.NewTesterWith(func() {
			ctx := ui.Current()
			bridge.BuildImageBlock(ctx, "./assets/fig.png", "Fig", nil)
		}, 160, 120, ui.TesterOptions{Dark: true})
		ttAttempt.Frame()
		// Switch immediately to docB right after spawning BuildImageBlock goroutine.
		bridge.SetDocPath(docB)
		time.Sleep(100 * time.Microsecond)
		ttAttempt.Close()

		if cached, ok := bridge.images.get(imageCacheKey{docPath: docA, rawLink: "./assets/fig.png", assetRev: bridge.imageEpochNow()}); ok && cached != nil {
			if w, h := ui.ImageSize(cached); w == 90 && h == 30 {
				t.Fatalf("attempt %d: cross-tab cache poison stored docB 90x30 image under docA key", attempt)
			}
		}
	}

	// 2. Stale in-flight load before ClearImageCache MUST NOT overwrite invalidated epoch cache.
	bridge.ClearImageCache()
	bridge.SetDocPath(docA)
	startedEpoch, releaseEpoch := gatedFs.setGate(figA)
	tt3 := ui.NewTesterWith(func() {
		ctx := ui.Current()
		bridge.BuildImageBlock(ctx, "./assets/fig.png", "Fig", nil)
	}, 400, 240, ui.TesterOptions{Dark: true})
	tt3.Frame()
	select {
	case <-startedEpoch:
	case <-time.After(2 * time.Second):
		tt3.Close()
		t.Fatalf("timed out waiting for epoch test ReadBytes start")
	}

	// Overwrite figA with orange AND invalidate image cache BEFORE releasing stale blue load!
	if err := os.WriteFile(figA, orangePNG, 0o644); err != nil {
		t.Fatal(err)
	}
	bridge.ClearImageCache()
	releaseEpoch()
	time.Sleep(80 * time.Millisecond)
	tt3.Advance(25 * time.Millisecond)
	tt3.Frame()
	tt3.Close()

	// Next mount on docA must load new orangePNG instead of serving stale blue from cache!
	tt4 := ui.NewTesterWith(func() {
		ctx := ui.Current()
		bridge.BuildImageBlock(ctx, "./assets/fig.png", "Fig", nil)
	}, 400, 240, ui.TesterOptions{Dark: true})
	defer tt4.Close()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		tt4.Advance(25 * time.Millisecond)
		tt4.Frame()
		if countOrangePixelsBatch6(tt4) > 200 || countBluePixelsBatch6(tt4) > 200 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if bluePx := countBluePixelsBatch6(tt4); bluePx > 0 {
		t.Fatalf("stale in-flight image load poisoned cache after ClearImageCache: bluePx=%d orangePx=%d",
			bluePx, countOrangePixelsBatch6(tt4))
	}
	if orangePx := countOrangePixelsBatch6(tt4); orangePx <= 200 {
		t.Fatalf("expected updated orangePNG rendered (>200 orangePx), got %d", orangePx)
	}
}

func TestBatch6_PR11_4_ChromeFocusCtrlVDoesNotPasteIntoDocument(t *testing.T) {
	timer := time.AfterFunc(15*time.Second, func() {
		panic("DEADLOCK DETECTED: TestBatch6_PR11_4_ChromeFocusCtrlVDoesNotPasteIntoDocument exceeded 15s")
	})
	defer timer.Stop()

	svc, err := render.NewEngineService()
	if err != nil {
		t.Fatalf("NewEngineService: %v", err)
	}
	defer func() { _ = svc.Close() }()

	tmp := t.TempDir()
	docPath := filepath.Join(tmp, "chrome_focus.md")
	initial := "# Heading One\n\nBody text.\n"
	if err := os.WriteFile(docPath, []byte(initial), 0o644); err != nil {
		t.Fatalf("write doc: %v", err)
	}

	reg := automation.NewRegistry()
	model := NewWorkspaceModel(spanfs.NewDefaultFs(), svc, reg)
	defer model.StopWatching()

	clip := NewMemoryClipboardProvider()
	clip.SetPNG(makeSolidPNG(t, 16, 16, color.RGBA{R: 30, G: 200, B: 180, A: 255}))
	model.SetClipboardProvider(clip)

	if err := model.OpenPath(context.Background(), docPath); err != nil {
		t.Fatalf("OpenPath: %v", err)
	}
	model.SetMode(doc.ModeSource)

	shell := NewShell(model, nil)
	tt := ui.NewTesterWith(shell.Build, 1024, 680, ui.TesterOptions{Dark: true})
	defer tt.Close()
	tt.Frame()

	// Focus Outline item chrome button (outside EditorCanvas).
	if err := tt.Focus("Heading One"); err != nil {
		t.Fatalf("tt.Focus Heading One: %v", err)
	}
	tt.Frame()

	tt.Key(ui.Cmd, ui.KeyV)
	tt.Frame()

	if got := model.ActiveSession().SerializedString(); got != initial {
		t.Fatalf("Ctrl+V while chrome Outline button focused mutated document to %q", got)
	}
	if model.ActiveSession().Dirty {
		t.Fatalf("Ctrl+V while chrome focused set Dirty=true")
	}
	if entries, err := os.ReadDir(filepath.Join(tmp, "assets")); err == nil && len(entries) > 0 {
		t.Fatalf("Ctrl+V while chrome focused unexpectedly wrote image assets: %+v", entries)
	}

	// Verify returning focus via SearchBar open->Esc restores Ctrl+V paste into editor cleanly.
	tt.Key(ui.Cmd, ui.KeyF)
	tt.Frame()
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	tt.Key(ui.Cmd, ui.KeyV)
	tt.Frame()
	if !strings.Contains(model.ActiveSession().SerializedString(), "./assets/paste-") {
		t.Fatalf("expected Ctrl+V after returning focus to EditorCanvas to paste image, got %q",
			model.ActiveSession().SerializedString())
	}
}

func TestBatch6_PR12_1_LivePreviewBlockBoundsWindowClampedPostLayoutPositive(t *testing.T) {
	timer := time.AfterFunc(15*time.Second, func() {
		panic("DEADLOCK DETECTED: TestBatch6_PR12_1_LivePreviewBlockBoundsWindowClampedPostLayoutPositive exceeded 15s")
	})
	defer timer.Stop()

	svc, err := render.NewEngineService()
	if err != nil {
		t.Fatalf("NewEngineService: %v", err)
	}
	defer func() { _ = svc.Close() }()

	tmp := t.TempDir()
	docPath := filepath.Join(tmp, "bounds.md")
	var sb strings.Builder
	sb.WriteString("# Big Styled Heading\n\n")
	for i := 1; i <= 40; i++ {
		fmt.Fprintf(&sb, "Paragraph %02d with enough text for testing narrow viewport clamping and offscreen negative Y filtering.\n\n", i)
	}
	if err := os.WriteFile(docPath, []byte(sb.String()), 0o644); err != nil {
		t.Fatalf("write bounds.md: %v", err)
	}

	reg := automation.NewRegistry()
	model := NewWorkspaceModel(spanfs.NewDefaultFs(), svc, reg)
	defer model.StopWatching()
	if err := model.OpenPath(context.Background(), docPath); err != nil {
		t.Fatalf("OpenPath: %v", err)
	}
	model.SetMode(doc.ModeLivePreview)

	// Mount full Shell with Sidebar + Outline + narrow total width so pane width < 640 and pane origin (X,Y) >> (0,0).
	shell := NewShell(model, nil)
	tt := ui.NewTesterWith(shell.Build, 660, 480, ui.TesterOptions{Dark: true})
	defer tt.Close()
	tt.Frame()
	tt.Frame()

	paneRect, okPane := tt.Find("LivePreview Active Block")
	if !okPane || paneRect.W >= 500 || paneRect.X <= 10 || paneRect.Y <= 20 {
		t.Fatalf("expected offset narrow LivePreview pane (W<500, X>10, Y>20), got ok=%v rect=%+v", okPane, paneRect)
	}

	// Move caret to block 1 without top-aligning scroll so block 0 (# Big Styled Heading) stays visible and non-active.
	if !model.SetCursorByte(strings.Index(sb.String(), "Paragraph 01")) {
		t.Fatalf("SetCursorByte(Paragraph 01) failed")
	}
	tt.Frame()
	tt.Frame()

	b0, okB0 := reg.GetBounds("editor.preview.block.0")
	if !okB0 {
		t.Fatalf("expected editor.preview.block.0 bounds")
	}
	if b0.Bounds.X < paneRect.X-1 || b0.Bounds.Y < paneRect.Y-1 {
		t.Fatalf("editor.preview.block.0 reported local coords %+v outside pane %+v", b0.Bounds, paneRect)
	}
	if b0.Bounds.Width > paneRect.W+1 || b0.Bounds.X+b0.Bounds.Width > paneRect.X+paneRect.W+1 {
		t.Fatalf("editor.preview.block.0 width overflowed narrow pane %+v: bounds=%+v", paneRect, b0.Bounds)
	}
	if b0.Bounds.Height <= 24 {
		t.Fatalf("editor.preview.block.0 H1 height=%.2f looks pre-layout (want > 24)", b0.Bounds.Height)
	}

	// Scroll down to near bottom (block 38) -> offscreen top blocks MUST NOT publish negative Y.
	if err := model.ActivateBlock(38); err != nil {
		t.Fatalf("ActivateBlock(38): %v", err)
	}
	tt.Frame()
	tt.Frame()

	if _, ok := reg.GetBounds("editor.preview.block.0"); ok {
		t.Fatalf("expected offscreen editor.preview.block.0 to be culled when scrolled to block 38")
	}
	visibleCount := 0
	for _, rec := range reg.ListBounds() {
		if !strings.HasPrefix(rec.SemanticID, "editor.preview.block.") {
			continue
		}
		visibleCount++
		if rec.Bounds.Y < paneRect.Y-1 || rec.Bounds.Y < 0 || rec.Bounds.Width <= 0 || rec.Bounds.Height <= 0 {
			t.Fatalf("invalid offscreen/negative bounds %s: bounds=%+v (pane=%+v)", rec.SemanticID, rec.Bounds, paneRect)
		}
		if rec.Bounds.X < paneRect.X-1 || rec.Bounds.X+rec.Bounds.Width > paneRect.X+paneRect.W+1 {
			t.Fatalf("out-of-pane horizontal bounds %s: bounds=%+v (pane=%+v)", rec.SemanticID, rec.Bounds, paneRect)
		}
	}
	if visibleCount == 0 {
		t.Fatalf("expected at least one visible preview block bounds at block 38")
	}
}
