package doc

import (
	"fmt"
	"math/rand"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/egoist/mygo/ui/editor"
)

func makePerf1MDoc() string {
	unit := strings.Join([]string{
		"## 章节 Heading Alpha",
		"",
		"这是一个包含中英文混排的 **Mermaid** 与数学公式段落，$E = mc^2$，以及常规链接 [SpanMD](https://example.com)。",
		"",
		"- [x] 完成 `SyncASTIfNeeded` 增量 diff 与 ASCII folded search",
		"- [ ] 保持 CRLF/LF/MIXED 行尾保真（Line Ending Fidelity）",
		"",
		"| Module | Role | Target |",
		"| :--- | :--- | ---: |",
		"| doc | Incremental AST & Search | < 1 ms |",
		"| ui | Virtualized List & Split | 120 FPS |",
		"",
		"",
	}, "\n")
	reps := (1240*1024)/len(unit) + 1
	var b strings.Builder
	b.Grow(reps*len(unit) + 64)
	b.WriteString("# Large Document Scale Test\n\n")
	for i := 0; i < reps; i++ {
		b.WriteString(unit)
	}
	return b.String()
}

func makePerf500TableDoc() (src string, tableLines []int) {
	var b strings.Builder
	line := 0
	for i := 0; i < 500; i++ {
		hdr := fmt.Sprintf("## Section %03d\n\n", i)
		b.WriteString(hdr)
		line += 2
		tableLines = append(tableLines, line)
		tbl := fmt.Sprintf("| Key | Val |\n| :--- | :--- |\n| r%d | v%d |\n\n", i, i)
		b.WriteString(tbl)
		line += 4
	}
	return b.String(), tableLines
}

func TestP2_01_CaseInsensitiveSearchAccuracy(t *testing.T) {
	raw := strings.Join([]string{
		"aaaaa AAaaa aAa",
		"Hello Mermaid world mermaid MERMAID!",
		"中文前缀straße后缀 Σ vs σ and ς",
		"Café Éclair résumé RÉSUMÉ",
		"no-match-here",
	}, "\n")
	buf := editor.NewBuffer(raw)
	snap := buf.Snapshot()

	queries := []struct {
		q    string
		want int
	}{
		{"aa", 4}, // two in "aaaaa" + one in "AAaaa"? Wait: check exact non-overlapping left-to-right!
		{"mermaid", 3},
		{"MERMAID", 3},
		{"mErMaId", 3},
		{"世界", 0},
		{"résumé", 2},
		{"Σ", 3},
		{"σ", 3},
		{"ς", 3},
		{"éclair", 1},
		{"", 0},
	}

	// Verify aa count explicitly: "aaaaa AAaaa aAa" -> [0,2) "aa", [2,4) "aa", [6,8) "AA", [8,10) "aa", [12,14) "aA" = 5!
	queries[0].want = 5

	for _, tc := range queries {
		got := FindMatches(snap, tc.q, false)
		if len(got) != tc.want {
			t.Fatalf("FindMatches(%q, ci) count = %d, want %d (matches=%+v)", tc.q, len(got), tc.want, got)
		}
		for _, m := range got {
			slice := raw[m.Start:m.End]
			if tc.q == "mermaid" || tc.q == "MERMAID" || tc.q == "mErMaId" || tc.q == "aa" {
				if !strings.EqualFold(slice, tc.q) {
					t.Fatalf("match %+v slice %q does not equal-fold %q", m, slice, tc.q)
				}
			}
		}
	}

	// Ensure CJK + ASCII mixed offsets match line start & col exactly.
	cjkMatches := FindMatches(snap, "VS", false)
	if len(cjkMatches) != 1 {
		t.Fatalf("expected 1 match for 'VS', got %+v", cjkMatches)
	}
	m := cjkMatches[0]
	if raw[m.Start:m.End] != "vs" || m.Line != 2 || snap.LineStart(m.Line)+m.Col != m.Start {
		t.Fatalf("unexpected match coordinates %+v for %q", m, raw[m.Start:m.End])
	}
}

func TestP2_01_TableEditAt490ExactAndFast(t *testing.T) {
	src, tableLines := makePerf500TableDoc()
	sess := NewDocumentSession("500-tables.md", src, ModeLivePreview)

	tLine := tableLines[490]
	l0, l1, ok := TableLineRangeAt(sess, tLine+1)
	if !ok || l0 != tLine || l1 != tLine+3 {
		t.Fatalf("TableLineRangeAt(%d) = (%d, %d, %v), want (%d, %d, true)", tLine+1, l0, l1, ok, tLine, tLine+3)
	}

	if _, _, ok := ApplyTableCellEdit(sess, tLine, 1, 1, "updated-490"); !ok {
		t.Fatalf("ApplyTableCellEdit(table 490) failed")
	}
	if !strings.Contains(sess.NormalizedSource(), "| r490 | updated-490 |") {
		t.Fatalf("edited cell for table 490 not present in buffer")
	}

	if _, newRowIdx, ok := AppendTableRow(sess, tLine); !ok || newRowIdx != 2 {
		t.Fatalf("AppendTableRow(table 490) = (%d, %v), want (2, true)", newRowIdx, ok)
	}
	if _, _, ok := DeleteTrailingEmptyTableRow(sess, tLine); !ok {
		t.Fatalf("DeleteTrailingEmptyTableRow(table 490) failed")
	}
	if !strings.Contains(sess.NormalizedSource(), "| r490 | updated-490 |") {
		t.Fatalf("table 490 edit lost after append+delete")
	}
}

func TestP2_01_IncrementalSyncASTMatchesFullParse(t *testing.T) {
	base := strings.Join([]string{
		"# Title Alpha 中文标题",
		"",
		"Paragraph with **bold** and `code` and $x^2$.",
		"",
		"## Section Beta",
		"",
		"| A | B |",
		"| :--- | ---: |",
		"| c1 | c2 |",
		"",
		"Trailing 中文结尾行。",
	}, "\n")

	rng := rand.New(rand.NewSource(42))
	sess := NewDocumentSession("inc-sync.md", base, ModeSource)

	tokens := []string{"X", "汉字", "\n## New Heading\n", "", "**bold**", "——", "\n\n"}
	for step := 0; step < 60; step++ {
		cur := sess.Buffer.String()
		// Pick valid UTF-8 rune boundaries for start and end.
		var runeBounds []int
		for off := 0; off < len(cur); {
			runeBounds = append(runeBounds, off)
			_, w := utf8.DecodeRuneInString(cur[off:])
			if w <= 0 {
				w = 1
			}
			off += w
		}
		runeBounds = append(runeBounds, len(cur))

		i1 := rng.Intn(len(runeBounds))
		i2 := rng.Intn(len(runeBounds))
		if i1 > i2 {
			i1, i2 = i2, i1
		}
		start := runeBounds[i1]
		end := runeBounds[i2]
		ins := tokens[rng.Intn(len(tokens))]

		sess.Buffer.Edit(editor.Edit{Start: start, End: end, Text: ins})
		_ = sess.SyncASTIfNeeded()

		full := NewDocumentSession("full.md", sess.Buffer.String(), ModeSource)
		if sess.AST.Source() != full.AST.Source() {
			t.Fatalf("step %d: AST source mismatch", step)
		}
		if len(sess.BlockSpans()) != len(full.BlockSpans()) {
			t.Fatalf("step %d: BlockCount=%d, want %d", step, len(sess.BlockSpans()), len(full.BlockSpans()))
		}
		for bi, sp := range sess.BlockSpans() {
			want := full.BlockSpans()[bi]
			if sp.Kind != want.Kind || sp.Start != want.Start || sp.End != want.End ||
				sp.StartLine != want.StartLine || sp.EndLineExcl != want.EndLineExcl {
				t.Fatalf("step %d block[%d]: got %+v, want %+v", step, bi, sp, want)
			}
		}
		if len(sess.Outline) != len(full.Outline) {
			t.Fatalf("step %d: Outline len=%d, want %d\ngot=%+v\nwant=%+v", step, len(sess.Outline), len(full.Outline), sess.Outline, full.Outline)
		}
		for hi, h := range sess.Outline {
			wh := full.Outline[hi]
			if h.Level != wh.Level || h.Title != wh.Title || h.AnchorID != wh.AnchorID ||
				h.Start != wh.Start || h.End != wh.End || h.Line != wh.Line {
				t.Fatalf("step %d outline[%d]: got %+v, want %+v", step, hi, h, wh)
			}
		}
	}
}

func TestSerializedStringFastPathMatchesWriteTo(t *testing.T) {
	cases := []struct {
		name string
		raw  string
	}{
		{"lf", "# Title\n\nLine 1\nLine 2\n"},
		{"crlf", "# Title\r\n\r\nLine 1\r\nLine 2\r\n"},
		{"mixed", "# Title\r\n\nLine 1\nLine 2\r\n"},
		{"empty", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sess := NewDocumentSession(tc.name+".md", tc.raw, ModeSource)
			wantBytes, err := sess.SerializedBytes()
			if err != nil {
				t.Fatalf("SerializedBytes: %v", err)
			}
			if got := sess.SerializedString(); got != string(wantBytes) {
				t.Fatalf("initial SerializedString = %q, want %q", got, string(wantBytes))
			}

			sess.Buffer.Edit(editor.Edit{Start: 0, End: 0, Text: "> Quote\n"})
			sess.SyncASTIfNeeded()
			wantAfterBytes, err := sess.SerializedBytes()
			if err != nil {
				t.Fatalf("SerializedBytes after edit: %v", err)
			}
			if got := sess.SerializedString(); got != string(wantAfterBytes) {
				t.Fatalf("post-edit SerializedString = %q, want %q", got, string(wantAfterBytes))
			}
		})
	}
}

func BenchmarkSearchCaseInsensitive1M(b *testing.B) {
	src := makePerf1MDoc()
	buf := editor.NewBuffer(src)
	snap := buf.Snapshot()
	b.SetBytes(int64(len(src)))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		matches := FindMatches(snap, "mermaid", false)
		if len(matches) == 0 {
			b.Fatal("expected matches")
		}
	}
}

func BenchmarkTableCellEditTable10Vs490(b *testing.B) {
	src, tableLines := makePerf500TableDoc()
	for _, tc := range []struct {
		name string
		idx  int
	}{
		{"Table10", 10},
		{"Table490", 490},
	} {
		b.Run(tc.name, func(b *testing.B) {
			sess := NewDocumentSession("bench-tables.md", src, ModeLivePreview)
			tLine := tableLines[tc.idx]
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				val := "alpha"
				if i%2 == 1 {
					val = "omega"
				}
				if _, _, ok := ApplyTableCellEdit(sess, tLine, 1, 1, val); !ok {
					b.Fatal("ApplyTableCellEdit failed")
				}
			}
		})
	}
}

func BenchmarkSyncASTViaBufferEdit1M(b *testing.B) {
	src := makePerf1MDoc()
	sess := NewDocumentSession("bench-1m.md", src, ModeSource)
	tailStart := int(float64(len(src)) * 0.85)
	rel := strings.Index(src[tailStart:], "这是一个")
	if rel < 0 {
		b.Fatal("paragraph anchor not found")
	}
	mid := tailStart + rel
	toggle := true
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if toggle {
			sess.Buffer.Edit(editor.Edit{Start: mid, End: mid, Text: "x"})
		} else {
			sess.Buffer.Edit(editor.Edit{Start: mid, End: mid + 1, Text: ""})
		}
		if !sess.SyncASTIfNeeded() {
			b.Fatal("SyncASTIfNeeded returned false")
		}
		toggle = !toggle
	}
}

func BenchmarkSyncASTViaBufferEdit1M_Heading(b *testing.B) {
	src := makePerf1MDoc()
	sess := NewDocumentSession("bench-1m-heading.md", src, ModeSource)
	tailStart := int(float64(len(src)) * 0.85)
	rel := strings.Index(src[tailStart:], "Heading Alpha")
	if rel < 0 {
		b.Fatal("heading anchor not found")
	}
	mid := tailStart + rel
	toggle := true
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if toggle {
			sess.Buffer.Edit(editor.Edit{Start: mid, End: mid, Text: "x"})
		} else {
			sess.Buffer.Edit(editor.Edit{Start: mid, End: mid + 1, Text: ""})
		}
		if !sess.SyncASTIfNeeded() {
			b.Fatal("SyncASTIfNeeded returned false")
		}
		toggle = !toggle
	}
}
