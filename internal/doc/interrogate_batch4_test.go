package doc

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/egoist/mygo/ui/markdown/parser"
)

func renderBlockToRGBA(t *testing.T, blk editor.Block) (nonBgPx int) {
	t.Helper()
	bg := style.Hex("#0D1117")
	const w, h = 680, 240
	tt := ui.NewTesterWith(func() {
		ui.Column().Style(
			style.Width(w),
			style.Height(h),
			style.Background(bg),
			style.Padding(8, 8),
		).Children(func() {
			slot := ui.Column().Style(style.Width(w - 16))
			blk.Content(slot, blk)
		})
	}, w, h, ui.TesterOptions{Dark: true})
	defer tt.Close()
	tt.Frame()
	tt.Frame()
	img := tt.Image()
	b := img.Bounds()
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			c := img.RGBAAt(x, y)
			if c.R != 0x0D || c.G != 0x11 || c.B != 0x17 {
				nonBgPx++
			}
		}
	}
	return nonBgPx
}

func assertSortedNonOverlapping(t *testing.T, label string, rs []editor.Replacement) {
	t.Helper()
	for i := 0; i < len(rs); i++ {
		if rs[i].End <= rs[i].Start {
			t.Fatalf("%s replacement[%d] empty/inverted: [%d,%d)", label, i, rs[i].Start, rs[i].End)
		}
		if i > 0 && rs[i].Start < rs[i-1].End {
			t.Fatalf("%s overlap between repl[%d]=[%d,%d) and repl[%d]=[%d,%d)",
				label, i-1, rs[i-1].Start, rs[i-1].End, i, rs[i].Start, rs[i].End)
		}
	}
}

func TestBatch4_PR05_1_DirectBufferAndStateEditsBeforeApplyEditAndToggleBold(t *testing.T) {
	// 1. Direct Buffer.Edit expanding buffer beyond stale AST followed by ToggleBold.
	s1 := NewDocumentSession("direct-buf-toggle.md", "hello", ModeSource)
	s1.Buffer.Edit(editor.Edit{Start: 5, End: 5, Text: " world\n\n# Added Heading\n"})
	_, _, changed := s1.ToggleBold(6, 11)
	if !changed {
		t.Fatalf("subcase 1 ToggleBold expected changed=true")
	}
	want1 := "hello **world**\n\n# Added Heading\n"
	if got := s1.Buffer.String(); got != want1 {
		t.Fatalf("subcase 1 Buffer=%q, want %q", got, want1)
	}
	if got := s1.AST.Source(); got != want1 {
		t.Fatalf("subcase 1 AST stale: got %q, want %q", got, want1)
	}
	if len(s1.Outline) != 1 || s1.Outline[0].Title != "Added Heading" {
		t.Fatalf("subcase 1 Outline stale: %+v", s1.Outline)
	}

	// 2. Direct Buffer.Edit followed by ApplyEdit inside old AST bounds must not desync AST while bumping LastVer.
	s2 := NewDocumentSession("direct-buf-apply.md", "hello", ModeSource)
	s2.Buffer.Edit(editor.Edit{Start: 5, End: 5, Text: " tail\n## Sec2"})
	if !s2.ApplyEdit(0, 5, "HELLO") {
		t.Fatalf("subcase 2 ApplyEdit expected true")
	}
	want2 := "HELLO tail\n## Sec2"
	if got := s2.AST.Source(); got != want2 {
		t.Fatalf("subcase 2 AST stale after ApplyEdit: AST=%q Buffer=%q", got, s2.Buffer.String())
	}
	if len(s2.Outline) != 1 || s2.Outline[0].Title != "Sec2" {
		t.Fatalf("subcase 2 Outline stale: %+v", s2.Outline)
	}
	if s2.SyncASTIfNeeded() {
		t.Fatalf("subcase 2 SyncASTIfNeeded expected false after ApplyEdit already synced AST")
	}

	// 3. Direct State.Insert followed by ToggleBold.
	s3 := NewDocumentSession("direct-state-insert.md", "alpha", ModeSource)
	s3.State.Select(5, 5)
	s3.State.Insert(" beta\n# Title")
	_, _, changed3 := s3.ToggleBold(6, 10)
	if !changed3 {
		t.Fatalf("subcase 3 ToggleBold expected changed=true")
	}
	want3 := "alpha **beta**\n# Title"
	if got := s3.Buffer.String(); got != want3 {
		t.Fatalf("subcase 3 Buffer=%q, want %q", got, want3)
	}
	if got := s3.AST.Source(); got != want3 {
		t.Fatalf("subcase 3 AST stale: %q", got)
	}
	if len(s3.Outline) != 1 || s3.Outline[0].Title != "Title" {
		t.Fatalf("subcase 3 Outline stale: %+v", s3.Outline)
	}

	// 4. Direct Buffer.Edit followed by no-op ApplyEdit(0,0,"") should still keep AST reconciled.
	s4 := NewDocumentSession("direct-buf-noop.md", "hello", ModeSource)
	s4.Buffer.Edit(editor.Edit{Start: 5, End: 5, Text: "\n# SyncMe"})
	_ = s4.ApplyEdit(0, 0, "")
	if got, want := s4.AST.Source(), s4.Buffer.String(); got != want {
		t.Fatalf("subcase 4 AST=%q != Buffer=%q", got, want)
	}
	if len(s4.Outline) != 1 || s4.Outline[0].Title != "SyncMe" {
		t.Fatalf("subcase 4 Outline stale: %+v", s4.Outline)
	}
}

func TestBatch4_PR06_1_TableBlockUsesImmutableSnapshot(t *testing.T) {
	proj := NewLivePreviewProjector()
	hooks := RenderHooks{
		BaseFontSize: 14,
		TableWidthPx: 640,
		Dark:         true,
	}

	// 1. Shrinking session AST below previous tableIdx must not panic and must keep rendering table.
	var sb strings.Builder
	for i := 0; i < 10; i++ {
		sb.WriteString("paragraph block line\n\n")
	}
	sb.WriteString("| ColA | ColB |\n| --- | --- |\n| Val1 | Val2 |\n\ntail\n")
	s1 := NewDocumentSession("table-shrink.md", sb.String(), ModeLivePreview)
	res1 := proj.Project(s1, []editor.Selection{{Anchor: 0, Head: 0}}, hooks)
	var tbl1 editor.Block
	found1 := false
	for _, blk := range res1.Blocks {
		if blk.Label == "Table" {
			tbl1 = blk
			found1 = true
			break
		}
	}
	if !found1 {
		t.Fatalf("subcase 1 missing Table block")
	}
	s1.ApplyEdit(0, s1.Buffer.Len(), "tiny")
	if px := renderBlockToRGBA(t, tbl1); px < 50 {
		t.Fatalf("subcase 1 shrunk AST rendered %d non-bg pixels, want > 50", px)
	}

	// 2. Shifting AST block indices so old tableIdx points to a Paragraph must not lose table content.
	doc2 := "# H1\n\npara\n\n| A | B |\n| - | - |\n| 1 | 2 |\n\ntail\n"
	s2 := NewDocumentSession("table-shift.md", doc2, ModeLivePreview)
	res2 := proj.Project(s2, []editor.Selection{{Anchor: 0, Head: 0}}, hooks)
	var tbl2 editor.Block
	for _, blk := range res2.Blocks {
		if blk.Label == "Table" {
			tbl2 = blk
			break
		}
	}
	var shift strings.Builder
	for i := 0; i < 6; i++ {
		shift.WriteString("shifted paragraph\n\n")
	}
	s2.ApplyEdit(0, s2.Buffer.Len(), shift.String())
	if px := renderBlockToRGBA(t, tbl2); px < 50 {
		t.Fatalf("subcase 2 shifted AST table vanished (rendered %d non-bg pixels)", px)
	}

	// 3. Custom hooks.RenderTable receives isolated immutable Table AST instead of mutating s.AST.
	var gotKind parser.Kind
	var gotRows int
	hooks3 := RenderHooks{
		BaseFontSize: 14,
		TableWidthPx: 640,
		Dark:         true,
		RenderTable: func(doc *parser.Document, tableIdx int) ui.Element {
			if tableIdx > 0 && tableIdx < doc.Len() {
				gotKind = doc.Block(tableIdx).Kind
				for range doc.Children(tableIdx) {
					gotRows++
				}
			}
			return ui.Text("custom-table")
		},
	}
	s3 := NewDocumentSession("table-hook.md", sb.String(), ModeLivePreview)
	res3 := proj.Project(s3, []editor.Selection{{Anchor: 0, Head: 0}}, hooks3)
	var tbl3 editor.Block
	for _, blk := range res3.Blocks {
		if blk.Label == "Table" {
			tbl3 = blk
			break
		}
	}
	s3.ApplyEdit(0, s3.Buffer.Len(), "tiny")
	_ = renderBlockToRGBA(t, tbl3)
	if gotKind != parser.Table || gotRows != 2 {
		t.Fatalf("subcase 3 custom RenderTable got kind=%v rows=%d, want Table / 2", gotKind, gotRows)
	}
}

func TestBatch4_PR06_2_EOFBlocksWithoutTrailingNewline(t *testing.T) {
	proj := NewLivePreviewProjector()
	hooks := RenderHooks{
		BaseFontSize:  14,
		TableWidthPx:  640,
		Dark:          true,
		RenderMath:    func(tex string) { ui.Text(tex) },
		RenderMermaid: func(src string) { ui.Text(src) },
		RenderImage:   func(dest, alt string) { ui.Text(dest) },
	}

	cases := []struct {
		name      string
		srcNoNL   string
		wantLabel string
	}{
		{"eof_table", "Intro\n\n| a | b |\n| - | - |\n| 1 | 2 |", "Table"},
		{"eof_math_multiline", "Intro\n\n$$\nx^2 + y^2\n$$", "Display Math"},
		{"eof_math_singleline", "Intro\n\n$$x^2$$", "Display Math"},
		{"eof_mermaid", "Intro\n\n```mermaid\nflowchart LR\n  A-->B\n```", "Mermaid Diagram"},
		{"eof_image", "Intro\n\n![alt](fig.png)", "Image"},
	}

	for _, tc := range cases {
		sNo := NewDocumentSession(tc.name+".md", tc.srcNoNL, ModeLivePreview)
		resNo := proj.Project(sNo, []editor.Selection{{Anchor: 0, Head: 0}}, hooks)
		if len(resNo.Blocks) != 1 || len(resNo.Replacements) != 1 || resNo.Blocks[0].Label != tc.wantLabel {
			t.Fatalf("%s without trailing \\n: blocks=%d repls=%d labels=%v, want 1/1/%q",
				tc.name, len(resNo.Blocks), len(resNo.Replacements), blockLabels(resNo.Blocks), tc.wantLabel)
		}

		sWith := NewDocumentSession(tc.name+"_nl.md", tc.srcNoNL+"\n", ModeLivePreview)
		resWith := proj.Project(sWith, []editor.Selection{{Anchor: 0, Head: 0}}, hooks)
		if len(resWith.Blocks) != 1 || len(resWith.Replacements) != 1 {
			t.Fatalf("%s with trailing \\n sanity check failed: blocks=%d repls=%d",
				tc.name, len(resWith.Blocks), len(resWith.Replacements))
		}
	}

	// Verify real editor.State mounts EOF table block cleanly without panic.
	eofTableSrc := "Intro\n\n| a | b |\n| - | - |\n| 1 | 2 |"
	sess := NewDocumentSession("eof-table-ui.md", eofTableSrc, ModeLivePreview)
	res := proj.Project(sess, []editor.Selection{{Anchor: 0, Head: 0}}, hooks)
	st := &editor.State{
		Buffer: sess.Buffer,
		Font:   editor.Font{Size: 14},
	}
	tt := ui.NewTesterWith(func() {
		editor.View(st).Style(style.Width(style.Fill), style.Height(style.Fill))
	}, 720, 320, ui.TesterOptions{Dark: true})
	defer tt.Close()
	st.SetReplacements(res.Replacements)
	st.SetBlocks(res.Blocks)
	tt.Frame()
	if len(st.Replacements()) != 1 || len(st.Blocks()) != 1 {
		t.Fatalf("editor.State dropped EOF projection: repls=%d blocks=%d", len(st.Replacements()), len(st.Blocks()))
	}
}

func blockLabels(blks []editor.Block) []string {
	out := make([]string, 0, len(blks))
	for _, b := range blks {
		out = append(out, b.Label)
	}
	return out
}

func TestBatch4_PR06_3_ListAndTaskNestedBlocksNonOverlappingReplacements(t *testing.T) {
	proj := NewLivePreviewProjector()
	hooks := RenderHooks{
		BaseFontSize:  14,
		TableWidthPx:  640,
		Dark:          true,
		RenderMath:    func(tex string) { ui.Text(tex) },
		RenderMermaid: func(src string) { ui.Text(src) },
		RenderImage:   func(dest, alt string) { ui.Text(dest) },
	}

	type checkCase struct {
		name      string
		src       string
		caretByte int
		wantRepls int
		wantBlk   string
	}
	tailCaret := func(src string) int {
		idx := strings.Index(src, "tail")
		if idx < 0 {
			return 0
		}
		return idx
	}

	cases := []checkCase{
		{
			name:      "bullet_math_single",
			src:       "- $$x$$\n\ntail\n",
			caretByte: -1,
			wantRepls: 2,
			wantBlk:   "Display Math",
		},
		{
			name:      "task_math_single",
			src:       "- [x] $$x$$\n\ntail\n",
			caretByte: -1,
			wantRepls: 2,
			wantBlk:   "Display Math",
		},
		{
			name:      "task_math_multiline",
			src:       "- [ ] $$\n  x^2\n  $$\n\ntail\n",
			caretByte: -1,
			wantRepls: 2,
			wantBlk:   "Display Math",
		},
		{
			name:      "task_mermaid",
			src:       "- [x] ```mermaid\n  flowchart LR\n    A-->B\n  ```\n\ntail\n",
			caretByte: -1,
			wantRepls: 2,
			wantBlk:   "Mermaid Diagram",
		},
		{
			name:      "task_table",
			src:       "- [x] | a | b |\n  | - | - |\n  | 1 | 2 |\n\ntail\n",
			caretByte: -1,
			wantRepls: 2,
			wantBlk:   "Table",
		},
		{
			name:      "eof_task_math",
			src:       "head\n\n- [x] $$x$$",
			caretByte: 0,
			wantRepls: 2,
			wantBlk:   "Display Math",
		},
		{
			name:      "nested_bullet_task_math",
			src:       "- - [x] $$x$$\n\ntail\n",
			caretByte: -1,
			wantRepls: 3,
			wantBlk:   "Display Math",
		},
	}

	for _, tc := range cases {
		caret := tc.caretByte
		if caret < 0 {
			caret = tailCaret(tc.src)
		}
		sess := NewDocumentSession(tc.name+".md", tc.src, ModeLivePreview)
		res := proj.Project(sess, []editor.Selection{{Anchor: caret, Head: caret}}, hooks)
		if len(res.Blocks) != 1 || res.Blocks[0].Label != tc.wantBlk {
			t.Fatalf("%s blocks=%v, want 1 block %q", tc.name, blockLabels(res.Blocks), tc.wantBlk)
		}
		if len(res.Replacements) != tc.wantRepls {
			t.Fatalf("%s projected %d replacements (%+v), want %d", tc.name, len(res.Replacements), res.Replacements, tc.wantRepls)
		}
		assertSortedNonOverlapping(t, tc.name, res.Replacements)

		// Multiline nested block hide must stop BEFORE trailing newline so following lines remain intact.
		if tc.name == "task_math_multiline" {
			last := res.Replacements[len(res.Replacements)-1]
			if got := tc.src[last.Start:last.End]; strings.HasSuffix(got, "\n") {
				t.Fatalf("%s nested block replacement swallowed trailing newline: %q", tc.name, got)
			}
		}

		// Verify editor.State retains every projected replacement (none dropped by SetReplacements overlap filter).
		st := &editor.State{
			Buffer: sess.Buffer,
			Font:   editor.Font{Size: 14},
		}
		st.SetReplacements(res.Replacements)
		st.SetBlocks(res.Blocks)
		if gotKept := len(st.Replacements()); gotKept != tc.wantRepls {
			t.Fatalf("%s SetReplacements dropped overlapping entries: projected=%d kept=%d",
				tc.name, len(res.Replacements), gotKept)
		}
	}

	// Render "- [x] $$x$$\n\ntail\n" in real editor.View to ensure layout completes without panic.
	src := "- [x] $$x$$\n\ntail\n"
	sess := NewDocumentSession("task-math-ui.md", src, ModeLivePreview)
	res := proj.Project(sess, []editor.Selection{{Anchor: tailCaret(src), Head: tailCaret(src)}}, hooks)
	st := &editor.State{
		Buffer: sess.Buffer,
		Font:   editor.Font{Size: 14},
	}
	tt := ui.NewTesterWith(func() {
		editor.View(st).Style(style.Width(style.Fill), style.Height(style.Fill))
	}, 680, 260, ui.TesterOptions{Dark: true})
	defer tt.Close()
	st.SetReplacements(res.Replacements)
	st.SetBlocks(res.Blocks)
	tt.Frame()
	if len(st.Replacements()) != 2 || len(st.Blocks()) != 1 {
		t.Fatalf("editor.View dropped task/math projection: repls=%d blocks=%d", len(st.Replacements()), len(st.Blocks()))
	}
}
