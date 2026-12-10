package ui

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"spanmd/internal/automation"
	"spanmd/internal/doc"
	spanfs "spanmd/internal/fs"
	"spanmd/internal/render"
)

func makeSolidPNG(t testing.TB, w, h int, c color.RGBA) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, c)
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("png.Encode: %v", err)
	}
	return buf.Bytes()
}

func TestThemeTypographyPerOS(t *testing.T) {
	linux := TypographyForOS("linux")
	if linux.ProseFont != "Noto Sans CJK SC" || linux.MonoFont != "JetBrains Mono" {
		t.Fatalf("unexpected linux typography: %+v", linux)
	}
	win := TypographyForOS("windows")
	if win.ProseFont != "Microsoft YaHei UI" || win.MonoFont != "Cascadia Mono" {
		t.Fatalf("unexpected windows typography: %+v", win)
	}
	mac := TypographyForOS("darwin")
	if mac.ProseFont != "PingFang SC" || mac.MonoFont != "SF Mono" {
		t.Fatalf("unexpected darwin typography: %+v", mac)
	}
}

func TestRenderBridgeHandleLRUEvictionAndDarkPixels(t *testing.T) {
	timer := time.AfterFunc(15*time.Second, func() {
		panic("DEADLOCK DETECTED: TestRenderBridgeHandleLRUEvictionAndDarkPixels exceeded 15s")
	})
	defer timer.Stop()

	svc, err := render.NewEngineService()
	if err != nil {
		t.Fatalf("NewEngineService: %v", err)
	}
	defer func() { _ = svc.Close() }()

	workspaceFS := spanfs.NewDefaultFs()
	theme := NewSpanMDTheme(true, DefaultTypography())
	smallBridge := NewRenderBridge(svc, workspaceFS, theme, 2)

	svg1 := []byte(`<svg xmlns="http://www.w3.org/2000/svg" width="12" height="12"><rect width="10" height="10" fill="currentColor"/></svg>`)
	svg2 := []byte(`<svg xmlns="http://www.w3.org/2000/svg" width="14" height="14"><rect width="12" height="12" fill="currentColor"/></svg>`)
	svg3 := []byte(`<svg xmlns="http://www.w3.org/2000/svg" width="16" height="16"><rect width="14" height="14" fill="currentColor"/></svg>`)

	h1, err := smallBridge.ResolveExplicitSVG(svg1, false, theme.ForegroundHex)
	if err != nil {
		t.Fatalf("ResolveExplicitSVG svg1: %v", err)
	}
	h1Again, err := smallBridge.ResolveExplicitSVG(svg1, false, theme.ForegroundHex)
	if err != nil || h1Again != h1 {
		t.Fatalf("expected cache hit returning exact *ui.SVG pointer: h1=%p again=%p err=%v", h1, h1Again, err)
	}
	if _, err := smallBridge.ResolveExplicitSVG(svg2, false, theme.ForegroundHex); err != nil {
		t.Fatalf("ResolveExplicitSVG svg2: %v", err)
	}
	if _, err := smallBridge.ResolveExplicitSVG(svg3, true, theme.ForegroundHex); err != nil {
		t.Fatalf("ResolveExplicitSVG svg3: %v", err)
	}
	if smallBridge.HandleCacheLen() != 2 || smallBridge.HandleCacheEvictions() != 1 {
		t.Fatalf("unexpected LRU state len=%d evictions=%d, want len=2 evictions=1",
			smallBridge.HandleCacheLen(), smallBridge.HandleCacheEvictions())
	}
	smallBridge.ClearHandleCache()
	if smallBridge.HandleCacheLen() != 0 {
		t.Fatalf("ClearHandleCache did not empty cache")
	}

	// Prepare fixture document with inline/display math, \tag{1}, DegradeNotes,
	// TierSourcePill, TierErrorCard, Mermaid, GFM table, local PNG, and data: PNG.
	tmp := t.TempDir()
	assetsDir := filepath.Join(tmp, "assets")
	if err := os.MkdirAll(assetsDir, 0o755); err != nil {
		t.Fatalf("MkdirAll assets: %v", err)
	}
	tealPNG := makeSolidPNG(t, 48, 32, color.RGBA{R: 20, G: 200, B: 190, A: 255})
	if err := os.WriteFile(filepath.Join(assetsDir, "teal.png"), tealPNG, 0o644); err != nil {
		t.Fatalf("write teal.png: %v", err)
	}
	orangePNG := makeSolidPNG(t, 48, 32, color.RGBA{R: 235, G: 120, B: 25, A: 255})
	dataURI := "data:image/png;base64," + base64.StdEncoding.EncodeToString(orangePNG)

	docPath := filepath.Join(tmp, "fixture.md")
	fixtureMD := strings.Join([]string{
		"# SpanMD M1 Dark Read Fixture",
		"",
		`Inline fast $E = mc^2$ and CJK slot $\text{速度 } v = \frac{s}{t}$ text.`,
		"",
		`$$x^2 + y^2 = 1 \tag{1}$$`,
		"",
		`$$\colorbox{yellow}{note} + \frac{a}{b}$$`,
		"",
		`$$\ce{2H2 + O2 -> 2H2O}$$`,
		"",
		"$$\\frac{1}{$$",
		"",
		"```mermaid",
		"flowchart LR",
		`    Fs["WorkspaceFs"] --> Br["RenderBridge"]`,
		"```",
		"",
		"| Column A | Column B |",
		"| :--- | ---: |",
		"| Read Mode | 100 |",
		"",
		"![Local Teal](./assets/teal.png)",
		"",
		fmt.Sprintf("![Inline Orange](%s)", dataURI),
	}, "\n")
	if err := os.WriteFile(docPath, []byte(fixtureMD), 0o644); err != nil {
		t.Fatalf("write fixture.md: %v", err)
	}

	reg := automation.NewRegistry()
	model := NewWorkspaceModel(workspaceFS, svc, reg)
	if err := model.OpenPath(context.Background(), docPath); err != nil {
		t.Fatalf("OpenPath: %v", err)
	}
	shell := NewShell(model, nil)

	tt := ui.NewTesterWith(shell.Build, 960, 1280, ui.TesterOptions{Dark: true})
	defer tt.Close()

	var tealPx, orangePx, brightPx int
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		tt.Advance(25 * time.Millisecond)
		tt.Frame()
		img := tt.Image()
		tealPx, orangePx, brightPx = 0, 0, 0
		b := img.Bounds()
		for y := b.Min.Y; y < b.Max.Y; y++ {
			for x := b.Min.X; x < b.Max.X; x++ {
				c := img.RGBAAt(x, y)
				if c.R > 160 || c.G > 160 || c.B > 160 {
					brightPx++
				}
				if c.G > 150 && c.B > 140 && int(c.G)-int(c.R) > 80 {
					tealPx++
				}
				if c.R > 180 && c.G > 80 && c.G < 160 && int(c.R)-int(c.B) > 100 {
					orangePx++
				}
			}
		}
		if tealPx > 200 && orangePx > 200 && brightPx > 1000 {
			break
		}
	}

	if len(tt.Untracked()) != 0 {
		t.Fatalf("unexpected untracked signal reads: %v", tt.Untracked())
	}
	if brightPx < 1000 {
		t.Fatalf("expected >=1000 bright dark-theme foreground pixels, got %d", brightPx)
	}
	if tealPx < 200 {
		t.Fatalf("expected local teal.png rendered pixels >=200, got %d", tealPx)
	}
	if orangePx < 200 {
		t.Fatalf("expected data: orange PNG rendered pixels >=200, got %d", orangePx)
	}
	if !tt.HasText("SpanMD M1 Dark Read Fixture") || !tt.HasText("(1)") || !tt.HasText("[Extended Syntax · Source Retained]") {
		t.Fatalf("missing expected M1 rendered texts in ReadPane: %v", tt.Texts())
	}
}

func TestEditorControllerSelectAndRefresh(t *testing.T) {
	buf := editor.NewBuffer("alpha beta gamma\nsecond line\n")
	st := &editor.State{
		Buffer:     buf,
		LineHeight: 1.5,
	}
	ctrl := NewEditorController(st)

	tt := ui.NewTesterWith(func() {
		ui.Column().Style(style.Width(500), style.Height(300)).Children(func() {
			editor.View(st).Style(style.Grow(1), style.MinHeight(0))
			ui.Text(func() string {
				sel := ctrl.Selection()
				pos := ctrl.CursorPos()
				return fmt.Sprintf("SEL:%d..%d LINE:%d COL:%d", sel.Anchor, sel.Head, pos.Line, pos.Col)
			})
		})
	}, 500, 300, ui.TesterOptions{Dark: true})
	defer tt.Close()
	tt.Frame()

	ctrl.SelectAndRefresh(6, 10)
	tt.Frame()

	if !tt.HasText("SEL:6..10 LINE:0 COL:10") {
		t.Fatalf("SelectAndRefresh did not propagate reactive selection state, texts=%v", tt.Texts())
	}
	if ctrl.SelectionLen() != 4 || ctrl.CursorPos() != (editor.Pos{Line: 0, Col: 10}) {
		t.Fatalf("unexpected controller getters len=%d pos=%+v", ctrl.SelectionLen(), ctrl.CursorPos())
	}

	ctrl.MoveCaretAndRefresh(99999)
	tt.Frame()
	if ctrl.Selection().Head != buf.Len() {
		t.Fatalf("expected clamped caret at %d, got %d", buf.Len(), ctrl.Selection().Head)
	}
}

func TestReadModeMutationGuardAndTitleFormat(t *testing.T) {
	if got := FormatWindowTitle("", false, doc.ModeRead); got != "Welcome.md [Read] - SpanMD" {
		t.Fatalf("FormatWindowTitle empty = %q", got)
	}
	if got := FormatWindowTitle("/workspace/notes.md", true, doc.ModeSplit); got != "notes.md* [Split] - SpanMD" {
		t.Fatalf("FormatWindowTitle dirty split = %q", got)
	}

	svc, err := render.NewEngineService()
	if err != nil {
		t.Fatalf("NewEngineService: %v", err)
	}
	defer func() { _ = svc.Close() }()

	reg := automation.NewRegistry()
	model := NewWorkspaceModel(spanfs.NewDefaultFs(), svc, reg)
	if model.WindowTitle() != "Welcome.md [Read] - SpanMD" {
		t.Fatalf("initial WindowTitle = %q", model.WindowTitle())
	}

	ctx := context.Background()
	for _, blocked := range []string{
		"editor.insert:blocked",
		ActionEditorUndo,
		ActionEditorBold,
		ActionEditorPaste,
	} {
		if _, err := model.Dispatch(ctx, blocked); err == nil {
			t.Fatalf("expected Read mode to reject %q", blocked)
		}
		snap := reg.Snapshot()
		if snap.Dirty || snap.EditorMode != "read" || snap.LastError == nil {
			t.Fatalf("Read rejection corrupted state for %q: %+v", blocked, snap)
		}
	}

	shell := NewShell(model, nil)
	tt := ui.NewTesterWith(shell.Build, 900, 640, ui.TesterOptions{Dark: true})
	defer tt.Close()
	tt.Frame()

	if len(tt.Untracked()) != 0 {
		t.Fatalf("unexpected untracked reads on Shell: %v", tt.Untracked())
	}

	// Cycle modes via button click + shortcut.
	if err := tt.Click("[Read]"); err != nil {
		t.Fatalf("click mode badge: %v", err)
	}
	tt.Frame()
	if model.Mode() != doc.ModeSource || model.WindowTitle() != "Welcome.md [Source] - SpanMD" {
		t.Fatalf("click cycle failed: mode=%v title=%q", model.Mode(), model.WindowTitle())
	}

	tt.Key(ui.Cmd|ui.Shift, ui.KeyE)
	tt.Frame()
	if model.Mode() != doc.ModeSplit {
		t.Fatalf("Ctrl+Shift+E expected Split, got %v", model.Mode())
	}

	tt.Key(ui.Cmd, ui.Key1)
	tt.Frame()
	if model.Mode() != doc.ModeRead {
		t.Fatalf("Ctrl+1 expected Read, got %v", model.Mode())
	}

	beforeSeq := reg.Snapshot().FrameSeq
	res, err := model.Dispatch(ctx, ActionForceRepaint)
	if err != nil {
		t.Fatalf("Dispatch force_repaint: %v", err)
	}
	tt.Frame()
	afterSeq := reg.Snapshot().FrameSeq
	if afterSeq <= beforeSeq {
		t.Fatalf("expected frame_seq to increase (%d -> %d), res=%v", beforeSeq, afterSeq, res)
	}
}
