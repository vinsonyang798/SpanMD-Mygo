package doc

import (
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/egoist/mygo/ui/markdown/parser"
)

func TestTableColumnWidthsNoZeroOrStarvation(t *testing.T) {
	headers := []string{"模块", "状态", "详细说明描述字段很长以测试上限夹紧"}
	rows := [][]string{
		{"fs", "OK", "本地与 WSL2 9P 异步轮询监控实现说明"},
		{"doc", "OK", "单 Buffer 与 LivePreview 投影器"},
	}

	widths := TableColumnWidths(headers, rows, 680)
	if len(widths) != 3 {
		t.Fatalf("len(widths) = %d, want 3", len(widths))
	}
	var sum float32
	for i, w := range widths {
		if w < MinTableColWidthPx {
			t.Fatalf("col %d width %.2f < MinTableColWidthPx %.2f", i, w, MinTableColWidthPx)
		}
		sum += w
	}
	if sum > 680 {
		t.Fatalf("sum(widths)=%.2f exceeds availablePx=680", sum)
	}
	if widths[2] <= widths[1] {
		t.Fatalf("CJK wider column %f should exceed short ASCII column %f", widths[2], widths[1])
	}

	if narrow := TableColumnWidths([]string{"a", "b", "c"}, nil, 100); len(narrow) != 3 || narrow[0] != MinTableColWidthPx {
		t.Fatalf("narrow clamp unexpected: %v", narrow)
	}
	if empty := TableColumnWidths(nil, nil, 600); empty != nil {
		t.Fatalf("empty table should return nil widths, got %v", empty)
	}
}

func TestLivePreviewCJKSpanAccuracyAndTaskOffsets(t *testing.T) {
	doc := strings.Join([]string{
		"## 中文标题",
		"",
		"包含 **加粗中文**、*斜体中文*、`代码片段` 与行内公式 $E = mc^2$。",
		"",
		"- [ ] 中文待办事项",
		"- [x] 已完成任务",
		"",
		"尾部锚点行",
		"",
	}, "\n")

	sess := NewDocumentSession("cjk-lp.md", doc, ModeLivePreview)
	proj := NewLivePreviewProjector()
	tailOff := strings.Index(doc, "尾部锚点行")

	var toggleCalls []string
	hooks := RenderHooks{
		BaseFontSize: 14,
		Dark:         true,
		OnToggleTask: func(start, end int, nextText string) {
			toggleCalls = append(toggleCalls, sess.Buffer.Slice(start, end)+"->"+nextText)
			sess.ApplyEdit(start, end, nextText)
		},
		RenderInlineMath: func(tex string, size float32) (float32, func(e ui.Element, r editor.Replacement)) {
			return 58, func(e ui.Element, _ editor.Replacement) {}
		},
	}

	res := proj.Project(sess, []editor.Selection{{Anchor: tailOff, Head: tailOff}}, hooks)
	var replaced []string
	for _, r := range res.Replacements {
		replaced = append(replaced, doc[r.Start:r.End])
	}
	joined := strings.Join(replaced, "|")
	for _, want := range []string{"## ", "**", "*", "`", "$E = mc^2$", "[ ]", "[x]"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("missing folded token %q in replacements %v", want, replaced)
		}
	}

	// Simulate clicking the unchecked "[ ]" replacement and verify exact UTF-8 buffer edit.
	var taskRepl editor.Replacement
	foundTask := false
	for _, r := range res.Replacements {
		if r.Label == "Task unchecked" {
			taskRepl = r
			foundTask = true
			break
		}
	}
	if !foundTask || doc[taskRepl.Start:taskRepl.End] != "[ ]" {
		t.Fatalf("unexpected task replacement: found=%v span=%q", foundTask, doc[taskRepl.Start:taskRepl.End])
	}
	hooks.OnToggleTask(taskRepl.Start, taskRepl.End, "[x]")
	if !strings.Contains(sess.Buffer.String(), "- [x] 中文待办事项") {
		t.Fatalf("task toggle corrupted CJK line: %q", sess.Buffer.String())
	}
	if len(toggleCalls) != 1 || toggleCalls[0] != "[ ]->[x]" {
		t.Fatalf("unexpected toggle call log: %v", toggleCalls)
	}
}

func TestLivePreviewActiveBlockAndEnterBlankLine(t *testing.T) {
	doc := strings.Join([]string{
		"# 标题块",
		"",
		"第二块段落",
		"",
		"- 列表项",
		"",
	}, "\n")
	sess := NewDocumentSession("blocks.md", doc, ModeLivePreview)
	proj := NewLivePreviewProjector()
	hooks := RenderHooks{BaseFontSize: 14, Dark: true}

	// Caret on heading block 0.
	res0 := proj.Project(sess, []editor.Selection{{Anchor: 2, Head: 2}}, hooks)
	if res0.ActiveBlockIndex != 0 || res0.ActiveLine != 0 {
		t.Fatalf("expected block 0 line 0, got %+v", res0)
	}

	// Insert newline after heading (Enter creates inter-block blank line on line 1).
	endLine0 := len("# 标题块")
	sess.ApplyEdit(endLine0, endLine0, "\n")
	caretBlank := endLine0 + 1
	resBlank := proj.Project(sess, []editor.Selection{{Anchor: caretBlank, Head: caretBlank}}, hooks)
	if resBlank.ActiveBlockIndex != 0 || resBlank.ActiveLine != 1 {
		t.Fatalf("blank line after block 0 unexpected: %+v", resBlank)
	}
	if resBlank.ActiveBlockStartLine > 0 || resBlank.ActiveBlockEndLine <= 1 {
		t.Fatalf("ActiveBlock line range [%d,%d) failed to cover blank line %d",
			resBlank.ActiveBlockStartLine, resBlank.ActiveBlockEndLine, resBlank.ActiveLine)
	}

	// Block stepping helpers.
	target1, ok := sess.StepNextBlock(0)
	if !ok || !strings.HasPrefix(sess.Buffer.String()[target1:], "第二块段落") {
		t.Fatalf("StepNextBlock(0) = (%d,%v)", target1, ok)
	}
	targetBack, ok := sess.StepPrevBlock(1)
	if !ok || targetBack != endLine0 {
		t.Fatalf("StepPrevBlock(1) = (%d,%v), want %d", targetBack, ok, endLine0)
	}
	if _, ok := sess.ActivateBlock(99); ok {
		t.Fatal("out-of-bounds ActivateBlock unexpectedly succeeded")
	}
}

func TestLivePreviewDarkVisualAndTableHeight(t *testing.T) {
	initial := strings.Join([]string{
		"# SpanMD LivePreview 暗色基线（PR-06）",
		"",
		"正文含 **加粗中文**、*斜体*、`inline_code` 与行内公式 $E = mc^2$ 测试。",
		"",
		"| 模块 | 状态 | 说明（固定像素列宽防膨胀） |",
		"| :--- | :---: | ---: |",
		"| internal/fs | Done | WSL2 9P 轮询 + .gitignore 剪枝 |",
		"| internal/render | Done | 4 级公式降级 + Mermaid Dark |",
		"| internal/doc | PR-06 | 定宽表格块与 LivePreview 投影 |",
		"",
		"$$",
		`\sum_{i=1}^{n} i = \frac{n(n+1)}{2}`,
		"$$",
		"",
		"```mermaid",
		"flowchart LR",
		"  A[Doc] --> B[LivePreview]",
		"```",
		"",
		"```go",
		`func Render() string { return "Pure Go" }`,
		"```",
		"",
		"- [ ] 验证定宽表格块高度",
		"- 普通无序列表条目",
		"",
		"结尾交互验证行",
		"",
	}, "\n")

	sess := NewDocumentSession("live-preview-dark.md", initial, ModeLivePreview)
	proj := NewLivePreviewProjector()

	darkBg := style.Hex("#0D1117")
	darkFg := style.Hex("#E6EDF3")
	cardBg := style.Hex("#161B22")
	borderClr := style.Hex("#30363D")
	accentFg := style.Hex("#79C0FF")
	mathFg := style.Hex("#D2A8FF")

	edTheme := editor.DefaultTheme(ui.DarkTheme())
	edTheme.Background = darkBg
	edTheme.Text = darkFg

	st := &editor.State{
		Buffer:          sess.Buffer,
		Label:           "LivePreview Dark Test",
		Font:            editor.Font{Size: 14},
		LineHeight:      1.5,
		Theme:           edTheme,
		NoScrollPastEnd: true,
	}

	var lastProj ProjectionResult
	hooks := RenderHooks{
		BaseFontSize: 14,
		TableWidthPx: 720,
		Dark:         true,
		OnToggleTask: func(start, end int, nextText string) {
			sess.ApplyEdit(start, end, nextText)
			st.Refresh()
		},
		RenderMath: func(tex string) {
			ui.Column().Style(
				style.Width(680),
				style.Background(cardBg),
				style.BorderWidth(1),
				style.BorderColor(borderClr),
				style.Radius(6),
				style.Padding(8, 14),
				style.Gap(2),
			).Children(func() {
				ui.Text("[Display Math · TierDirect]").Style(style.TextColor(mathFg), style.FontSize(11), style.FontWeight(600))
				ui.Text(tex).Style(style.TextColor(darkFg), style.Font("monospace"), style.FontSize(13))
			})
		},
		RenderMermaid: func(src string) {
			ui.Column().Style(
				style.Width(680),
				style.Background(cardBg),
				style.BorderWidth(1),
				style.BorderColor(borderClr),
				style.Radius(6),
				style.Padding(8, 14),
				style.Gap(4),
			).Children(func() {
				ui.Text("[Mermaid Diagram · Flowchart Dark]").Style(style.TextColor(accentFg), style.FontSize(11), style.FontWeight(600))
				ui.Text("Doc  ──▶  LivePreview").Style(style.TextColor(darkFg), style.FontSize(13), style.FontWeight(600))
			})
		},
		RenderInlineMath: func(tex string, size float32) (float32, func(e ui.Element, r editor.Replacement)) {
			w := float32(len(tex)*8 + 14)
			return w, func(e ui.Element, _ editor.Replacement) {
				e.Style(
					style.Width(w),
					style.Height(size*1.35),
					style.Background(cardBg),
					style.BorderWidth(1),
					style.BorderColor(borderClr),
					style.Radius(4),
					style.Align(style.Center),
					style.Justify(style.Center),
				).Children(func() {
					ui.Text(tex).Style(style.TextColor(mathFg), style.Font("monospace"), style.FontSize(size*0.85))
				})
			}
		},
	}

	const canvasW, canvasH = 960, 720
	tt := ui.NewTesterWith(func() {
		ui.Effect(func() {
			_ = st.Version()
			sels := st.Selections()
			ui.Untrack(func() struct{} {
				lastProj = proj.Project(sess, sels, hooks)
				st.LineBackgrounds = lastProj.LineBackgrounds
				st.SetLineStyles(lastProj.LineStyles)
				st.SetReplacements(lastProj.Replacements)
				st.SetBlocks(lastProj.Blocks)
				return struct{}{}
			})
		})

		ui.Column().Style(
			style.Width(canvasW),
			style.Height(canvasH),
			style.Background(darkBg),
			style.TextColor(darkFg),
			style.Padding(12, 20),
		).Children(func() {
			el := editor.View(st).Style(style.Width(style.Fill), style.Height(style.Fill))
			el.Focus()
		})
	}, canvasW, canvasH, ui.TesterOptions{Dark: true})
	defer tt.Close()

	// 1. Place caret on trailing line via Pitfall 3 Refresh() -> all upper blocks fold!
	tailOff := strings.Index(sess.Buffer.String(), "结尾交互验证行")
	st.Select(tailOff, tailOff)
	st.Refresh()
	tt.Frame()
	tt.Frame()

	if len(lastProj.Blocks) != 3 {
		t.Fatalf("expected 3 folded blocks (Table, Display Math, Mermaid), got %d", len(lastProj.Blocks))
	}
	if len(lastProj.LineStyles) < 3 {
		t.Fatalf("expected heading + code line styles, got %d", len(lastProj.LineStyles))
	}

	// Verify GFM fixed-width table block height is compact (80..160 px, never Pitfall 4 ~760 px).
	var tableStartLine, tableEndLine int
	foundTable := false
	for _, bs := range sess.BlockSpans() {
		if bs.Kind == parser.Table {
			tableStartLine, tableEndLine = bs.StartLine, bs.EndLine
			foundTable = true
			break
		}
	}
	if !foundTable {
		t.Fatal("table block missing from BlockSpans")
	}
	tableH := st.LineTop(tableEndLine) - st.LineTop(tableStartLine)
	t.Logf("LIVE_PREVIEW_TABLE_HEIGHT=%.2f px (lines [%d,%d))", tableH, tableStartLine, tableEndLine)
	if tableH < 80 || tableH > 160 {
		t.Fatalf("Pitfall 4 check failed: table height %.2f px outside natural range [80, 160]", tableH)
	}

	// 2. Drive keyboard moves onto heading line (expand '# ') and back down (re-fold '# ').
	st.Select(strings.Index(sess.Buffer.String(), "正文含"), strings.Index(sess.Buffer.String(), "正文含"))
	st.Refresh()
	tt.Frame()
	tt.Key(0, ui.KeyUp)
	tt.Key(0, ui.KeyUp)
	if hasHeadingFold(lastProj.Replacements) {
		t.Fatal("heading prefix '# ' should expand when KeyUp moves caret onto line 0")
	}
	tt.Key(0, ui.KeyDown)
	tt.Key(0, ui.KeyDown)
	if !hasHeadingFold(lastProj.Replacements) {
		t.Fatal("heading prefix '# ' did not re-fold when KeyDown left line 0")
	}

	// 3. Test KeyEnd + KeyReturn creates a blank line while keeping ActiveBlockIndex stable, then Undo.
	st.Select(2, 2)
	st.Refresh()
	tt.Frame()
	tt.Key(0, ui.KeyEnd)
	tt.Key(0, ui.KeyEnter)
	if lastProj.ActiveBlockIndex != 0 || lastProj.ActiveLine != 1 || lastProj.ActiveBlockEndLine <= 1 {
		t.Fatalf("Return at end of heading broke ActiveBlock tracking: %+v", lastProj)
	}
	if !sess.Undo() {
		t.Fatal("Undo after KeyReturn failed")
	}
	sess.SyncASTIfNeeded()

	// 4. Verify atomic cursor stepping over inline math replacement via KeyRight / KeyLeft.
	verifyAtomicInlineMathStep(t)

	// 5. Park caret on trailing line, click checkbox via UI interaction, capture & validate dark PNG.
	tailOff = strings.Index(sess.Buffer.String(), "结尾交互验证行")
	st.Select(tailOff, tailOff)
	st.Refresh()
	tt.Frame()
	tt.Frame()

	if err := tt.Click("Task unchecked"); err != nil {
		t.Fatalf("clicking interactive task checkbox failed: %v", err)
	}
	tt.Frame()
	tt.Frame()
	if !strings.Contains(sess.Buffer.String(), "- [x] 验证定宽表格块高度") {
		t.Fatalf("clicking task checkbox did not update buffer: %q", sess.Buffer.String())
	}

	img := tt.Image()
	outPath := os.Getenv("SPANMD_PR06_PNG")
	if outPath == "" {
		outPath = filepath.Join(t.TempDir(), "pr06-livepreview-dark.png")
	}
	f, err := os.Create(outPath)
	if err != nil {
		t.Fatalf("create png %s: %v", outPath, err)
	}
	if err := png.Encode(f, img); err != nil {
		f.Close()
		t.Fatalf("encode png: %v", err)
	}
	f.Close()

	// Verify rendered dark-mode pixels are visibly populated.
	brightPx := 0
	b := img.Bounds()
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			c := img.RGBAAt(x, y)
			if c.R > 120 || c.G > 120 || c.B > 120 {
				brightPx++
			}
		}
	}
	t.Logf("LIVE_PREVIEW_DARK_PNG=%s size=(%d,%d) brightPx=%d", outPath, b.Dx(), b.Dy(), brightPx)
	if brightPx < 2000 {
		t.Fatalf("dark LivePreview screenshot has too few bright pixels: %d", brightPx)
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked reactive reads: %v", u)
	}
}

func hasHeadingFold(repls []editor.Replacement) bool {
	for _, r := range repls {
		if r.Start == 0 && r.End == 2 {
			return true
		}
	}
	return false
}

func verifyAtomicInlineMathStep(t *testing.T) {
	t.Helper()
	text := "公式 $E = mc^2$ 后"
	s := NewDocumentSession("atomic.md", text, ModeLivePreview)
	proj := NewLivePreviewProjector()
	res := proj.Project(s, nil, RenderHooks{
		BaseFontSize: 14,
		Dark:         true,
		RenderInlineMath: func(tex string, size float32) (float32, func(e ui.Element, r editor.Replacement)) {
			return 56, func(e ui.Element, _ editor.Replacement) {}
		},
	})
	var mathRepl editor.Replacement
	found := false
	for _, r := range res.Replacements {
		if strings.HasPrefix(r.Label, "Math ") {
			mathRepl = r
			found = true
			break
		}
	}
	if !found || text[mathRepl.Start:mathRepl.End] != "$E = mc^2$" {
		t.Fatalf("missing inline math replacement: %+v", res.Replacements)
	}

	st := &editor.State{Buffer: s.Buffer}
	tt := ui.NewTesterWith(func() {
		el := editor.View(st).Style(style.Width(style.Fill), style.Height(style.Fill))
		el.Focus()
	}, 400, 120, ui.TesterOptions{Dark: true})
	defer tt.Close()

	st.SetReplacements([]editor.Replacement{mathRepl})
	st.Select(mathRepl.Start, mathRepl.Start)
	st.Refresh()
	tt.Frame()

	tt.Key(0, ui.KeyRight)
	if got := st.Cursor(); got != mathRepl.End {
		t.Fatalf("KeyRight across inline math landed at %d, want atomic jump to %d", got, mathRepl.End)
	}
	tt.Key(0, ui.KeyLeft)
	if got := st.Cursor(); got != mathRepl.Start {
		t.Fatalf("KeyLeft across inline math landed at %d, want atomic jump back to %d", got, mathRepl.Start)
	}
	if s.Buffer.String() != text {
		t.Fatalf("atomic cursor stepping altered buffer text: %q", s.Buffer.String())
	}
}

func BenchmarkLivePreviewProject200KB(b *testing.B) {
	src := makeLargeMarkdownFixture(200 * 1024)
	sess := NewDocumentSession("bench-lp-200kb.md", src, ModeLivePreview)
	proj := NewLivePreviewProjector()

	hooks := RenderHooks{
		BaseFontSize: 14,
		Dark:         true,
		RenderMath:   func(tex string) {},
		RenderInlineMath: func(tex string, size float32) (float32, func(e ui.Element, r editor.Replacement)) {
			return 44, func(e ui.Element, _ editor.Replacement) {}
		},
	}

	midAnchor := strings.Index(src[len(src)/2:], "正文段落")
	if midAnchor < 0 {
		b.Fatal("mid-document anchor not found")
	}
	editPos := len(src)/2 + midAnchor

	// Warm initial inline AST caches.
	_ = proj.Project(sess, []editor.Selection{{Anchor: editPos, Head: editPos}}, hooks)

	toggle := true
	sels := []editor.Selection{{Anchor: editPos, Head: editPos}}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if toggle {
			sess.ApplyEdit(editPos, editPos, "x")
		} else {
			sess.ApplyEdit(editPos, editPos+1, "")
		}
		res := proj.Project(sess, sels, hooks)
		if res.BlockCount == 0 || len(res.Blocks) == 0 {
			b.Fatalf("empty projection: %+v", res)
		}
		toggle = !toggle
	}
}

func TestLivePreviewProjector_WindowedLargeDoc(t *testing.T) {
	src := makeLargeMarkdownFixture(210 * 1024)
	sess := NewDocumentSession("windowed-200kb.md", src, ModeLivePreview)
	proj := NewLivePreviewProjector()

	full := proj.Project(sess, []editor.Selection{{Anchor: 0, Head: 0}}, RenderHooks{
		BaseFontSize: 14,
		Dark:         true,
		RenderMath:   func(tex string) {},
		RenderInlineMath: func(tex string, size float32) (float32, func(e ui.Element, r editor.Replacement)) {
			return 40, func(e ui.Element, _ editor.Replacement) {}
		},
	})
	if full.BlockCount == 0 || len(full.Replacements) < 100 {
		t.Fatalf("unexpected full projection: blocks=%d repls=%d", full.BlockCount, len(full.Replacements))
	}

	topWin := proj.Project(sess, []editor.Selection{{Anchor: 0, Head: 0}}, RenderHooks{
		BaseFontSize:    14,
		Dark:            true,
		WindowEnabled:   true,
		WindowStartLine: 0,
		WindowEndLine:   60,
		RenderMath:      func(tex string) {},
		RenderInlineMath: func(tex string, size float32) (float32, func(e ui.Element, r editor.Replacement)) {
			return 40, func(e ui.Element, _ editor.Replacement) {}
		},
	})
	if topWin.BlockCount != full.BlockCount {
		t.Fatalf("windowed BlockCount=%d != full %d", topWin.BlockCount, full.BlockCount)
	}
	if len(topWin.Replacements) == 0 || len(topWin.Replacements) >= len(full.Replacements)/3 {
		t.Fatalf("windowed Replacements=%d should be sharply bounded vs full=%d", len(topWin.Replacements), len(full.Replacements))
	}
	if len(topWin.Blocks) == 0 || len(topWin.Blocks) >= len(full.Blocks)/3 {
		t.Fatalf("windowed Blocks=%d should be bounded vs full=%d", len(topWin.Blocks), len(full.Blocks))
	}

	midAnchor := len(src) / 2
	midLine := sess.Buffer.Snapshot().LineOf(midAnchor)
	midWin := proj.Project(sess, []editor.Selection{{Anchor: midAnchor, Head: midAnchor}}, RenderHooks{
		BaseFontSize:    14,
		Dark:            true,
		WindowEnabled:   true,
		WindowStartLine: max(0, midLine-30),
		WindowEndLine:   midLine + 40,
		RenderMath:      func(tex string) {},
		RenderInlineMath: func(tex string, size float32) (float32, func(e ui.Element, r editor.Replacement)) {
			return 40, func(e ui.Element, _ editor.Replacement) {}
		},
	})
	if midWin.BlockCount != full.BlockCount || midWin.ActiveBlockIndex <= 10 {
		t.Fatalf("midWin BlockCount=%d ActiveBlockIndex=%d unexpected", midWin.BlockCount, midWin.ActiveBlockIndex)
	}
	if len(midWin.Replacements) == 0 || len(midWin.Blocks) == 0 {
		t.Fatalf("midWin emitted empty replacements/blocks: repls=%d blocks=%d", len(midWin.Replacements), len(midWin.Blocks))
	}
	snap := sess.Buffer.Snapshot()
	for _, r := range midWin.Replacements {
		line := snap.LineOf(r.Start)
		if line < midLine-45 || line > midLine+55 {
			t.Fatalf("replacement line=%d leaked outside mid window [%d,%d]", line, midLine-30, midLine+40)
		}
	}
}
