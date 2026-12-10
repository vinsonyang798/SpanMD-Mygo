package ui

import (
	"context"
	"fmt"
	"image"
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

func countGreenPixelsBatch1(img *image.RGBA) int {
	if img == nil {
		return 0
	}
	b := img.Bounds()
	count := 0
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			c := img.RGBAAt(x, y)
			if c.G > 190 && int(c.G)-int(c.R) > 100 && int(c.G)-int(c.B) > 100 {
				count++
			}
		}
	}
	return count
}

func countOrangePixelsBatch1(img *image.RGBA) int {
	if img == nil {
		return 0
	}
	b := img.Bounds()
	count := 0
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			c := img.RGBAAt(x, y)
			if c.R > 190 && c.G > 80 && c.G < 180 && c.B < 80 {
				count++
			}
		}
	}
	return count
}

func diffPixelCount(a, b *image.RGBA) int {
	if a == nil || b == nil {
		return 0
	}
	ba := a.Bounds()
	bb := b.Bounds()
	if ba != bb {
		return -1
	}
	diffs := 0
	for y := ba.Min.Y; y < ba.Max.Y; y++ {
		for x := ba.Min.X; x < ba.Max.X; x++ {
			ca := a.RGBAAt(x, y)
			cb := b.RGBAAt(x, y)
			if ca != cb {
				diffs++
			}
		}
	}
	return diffs
}

func TestBatch1_PR08_2_ManualReloadDoesNotOverwriteConcurrentEdit(t *testing.T) {
	svc, err := render.NewEngineService()
	if err != nil {
		t.Fatalf("NewEngineService: %v", err)
	}
	defer func() { _ = svc.Close() }()

	tmp := t.TempDir()
	docPath := filepath.Join(tmp, "reload.md")
	if err := os.WriteFile(docPath, []byte("original\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	reg := automation.NewRegistry()
	model := NewWorkspaceModel(spanfs.NewDefaultFs(), svc, reg)
	ctx := context.Background()
	if err := model.OpenPath(ctx, docPath); err != nil {
		t.Fatalf("OpenPath: %v", err)
	}
	model.SetMode(doc.ModeSource)

	if err := os.WriteFile(docPath, []byte("external disk update\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	loaded, dirtyBefore, err := model.PrepareReload(ctx)
	if err != nil || dirtyBefore {
		t.Fatalf("PrepareReload expected clean load, got dirty=%v err=%v", dirtyBefore, err)
	}

	// Simulate user typing while off-thread disk read completed.
	if !model.InsertText("UNSAVED ") {
		t.Fatalf("InsertText failed")
	}

	model.ApplyReload(loaded)

	sess := model.ActiveSession()
	if sess == nil || sess.SerializedString() != "UNSAVED original\n" {
		t.Fatalf("concurrent edit lost on ApplyReload: got %q, want %q", sess.SerializedString(), "UNSAVED original\n")
	}
	if !sess.Dirty {
		t.Fatalf("expected Dirty=true after aborting stale reload, got false")
	}
	snap := reg.Snapshot()
	if snap.LastError == nil || *snap.LastError == "" {
		t.Fatalf("expected non-empty LastError explaining aborted reload, got %+v", snap.LastError)
	}
}

func TestBatch1_PR10_1_AsyncSaveKeepsDirtyOnConcurrentEdit(t *testing.T) {
	svc, err := render.NewEngineService()
	if err != nil {
		t.Fatalf("NewEngineService: %v", err)
	}
	defer func() { _ = svc.Close() }()

	tmp := t.TempDir()
	docPath := filepath.Join(tmp, "async-save.md")
	if err := os.WriteFile(docPath, []byte("original\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	fsys := spanfs.NewDefaultFs()
	reg := automation.NewRegistry()
	model := NewWorkspaceModel(fsys, svc, reg)
	ctx := context.Background()
	if err := model.OpenPath(ctx, docPath); err != nil {
		t.Fatalf("OpenPath: %v", err)
	}
	model.SetMode(doc.ModeSource)

	if !model.InsertText("first ") {
		t.Fatalf("first InsertText failed")
	}
	path, content, ending, ok := model.PrepareSave()
	if !ok || content != "first original\n" {
		t.Fatalf("PrepareSave = (%q, %q, %q, %v)", path, content, ending, ok)
	}
	if err := fsys.WriteDocument(ctx, path, content, ending); err != nil {
		t.Fatalf("WriteDocument: %v", err)
	}

	// User types again while disk write was in flight.
	if !model.InsertText("second ") {
		t.Fatalf("second InsertText failed")
	}

	model.CompleteSave(path, nil)

	sess := model.ActiveSession()
	if sess == nil || sess.SerializedString() != "first second original\n" {
		t.Fatalf("unexpected buffer content: %q", sess.SerializedString())
	}
	if !sess.Dirty || !sess.Buffer.Modified() {
		t.Fatalf("expected Dirty=true and Buffer.Modified=true for unsaved concurrent edit (dirty=%v modified=%v)",
			sess.Dirty, sess.Buffer.Modified())
	}
	if _, dirtyReload, reloadErr := model.PrepareReload(ctx); !dirtyReload || reloadErr == nil {
		t.Fatalf("expected PrepareReload to refuse dirty buffer, got dirty=%v err=%v", dirtyReload, reloadErr)
	}

	// Now save the second edit cleanly without concurrent mutations -> Dirty must become false.
	path2, content2, ending2, ok2 := model.PrepareSave()
	if !ok2 || content2 != "first second original\n" {
		t.Fatalf("second PrepareSave = (%q, %q, %v)", path2, content2, ok2)
	}
	if err := fsys.WriteDocument(ctx, path2, content2, ending2); err != nil {
		t.Fatalf("second WriteDocument: %v", err)
	}
	model.CompleteSave(path2, nil)
	if sess.Dirty || sess.Buffer.Modified() {
		t.Fatalf("expected Dirty=false after clean save, got dirty=%v modified=%v", sess.Dirty, sess.Buffer.Modified())
	}
}

func TestBatch1_PR15_1_LivePreviewRefreshesBlocksOnReloadPasteAndASTShift(t *testing.T) {
	timer := time.AfterFunc(20*time.Second, func() {
		panic("DEADLOCK DETECTED: TestBatch1_PR15_1 exceeded 20s")
	})
	defer timer.Stop()

	ctx := context.Background()

	// Subtest A & B: Math & Table hot-reload keeping identical block geometry/line counts.
	t.Run("MathAndTableHotReload", func(t *testing.T) {
		svc, err := render.NewEngineService()
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = svc.Close() }()

		tmp := t.TempDir()
		docPath := filepath.Join(tmp, "reload-lp.md")
		initMD := strings.Join([]string{
			"# Header Title",
			"",
			"$$",
			"H_2",
			"$$",
			"",
			"| Col | Val |",
			"| --- | --- |",
			"| R1  | OLDCELL |",
			"",
		}, "\n")
		if err := os.WriteFile(docPath, []byte(initMD), 0o644); err != nil {
			t.Fatal(err)
		}

		reg := automation.NewRegistry()
		model := NewWorkspaceModel(spanfs.NewDefaultFs(), svc, reg)
		drainMain := attachTesterMainQueue(model)
		if err := model.OpenPath(ctx, docPath); err != nil {
			t.Fatal(err)
		}
		model.SetMode(doc.ModeLivePreview)

		shell := NewShell(model, nil)
		tt := ui.NewTesterWith(shell.Build, 960, 720, ui.TesterOptions{Dark: true})
		defer func() {
			model.StopWatching()
			drainMain()
			tt.Close()
		}()
		tt.Frame()
		tt.Advance(25 * time.Millisecond)
		tt.Frame()

		if !strings.Contains(strings.Join(tt.Texts(), "\n"), "OLDCELL") {
			t.Fatalf("expected initial OLDCELL in LivePreview texts")
		}
		beforeImg := tt.Image()

		updatedMD := strings.ReplaceAll(strings.ReplaceAll(initMD, "H_2", "O_2"), "OLDCELL", "NEWCELL")
		if err := os.WriteFile(docPath, []byte(updatedMD), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := model.ReloadCurrent(ctx); err != nil {
			t.Fatalf("ReloadCurrent: %v", err)
		}
		drainMain()
		tt.Advance(25 * time.Millisecond)
		tt.Frame()
		tt.Frame()

		allText := strings.Join(tt.Texts(), "\n")
		if !strings.Contains(allText, "NEWCELL") || strings.Contains(allText, "OLDCELL") {
			t.Fatalf("LivePreview table remained stale after hot-reload; got texts containing OLD=%v NEW=%v",
				strings.Contains(allText, "OLDCELL"), strings.Contains(allText, "NEWCELL"))
		}

		// Also verify math reload alone (without table changes) updates rendered pixels.
		mathOnlyPath := filepath.Join(tmp, "math-only.md")
		mathInit := "# Header\n\n$$\nHHHH_2\n$$\n"
		if err := os.WriteFile(mathOnlyPath, []byte(mathInit), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := model.OpenPath(ctx, mathOnlyPath); err != nil {
			t.Fatal(err)
		}
		model.SetMode(doc.ModeLivePreview)
		tt.Frame()
		tt.Frame()
		imgMath1 := tt.Image()

		mathNew := "# Header\n\n$$\nWWWW_9\n$$\n"
		if err := os.WriteFile(mathOnlyPath, []byte(mathNew), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := model.ReloadCurrent(ctx); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
		tt.Frame()
		imgMath2 := tt.Image()
		if diffs := diffPixelCount(imgMath1, imgMath2); diffs <= 0 {
			t.Fatalf("expected rendered math SVG pixels to change after hot-reload (same geometry), diffPixels=%d (beforeImg!=nil=%v)", diffs, beforeImg != nil)
		}
	})

	// Subtest C: Paste PNG over existing image block with caret away after paste / identical block metrics.
	t.Run("PasteOverSelectedImage", func(t *testing.T) {
		svc, err := render.NewEngineService()
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = svc.Close() }()

		tmp := t.TempDir()
		assetsDir := filepath.Join(tmp, "assets")
		if err := os.MkdirAll(assetsDir, 0o755); err != nil {
			t.Fatal(err)
		}
		greenPNG := makeClipboardTestPNG(160, 48, color.NRGBA{R: 25, G: 225, B: 60, A: 255})
		if err := os.WriteFile(filepath.Join(assetsDir, "green.png"), greenPNG, 0o644); err != nil {
			t.Fatal(err)
		}
		docPath := filepath.Join(tmp, "paste-lp.md")
		initMD := "# Paste Target\n\n![](./assets/green.png)\n"
		if err := os.WriteFile(docPath, []byte(initMD), 0o644); err != nil {
			t.Fatal(err)
		}

		reg := automation.NewRegistry()
		model := NewWorkspaceModel(spanfs.NewDefaultFs(), svc, reg)
		drainMain := attachTesterMainQueue(model)
		if err := model.OpenPath(ctx, docPath); err != nil {
			t.Fatal(err)
		}
		model.SetMode(doc.ModeLivePreview)

		shell := NewShell(model, nil)
		tt := ui.NewTesterWith(shell.Build, 960, 720, ui.TesterOptions{Dark: true})
		defer func() {
			model.StopWatching()
			drainMain()
			tt.Close()
		}()
		tt.Frame()
		tt.Advance(25 * time.Millisecond)
		tt.Frame()

		deadline := time.Now().Add(2 * time.Second)
		greenPx := 0
		for time.Now().Before(deadline) {
			drainMain()
			tt.Advance(20 * time.Millisecond)
			tt.Frame()
			greenPx = countGreenPixelsBatch1(tt.Image())
			if greenPx > 500 {
				break
			}
			time.Sleep(5 * time.Millisecond)
		}
		if greenPx <= 500 {
			t.Fatalf("expected initial green PNG rendered in LivePreview, got greenPx=%d", greenPx)
		}

		// Replace image link with pasted orange PNG and return caret to line 0 within one UI turn
		// so block geometry/line stays unchanged (exact scenario where sameEditorBlocks skipped SetBlocks).
		imgStart := strings.Index(initMD, "![")
		imgEnd := strings.Index(initMD[imgStart:], ")") + imgStart + 1
		model.Controller.SelectAndRefresh(imgStart, imgEnd)
		orangePNG := makeClipboardTestPNG(160, 48, color.NRGBA{R: 235, G: 120, B: 25, A: 255})
		if _, err := model.PasteImageBytes(ctx, orangePNG); err != nil {
			t.Fatalf("PasteImageBytes: %v", err)
		}
		model.SetCursorByte(0)
		tt.Frame()

		orangePx := 0
		deadline = time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			drainMain()
			tt.Advance(20 * time.Millisecond)
			tt.Frame()
			img := tt.Image()
			orangePx = countOrangePixelsBatch1(img)
			greenPx = countGreenPixelsBatch1(img)
			if orangePx > 500 && greenPx == 0 {
				break
			}
			time.Sleep(5 * time.Millisecond)
		}
		if orangePx <= 500 || greenPx != 0 {
			t.Fatalf("LivePreview retained stale green image after paste-over: orangePx=%d greenPx=%d", orangePx, greenPx)
		}
	})

	// Subtest D: AST block index shift keeping identical table line number must still render table.
	t.Run("ASTBlockShiftTableStillRenders", func(t *testing.T) {
		svc, err := render.NewEngineService()
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = svc.Close() }()

		tmp := t.TempDir()
		docPath := filepath.Join(tmp, "shift.md")
		initMD := strings.Join([]string{
			"First block",
			"",
			"Second block",
			"",
			"| Key | Val |",
			"| --- | --- |",
			"| Keep | TABLEOK |",
			"",
		}, "\n")
		if err := os.WriteFile(docPath, []byte(initMD), 0o644); err != nil {
			t.Fatal(err)
		}

		reg := automation.NewRegistry()
		model := NewWorkspaceModel(spanfs.NewDefaultFs(), svc, reg)
		if err := model.OpenPath(ctx, docPath); err != nil {
			t.Fatal(err)
		}
		model.SetMode(doc.ModeLivePreview)

		shell := NewShell(model, nil)
		tt := ui.NewTesterWith(shell.Build, 960, 720, ui.TesterOptions{Dark: true})
		defer func() {
			model.StopWatching()
			tt.Close()
		}()
		tt.Frame()
		tt.Frame()

		// Merge blocks 0 and 1 by replacing "\n\nSecond" with "\nSecond" so table line stays 4, AST block shifts 2 -> 1.
		blankOff := strings.Index(initMD, "\n\nSecond")
		sess := model.ActiveSession()
		if !sess.ApplyEdit(blankOff, blankOff+2, "\n") {
			t.Fatal("ApplyEdit failed")
		}
		tt.Frame()
		tt.Frame()

		if !strings.Contains(strings.Join(tt.Texts(), "\n"), "TABLEOK") {
			t.Fatalf("table vanished after AST block index shift in LivePreview: texts=%v", tt.Texts())
		}
	})
}

func TestBatch1_PR15_2_LivePreviewWindowTracksWheelScrollTallViewportAndForceRepaint(t *testing.T) {
	timer := time.AfterFunc(25*time.Second, func() {
		panic("DEADLOCK DETECTED: TestBatch1_PR15_2 exceeded 25s")
	})
	defer timer.Stop()

	var sb strings.Builder
	for i := 0; i < 80; i++ {
		if i == 11 {
			sb.WriteString(fmt.Sprintf("## TallViewportHeading %d\n\n", i))
		} else {
			sb.WriteString(fmt.Sprintf("## SectionHeading %d\n\n", i))
		}
		sb.WriteString("Line with **bold** and `code` and $x^2+1$.\n\n")
		if i%5 == 0 {
			sb.WriteString("| ColA | ColB |\n| --- | --- |\n| R1 | R2 |\n\n")
		}
	}

	tmp := t.TempDir()
	docPath := filepath.Join(tmp, "large-lp.md")
	if err := os.WriteFile(docPath, []byte(sb.String()), 0o644); err != nil {
		t.Fatal(err)
	}

	svc, err := render.NewEngineService()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = svc.Close() }()

	reg := automation.NewRegistry()
	model := NewWorkspaceModel(spanfs.NewDefaultFs(), svc, reg)
	ctx := context.Background()
	if err := model.OpenPath(ctx, docPath); err != nil {
		t.Fatal(err)
	}
	model.SetMode(doc.ModeLivePreview)

	shell := NewShell(model, nil)
	// Start with tall 960x1440 viewport to test tall-viewport decoration coverage at ScrollY=0.
	tt := ui.NewTesterWith(shell.Build, 960, 1440, ui.TesterOptions{Dark: true})
	defer func() {
		model.StopWatching()
		tt.Close()
	}()

	tt.Frame()
	tt.Advance(25 * time.Millisecond)
	tt.Frame()

	sess := model.ActiveSession()
	if sess == nil || sess.State == nil {
		t.Fatal("missing LivePreview session/state")
	}

	hasLineStyleAt := func(line int) bool {
		for _, ls := range sess.State.LineStyles() {
			if ls.Line == line {
				return true
			}
		}
		return false
	}

	// Subtest A: Find TallViewportHeading 11 (~line 46-55), visible in 1440px viewport.
	targetLine := -1
	for i, ln := range strings.Split(sb.String(), "\n") {
		if strings.Contains(ln, "TallViewportHeading 11") {
			targetLine = i
			break
		}
	}
	visFirst, visLast := sess.State.VisibleLines()
	if targetLine < visFirst || targetLine > visLast {
		t.Fatalf("expected targetLine=%d inside 1440px tall VisibleLines=[%d,%d]", targetLine, visFirst, visLast)
	}
	if !hasLineStyleAt(targetLine) {
		t.Fatalf("tall 960x1440 viewport failed to project visible heading line %d (VisibleLines=[%d,%d])",
			targetLine, visFirst, visLast)
	}

	// Resize to normal height 720 and scroll via wheel into middle of document (without moving caret from line 0).
	tt.Resize(960, 720)
	tt.Frame()
	paneRect, ok := tt.Find("LivePreview Active Block")
	if !ok {
		t.Fatal("LivePreview Active Block not found")
	}
	center := ui.Point{X: paneRect.X + paneRect.W/2, Y: paneRect.Y + paneRect.H/2}
	for i := 0; i < 40; i++ {
		tt.Wheel(center, 0, 120, false, 0)
		tt.Frame()
		vf, _ := sess.State.VisibleLines()
		if vf >= 140 {
			break
		}
	}
	tt.Advance(25 * time.Millisecond)
	tt.Frame()
	tt.Frame()

	vf, vl := sess.State.VisibleLines()
	if vf < 100 {
		t.Fatalf("wheel scroll did not move VisibleLines far enough: [%d,%d]", vf, vl)
	}
	inViewStyled := false
	for l := vf; l <= vl; l++ {
		if hasLineStyleAt(l) {
			inViewStyled = true
			break
		}
	}
	inViewBlock := false
	for _, b := range sess.State.Blocks() {
		if b.Line >= vf && b.Line <= vl {
			inViewBlock = true
			break
		}
	}
	if !inViewStyled && !inViewBlock {
		t.Fatalf("LivePreview projection froze on wheel scroll: VisibleLines=[%d,%d] had 0 projected styles or blocks", vf, vl)
	}

	// Subtest C: Programmatic SetScrollY with variable-height blocks above + force_repaint.
	sess.State.SetScrollY(2600)
	_, _ = model.Dispatch(ctx, ActionForceRepaint)
	tt.Frame()
	tt.Advance(25 * time.Millisecond)
	tt.Frame()
	vf2, vl2 := sess.State.VisibleLines()
	foundAfterScrollY := false
	for l := vf2; l <= vl2; l++ {
		if hasLineStyleAt(l) {
			foundAfterScrollY = true
			break
		}
	}
	if !foundAfterScrollY {
		t.Fatalf("SetScrollY + force_repaint projected disjoint window from VisibleLines=[%d,%d]", vf2, vl2)
	}
}

func TestBatch1_PR15_3_ReadModeLargeDocOutlineJumpScrollsList(t *testing.T) {
	timer := time.AfterFunc(20*time.Second, func() {
		panic("DEADLOCK DETECTED: TestBatch1_PR15_3 exceeded 20s")
	})
	defer timer.Stop()

	var sb strings.Builder
	for i := 0; i < 72; i++ {
		fmt.Fprintf(&sb, "## Chapter %d\n\nParagraph content for section %d with enough text to wrap and scroll cleanly.\n\n", i, i)
	}

	tmp := t.TempDir()
	docPath := filepath.Join(tmp, "large-read.md")
	if err := os.WriteFile(docPath, []byte(sb.String()), 0o644); err != nil {
		t.Fatal(err)
	}

	svc, err := render.NewEngineService()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = svc.Close() }()

	reg := automation.NewRegistry()
	model := NewWorkspaceModel(spanfs.NewDefaultFs(), svc, reg)
	ctx := context.Background()
	if err := model.OpenPath(ctx, docPath); err != nil {
		t.Fatal(err)
	}
	model.SetMode(doc.ModeRead)

	shell := NewShell(model, nil)
	tt := ui.NewTesterWith(shell.Build, 960, 720, ui.TesterOptions{Dark: true})
	defer func() {
		model.StopWatching()
		tt.Close()
	}()
	tt.Frame()
	tt.Frame()

	if model.ReadScroll.Y() != 0 {
		t.Fatalf("expected initial ReadScroll.Y()=0, got %.2f", model.ReadScroll.Y())
	}

	if err := model.OutlineJump(58); err != nil {
		t.Fatalf("OutlineJump(58): %v", err)
	}
	for i := 0; i < 4; i++ {
		tt.Advance(25 * time.Millisecond)
		tt.Frame()
	}

	if model.ReadScroll.Y() <= 0 {
		t.Fatalf("expected ReadScroll.Y() > 0 after OutlineJump(58) in virtualized Read mode, got %.2f", model.ReadScroll.Y())
	}
	if !strings.Contains(strings.Join(tt.Texts(), "\n"), "Chapter 58") {
		t.Fatalf("expected Chapter 58 to be visible in Read list after OutlineJump(58)")
	}
	if snap := reg.Snapshot(); snap.PreviewSyncBlock != nil {
		t.Fatalf("expected PreviewSyncBlock to remain nil in Read mode, got %v", *snap.PreviewSyncBlock)
	}

	// Verify repeat jump to the exact same heading still scrolls back after returning to top.
	model.ReadScroll.ScrollTo(0, 0)
	tt.Frame()
	tt.Frame()
	if model.ReadScroll.Y() > 1.0 || !strings.Contains(strings.Join(tt.Texts(), "\n"), "Chapter 0") {
		t.Fatalf("expected top of doc after manual ScrollTo(0,0), got ReadScroll.Y()=%g", model.ReadScroll.Y())
	}
	if err := model.OutlineJump(58); err != nil {
		t.Fatalf("repeat OutlineJump(58): %v", err)
	}
	for i := 0; i < 4; i++ {
		tt.Advance(25 * time.Millisecond)
		tt.Frame()
	}
	if model.ReadScroll.Y() <= 0 || !strings.Contains(strings.Join(tt.Texts(), "\n"), "Chapter 58") {
		t.Fatalf("repeat OutlineJump(58) failed: ReadScroll.Y()=%.2f", model.ReadScroll.Y())
	}
}
