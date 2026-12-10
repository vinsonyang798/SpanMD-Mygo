package doc

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui/markdown/parser"
)

func TestEditorModeCycleAndJSON(t *testing.T) {
	cases := []struct {
		mode     EditorMode
		id       string
		label    string
		next     EditorMode
		editable bool
	}{
		{ModeRead, "read", "Read", ModeSource, false},
		{ModeSource, "source", "Source", ModeSplit, true},
		{ModeSplit, "split", "Split", ModeLivePreview, true},
		{ModeLivePreview, "live_preview", "LivePreview", ModeRead, true},
	}

	if all := AllModes(); len(all) != 4 || all[0] != ModeRead || all[3] != ModeLivePreview {
		t.Fatalf("AllModes unexpected: %v", all)
	}

	for _, tc := range cases {
		if tc.mode.ID() != tc.id || tc.mode.String() != tc.label {
			t.Fatalf("mode %v got id=%q label=%q", tc.mode, tc.id, tc.label)
		}
		if tc.mode.Next() != tc.next || tc.next.Prev() != tc.mode {
			t.Fatalf("cycle mismatch for %v", tc.mode)
		}
		if tc.mode.IsEditable() != tc.editable {
			t.Fatalf("IsEditable(%v) = %v, want %v", tc.mode, tc.mode.IsEditable(), tc.editable)
		}
		b, err := json.Marshal(tc.mode)
		if err != nil || string(b) != `"`+tc.id+`"` {
			t.Fatalf("json marshal %v = %q (%v)", tc.mode, string(b), err)
		}
		var round EditorMode
		if err := json.Unmarshal(b, &round); err != nil || round != tc.mode {
			t.Fatalf("json unmarshal %q = %v (%v)", string(b), round, err)
		}
		for _, alias := range []string{tc.id, tc.label, " " + strings.ToUpper(tc.label) + " "} {
			parsed, err := ParseEditorMode(alias)
			if err != nil || parsed != tc.mode {
				t.Fatalf("ParseEditorMode(%q) = %v (%v)", alias, parsed, err)
			}
		}
	}
	if _, err := ParseEditorMode("invalid-mode"); err == nil {
		t.Fatal("expected error for unknown editor mode")
	}
}

func TestLineEndingFidelityAndUndoRedo(t *testing.T) {
	cases := []struct {
		name     string
		initial  string
		wantEnd  string
		replace  string
		with     string
		expected string
	}{
		{
			name:     "lf",
			initial:  "# Title\nunchanged 1\nedit me\nunchanged 2\n",
			wantEnd:  "LF",
			replace:  "edit me",
			with:     "edited!",
			expected: "# Title\nunchanged 1\nedited!\nunchanged 2\n",
		},
		{
			name:     "crlf",
			initial:  "# Title\r\nunchanged 1\r\nedit me\r\nunchanged 2\r\n",
			wantEnd:  "CRLF",
			replace:  "edit me",
			with:     "edited!\nadded line",
			expected: "# Title\r\nunchanged 1\r\nedited!\r\nadded line\r\nunchanged 2\r\n",
		},
		{
			name:     "mixed",
			initial:  "# Title\r\nmiddle lf\nedit me\r\ntail crlf\r\n",
			wantEnd:  "MIXED",
			replace:  "edit me",
			with:     "edited!",
			expected: "# Title\r\nmiddle lf\nedited!\r\ntail crlf\r\n",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sess := NewDocumentSession("note.md", tc.initial, ModeSource)
			if sess.LineEnding != tc.wantEnd {
				t.Fatalf("LineEnding=%q, want %q", sess.LineEnding, tc.wantEnd)
			}
			if sess.Dirty {
				t.Fatal("fresh session should not be dirty")
			}
			if got := sess.SerializedString(); got != tc.initial {
				t.Fatalf("initial serialization changed:\ngot:  %q\nwant: %q", got, tc.initial)
			}

			bufText := sess.Buffer.String()
			pos := strings.Index(bufText, tc.replace)
			if pos < 0 {
				t.Fatalf("target %q not found", tc.replace)
			}
			if !sess.ApplyEdit(pos, pos+len(tc.replace), tc.with) {
				t.Fatal("ApplyEdit returned false")
			}
			if !sess.Dirty {
				t.Fatal("expected Dirty=true after edit")
			}
			if got := sess.SerializedString(); got != tc.expected {
				t.Fatalf("edited serialization mismatch:\ngot:  %q\nwant: %q", got, tc.expected)
			}

			if !sess.CanUndo() || !sess.Undo() {
				t.Fatal("Undo failed")
			}
			if got := sess.SerializedString(); got != tc.initial {
				t.Fatalf("Undo did not restore verbatim bytes:\ngot:  %q\nwant: %q", got, tc.initial)
			}
			if sess.Dirty {
				t.Fatal("Dirty should clear after undoing back to saved state")
			}

			if !sess.CanRedo() || !sess.Redo() {
				t.Fatal("Redo failed")
			}
			if got := sess.SerializedString(); got != tc.expected {
				t.Fatalf("Redo mismatch:\ngot:  %q\nwant: %q", got, tc.expected)
			}
		})
	}
}

func TestExternalReloadPreservesUndoAndEndings(t *testing.T) {
	initial := "# Header\r\nmiddle lf\nbody line 1\r\nbody line 2\r\n"
	sess := NewDocumentSession("mixed.md", initial, ModeSource)

	// User appends a local edit at EOF.
	eof := sess.Buffer.Len()
	if !sess.ApplyEdit(eof, eof, "local edit\n") {
		t.Fatal("local ApplyEdit failed")
	}

	// Disk changes an earlier line while keeping untouched middle LF and tail CRLF intact.
	diskUpdate := "<!-- remote comment -->\r\n# Header updated\r\nmiddle lf\nbody line 1\r\nbody line 2\r\nlocal edit\r\n"
	if !sess.ApplyExternalReload(diskUpdate, false) {
		t.Fatal("ApplyExternalReload returned false")
	}

	wantAfterReload := diskUpdate
	if got := sess.SerializedString(); got != wantAfterReload {
		t.Fatalf("after external reload:\ngot:  %q\nwant: %q", got, wantAfterReload)
	}
	if !sess.CanUndo() {
		t.Fatal("remote reload wiped non-overlapping local Undo stack")
	}
	if !sess.Undo() {
		t.Fatal("local Undo failed after remote reload")
	}
	wantAfterUndo := "<!-- remote comment -->\r\n# Header updated\r\nmiddle lf\nbody line 1\r\nbody line 2\r\n"
	if got := sess.SerializedString(); got != wantAfterUndo {
		t.Fatalf("after Undo post-reload:\ngot:  %q\nwant: %q", got, wantAfterUndo)
	}
	if sess.CanUndo() {
		t.Fatal("remote reload polluted undo stack beyond user edit")
	}

	// Clean-buffer reload with markSaved=true marks clean.
	cleanReload := "<!-- remote comment -->\r\n# Header updated\r\nmiddle lf\nbody line 1 refreshed\r\nbody line 2\r\n"
	if !sess.ApplyExternalReload(cleanReload, true) {
		t.Fatal("clean ApplyExternalReload failed")
	}
	if sess.Dirty {
		t.Fatal("expected Dirty=false when markSaved=true")
	}
	if got := sess.SerializedString(); got != cleanReload {
		t.Fatalf("clean reload mismatch:\ngot:  %q\nwant: %q", got, cleanReload)
	}
}

func TestOutlineExtractionAndNavigation(t *testing.T) {
	doc := strings.Join([]string{
		"# 第一章 `init()`",
		"",
		"正文",
		"",
		"## **重复** 标题",
		"",
		"### 重复 标题",
		"",
		"Setext 二级",
		"---------",
		"",
		"###### Section",
		"",
	}, "\n")
	sess := NewDocumentSession("outline.md", doc, ModeRead)
	if len(sess.Outline) != 5 {
		t.Fatalf("len(Outline) = %d, want 5: %+v", len(sess.Outline), sess.Outline)
	}

	if got := sess.Outline[0]; got.Level != 1 || got.Title != "第一章 init()" || got.AnchorID != "第一章-init" || got.Line != 0 {
		t.Fatalf("heading 0 unexpected: %+v", got)
	}
	if sess.Outline[1].AnchorID != "重复-标题" || sess.Outline[2].AnchorID != "重复-标题-1" {
		t.Fatalf("duplicate anchor dedup mismatch: %s vs %s", sess.Outline[1].AnchorID, sess.Outline[2].AnchorID)
	}
	if sess.Outline[3].Level != 2 || sess.Outline[3].Title != "Setext 二级" || sess.Outline[3].Line != 8 {
		t.Fatalf("setext heading unexpected: %+v", sess.Outline[3])
	}
	if sess.Outline[4].Level != 6 || sess.Outline[4].AnchorID != "section" {
		t.Fatalf("heading 4 unexpected: %+v", sess.Outline[4])
	}

	if h, ok := sess.FindHeadingByAnchor("重复-标题-1"); !ok || h.Level != 3 {
		t.Fatalf("FindHeadingByAnchor failed: %+v (%v)", h, ok)
	}
	if idx := sess.OutlineIndexAtByte(sess.Outline[1].Start + 1); idx != 1 {
		t.Fatalf("OutlineIndexAtByte = %d, want 1", idx)
	}
	if next, ok := sess.NextHeading(sess.Outline[4].Start); !ok || next.Start != sess.Outline[0].Start {
		t.Fatalf("NextHeading wrap failed: %+v (%v)", next, ok)
	}
	if prev, ok := sess.PrevHeading(sess.Outline[0].Start); !ok || prev.Start != sess.Outline[4].Start {
		t.Fatalf("PrevHeading wrap failed: %+v (%v)", prev, ok)
	}

	// Editing a heading title updates Outline title cleanly.
	insertAt := len("# 第一章")
	sess.ApplyEdit(insertAt, insertAt, "补充")
	if !strings.Contains(sess.Outline[0].Title, "补充") {
		t.Fatalf("Outline title did not update after edit: %+v", sess.Outline[0])
	}
}

func TestSearchMatchesAndWrapAround(t *testing.T) {
	text := "Alpha 测试 βeta\nsecond ALPHA 中文测试 end\n"
	sess := NewDocumentSession("search.md", text, ModeRead)
	snap := sess.Buffer.Snapshot()

	var st SearchState
	if count := st.Update(snap, "alpha", false); count != 2 {
		t.Fatalf("case-insensitive ASCII count = %d, want 2", count)
	}
	m0, ok := st.Current()
	if !ok || m0.Start != 0 || m0.Line != 0 || snap.Slice(m0.Start, m0.End) != "Alpha" {
		t.Fatalf("match 0 unexpected: %+v (%v)", m0, ok)
	}
	m1, ok := st.Next()
	if !ok || m1.Line != 1 || snap.Slice(m1.Start, m1.End) != "ALPHA" {
		t.Fatalf("match 1 unexpected: %+v (%v)", m1, ok)
	}
	mWrap, ok := st.Next()
	if !ok || mWrap.Start != m0.Start {
		t.Fatalf("Next wrap mismatch: %+v", mWrap)
	}
	mPrev, ok := st.Prev()
	if !ok || mPrev.Start != m1.Start {
		t.Fatalf("Prev wrap mismatch: %+v", mPrev)
	}

	if count := st.Update(snap, "测试", false); count != 2 {
		t.Fatalf("CJK count = %d, want 2", count)
	}
	near, ok := st.SelectNearest(st.Matches[0].End)
	if !ok || near.Start != st.Matches[1].Start || snap.Slice(near.Start, near.End) != "测试" {
		t.Fatalf("SelectNearest UTF-8 mismatch: %+v", near)
	}

	st.Clear()
	if len(st.Matches) != 0 || st.Active != -1 {
		t.Fatalf("Clear failed: %+v", st)
	}
	if m := FindMatches(snap, "", false); len(m) != 0 {
		t.Fatalf("empty query returned matches: %v", m)
	}
}

func TestScrollSyncMonotonicMapping(t *testing.T) {
	doc := strings.Join([]string{
		"# Title",
		"",
		"Paragraph line 1",
		"Paragraph line 2",
		"",
		"```go",
		"x := 1",
		"```",
		"",
	}, "\n")
	sess := NewDocumentSession("sync.md", doc, ModeSplit)
	spans := sess.BlockSpans()
	if len(spans) != 3 {
		t.Fatalf("BlockCount = %d, want 3: %+v", len(spans), spans)
	}
	if spans[0].Kind != parser.Heading || spans[1].Kind != parser.Paragraph || spans[2].Kind != parser.CodeBlock {
		t.Fatalf("unexpected block kinds: %+v", spans)
	}
	if s0, e0, ok := sess.BlockLineRange(0); !ok || s0 != 0 || e0 != 1 {
		t.Fatalf("block 0 line range = [%d,%d) ok=%v, want [0,1)", s0, e0, ok)
	}
	if s1, e1, ok := sess.BlockLineRange(1); !ok || s1 != 2 || e1 != 4 {
		t.Fatalf("block 1 line range = [%d,%d) ok=%v, want [2,4)", s1, e1, ok)
	}
	if s2, e2, ok := sess.BlockLineRange(2); !ok || s2 != 5 || e2 != 8 {
		t.Fatalf("block 2 line range = [%d,%d) ok=%v, want [5,8)", s2, e2, ok)
	}

	if bi, ok := sess.BlockIndexForLine(6); !ok || bi != 2 || sess.LineForBlockIndex(bi) != 5 {
		t.Fatalf("BlockIndexForLine(6) = %d (%v)", bi, ok)
	}
	if bi, ok := sess.BlockIndexForByte(sess.Buffer.Len()); !ok || bi != 2 {
		t.Fatalf("BlockIndexForByte(EOF) = %d (%v), want 2", bi, ok)
	}
}

func TestFormattingToggleParity(t *testing.T) {
	sess := NewDocumentSession("fmt.md", "hello 世界 end", ModeSource)
	mid := strings.Index(sess.Buffer.String(), "世界")

	// Clamp mid-rune offset and wrap "世界".
	s, e, ok := sess.ToggleBold(mid+1, mid+len("世界"))
	if !ok || sess.Buffer.String() != "hello **世界** end" {
		t.Fatalf("bold wrap failed: (%d,%d,%v) buf=%q", s, e, ok, sess.Buffer.String())
	}
	// Outer unwrap while keeping inner selection.
	s, e, ok = sess.ToggleBold(s, e)
	if !ok || sess.Buffer.String() != "hello 世界 end" || sess.Buffer.Slice(s, e) != "世界" {
		t.Fatalf("outer bold unwrap failed: (%d,%d,%v) buf=%q", s, e, ok, sess.Buffer.String())
	}

	// Wrap inside bold + italic distinction (`*` vs `**` vs `***`).
	s, e, _ = sess.ToggleBold(s, e) // **世界**
	// With only ** surrounding "世界", ToggleItalic wraps rather than unwrapping **.
	s2, e2, ok := sess.ToggleItalic(s, e)
	if !ok || sess.Buffer.String() != "hello ***世界*** end" {
		t.Fatalf("italic inside bold failed: (%d,%d,%v) buf=%q", s2, e2, ok, sess.Buffer.String())
	}
	// Unwrap single * layer while leaving ** intact.
	s3, e3, ok := sess.ToggleItalic(s2, e2)
	if !ok || sess.Buffer.String() != "hello **世界** end" || sess.Buffer.Slice(s3, e3) != "世界" {
		t.Fatalf("italic unwrap inside *** failed: (%d,%d,%v) buf=%q", s3, e3, ok, sess.Buffer.String())
	}

	// Inside-marker unwrap when markers are part of selection (`code`).
	cPos := strings.Index(sess.Buffer.String(), "hello")
	s4, e4, ok := sess.ToggleInlineCode(cPos, cPos+len("hello"))
	if !ok || !strings.HasPrefix(sess.Buffer.String(), "`hello`") {
		t.Fatalf("inline code wrap failed: %q", sess.Buffer.String())
	}
	s5, e5, ok := sess.ToggleInlineCode(s4-1, e4+1)
	if !ok || !strings.HasPrefix(sess.Buffer.String(), "hello") || sess.Buffer.Slice(s5, e5) != "hello" {
		t.Fatalf("inner inline code unwrap failed: (%d,%d) %q", s5, e5, sess.Buffer.String())
	}

	// Empty selection inserts marker pair with centered caret.
	end := sess.Buffer.Len()
	c0, c1, ok := sess.ToggleStrikethrough(end, end)
	if !ok || c0 != c1 || !strings.HasSuffix(sess.Buffer.String(), "~~~~") || c0 != end+2 {
		t.Fatalf("empty marker pair failed: (%d,%d) buf=%q", c0, c1, sess.Buffer.String())
	}
}

func TestLiveSession200KBWorkflow(t *testing.T) {
	base := makeLargeMarkdownFixture(200 * 1024)

	for _, endingMode := range []string{"CRLF", "MIXED"} {
		t.Run(endingMode, func(t *testing.T) {
			lines := strings.SplitAfter(base, "\n")
			var rawBuilder strings.Builder
			rawBuilder.Grow(len(base) + len(lines))
			for idx, ln := range lines {
				if ln == "" {
					continue
				}
				trimmed := strings.TrimSuffix(ln, "\n")
				rawBuilder.WriteString(trimmed)
				if endingMode == "CRLF" || (idx+1)%5 != 0 {
					rawBuilder.WriteString("\r\n")
				} else {
					rawBuilder.WriteByte('\n')
				}
			}
			raw := rawBuilder.String()

			sess := NewDocumentSession("large.md", raw, ModeSource)
			if sess.LineEnding != endingMode {
				t.Fatalf("LineEnding=%q, want %q", sess.LineEnding, endingMode)
			}

			// 1. Mid-document insert.
			midMarker := strings.Index(sess.Buffer.String(), "## 模块标题 Section")
			mid := midMarker + strings.Index(sess.Buffer.String()[midMarker:], "正文段落")
			if !sess.ApplyEdit(mid, mid, "关键修订 ") {
				t.Fatal("mid-document insert failed")
			}

			// 2. Toggle bold around inserted CJK token near tail, preserving middle edits.
			tailAnchor := strings.LastIndex(sess.Buffer.String(), "原生渲染测试")
			if tailAnchor < 0 {
				t.Fatal("missing tail anchor")
			}
			bStart, bEnd, ok := sess.ToggleBold(tailAnchor, tailAnchor+len("原生渲染测试"))
			if !ok || bEnd <= bStart {
				t.Fatalf("tail ToggleBold failed: (%d,%d,%v)", bStart, bEnd, ok)
			}

			// 3. Apply external edit to the very first line while keeping tail bold & mid edits.
			curRaw := sess.SerializedString()
			remoteBanner := "<!-- external-watch-sync -->\r\n"
			if !sess.ApplyExternalReload(remoteBanner+curRaw, false) {
				t.Fatal("ApplyExternalReload failed")
			}
			if !sess.CanUndo() {
				t.Fatal("local Undo lost after non-overlapping remote reload")
			}

			// 4. Undo removes only ToggleBold, Redo restores it; untouched endings stay verbatim.
			if !sess.Undo() || strings.Contains(sess.Buffer.String(), "**原生渲染测试**") {
				t.Fatalf("Undo did not revert tail bold edit cleanly")
			}
			if !sess.Redo() || !strings.Contains(sess.Buffer.String(), "**原生渲染测试**") {
				t.Fatalf("Redo did not restore tail bold edit cleanly")
			}

			// 5. Outline & search navigation on 200 KB doc.
			if len(sess.Outline) < 100 {
				t.Fatalf("expected >=100 headings in 200KB fixture, got %d", len(sess.Outline))
			}
			h, ok := sess.NextHeading(sess.Outline[10].Start)
			if !ok || h.Start != sess.Outline[11].Start {
				t.Fatalf("NextHeading failed on 200KB fixture: got %+v", h)
			}
			var search SearchState
			if matches := search.Update(sess.Buffer.Snapshot(), "关键修订", false); matches != 1 {
				t.Fatalf("search matches for local insert = %d, want 1", matches)
			}

			// 6. Verify untouched tail CRLF/MIXED lines remain byte-identical to initial fixture.
			finalDisk := sess.SerializedString()
			if !strings.HasPrefix(finalDisk, remoteBanner) {
				t.Fatalf("remote banner missing at start of serialized 200KB output")
			}
			origLines := strings.SplitAfter(raw, "\n")
			finalLines := strings.SplitAfter(finalDisk, "\n")
			// Line count shifted by +1 for remoteBanner; check 20 untouched suffix lines match byte-for-byte.
			tailOffset := 12
			for i := 1; i <= 10; i++ {
				ol := origLines[len(origLines)-tailOffset-i]
				fl := finalLines[len(finalLines)-tailOffset-i]
				if ol != fl {
					t.Fatalf("untouched suffix line %d line-ending corrupted:\ngot:  %q\nwant: %q", i, fl, ol)
				}
			}
		})
	}
}

func makeLargeMarkdownFixture(targetBytes int) string {
	chunk := "## 模块标题 Section\n\n这里是一段包含 **加粗中文**、*斜体*、`inline_code` 与公式 $E=mc^2$ 的正文段落。\n\n```go\nfunc Hello(name string) string {\n\treturn \"hi \" + name\n}\n```\n\n| 名称 | 状态 | 备注 |\n| --- | --- | --- |\n| SpanMD | 正常 | 原生渲染测试 |\n\n"
	var b strings.Builder
	b.Grow(targetBytes + len(chunk))
	for i := 0; b.Len() < targetBytes; i++ {
		fmt.Fprintf(&b, "### 条目 %d\n\n", i)
		b.WriteString(chunk)
	}
	return b.String()
}

func TestApplyExternalReloadPreservesDiskLineEndingTransitions(t *testing.T) {
	cases := []struct {
		name           string
		initial        string
		disk           string
		seedUndo       bool
		wantEnding     string
		wantDirty      bool
	}{
		{
			name:       "lf_to_crlf_with_text_edit",
			initial:    "a\nb\nc\n",
			disk:       "a\r\nB\r\nc\r\n",
			wantEnding: "CRLF",
			wantDirty:  false,
		},
		{
			name:       "crlf_to_lf_with_text_edit",
			initial:    "a\r\nb\r\nc\r\n",
			disk:       "a\nB\nc\n",
			wantEnding: "LF",
			wantDirty:  false,
		},
		{
			name:       "lf_appends_crlf_becomes_mixed",
			initial:    "a\nb\n",
			disk:       "a\nb\nc\r\n",
			wantEnding: "MIXED",
			wantDirty:  false,
		},
		{
			name:       "endings_only_to_mixed_with_undo",
			initial:    "a\nb\nc\n",
			disk:       "a\r\nb\nc\r\n",
			seedUndo:   true,
			wantEnding: "MIXED",
			wantDirty:  false,
		},
		{
			name:       "mixed_to_mixed_ending_flip",
			initial:    "a\r\nb\nc\n",
			disk:       "a\nb\r\nc\n",
			seedUndo:   true,
			wantEnding: "MIXED",
			wantDirty:  false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sess := NewDocumentSession("reload-endings.md", tc.initial, ModeSource)
			if tc.seedUndo {
				if !sess.ApplyEdit(0, 0, "X") || !sess.Undo() {
					t.Fatalf("failed to seed undo history")
				}
			}

			sess.ApplyExternalReload(tc.disk, true)

			if got := sess.SerializedString(); got != tc.disk {
				t.Fatalf("SerializedString = %q, want %q", got, tc.disk)
			}
			if sess.LineEnding != tc.wantEnding {
				t.Fatalf("LineEnding = %q, want %q", sess.LineEnding, tc.wantEnding)
			}
			if sess.Dirty != tc.wantDirty {
				t.Fatalf("Dirty = %v, want %v", sess.Dirty, tc.wantDirty)
			}
		})
	}
}
