package ui

import (
	"bytes"
	"context"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"

	"spanmd/internal/automation"
	spanfs "spanmd/internal/fs"
	"spanmd/internal/render"
)

func absF32(v float32) float32 {
	if v < 0 {
		return -v
	}
	return v
}

func setupIMEDPIShell(t *testing.T, name, content string, w, h int) (*WorkspaceModel, *automation.Registry, *ui.Tester, string) {
	t.Helper()

	svc, err := render.NewEngineService()
	if err != nil {
		t.Fatalf("NewEngineService: %v", err)
	}
	t.Cleanup(func() { _ = svc.Close() })

	tmp := t.TempDir()
	docPath := filepath.Join(tmp, name)
	if err := os.WriteFile(docPath, []byte(content), 0o644); err != nil {
		t.Fatalf("WriteFile(%s): %v", docPath, err)
	}

	reg := automation.NewRegistry()
	model := NewWorkspaceModel(spanfs.NewDefaultFs(), svc, reg)
	t.Cleanup(model.StopWatching)

	if err := model.OpenPath(context.Background(), docPath); err != nil {
		t.Fatalf("OpenPath(%s): %v", docPath, err)
	}

	shell := NewShell(model, nil)
	tt := ui.NewTesterWith(shell.Build, float32(w), float32(h), ui.TesterOptions{Dark: true})
	t.Cleanup(tt.Close)
	tt.Frame()
	tt.Frame()
	return model, reg, tt, docPath
}

func assertCaretAligned(t *testing.T, tt *ui.Tester, model *WorkspaceModel, paneLabel string, tol float32) ui.Rect {
	t.Helper()
	paneRect, okPane := tt.Find(paneLabel)
	if !okPane {
		t.Fatalf("expected pane %q in tester tree", paneLabel)
	}
	localCaret, okLocal := model.Controller.CaretRect()
	if !okLocal || localCaret.H <= 0 {
		t.Fatalf("expected valid Controller.CaretRect(), got ok=%v rect=%+v", okLocal, localCaret)
	}
	imeCaret, okIME := tt.TextCaret()
	if !okIME || imeCaret.H <= 0 {
		t.Fatalf("expected active tt.TextCaret(), got ok=%v rect=%+v", okIME, imeCaret)
	}

	wantX := paneRect.X + localCaret.X
	wantY := paneRect.Y + localCaret.Y
	dx := absF32(imeCaret.X - wantX)
	dy := absF32(imeCaret.Y - wantY)
	dh := absF32(imeCaret.H - localCaret.H)
	if dx > tol || dy > tol || dh > tol {
		t.Fatalf("IME caret rect mismatch against %s + local caret (tol=%.2f):\n  pane=%+v local=%+v\n  want=(X:%.2f Y:%.2f H:%.2f) got=%+v (dx=%.2f dy=%.2f dh=%.2f)",
			paneLabel, tol, paneRect, localCaret, wantX, wantY, localCaret.H, imeCaret, dx, dy, dh)
	}
	return imeCaret
}

func countViewportTextPixels(tt *ui.Tester, bounds ui.Rect, scale float32) int {
	img := tt.Image()
	b := img.Bounds()
	x0 := max(b.Min.X, int(math.Floor(float64(bounds.X*scale))))
	y0 := max(b.Min.Y, int(math.Floor(float64(bounds.Y*scale))))
	x1 := min(b.Max.X, int(math.Ceil(float64((bounds.X+bounds.W)*scale))))
	y1 := min(b.Max.Y, int(math.Ceil(float64((bounds.Y+bounds.H)*scale))))

	bright := 0
	for y := y0; y < y1; y++ {
		for x := x0; x < x1; x++ {
			c := img.RGBAAt(x, y)
			if int(c.R)+int(c.G)+int(c.B) > 360 {
				bright++
			}
		}
	}
	return bright
}

func richIMEDPIDocument() string {
	return strings.Join([]string{
		"# PR-13 IME & HiDPI Heading",
		"",
		"Inline formula $E = mc^2$ and CJK $\\text{速度 } v = \\frac{s}{t}$.",
		"",
		"$$",
		"x^2 + y^2 = 1",
		"$$",
		"",
		"```mermaid",
		"flowchart LR",
		`    A["Input"] --> B["fcitx5"]`,
		"```",
		"",
		"A long soft-wrapping paragraph alpha beta gamma delta epsilon zeta eta theta iota kappa lambda mu nu xi omicron pi rho sigma tau upsilon phi chi psi omega alpha2 beta2 gamma2 delta2 epsilon2 end.",
		"",
		"Target line: ",
	}, "\n") + "\n"
}

func TestIMEDPI_ReadModeDisablesTextInputAndSourceTracksCaret(t *testing.T) {
	timer := time.AfterFunc(15*time.Second, func() {
		panic("DEADLOCK DETECTED: TestIMEDPI_ReadModeDisablesTextInputAndSourceTracksCaret exceeded 15s")
	})
	defer timer.Stop()

	wrapLine := "Long wrapping paragraph alpha beta gamma delta epsilon zeta eta theta iota kappa lambda mu nu xi omicron pi rho sigma tau upsilon phi chi psi omega alpha2 beta2 gamma2 delta2 end."
	content := "# Header Line Alpha\n\n" + wrapLine + "\n\nTarget line: \n"
	model, _, tt, _ := setupIMEDPIShell(t, "source-ime.md", content, 960, 640)

	// In initial Read mode, text input must be inactive.
	if active, _ := tt.TextInputActive(); active {
		t.Fatalf("expected TextInputActive=false in Read mode, got true (state=%+v)", tt.TextInputState())
	}

	// Switch to Source mode -> IME becomes active immediately.
	if _, err := model.Dispatch(context.Background(), ActionModeSource); err != nil {
		t.Fatalf("dispatch %s: %v", ActionModeSource, err)
	}
	tt.Frame()
	tt.Frame()

	active, noIM := tt.TextInputActive()
	if !active || noIM {
		t.Fatalf("expected TextInputActive=(true, false) in Source mode, got (%v, %v)", active, noIM)
	}

	// 1. Start, mid, and end of line 0.
	model.Controller.MoveCaretAndRefresh(0)
	tt.Frame()
	rStart := assertCaretAligned(t, tt, model, "Source Pane", 1.5)

	model.Controller.MoveCaretAndRefresh(8)
	tt.Frame()
	rMid := assertCaretAligned(t, tt, model, "Source Pane", 1.5)
	if rMid.X <= rStart.X || absF32(rMid.Y-rStart.Y) > 0.5 {
		t.Fatalf("expected mid-line caret right of start on same line: start=%+v mid=%+v", rStart, rMid)
	}

	line0End := strings.IndexByte(content, '\n')
	model.Controller.MoveCaretAndRefresh(line0End)
	tt.Frame()
	rEnd := assertCaretAligned(t, tt, model, "Source Pane", 1.5)
	if rEnd.X <= rMid.X || absF32(rEnd.Y-rStart.Y) > 0.5 {
		t.Fatalf("expected EOL caret right of mid-line on same line: mid=%+v end=%+v", rMid, rEnd)
	}

	// 2. Soft-wrapped paragraph spanning >= 3 visual rows.
	wrapStart := strings.Index(content, wrapLine)
	model.Controller.MoveCaretAndRefresh(wrapStart)
	tt.Frame()
	rWrap0 := assertCaretAligned(t, tt, model, "Source Pane", 1.5)

	var rWrap1, rWrap2 ui.Rect
	var row0MaxX float32 = rWrap0.X
	var offRow1, offRow2 int
	for delta := 4; delta <= len(wrapLine); delta += 4 {
		model.Controller.MoveCaretAndRefresh(wrapStart + delta)
		tt.Frame()
		rc := assertCaretAligned(t, tt, model, "Source Pane", 1.5)
		if absF32(rc.Y-rWrap0.Y) < 2.0 {
			if rc.X > row0MaxX {
				row0MaxX = rc.X
			}
			continue
		}
		if offRow1 == 0 {
			offRow1 = wrapStart + delta
			rWrap1 = rc
			continue
		}
		if rc.Y > rWrap1.Y+2.0 && offRow2 == 0 {
			offRow2 = wrapStart + delta
			rWrap2 = rc
			break
		}
	}
	if offRow1 == 0 || offRow2 == 0 {
		t.Fatalf("expected soft-wrapped paragraph to span >= 3 visual rows in 960x640, got row1Off=%d row2Off=%d", offRow1, offRow2)
	}
	if !(rWrap2.Y > rWrap1.Y && rWrap1.Y > rWrap0.Y) {
		t.Fatalf("expected strictly increasing Y across wrapped rows: row0=%+v row1=%+v row2=%+v", rWrap0, rWrap1, rWrap2)
	}
	if rWrap1.X >= row0MaxX {
		t.Fatalf("expected wrapped row1 X (%.2f) to reset left of row0 end (%.2f)", rWrap1.X, row0MaxX)
	}

	// 3. Move to target line end, test live Compose + Type CJK commit + Undo.
	targetEnd := strings.Index(content, "Target line: ") + len("Target line: ")
	model.Controller.MoveCaretAndRefresh(targetEnd)
	tt.Frame()
	beforeCompose := assertCaretAligned(t, tt, model, "Source Pane", 1.5)

	tt.Compose("ni", 2)
	if !tt.TextInputState().Active {
		t.Fatalf("expected TextInputState.Active during preedit")
	}
	rPre1 := assertCaretAligned(t, tt, model, "Source Pane", 1.5)

	tt.Compose("ni hao", 6)
	rPre2 := assertCaretAligned(t, tt, model, "Source Pane", 1.5)
	if rPre2.X <= rPre1.X {
		t.Fatalf("expected preedit caret to advance from %+v to %+v", rPre1, rPre2)
	}

	tt.Type("你好")
	tt.Frame()
	sess := model.ActiveSession()
	if sess == nil {
		t.Fatal("expected non-nil active session")
	}
	gotText := sess.Buffer.String()
	if !strings.Contains(gotText, "Target line: 你好") {
		t.Fatalf("expected committed CJK in buffer, got %q", gotText)
	}
	if bytes.Contains([]byte(gotText), []byte("\r")) {
		t.Fatalf("unexpected CR in LF buffer after IME commit")
	}
	afterCommit := assertCaretAligned(t, tt, model, "Source Pane", 1.5)
	if afterCommit.X <= beforeCompose.X {
		t.Fatalf("expected committed CJK caret X (%.2f) > pre-compose X (%.2f)", afterCommit.X, beforeCompose.X)
	}

	// Ctrl+Z undoes committed composition cleanly.
	tt.Key(ui.Cmd, ui.KeyZ)
	tt.Frame()
	if strings.Contains(sess.Buffer.String(), "你好") {
		t.Fatalf("expected Ctrl+Z to undo committed IME text, got %q", sess.Buffer.String())
	}

	assertNoReactiveWarnings(t, tt)
}

func TestIMEDPI_SourceVerticalScrollUpdatesCaretRect(t *testing.T) {
	timer := time.AfterFunc(15*time.Second, func() {
		panic("DEADLOCK DETECTED: TestIMEDPI_SourceVerticalScrollUpdatesCaretRect exceeded 15s")
	})
	defer timer.Stop()

	var sb strings.Builder
	for i := 0; i < 65; i++ {
		fmt.Fprintf(&sb, "Line %03d scroll verification content.\n", i)
	}
	docStr := sb.String()
	model, _, tt, _ := setupIMEDPIShell(t, "scroll-ime.md", docStr, 900, 480)

	if _, err := model.Dispatch(context.Background(), ActionModeSource); err != nil {
		t.Fatalf("dispatch %s: %v", ActionModeSource, err)
	}
	tt.Frame()
	tt.Frame()

	sess := model.ActiveSession()
	if sess == nil || sess.State == nil {
		t.Fatal("expected active editor state")
	}

	// Jump to line 55 inside a 480 px window to force vertical scroll.
	off55 := strings.Index(docStr, "Line 055") + 4
	model.Controller.MoveCaretAndRefresh(off55)
	tt.Frame()
	tt.Frame()

	scrollBottom := sess.State.ScrollY()
	if scrollBottom <= 0 {
		t.Fatalf("expected positive ScrollY after jumping to line 55, got %.2f", scrollBottom)
	}
	paneRect, okPane := tt.Find("Source Pane")
	if !okPane {
		t.Fatal("missing Source Pane bounds")
	}
	imeBottom := assertCaretAligned(t, tt, model, "Source Pane", 1.5)
	if imeBottom.Y < paneRect.Y || imeBottom.Y+imeBottom.H > paneRect.Y+paneRect.H {
		t.Fatalf("scrolled caret outside visible Source Pane bounds: caret=%+v pane=%+v", imeBottom, paneRect)
	}

	// Jump back near top using MoveCaretAndRefresh + ScrollToLine(2).
	off5 := strings.Index(docStr, "Line 005") + 4
	model.Controller.MoveCaretAndRefresh(off5)
	model.Controller.ScrollToLine(2)
	tt.Frame()
	tt.Frame()

	if sess.State.ScrollY() >= scrollBottom {
		t.Fatalf("expected ScrollY to decrease after scrolling back to line 2: before=%.2f after=%.2f", scrollBottom, sess.State.ScrollY())
	}
	imeTop := assertCaretAligned(t, tt, model, "Source Pane", 1.5)
	if imeTop.Y < paneRect.Y || imeTop.Y+imeTop.H > paneRect.Y+paneRect.H {
		t.Fatalf("top-scrolled caret outside Source Pane bounds: caret=%+v pane=%+v", imeTop, paneRect)
	}

	assertNoReactiveWarnings(t, tt)
}

func TestIMEDPI_LivePreviewCaretTrackingAnd20PreeditUpdates(t *testing.T) {
	timer := time.AfterFunc(15*time.Second, func() {
		panic("DEADLOCK DETECTED: TestIMEDPI_LivePreviewCaretTrackingAnd20PreeditUpdates exceeded 15s")
	})
	defer timer.Stop()

	content := richIMEDPIDocument()
	model, reg, tt, _ := setupIMEDPIShell(t, "lp-ime.md", content, 960, 800)

	targetOff := strings.Index(content, "Target line: ") + len("Target line: ")

	// Measure Source-mode Y at Target line for comparison against LivePreview block layout.
	if _, err := model.Dispatch(context.Background(), ActionModeSource); err != nil {
		t.Fatalf("dispatch %s: %v", ActionModeSource, err)
	}
	tt.Frame()
	model.Controller.MoveCaretAndRefresh(targetOff)
	tt.Frame()
	srcTargetCaret := assertCaretAligned(t, tt, model, "Source Pane", 1.5)

	// Switch to LivePreview and settle frames (letting async math/Mermaid blocks mount).
	if _, err := model.Dispatch(context.Background(), ActionModeLivePreview); err != nil {
		t.Fatalf("dispatch %s: %v", ActionModeLivePreview, err)
	}
	for i := 0; i < 6; i++ {
		tt.Frame()
		time.Sleep(15 * time.Millisecond)
	}

	model.Controller.MoveCaretAndRefresh(targetOff)
	tt.Frame()
	tt.Frame()
	lpTargetCaret := assertCaretAligned(t, tt, model, "LivePreview Active Block", 1.5)
	if absF32(lpTargetCaret.Y-srcTargetCaret.Y) < 10.0 {
		t.Fatalf("expected LivePreview block heights (H1 + math + Mermaid) to shift Target line Y vs Source: srcY=%.2f lpY=%.2f",
			srcTargetCaret.Y, lpTargetCaret.Y)
	}

	// Jump caret INTO the folded display math block and verify ActiveBlockIndex unfolds + caret tracks.
	mathOff := strings.Index(content, "x^2 + y^2 = 1")
	model.Controller.MoveCaretAndRefresh(mathOff)
	tt.Frame()
	tt.Frame()
	snap := reg.Snapshot()
	if snap.ActiveBlockIndex == nil || *snap.ActiveBlockIndex != 2 {
		t.Fatalf("expected math block index 2 to activate when caret moved inside, got %+v", snap.ActiveBlockIndex)
	}
	mathCaret := assertCaretAligned(t, tt, model, "LivePreview Active Block", 1.5)
	if mathCaret.Y >= lpTargetCaret.Y {
		t.Fatalf("expected math caret Y (%.2f) above Target line Y (%.2f)", mathCaret.Y, lpTargetCaret.Y)
	}

	// Return to Target line end and perform 20 consecutive preedit composition updates.
	model.Controller.MoveCaretAndRefresh(targetOff)
	tt.Frame()
	tt.Frame()
	baseCaret := assertCaretAligned(t, tt, model, "LivePreview Active Block", 1.5)

	const preeditFull = "zhongwenyinyuceshish"
	if len(preeditFull) != 20 {
		t.Fatalf("internal test bug: preeditFull length = %d, want 20", len(preeditFull))
	}
	var prevX float32 = baseCaret.X
	for i := 1; i <= len(preeditFull); i++ {
		prefix := preeditFull[:i]
		tt.Compose(prefix, utf8.RuneCountInString(prefix))
		if !tt.TextInputState().Active {
			t.Fatalf("step %d (%q): expected TextInputState.Active=true", i, prefix)
		}
		stepCaret := assertCaretAligned(t, tt, model, "LivePreview Active Block", 1.5)
		if stepCaret.X < prevX-0.5 {
			t.Fatalf("step %d (%q): preedit caret moved backwards from %.2f to %.2f", i, prefix, prevX, stepCaret.X)
		}
		prevX = stepCaret.X
	}
	if prevX <= baseCaret.X+40 {
		t.Fatalf("expected 20-char preedit to advance caret substantially: base=%.2f final=%.2f", baseCaret.X, prevX)
	}

	tt.Type("中文测试")
	tt.Frame()
	sess := model.ActiveSession()
	if !strings.Contains(sess.Buffer.String(), "Target line: 中文测试") {
		t.Fatalf("expected committed preedit text in LivePreview buffer, got %q", sess.Buffer.String())
	}
	assertCaretAligned(t, tt, model, "LivePreview Active Block", 1.5)

	assertNoReactiveWarnings(t, tt)
}

func TestIMEDPI_SplitModeCaretTracking(t *testing.T) {
	timer := time.AfterFunc(15*time.Second, func() {
		panic("DEADLOCK DETECTED: TestIMEDPI_SplitModeCaretTracking exceeded 15s")
	})
	defer timer.Stop()

	content := richIMEDPIDocument()
	model, _, tt, _ := setupIMEDPIShell(t, "split-ime.md", content, 1180, 760)

	if _, err := model.Dispatch(context.Background(), ActionModeSplit); err != nil {
		t.Fatalf("dispatch %s: %v", ActionModeSplit, err)
	}
	tt.Frame()
	tt.Frame()

	srcRect, okSrc := tt.Find("Source Pane")
	prevRect, okPrev := tt.Find("Preview Pane")
	if !okSrc || !okPrev {
		t.Fatalf("expected both Source Pane and Preview Pane in Split mode: okSrc=%v okPrev=%v", okSrc, okPrev)
	}

	model.Controller.MoveCaretAndRefresh(0)
	tt.Frame()
	c0 := assertCaretAligned(t, tt, model, "Source Pane", 1.5)

	targetOff := strings.Index(content, "Target line: ") + len("Target line: ")
	model.Controller.MoveCaretAndRefresh(targetOff)
	tt.Frame()
	cTarget := assertCaretAligned(t, tt, model, "Source Pane", 1.5)

	if cTarget.Y <= c0.Y || cTarget.X < srcRect.X || cTarget.X >= prevRect.X {
		t.Fatalf("expected Split caret inside left Source Pane and below line 0: c0=%+v cTarget=%+v src=%+v prev=%+v",
			c0, cTarget, srcRect, prevRect)
	}

	assertNoReactiveWarnings(t, tt)
}

func TestIMEDPI_ScaleTransitionsPreserveLogicalCaretAndPhysicalPixels(t *testing.T) {
	timer := time.AfterFunc(15*time.Second, func() {
		panic("DEADLOCK DETECTED: TestIMEDPI_ScaleTransitionsPreserveLogicalCaretAndPhysicalPixels exceeded 15s")
	})
	defer timer.Stop()

	modes := []struct {
		name      string
		action    string
		paneLabel string
	}{
		{name: "Source", action: ActionModeSource, paneLabel: "Source Pane"},
		{name: "LivePreview", action: ActionModeLivePreview, paneLabel: "LivePreview Active Block"},
	}

	content := richIMEDPIDocument()
	for _, tc := range modes {
		t.Run(tc.name, func(t *testing.T) {
			model, _, tt, _ := setupIMEDPIShell(t, "dpi-"+strings.ToLower(tc.name)+".md", content, 1200, 800)

			if _, err := model.Dispatch(context.Background(), tc.action); err != nil {
				t.Fatalf("dispatch %s: %v", tc.action, err)
			}
			for i := 0; i < 4; i++ {
				tt.Frame()
				time.Sleep(10 * time.Millisecond)
			}

			targetOff := strings.Index(content, "Target line: ") + len("Target line: ")
			model.Controller.MoveCaretAndRefresh(targetOff)
			tt.Frame()
			tt.Frame()

			baseCanvas, okCanvas := tt.Find("Editor Canvas")
			if !okCanvas {
				t.Fatal("missing Editor Canvas bounds")
			}
			baseCaret := assertCaretAligned(t, tt, model, tc.paneLabel, 1.5)

			for _, sc := range []float32{1.0, 1.5, 2.0, 1.0} {
				tt.SetScale(sc)
				tt.Frame()

				imgB := tt.Image().Bounds()
				wantW := int(math.Round(float64(1200 * sc)))
				wantH := int(math.Round(float64(800 * sc)))
				if imgB.Dx() != wantW || imgB.Dy() != wantH {
					t.Fatalf("%s scale=%.2f: physical image bounds = %dx%d, want %dx%d",
						tc.name, sc, imgB.Dx(), imgB.Dy(), wantW, wantH)
				}

				canvas, okC := tt.Find("Editor Canvas")
				if !okC {
					t.Fatalf("%s scale=%.2f: missing Editor Canvas", tc.name, sc)
				}
				if absF32(canvas.W-baseCanvas.W) > 1.0 || absF32(canvas.H-baseCanvas.H) > 1.0 {
					t.Fatalf("%s scale=%.2f: logical Editor Canvas drifted: got=%+v want=%+v", tc.name, sc, canvas, baseCanvas)
				}

				caret := assertCaretAligned(t, tt, model, tc.paneLabel, 1.5)
				if absF32(caret.X-baseCaret.X) > 8.0 || absF32(caret.Y-baseCaret.Y) > 16.0 {
					t.Fatalf("%s scale=%.2f: TextCaret did not stay in logical DIPs (likely scaled by physical DPI): base=%+v got=%+v",
						tc.name, sc, baseCaret, caret)
				}

				if sc >= 1.5 {
					bright := countViewportTextPixels(tt, canvas, sc)
					if bright < 1500 {
						t.Fatalf("%s scale=%.2f: expected crisp rasterized text pixels (>= 1500), got %d", tc.name, sc, bright)
					}
				}
			}

			assertNoReactiveWarnings(t, tt)
		})
	}
}
