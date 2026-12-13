package ui

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"image"
	"image/color"
	"image/png"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"

	"spanmd/internal/automation"
	"spanmd/internal/doc"
	spanfs "spanmd/internal/fs"
	"spanmd/internal/render"
)

func makeClipboardTestPNG(w, h int, c color.NRGBA) []byte {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetNRGBA(x, y, c)
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		panic(err)
	}
	return buf.Bytes()
}

const bench2MiBPNGDim = 900

func makeIncompressible2MiBPNG(tb testing.TB) []byte {
	tb.Helper()
	const w, h = bench2MiBPNGDim, bench2MiBPNGDim
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	rng := rand.New(rand.NewPCG(42, 99))
	for i := 0; i < len(img.Pix); i += 8 {
		v := rng.Uint64()
		img.Pix[i+0] = byte(v)
		img.Pix[i+1] = byte(v >> 8)
		img.Pix[i+2] = byte(v >> 16)
		img.Pix[i+3] = 255
		img.Pix[i+4] = byte(v >> 32)
		img.Pix[i+5] = byte(v >> 40)
		img.Pix[i+6] = byte(v >> 48)
		img.Pix[i+7] = 255
	}
	var buf bytes.Buffer
	buf.Grow(2*1024*1024 + 262144)
	enc := png.Encoder{CompressionLevel: png.BestSpeed}
	if err := enc.Encode(&buf, img); err != nil {
		tb.Fatalf("encode 2 MiB PNG: %v", err)
	}
	out := buf.Bytes()
	if len(out) < 2<<20 {
		tb.Fatalf("generated PNG is %d bytes, want >= %d bytes (2 MiB)", len(out), 2<<20)
	}
	return out
}

func countTealPixels(img *image.RGBA) int {
	if img == nil {
		return 0
	}
	b := img.Bounds()
	count := 0
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			c := img.RGBAAt(x, y)
			if c.G > 150 && c.B > 140 && int(c.G)-int(c.R) > 80 {
				count++
			}
		}
	}
	return count
}

func attachTesterMainQueue(model *WorkspaceModel) func() {
	mainQ := make(chan func(), 128)
	model.SetMainThreadRunner(func(fn func()) {
		select {
		case mainQ <- fn:
		default:
		}
	})
	return func() {
		for {
			select {
			case fn := <-mainQ:
				fn()
			default:
				return
			}
		}
	}
}

func waitForTealPixels(tt *ui.Tester, drainMain func(), minCount int, timeout time.Duration) int {
	deadline := time.Now().Add(timeout)
	tealPx := 0
	for time.Now().Before(deadline) {
		if drainMain != nil {
			drainMain()
		}
		tt.Advance(25 * time.Millisecond)
		tt.Frame()
		tealPx = countTealPixels(tt.Image())
		if tealPx >= minCount {
			return tealPx
		}
		time.Sleep(10 * time.Millisecond)
	}
	return tealPx
}

func TestClipboardPNGPriorityOverText(t *testing.T) {
	timer := time.AfterFunc(15*time.Second, func() {
		panic("DEADLOCK DETECTED: TestClipboardPNGPriorityOverText exceeded 15s")
	})
	defer timer.Stop()

	svc, err := render.NewEngineService()
	if err != nil {
		t.Fatalf("NewEngineService: %v", err)
	}
	defer func() { _ = svc.Close() }()

	tmp := t.TempDir()
	docPath := filepath.Join(tmp, "split-paste.md")
	initMD := "# Split Paste\n\nTarget paragraph.\n"
	if err := os.WriteFile(docPath, []byte(initMD), 0o644); err != nil {
		t.Fatal(err)
	}

	reg := automation.NewRegistry()
	model := NewWorkspaceModel(spanfs.NewDefaultFs(), svc, reg)
	drainMain := attachTesterMainQueue(model)

	ctx := context.Background()
	if err := model.OpenPath(ctx, docPath); err != nil {
		model.StopWatching()
		t.Fatalf("OpenPath: %v", err)
	}
	model.SetMode(doc.ModeSplit)
	model.SetCursorByte(len(initMD))

	shell := NewShell(model, nil)
	tt := ui.NewTesterWith(shell.Build, 1024, 720, ui.TesterOptions{Dark: true})
	defer func() {
		model.StopWatching()
		drainMain()
		tt.Close()
	}()
	tt.Frame()

	tealPNG := makeClipboardTestPNG(160, 48, color.NRGBA{R: 35, G: 195, B: 175, A: 255})
	clipData := transfer.New(transfer.NewItem(
		transfer.Bytes(transfer.PNG, tealPNG),
		transfer.Bytes(transfer.Text, []byte("fallback text should lose")),
	))
	tt.SetClipboardData(clipData)

	tt.Key(ui.Cmd, ui.KeyV)
	tt.Frame()

	content := model.ContentSig.Peek()
	if strings.Contains(content, "fallback text") {
		t.Fatalf("plain text won over PNG on clipboard: %q", content)
	}
	if !strings.Contains(content, "![](./assets/paste-") {
		t.Fatalf("expected pasted markdown link in buffer, got %q", content)
	}
	if sess := model.ActiveSession(); sess == nil || !sess.Dirty {
		t.Fatalf("expected Dirty == true after PNG paste")
	}

	assetsDir := filepath.Join(tmp, "assets")
	entries, err := os.ReadDir(assetsDir)
	if err != nil || len(entries) != 1 {
		t.Fatalf("expected 1 pasted PNG file in assets/, got entries=%v err=%v", entries, err)
	}
	diskBytes, err := os.ReadFile(filepath.Join(assetsDir, entries[0].Name()))
	if err != nil || !bytes.Equal(diskBytes, tealPNG) {
		t.Fatalf("saved PNG bytes mismatch: err=%v len=%d want=%d", err, len(diskBytes), len(tealPNG))
	}

	tealPx := waitForTealPixels(tt, drainMain, 200, 3*time.Second)
	if tealPx < 200 {
		t.Fatalf("expected >= 200 rendered teal pixels in Split preview after paste, got %d", tealPx)
	}
	if len(tt.Untracked()) != 0 || len(tt.OwnedWrites()) != 0 || len(tt.StaticEffects()) != 0 {
		t.Fatalf("reactive violations: untracked=%v owned=%v static=%v",
			tt.Untracked(), tt.OwnedWrites(), tt.StaticEffects())
	}
}

func TestClipboardPlainTextFallback(t *testing.T) {
	timer := time.AfterFunc(15*time.Second, func() {
		panic("DEADLOCK DETECTED: TestClipboardPlainTextFallback exceeded 15s")
	})
	defer timer.Stop()

	svc, err := render.NewEngineService()
	if err != nil {
		t.Fatalf("NewEngineService: %v", err)
	}
	defer func() { _ = svc.Close() }()

	tmp := t.TempDir()
	docPath := filepath.Join(tmp, "text-paste.md")
	initMD := "# Source\n\n"
	if err := os.WriteFile(docPath, []byte(initMD), 0o644); err != nil {
		t.Fatal(err)
	}

	reg := automation.NewRegistry()
	model := NewWorkspaceModel(spanfs.NewDefaultFs(), svc, reg)
	drainMain := attachTesterMainQueue(model)

	ctx := context.Background()
	if err := model.OpenPath(ctx, docPath); err != nil {
		model.StopWatching()
		t.Fatalf("OpenPath: %v", err)
	}
	model.SetMode(doc.ModeSource)
	model.SetCursorByte(len(initMD))

	shell := NewShell(model, nil)
	tt := ui.NewTesterWith(shell.Build, 960, 640, ui.TesterOptions{Dark: true})
	defer func() {
		model.StopWatching()
		drainMain()
		tt.Close()
	}()
	tt.Frame()

	tt.SetClipboard("hello world")
	tt.Key(ui.Cmd, ui.KeyV)
	tt.Frame()

	if got := model.ContentSig.Peek(); !strings.Contains(got, "hello world") {
		t.Fatalf("expected plain text fallback in buffer, got %q", got)
	}
	if sess := model.ActiveSession(); sess == nil || !sess.Dirty {
		t.Fatalf("expected Dirty == true after text paste")
	}
	if _, err := os.Stat(filepath.Join(tmp, "assets")); !os.IsNotExist(err) {
		t.Fatalf("plain text paste should not create assets dir, stat err=%v", err)
	}
}

func TestClipboardEmptyAndCorruptPNGErrorReporting(t *testing.T) {
	svc, err := render.NewEngineService()
	if err != nil {
		t.Fatalf("NewEngineService: %v", err)
	}
	defer func() { _ = svc.Close() }()

	tmp := t.TempDir()
	docPath := filepath.Join(tmp, "errors.md")
	initMD := "# Errors\n\n"
	if err := os.WriteFile(docPath, []byte(initMD), 0o644); err != nil {
		t.Fatal(err)
	}

	reg := automation.NewRegistry()
	model := NewWorkspaceModel(spanfs.NewDefaultFs(), svc, reg)
	defer model.StopWatching()
	mem := NewMemoryClipboardProvider()
	model.SetClipboardProvider(mem)

	ctx := context.Background()
	if err := model.OpenPath(ctx, docPath); err != nil {
		t.Fatalf("OpenPath: %v", err)
	}
	model.SetMode(doc.ModeSource)

	cases := []struct {
		name    string
		setup   func()
		action  string
		wantErr error
	}{
		{
			name:    "empty PNG on clipboard",
			setup:   func() { mem.SetPNG([]byte{}) },
			action:  ActionEditorPaste,
			wantErr: ErrEmptyPNGPayload,
		},
		{
			name:    "non-PNG bytes advertised as PNG",
			setup:   func() { mem.SetPNG([]byte("not-a-png")) },
			action:  ActionEditorPaste,
			wantErr: ErrInvalidPNGPayload,
		},
		{
			name:    "empty editor.paste_image_b64",
			setup:   func() {},
			action:  ActionEditorPasteImageB64Prefix,
			wantErr: ErrEmptyPNGPayload,
		},
		{
			name:   "corrupt base64 editor.paste_image_b64",
			setup:  func() {},
			action: ActionEditorPasteImageB64Prefix + "%%%bad-b64%%%",
		},
		{
			name:    "non-PNG decoded editor.paste_image_b64",
			setup:   func() {},
			action:  ActionEditorPasteImageB64Prefix + base64.StdEncoding.EncodeToString([]byte("plain-text")),
			wantErr: ErrInvalidPNGPayload,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tc.setup()
			_, err := model.Dispatch(ctx, tc.action)
			if err == nil {
				t.Fatalf("expected error for %s, got nil", tc.name)
			}
			if tc.wantErr != nil && !errors.Is(err, tc.wantErr) {
				t.Fatalf("expected error %v, got %v", tc.wantErr, err)
			}
			snap := reg.Snapshot()
			if snap.LastError == nil || *snap.LastError == "" {
				t.Fatalf("expected LastError populated in snapshot for %s", tc.name)
			}
			if snap.Dirty {
				t.Fatalf("error case %s flipped Dirty to true", tc.name)
			}
		})
	}

	if _, err := os.Stat(filepath.Join(tmp, "assets")); !os.IsNotExist(err) {
		t.Fatalf("error cases should not create assets dir, stat err=%v", err)
	}
}

func TestClipboardConcurrentDoublePasteUniqueNaming(t *testing.T) {
	svc, err := render.NewEngineService()
	if err != nil {
		t.Fatalf("NewEngineService: %v", err)
	}
	defer func() { _ = svc.Close() }()

	tmp := t.TempDir()
	docPath := filepath.Join(tmp, "double.md")
	initMD := "# Double Paste\n\n"
	if err := os.WriteFile(docPath, []byte(initMD), 0o644); err != nil {
		t.Fatal(err)
	}

	fsys := spanfs.NewDefaultFs()
	reg := automation.NewRegistry()
	model := NewWorkspaceModel(fsys, svc, reg)
	defer model.StopWatching()

	ctx := context.Background()
	if err := model.OpenPath(ctx, docPath); err != nil {
		t.Fatalf("OpenPath: %v", err)
	}
	model.SetMode(doc.ModeSource)
	model.SetCursorByte(len(initMD))

	pngBytes := makeClipboardTestPNG(64, 32, color.NRGBA{R: 250, G: 130, B: 40, A: 255})

	target1, err := model.PreparePasteImage()
	if err != nil {
		t.Fatalf("PreparePasteImage 1: %v", err)
	}
	target2, err := model.PreparePasteImage()
	if err != nil {
		t.Fatalf("PreparePasteImage 2: %v", err)
	}

	type savedItem struct {
		abs string
		rel string
		err error
	}
	saved := make([]savedItem, 2)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			abs, rel, saveErr := fsys.SavePastedImage(ctx, docPath, pngBytes)
			saved[idx] = savedItem{abs: abs, rel: rel, err: saveErr}
		}(i)
	}
	close(start)
	wg.Wait()

	for i, s := range saved {
		if s.err != nil {
			t.Fatalf("concurrent SavePastedImage %d failed: %v", i, s.err)
		}
	}
	if saved[0].abs == saved[1].abs || saved[0].rel == saved[1].rel {
		t.Fatalf("concurrent double-paste produced identical paths: %+v vs %+v", saved[0], saved[1])
	}

	if _, err := model.CompletePasteImage(target1, saved[0].abs, saved[0].rel, nil); err != nil {
		t.Fatalf("CompletePasteImage 1: %v", err)
	}
	if _, err := model.CompletePasteImage(target2, saved[1].abs, saved[1].rel, nil); err != nil {
		t.Fatalf("CompletePasteImage 2: %v", err)
	}

	content := model.ContentSig.Peek()
	if !strings.Contains(content, saved[0].rel) || !strings.Contains(content, saved[1].rel) {
		t.Fatalf("expected both pasted links in buffer, got %q", content)
	}
	for i, s := range saved {
		got, err := os.ReadFile(s.abs)
		if err != nil || !bytes.Equal(got, pngBytes) {
			t.Fatalf("file %d readback mismatch: err=%v len=%d", i, err, len(got))
		}
	}
}

func TestClipboardReadModeGuardAndUnsavedWelcomeError(t *testing.T) {
	svc, err := render.NewEngineService()
	if err != nil {
		t.Fatalf("NewEngineService: %v", err)
	}
	defer func() { _ = svc.Close() }()

	reg := automation.NewRegistry()
	model := NewWorkspaceModel(spanfs.NewDefaultFs(), svc, reg)
	defer model.StopWatching()
	mem := NewMemoryClipboardProvider()
	model.SetClipboardProvider(mem)

	tealPNG := makeClipboardTestPNG(32, 32, color.NRGBA{R: 35, G: 195, B: 175, A: 255})
	b64 := base64.StdEncoding.EncodeToString(tealPNG)
	mem.SetPNG(tealPNG)

	ctx := context.Background()
	for _, action := range []string{ActionEditorPaste, ActionEditorPasteImageB64Prefix + b64} {
		if _, err := model.Dispatch(ctx, action); err == nil {
			t.Fatalf("expected Read mode to reject %q", action)
		}
		if snap := reg.Snapshot(); snap.Dirty || snap.EditorMode != "read" {
			t.Fatalf("Read rejection altered state for %q: %+v", action, snap)
		}
	}

	model.SetMode(doc.ModeSource)
	if _, err := model.Dispatch(ctx, ActionEditorPaste); !errors.Is(err, ErrUnsavedDocument) {
		t.Fatalf("expected ErrUnsavedDocument on Welcome.md, got %v", err)
	}
	snap := reg.Snapshot()
	if snap.LastError == nil || !strings.Contains(*snap.LastError, "Save document") && !strings.Contains(*snap.LastError, "save document") {
		t.Fatalf("expected save-before-paste guidance in LastError, got %v", snap.LastError)
	}
	if snap.Dirty {
		t.Fatalf("Welcome.md unsaved error should not set Dirty")
	}
}

func TestClipboardPasteRendersInLivePreviewAndSearchBarKeepsCtrlV(t *testing.T) {
	timer := time.AfterFunc(15*time.Second, func() {
		panic("DEADLOCK DETECTED: TestClipboardPasteRendersInLivePreviewAndSearchBarKeepsCtrlV exceeded 15s")
	})
	defer timer.Stop()

	svc, err := render.NewEngineService()
	if err != nil {
		t.Fatalf("NewEngineService: %v", err)
	}
	defer func() { _ = svc.Close() }()

	tmp := t.TempDir()
	docPath := filepath.Join(tmp, "live-paste.md")
	initMD := "# LivePreview Paste\n\nAlpha line.\n"
	if err := os.WriteFile(docPath, []byte(initMD), 0o644); err != nil {
		t.Fatal(err)
	}

	reg := automation.NewRegistry()
	model := NewWorkspaceModel(spanfs.NewDefaultFs(), svc, reg)
	drainMain := attachTesterMainQueue(model)

	ctx := context.Background()
	if err := model.OpenPath(ctx, docPath); err != nil {
		model.StopWatching()
		t.Fatalf("OpenPath: %v", err)
	}
	model.SetMode(doc.ModeLivePreview)
	model.SetCursorByte(len(initMD))

	shell := NewShell(model, nil)
	tt := ui.NewTesterWith(shell.Build, 1024, 720, ui.TesterOptions{Dark: true})
	defer func() {
		model.StopWatching()
		drainMain()
		tt.Close()
	}()
	tt.Frame()

	tealPNG := makeClipboardTestPNG(160, 48, color.NRGBA{R: 35, G: 195, B: 175, A: 255})
	tt.SetClipboardData(transfer.New(transfer.NewItem(transfer.Bytes(transfer.PNG, tealPNG))))
	tt.Key(ui.Cmd, ui.KeyV)
	tt.Frame()

	contentAfterPaste := model.ContentSig.Peek()
	if !strings.Contains(contentAfterPaste, "\n\n![](./assets/paste-") {
		t.Fatalf("expected paragraph-isolated image link in LivePreview buffer, got %q", contentAfterPaste)
	}

	tealPx := waitForTealPixels(tt, drainMain, 200, 3*time.Second)
	if tealPx < 200 {
		t.Fatalf("expected >= 200 rendered teal pixels in LivePreview after paste, got %d", tealPx)
	}

	tt.Key(ui.Cmd, ui.KeyF)
	tt.Frame()
	if !model.SearchOpenSig.Peek() {
		t.Fatalf("expected Ctrl+F to open SearchBar")
	}
	tt.SetClipboard("Alpha")
	tt.Key(ui.Cmd, ui.KeyV)
	tt.Frame()

	if gotQ := model.SearchQuerySig.Peek(); gotQ != "Alpha" {
		t.Fatalf("expected Ctrl+V inside SearchBar to paste 'Alpha', got %q", gotQ)
	}
	if gotDoc := model.ContentSig.Peek(); gotDoc != contentAfterPaste {
		t.Fatalf("SearchBar Ctrl+V mutated document buffer: %q vs %q", gotDoc, contentAfterPaste)
	}
	if len(tt.Untracked()) != 0 || len(tt.OwnedWrites()) != 0 || len(tt.StaticEffects()) != 0 {
		t.Fatalf("reactive violations: untracked=%v owned=%v static=%v",
			tt.Untracked(), tt.OwnedWrites(), tt.StaticEffects())
	}
}

func TestClipboardPastePreservesCRLFLineEndings(t *testing.T) {
	svc, err := render.NewEngineService()
	if err != nil {
		t.Fatalf("NewEngineService: %v", err)
	}
	defer func() { _ = svc.Close() }()

	tmp := t.TempDir()
	crlfPath := filepath.Join(tmp, "crlf-paste.md")
	initCRLF := "# CRLF Paste\r\n\r\nUntouched {{directive:keep_verbatim}}\r\n\r\n"
	if err := os.WriteFile(crlfPath, []byte(initCRLF), 0o644); err != nil {
		t.Fatal(err)
	}

	reg := automation.NewRegistry()
	model := NewWorkspaceModel(spanfs.NewDefaultFs(), svc, reg)
	defer model.StopWatching()

	ctx := context.Background()
	if err := model.OpenPath(ctx, crlfPath); err != nil {
		t.Fatalf("OpenPath: %v", err)
	}
	model.SetMode(doc.ModeSource)
	sess := model.ActiveSession()
	if sess == nil {
		t.Fatal("expected active session")
	}
	model.SetCursorByte(sess.Buffer.Len())

	tealPNG := makeClipboardTestPNG(48, 24, color.NRGBA{R: 35, G: 195, B: 175, A: 255})
	b64 := base64.StdEncoding.EncodeToString(tealPNG)
	if _, err := model.Dispatch(ctx, ActionEditorPasteImageB64Prefix+b64); err != nil {
		t.Fatalf("Dispatch paste_image_b64: %v", err)
	}
	if err := model.SaveCurrent(ctx); err != nil {
		t.Fatalf("SaveCurrent: %v", err)
	}

	saved, err := os.ReadFile(crlfPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(saved, []byte("\r\n")) {
		t.Fatalf("CRLF bytes missing after save: %q", string(saved))
	}
	if bytes.Contains(bytes.ReplaceAll(saved, []byte("\r\n"), nil), []byte("\n")) {
		t.Fatalf("lone LF byte introduced in CRLF file: %q", string(saved))
	}
	if !bytes.Contains(saved, []byte("Untouched {{directive:keep_verbatim}}\r\n")) {
		t.Fatalf("untouched CRLF line altered: %q", string(saved))
	}
	if !bytes.Contains(saved, []byte("![](./assets/paste-")) {
		t.Fatalf("pasted image link missing from saved CRLF file: %q", string(saved))
	}
}

func BenchmarkPaste2MiBPNGEndToEnd(b *testing.B) {
	svc, err := render.NewEngineService()
	if err != nil {
		b.Fatalf("NewEngineService: %v", err)
	}
	defer func() { _ = svc.Close() }()

	pngBytes := makeIncompressible2MiBPNG(b)
	ctx := context.Background()

	tmp := b.TempDir()
	docPath := filepath.Join(tmp, "bench-paste-2mib.md")
	const initialMD = "# Bench 2 MiB Paste\n\n"
	if err := os.WriteFile(docPath, []byte(initialMD), 0o644); err != nil {
		b.Fatal(err)
	}

	reg := automation.NewRegistry()
	model := NewWorkspaceModel(spanfs.NewDefaultFs(), svc, reg)
	defer model.StopWatching()

	if err := model.OpenPath(ctx, docPath); err != nil {
		b.Fatalf("OpenPath: %v", err)
	}
	model.StopWatching()
	model.SetMode(doc.ModeSplit)
	model.SetCursorByte(len(initialMD))

	sess := model.ActiveSession()
	if sess == nil {
		b.Fatal("expected active session")
	}

	resetDoc := func(absPath string) {
		if absPath != "" {
			_ = os.Remove(absPath)
		}
		if sess.Buffer != nil && sess.Buffer.Len() > len(initialMD) {
			sess.ApplyEdit(len(initialMD), sess.Buffer.Len(), "")
		}
		model.Controller.MoveCaretAndRefresh(len(initialMD))
		model.Bridge.ClearImageCache()
		model.SyncFromEditor()
	}

	warmRes, err := model.PasteImageBytes(ctx, pngBytes)
	if err != nil {
		b.Fatalf("warmup PasteImageBytes: %v", err)
	}
	warmDisk, err := os.ReadFile(warmRes.AbsPath)
	if err != nil || !bytes.Equal(warmDisk, pngBytes) {
		b.Fatalf("warmup disk PNG mismatch: err=%v len=%d", err, len(warmDisk))
	}
	warmSrc, err := model.Bridge.LoadMarkdownImage(warmRes.RelMarkdownLink)
	if err != nil {
		b.Fatalf("warmup LoadMarkdownImage: %v", err)
	}
	if bmp, ok := warmSrc.(*ui.Bitmap); !ok {
		b.Fatalf("expected *ui.Bitmap, got %T", warmSrc)
	} else if bw, bh := bmp.Size(); bw != bench2MiBPNGDim || bh != bench2MiBPNGDim {
		b.Fatalf("unexpected bitmap size %dx%d", bw, bh)
	}
	resetDoc(warmRes.AbsPath)

	var errCount int
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		res, pasteErr := model.PasteImageBytes(ctx, pngBytes)
		if pasteErr != nil || !res.Changed || res.RelMarkdownLink == "" {
			errCount++
			b.Fatalf("iter %d PasteImageBytes failed: res=%+v err=%v", i, res, pasteErr)
		}
		src, loadErr := model.Bridge.LoadMarkdownImage(res.RelMarkdownLink)
		if loadErr != nil {
			errCount++
			b.Fatalf("iter %d LoadMarkdownImage failed: %v", i, loadErr)
		}
		bmp, ok := src.(*ui.Bitmap)
		if !ok {
			errCount++
			b.Fatalf("iter %d expected *ui.Bitmap, got %T", i, src)
		}
		if bw, bh := bmp.Size(); bw != bench2MiBPNGDim || bh != bench2MiBPNGDim {
			errCount++
			b.Fatalf("iter %d unexpected bitmap size %dx%d", i, bw, bh)
		}

		b.StopTimer()
		resetDoc(res.AbsPath)
		b.StartTimer()
	}
	b.StopTimer()
	if errCount != 0 {
		b.Fatalf("non-zero error count: %d", errCount)
	}
	b.ReportMetric(float64(len(pngBytes))/(1024*1024), "png_MiB/op")
}

func TestCompletePasteImagePreservesAssetRevWhileExternalOverwriteBumpsIt(t *testing.T) {
	timer := time.AfterFunc(15*time.Second, func() {
		panic("DEADLOCK DETECTED: TestCompletePasteImagePreservesAssetRevWhileExternalOverwriteBumpsIt exceeded 15s")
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
		t.Fatal(err)
	}
	existingPath := filepath.Join(assetsDir, "existing.png")
	bluePNG := makeClipboardTestPNG(64, 48, color.NRGBA{R: 25, G: 90, B: 235, A: 255})
	if err := os.WriteFile(existingPath, bluePNG, 0o644); err != nil {
		t.Fatal(err)
	}
	docPath := filepath.Join(tmp, "doc.md")
	initMD := "# Asset Watch & Paste\n\n![Existing](./assets/existing.png)\n\n"
	if err := os.WriteFile(docPath, []byte(initMD), 0o644); err != nil {
		t.Fatal(err)
	}

	reg := automation.NewRegistry()
	model := NewWorkspaceModel(spanfs.NewDefaultFs(), svc, reg)
	drainMain := attachTesterMainQueue(model)

	ctx := context.Background()
	if err := model.OpenPath(ctx, tmp); err != nil {
		model.StopWatching()
		t.Fatalf("OpenPath workspace: %v", err)
	}
	model.SetMode(doc.ModeSplit)
	model.SetCursorByte(len(initMD))

	shell := NewShell(model, nil)
	tt := ui.NewTesterWith(shell.Build, 960, 720, ui.TesterOptions{Dark: true})
	defer func() {
		model.StopWatching()
		drainMain()
		tt.Close()
	}()

	var blueBefore int
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		drainMain()
		tt.Advance(25 * time.Millisecond)
		tt.Frame()
		blueBefore, _ = countBlueOrangePixels(tt)
		if blueBefore > 2000 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if blueBefore <= 2000 {
		t.Fatalf("expected initial blue existing.png pixels > 2000, got %d", blueBefore)
	}

	revBeforePaste := model.AssetRevSig.Peek()
	greenPNG := makeClipboardTestPNG(96, 48, color.NRGBA{R: 35, G: 210, B: 45, A: 255})
	res, err := model.PasteImageBytes(ctx, greenPNG)
	if err != nil || !res.Changed || res.RelMarkdownLink == "" {
		t.Fatalf("PasteImageBytes failed: res=%+v err=%v", res, err)
	}
	if got := model.AssetRevSig.Peek(); got != revBeforePaste {
		t.Fatalf("CompletePasteImage must not bump AssetRevSig (got %d, want %d)", got, revBeforePaste)
	}
	tt.Frame()
	if got := model.AssetRevSig.Peek(); got != revBeforePaste {
		t.Fatalf("AssetRevSig bumped unexpectedly on paste frame (got %d, want %d)", got, revBeforePaste)
	}

	revBeforeOverwrite := model.AssetRevSig.Peek()
	orangePNG := makeClipboardTestPNG(64, 48, color.NRGBA{R: 235, G: 120, B: 25, A: 255})
	if err := os.WriteFile(existingPath, orangePNG, 0o644); err != nil {
		t.Fatalf("overwrite existing.png: %v", err)
	}

	var blueAfter, orangeAfter int
	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		drainMain()
		tt.Advance(25 * time.Millisecond)
		tt.Frame()
		blueAfter, orangeAfter = countBlueOrangePixels(tt)
		if model.AssetRevSig.Peek() > revBeforeOverwrite && orangeAfter > 2000 && blueAfter < blueBefore-2000 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if model.AssetRevSig.Peek() <= revBeforeOverwrite {
		t.Fatalf("expected external asset overwrite to bump AssetRevSig (%d -> %d)", revBeforeOverwrite, model.AssetRevSig.Peek())
	}
	if orangeAfter <= 2000 || blueAfter >= blueBefore-2000 {
		t.Fatalf("expected rendered existing.png pixels to switch blue->orange, got blue=%d->%d orange=%d", blueBefore, blueAfter, orangeAfter)
	}
}
