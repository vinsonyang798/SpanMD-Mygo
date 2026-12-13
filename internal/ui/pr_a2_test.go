package ui

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"spanmd/internal/automation"
	"spanmd/internal/doc"
	spanfs "spanmd/internal/fs"
	"spanmd/internal/render"
)

func openPRTestShell(t *testing.T, initialMD string, mode doc.EditorMode, w, h float32) (*WorkspaceModel, *automation.Registry, *ui.Tester, func()) {
	t.Helper()
	svc, err := render.NewEngineService()
	if err != nil {
		t.Fatalf("NewEngineService: %v", err)
	}
	t.Cleanup(func() { _ = svc.Close() })

	tmp := t.TempDir()
	docPath := filepath.Join(tmp, "pr-a2.md")
	if err := os.WriteFile(docPath, []byte(initialMD), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	reg := automation.NewRegistry()
	model := NewWorkspaceModel(spanfs.NewDefaultFs(), svc, reg)
	drainMain := attachTesterMainQueue(model)
	if err := model.OpenPath(context.Background(), docPath); err != nil {
		model.StopWatching()
		t.Fatalf("OpenPath: %v", err)
	}
	model.SetMode(mode)

	shell := NewShell(model, nil)
	tt := ui.NewTesterWith(shell.Build, w, h, ui.TesterOptions{Dark: true})
	t.Cleanup(func() {
		model.StopWatching()
		drainMain()
		tt.Close()
	})
	tt.Frame()
	drainMain()
	tt.Frame()
	return model, reg, tt, drainMain
}

func TestB1_AltUpDownMoveLinesAndOutlineAltPageUpDown(t *testing.T) {
	md := strings.Join([]string{
		"# Section One",
		"Line A",
		"Line B",
		"Line C",
		"",
		"# Section Two",
		"| Name | Role |",
		"| :--- | :--- |",
		"| Alice | Lead |",
		"| Bob | Dev |",
		"",
		"```go",
		"x := 1",
		"y := 2",
		"```",
		"After Fence",
	}, "\n")

	model, _, tt, drainMain := openPRTestShell(t, md, doc.ModeSource, 1080, 720)
	if !tt.Focused("Code editor") {
		_ = tt.Focus("Code editor")
		tt.Frame()
	}

	// 1. Source mode Alt+Down / Alt+Up swaps lines.
	sess := model.ActiveSession()
	lineBOff := strings.Index(sess.NormalizedSource(), "Line B")
	model.SetCursorByte(lineBOff)
	tt.Frame()
	drainMain()

	tt.Key(ui.Alt, ui.KeyDown)
	tt.Frame()
	drainMain()
	got := sess.NormalizedSource()
	if !strings.Contains(got, "Line A\nLine C\nLine B\n") {
		t.Fatalf("Source Alt+Down failed to swap Line B below Line C:\n%s", got)
	}

	tt.Key(ui.Alt, ui.KeyUp)
	tt.Frame()
	drainMain()
	got = sess.NormalizedSource()
	if !strings.Contains(got, "Line A\nLine B\nLine C\n") {
		t.Fatalf("Source Alt+Up failed to swap Line B back above Line C:\n%s", got)
	}

	// 2. IME guards (preedit + native Compose) block Alt+Down without mutating buffer.
	model.SetIMEPreedit("zh")
	beforeIME := sess.NormalizedSource()
	tt.Key(ui.Alt, ui.KeyDown)
	tt.Frame()
	drainMain()
	if sess.NormalizedSource() != beforeIME {
		t.Fatalf("expected Model IME preedit to block Alt+Down")
	}
	model.SetIMEPreedit("")

	tt.Compose("ni", 2)
	if !model.IsNativeIMEComposing() {
		t.Fatalf("expected IsNativeIMEComposing=true after tt.Compose")
	}
	duringIME := sess.NormalizedSource()
	tt.Key(ui.Alt, ui.KeyDown)
	tt.Frame()
	drainMain()
	if sess.NormalizedSource() != duringIME {
		t.Fatalf("expected native IME composition to block Alt+Down:\ngot:\n%s\nwant:\n%s", sess.NormalizedSource(), duringIME)
	}
	tt.Compose("", 0)
	if model.IsNativeIMEComposing() {
		t.Fatalf("expected IsNativeIMEComposing=false after cancelling composition")
	}

	// 3. Alt+PageDown / Alt+PageUp jump outline headings cleanly without modifying text.
	head0Off := 0
	model.SetCursorByte(head0Off)
	tt.Frame()
	beforeJump := sess.NormalizedSource()
	tt.Key(ui.Alt, ui.KeyPageDown)
	tt.Frame()
	drainMain()
	if model.ActiveHeadingIdxSig.Peek() != 1 {
		t.Fatalf("Alt+PageDown ActiveHeadingIdx=%d, want 1", model.ActiveHeadingIdxSig.Peek())
	}
	if sess.NormalizedSource() != beforeJump {
		t.Fatalf("Alt+PageDown must not edit document text")
	}
	tt.Key(ui.Alt, ui.KeyPageUp)
	tt.Frame()
	drainMain()
	if model.ActiveHeadingIdxSig.Peek() != 0 {
		t.Fatalf("Alt+PageUp ActiveHeadingIdx=%d, want 0", model.ActiveHeadingIdxSig.Peek())
	}

	// 4. Read mode ignores Alt+Down cleanly.
	model.SetMode(doc.ModeRead)
	tt.Frame()
	drainMain()
	tt.Frame()
	tt.Key(ui.Alt, ui.KeyDown)
	tt.Frame()
	drainMain()
	if sess.NormalizedSource() != beforeJump {
		t.Fatalf("ModeRead Alt+Down must not mutate document")
	}

	// 5. LivePreview atomic fence jump (single Ctrl+Z undo) + rendered table body row swap.
	model.SetMode(doc.ModeLivePreview)
	tt.Frame()
	drainMain()
	tt.Frame()
	_ = tt.Focus("Code editor")
	tt.Frame()

	fenceOff := strings.Index(sess.NormalizedSource(), "```go")
	model.SetCursorByte(fenceOff)
	tt.Frame()
	drainMain()
	tt.Key(ui.Alt, ui.KeyDown)
	tt.Frame()
	drainMain()
	tt.Frame()
	afterFenceDown := sess.NormalizedSource()
	if !strings.Contains(afterFenceDown, "After Fence\n```go\nx := 1\ny := 2\n```") {
		t.Fatalf("expected LivePreview Alt+Down on fence opener to move entire fence past paragraph:\n%s", afterFenceDown)
	}

	tt.Key(ui.Cmd, ui.KeyZ)
	tt.Frame()
	drainMain()
	tt.Frame()
	if sess.NormalizedSource() != beforeJump {
		t.Fatalf("expected single Ctrl+Z to undo entire atomic fence move:\n%s", sess.NormalizedSource())
	}

	// Rendered table cell: Alt+Up blocked at header/separator; Alt+Down swaps Alice & Bob.
	rAlice, ok := tt.Find("Alice")
	if !ok {
		t.Fatalf("expected rendered table cell 'Alice', texts=%v", tt.Texts())
	}
	tt.ClickAt(ui.Point{X: rAlice.X + rAlice.W*0.5, Y: rAlice.Y + rAlice.H*0.5})
	tt.Frame()
	drainMain()
	tt.Frame()

	beforeSwap := sess.NormalizedSource()
	tt.Key(ui.Alt, ui.KeyUp)
	tt.Frame()
	drainMain()
	if sess.NormalizedSource() != beforeSwap {
		t.Fatalf("expected Alt+Up on first body row blocked at separator:\n%s", sess.NormalizedSource())
	}

	tt.Key(ui.Alt, ui.KeyDown)
	tt.Frame()
	drainMain()
	tt.Frame()
	afterRowSwap := sess.NormalizedSource()
	if !strings.Contains(afterRowSwap, "| Bob | Dev |\n| Alice | Lead |") {
		t.Fatalf("expected Alt+Down on active table body cell to swap rows:\n%s", afterRowSwap)
	}
}

func TestP1_11_SearchCountUpdatesAfterCutUndoAndFormat(t *testing.T) {
	md := strings.Join([]string{
		"# Title",
		"needle one",
		"needle two",
		"| Col |",
		"| --- |",
		"| needle three |",
		"needle four",
	}, "\n")

	model, _, tt, drainMain := openPRTestShell(t, md, doc.ModeSource, 1080, 720)
	sess := model.ActiveSession()

	model.OpenSearch()
	model.UpdateSearchQuery("needle")
	tt.Frame()
	drainMain()
	if got := model.SearchCountSig.Peek(); got != "1 / 4" {
		t.Fatalf("initial SearchCount=%q, want %q", got, "1 / 4")
	}

	// Cut one "needle" -> count must immediately drop to 3.
	firstOff := strings.Index(sess.NormalizedSource(), "needle one")
	model.SelectByteRange(firstOff, firstOff+len("needle"))
	tt.Frame()
	drainMain()
	if _, err := model.Dispatch(context.Background(), ActionEditorCut); err != nil {
		t.Fatalf("ActionEditorCut: %v", err)
	}
	drainMain()
	tt.Frame()
	if got := model.SearchCountSig.Peek(); !strings.HasSuffix(got, "/ 3") {
		t.Fatalf("after Cut SearchCount=%q, want .../ 3", got)
	}

	// Undo restores to 4.
	if _, err := model.Dispatch(context.Background(), ActionEditorUndo); err != nil {
		t.Fatalf("ActionEditorUndo: %v", err)
	}
	drainMain()
	tt.Frame()
	if got := model.SearchCountSig.Peek(); !strings.HasSuffix(got, "/ 4") {
		t.Fatalf("after Undo SearchCount=%q, want .../ 4", got)
	}

	// Redo drops back to 3.
	if _, err := model.Dispatch(context.Background(), ActionEditorRedo); err != nil {
		t.Fatalf("ActionEditorRedo: %v", err)
	}
	drainMain()
	tt.Frame()
	if got := model.SearchCountSig.Peek(); !strings.HasSuffix(got, "/ 3") {
		t.Fatalf("after Redo SearchCount=%q, want .../ 3", got)
	}

	// FormatBold on "needle" stays 3/3 (or updates after replacing via table cell edit).
	if _, _, ok := model.ApplyTableCellEdit(3, 1, 0, "replaced"); !ok {
		t.Fatal("ApplyTableCellEdit failed")
	}
	drainMain()
	tt.Frame()
	if got := model.SearchCountSig.Peek(); !strings.HasSuffix(got, "/ 2") {
		t.Fatalf("after ApplyTableCellEdit replacing table match SearchCount=%q, want .../ 2", got)
	}
}

func TestP1_05_ShiftTabUnindentedKeepsEditorFocus(t *testing.T) {
	md := strings.Join([]string{
		"# Heading",
		"unindented line",
		"    indented line",
		"```mermaid",
		"graph TD",
		"A-->B",
		"```",
		"```c",
		"int x = 1;",
		"```",
	}, "\n")

	for _, mode := range []doc.EditorMode{doc.ModeSource, doc.ModeSplit, doc.ModeLivePreview} {
		t.Run(mode.ID(), func(t *testing.T) {
			model, _, tt, drainMain := openPRTestShell(t, md, mode, 1080, 720)
			if !tt.Focused("Code editor") {
				_ = tt.Focus("Code editor")
				tt.Frame()
			}
			sess := model.ActiveSession()

			for _, target := range []string{"unindented line", "graph TD", "int x = 1;"} {
				off := strings.Index(sess.NormalizedSource(), target)
				model.SetCursorByte(off)
				tt.Frame()
				drainMain()

				tt.Key(ui.Shift, ui.KeyTab)
				tt.Frame()
				drainMain()

				if !tt.Focused("Code editor") {
					t.Fatalf("mode=%s target=%q: Shift+Tab escaped editor focus!", mode.ID(), target)
				}
				if active, _ := tt.TextInputActive(); !active {
					t.Fatalf("mode=%s target=%q: TextInputActive became false after Shift+Tab", mode.ID(), target)
				}
			}

			// Indented line still outdents while keeping focus.
			indOff := strings.Index(sess.NormalizedSource(), "    indented line") + 4
			model.SetCursorByte(indOff)
			tt.Frame()
			drainMain()
			tt.Key(ui.Shift, ui.KeyTab)
			tt.Frame()
			drainMain()
			if !tt.Focused("Code editor") {
				t.Fatalf("mode=%s: Shift+Tab on indented line lost focus", mode.ID())
			}
			if !strings.Contains(sess.NormalizedSource(), "\n  indented line\n") {
				t.Fatalf("mode=%s: expected Shift+Tab to outdent 4 spaces to 2 spaces:\n%s", mode.ID(), sess.NormalizedSource())
			}
			tt.Key(ui.Shift, ui.KeyTab)
			tt.Frame()
			drainMain()
			if !tt.Focused("Code editor") {
				t.Fatalf("mode=%s: second Shift+Tab lost focus", mode.ID())
			}
			if !strings.Contains(sess.NormalizedSource(), "\nindented line\n") {
				t.Fatalf("mode=%s: expected second Shift+Tab to outdent to column 0:\n%s", mode.ID(), sess.NormalizedSource())
			}
		})
	}
}

func TestP1_07_InlineCodeBacktickStepOverMidSpanAndIMECommit(t *testing.T) {
	// (a) Closing backtick step-over without breaking fenced code blocks.
	t.Run("ClosingStepOverAndFencePreserved", func(t *testing.T) {
		md := "Use `fmt` and\n```go\nx := 1\n```\n"
		model, _, tt, drainMain := openPRTestShell(t, md, doc.ModeSource, 1080, 720)
		_ = tt.Focus("Code editor")
		tt.Frame()
		sess := model.ActiveSession()

		closePos := strings.Index(sess.NormalizedSource(), "`fmt`") + len("`fmt")
		model.SetCursorByte(closePos)
		tt.Frame()
		drainMain()

		tt.Type("`")
		tt.Frame()
		drainMain()
		if sess.NormalizedSource() != md {
			t.Fatalf("closing backtick step-over modified buffer: got %q, want %q", sess.NormalizedSource(), md)
		}
		if pos := model.Controller.Selection().Head; pos != closePos+1 {
			t.Fatalf("caret after closing step-over=%d, want %d", pos, closePos+1)
		}

		// Placing caret on closing fence backtick still inserts literal backtick / doesn't break fence.
		fenceEnd := strings.Index(sess.NormalizedSource(), "```\n")
		model.SetCursorByte(fenceEnd + 2)
		tt.Frame()
		tt.Type("x")
		tt.Frame()
		drainMain()
		if !strings.Contains(sess.NormalizedSource(), "``x`") {
			t.Fatalf("expected fenced code line edit unaffected by inline step-over, got %q", sess.NormalizedSource())
		}
	})

	// (b) LivePreview mid-span literal backtick upgrades to CommonMark double-backtick.
	t.Run("LivePreviewMidSpanUpgrade", func(t *testing.T) {
		md := "Run `ab` end"
		model, _, tt, drainMain := openPRTestShell(t, md, doc.ModeLivePreview, 1080, 720)
		_ = tt.Focus("Code editor")
		tt.Frame()
		sess := model.ActiveSession()

		midOff := strings.Index(sess.NormalizedSource(), "ab") + 1
		model.SetCursorByte(midOff)
		tt.Frame()
		drainMain()

		tt.Type("`")
		tt.Frame()
		drainMain()
		want := "Run ``a`b`` end"
		if got := sess.NormalizedSource(); got != want {
			t.Fatalf("LivePreview mid-span literal backtick got %q, want %q", got, want)
		}
	})

	// (c2) Start + ` + IME commit containing trailing backtick deduplicates closer.
	t.Run("IMECommitTrailingBacktickDedup", func(t *testing.T) {
		md := "Start "
		model, _, tt, drainMain := openPRTestShell(t, md, doc.ModeSource, 1080, 720)
		_ = tt.Focus("Code editor")
		tt.Frame()
		sess := model.ActiveSession()

		model.SetCursorByte(len(md))
		tt.Frame()
		drainMain()

		tt.Type("`")
		tt.Frame()
		drainMain()

		tt.Compose("daima", 5)
		tt.Type("代码😀`")
		tt.Frame()
		drainMain()
		tt.Frame()

		want := "Start `代码😀`"
		if got := sess.NormalizedSource(); got != want {
			t.Fatalf("IME commit trailing backtick dedup got %q, want %q", got, want)
		}
	})
}

func TestP1_13_Table6x3EOFUndoAfterExitRefocusesCell(t *testing.T) {
	md := strings.Join([]string{
		"| C1 | C2 | C3 |",
		"| :--- | :--- | :--- |",
		"| r1c1 | r1c2 | r1c3 |",
		"| r2c1 | r2c2 | r2c3 |",
		"| r3c1 | r3c2 | r3c3 |",
		"| r4c1 | r4c2 | r4c3 |",
		"| r5c1 | r5c2 | r5c3 |",
	}, "\n")

	t.Run("UndoAfterDoubleEnterExitRefocusesCell", func(t *testing.T) {
		model, _, tt, drainMain := openPRTestShell(t, md, doc.ModeLivePreview, 1080, 720)
		sess := model.ActiveSession()

		r5, ok := tt.Find("r5c1")
		if !ok {
			t.Fatalf("expected r5c1 rendered in 6x3 table, texts=%v", tt.Texts())
		}
		tt.ClickAt(ui.Point{X: r5.X + r5.W*0.5, Y: r5.Y + r5.H*0.5})
		tt.Frame()
		drainMain()
		tt.Frame()

		// Append empty row 6 via Enter, then exit via second Enter.
		tt.Key(0, ui.KeyEnter)
		tt.Frame()
		drainMain()
		tt.Frame()
		tt.Key(0, ui.KeyEnter)
		tt.Frame()
		drainMain()
		tt.Frame()

		if !tt.Focused("Code editor") {
			t.Fatalf("expected double-Enter exit below table to focus Code editor")
		}

		// Undo after exiting EOF table must refocus restored cell inside table, not stay stuck below.
		tt.Key(ui.Cmd, ui.KeyZ)
		tt.Frame()
		drainMain()
		tt.Frame()
		drainMain()
		tt.Frame()

		if tt.Focused("Code editor") {
			t.Fatalf("expected Ctrl+Z after EOF table exit to refocus restored table cell")
		}
		tt.Type("_RESTORED")
		tt.Frame()
		drainMain()
		tt.Frame()

		got := sess.NormalizedSource()
		if !strings.Contains(got, "_RESTORED") {
			t.Fatalf("expected typing after Ctrl+Z recovery to land in table cell:\n%s", got)
		}
		if strings.Contains(got, "\n_RESTORED") {
			t.Fatalf("typing after Ctrl+Z leaked below table instead of editing table cell:\n%s", got)
		}
	})

	t.Run("UndoShrinkingActiveRowRestoresEditorFocus", func(t *testing.T) {
		model, _, tt, drainMain := openPRTestShell(t, md, doc.ModeLivePreview, 1080, 720)
		sess := model.ActiveSession()

		r5, ok := tt.Find("r5c1")
		if !ok {
			t.Fatalf("expected r5c1 rendered in 6x3 table, texts=%v", tt.Texts())
		}
		tt.ClickAt(ui.Point{X: r5.X + r5.W*0.5, Y: r5.Y + r5.H*0.5})
		tt.Frame()
		drainMain()
		tt.Frame()

		tt.Key(0, ui.KeyEnter)
		tt.Frame()
		drainMain()
		tt.Frame()
		if _, err := model.Dispatch(context.Background(), ActionEditorUndo); err != nil {
			t.Fatalf("ActionEditorUndo: %v", err)
		}
		tt.Frame()
		drainMain()
		tt.Frame()

		if got := sess.NormalizedSource(); got != md {
			t.Fatalf("expected Undo of appended row to restore table:\n%s", got)
		}
		if !tt.Focused("Code editor") {
			t.Fatalf("expected Undo shrinking away active row to restore focus to Code editor")
		}
	})
}

func TestP2_06_ReadModeInitialSpacePagingAndTallMermaidScale(t *testing.T) {
	t.Run("InitialSpacePagingSmallDoc", func(t *testing.T) {
		var sb strings.Builder
		for i := 1; i <= 40; i++ {
			fmt.Fprintf(&sb, "## Heading %d\n\nParagraph content line %d with enough text to wrap cleanly across the viewport.\n\n", i, i)
		}
		model, _, tt, drainMain := openPRTestShell(t, sb.String(), doc.ModeRead, 900, 500)

		active, _ := tt.TextInputActive()
		if active {
			t.Fatalf("expected Read mode initial TextInputActive=false")
		}
		if y0 := model.ReadScroll.Y(); y0 != 0 {
			t.Fatalf("expected initial ReadScroll.Y()=0, got %v", y0)
		}
		tt.Key(0, ui.KeySpace)
		tt.Frame()
		drainMain()
		y1 := model.ReadScroll.Y()
		if y1 <= 0 {
			t.Fatalf("expected initial Space in Read mode (col) to page down without clicking, got y=%v", y1)
		}

		tt.Key(ui.Shift, ui.KeySpace)
		tt.Frame()
		drainMain()
		if y2 := model.ReadScroll.Y(); y2 >= y1 {
			t.Fatalf("expected Shift+Space to page up, y2=%v >= y1=%v", y2, y1)
		}
	})

	t.Run("InitialSpacePagingLargeVirtualizedList", func(t *testing.T) {
		var sb strings.Builder
		for i := 1; i <= 90; i++ {
			fmt.Fprintf(&sb, "## Block Heading %d\n\nVirtualized read paragraph %d.\n\n", i, i)
		}
		model, _, tt, drainMain := openPRTestShell(t, sb.String(), doc.ModeRead, 900, 500)

		active, _ := tt.TextInputActive()
		if active {
			t.Fatalf("expected virtualized Read mode initial TextInputActive=false")
		}
		tt.Key(0, ui.KeySpace)
		tt.Frame()
		drainMain()
		y1 := model.ReadScroll.Y()
		if y1 <= 0 {
			t.Fatalf("expected initial Space in Read mode (listEl >64 blocks) to page down, got y=%v", y1)
		}
	})

	t.Run("TallMermaidUsesLegibleScrollViewport", func(t *testing.T) {
		tallMD := strings.Join([]string{
			"```mermaid",
			"flowchart TD",
			"    N1[Step One] --> N2[Step Two]",
			"    N2 --> N3[Step Three]",
			"    N3 --> N4[Step Four]",
			"    N4 --> N5[Step Five]",
			"    N5 --> N6[Step Six]",
			"    N6 --> N7[Step Seven]",
			"    N7 --> N8[Step Eight]",
			"    N8 --> N9[Step Nine]",
			"    N9 --> N10[Step Ten]",
			"    N10 --> N11[Step Eleven]",
			"    N11 --> N12[Step Twelve]",
			"```",
		}, "\n")
		_, _, ttTall, _ := openPRTestShell(t, tallMD, doc.ModeRead, 1080, 720)
		if !ttTall.HasText("Mermaid Diagram (scroll)") {
			t.Fatalf("expected tall Mermaid diagram to render scrollable legible container, texts=%v", ttTall.Texts())
		}

		smallMD := strings.Join([]string{
			"```mermaid",
			"flowchart LR",
			"    A[Start] --> B[Done]",
			"```",
		}, "\n")
		_, _, ttSmall, _ := openPRTestShell(t, smallMD, doc.ModeRead, 1080, 720)
		if !ttSmall.HasText("Mermaid Diagram") || ttSmall.HasText("Mermaid Diagram (scroll)") {
			t.Fatalf("expected standard Mermaid diagram without scroll label, texts=%v", ttSmall.Texts())
		}
	})
}
