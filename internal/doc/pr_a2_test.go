package doc

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/ui/editor"
)

func TestMoveLinesPlanSourceAndLivePreview(t *testing.T) {
	md := strings.Join([]string{
		"Alpha",
		"Beta",
		"| H1 | H2 |",
		"| :--- | ---: |",
		"| a1 | b1 |",
		"| a2 | b2 |",
		"```go",
		"x := 1",
		"y := 2",
		"```",
		"$$",
		"E = mc^2",
		"$$",
		"Omega",
	}, "\n")

	sess := NewDocumentSession("/tmp/move-plan.md", md, ModeSource)
	sess.SyncASTIfNeeded()
	snap := sess.Buffer.Snapshot()

	lineSel := func(line int) editor.Selection {
		off := snap.LineStart(line)
		return editor.Selection{Anchor: off, Head: off}
	}

	// Source mode allows moving everything except document boundaries.
	if p := PlanMoveLines(sess, lineSel(0), false, -1); p.Allowed {
		t.Fatalf("expected Source top line up disallowed, got %+v", p)
	}
	if p := PlanMoveLines(sess, lineSel(13), false, 1); p.Allowed {
		t.Fatalf("expected Source bottom line down disallowed, got %+v", p)
	}
	if p := PlanMoveLines(sess, lineSel(2), false, -1); !p.Allowed || p.Steps != 1 {
		t.Fatalf("expected Source header move up allowed 1 step, got %+v", p)
	}

	// LivePreview protects table header and separator lines.
	for _, protectedLine := range []int{2, 3} {
		for _, dir := range []int{-1, 1} {
			if p := PlanMoveLines(sess, lineSel(protectedLine), true, dir); p.Allowed {
				t.Fatalf("expected LivePreview protected table line %d dir=%d disallowed, got %+v", protectedLine, dir, p)
			}
		}
	}

	// Table body rows swap only inside [4, 5].
	if p := PlanMoveLines(sess, lineSel(4), true, -1); p.Allowed {
		t.Fatalf("expected first body row moving up into separator disallowed, got %+v", p)
	}
	if p := PlanMoveLines(sess, lineSel(4), true, 1); !p.Allowed || p.Steps != 1 || p.ExpandSelection {
		t.Fatalf("expected first body row moving down allowed 1 step, got %+v", p)
	}
	if p := PlanMoveLines(sess, lineSel(5), true, -1); !p.Allowed || p.Steps != 1 {
		t.Fatalf("expected second body row moving up allowed 1 step, got %+v", p)
	}
	if p := PlanMoveLines(sess, lineSel(5), true, 1); p.Allowed {
		t.Fatalf("expected last body row moving down past table disallowed, got %+v", p)
	}

	// Fenced code interior moves only inside fences; delimiter expands and jumps atomic blocks.
	if p := PlanMoveLines(sess, lineSel(7), true, -1); p.Allowed {
		t.Fatalf("expected first fence interior line moving up disallowed, got %+v", p)
	}
	if p := PlanMoveLines(sess, lineSel(7), true, 1); !p.Allowed || p.Steps != 1 || p.ExpandSelection {
		t.Fatalf("expected interior code line moving down allowed inside fence, got %+v", p)
	}
	if p := PlanMoveLines(sess, lineSel(8), true, 1); p.Allowed {
		t.Fatalf("expected last fence interior line moving down disallowed, got %+v", p)
	}

	// Opening fence at line 6 jumping up over the 4-line table (lines 2..5).
	pUp := PlanMoveLines(sess, lineSel(6), true, -1)
	if !pUp.Allowed || !pUp.ExpandSelection || pUp.Steps != 4 {
		t.Fatalf("expected fence delimiter jump up over 4-line table, got %+v", pUp)
	}
	if pUp.BlockSelStart != snap.LineStart(6) || pUp.BlockSelEnd != snap.LineEnd(9) {
		t.Fatalf("unexpected fence selection bounds [%d,%d], want [%d,%d]", pUp.BlockSelStart, pUp.BlockSelEnd, snap.LineStart(6), snap.LineEnd(9))
	}

	// Closing fence at line 9 jumping down over the 3-line math block (lines 10..12).
	pDown := PlanMoveLines(sess, lineSel(9), true, 1)
	if !pDown.Allowed || !pDown.ExpandSelection || pDown.Steps != 3 {
		t.Fatalf("expected fence delimiter jump down over 3-line math block, got %+v", pDown)
	}

	// Math delimiter jumping down over trailing paragraph (1 step).
	pMath := PlanMoveLines(sess, lineSel(10), true, 1)
	if !pMath.Allowed || !pMath.ExpandSelection || pMath.Steps != 1 {
		t.Fatalf("expected math delimiter jump down over Omega paragraph (1 step), got %+v", pMath)
	}
}

func TestInlineCodeSpanAtAndLiteralBacktickUpgrade(t *testing.T) {
	md := strings.Join([]string{
		"# Head `h1` end",
		"",
		"Use `foo` and empty `` literal.",
		"",
		"| C1 |",
		"| --- |",
		"| `cell` |",
		"",
		"```go",
		"`ignored`",
		"```",
	}, "\n")

	sess := NewDocumentSession("/tmp/inline-code.md", md, ModeLivePreview)
	sess.SyncASTIfNeeded()
	src := sess.NormalizedSource()

	hPos := strings.Index(src, "h1")
	if sp, ok := InlineCodeSpanAt(sess, hPos); !ok || sp.Ticks != 1 || src[sp.Start:sp.End] != "`h1`" {
		t.Fatalf("heading InlineCodeSpanAt=%+v ok=%v, want `h1`", sp, ok)
	}

	cellPos := strings.Index(src, "cell")
	if sp, ok := InlineCodeSpanAt(sess, cellPos); !ok || sp.Ticks != 1 || src[sp.Start:sp.End] != "`cell`" {
		t.Fatalf("table cell InlineCodeSpanAt=%+v ok=%v, want `cell`", sp, ok)
	}

	emptyPos := strings.Index(src, "``") + 1
	if sp, ok := InlineCodeSpanAt(sess, emptyPos); ok {
		t.Fatalf("empty `` should not be InlineCodeSpan, got %+v", sp)
	}

	fencedPos := strings.Index(src, "ignored")
	if sp, ok := InlineCodeSpanAt(sess, fencedPos); ok {
		t.Fatalf("fenced CodeBlock must not return InlineCodeSpanAt, got %+v", sp)
	}

	// Mid-span literal backtick upgrade without padding.
	midOff := strings.Index(sess.NormalizedSource(), "foo") + 1
	caret, ok := InsertLiteralBacktickInInlineCode(sess, midOff)
	if !ok {
		t.Fatal("expected mid-span InsertLiteralBacktickInInlineCode ok")
	}
	got := sess.NormalizedSource()
	if !strings.Contains(got, "``f`oo``") {
		t.Fatalf("expected CommonMark double-backtick upgrade ``f`oo``, got:\n%s", got)
	}
	// Already multi-tick span should not be double-upgraded.
	if _, ok := InsertLiteralBacktickInInlineCode(sess, caret); ok {
		t.Fatal("expected double-backtick span not to re-upgrade")
	}

	// Leading position inside single-backtick span must add CommonMark space padding.
	sessPad := NewDocumentSession("/tmp/inline-pad.md", "Run `abc`", ModeLivePreview)
	aOff := strings.Index(sessPad.NormalizedSource(), "abc")
	if caretPad, ok := InsertLiteralBacktickInInlineCode(sessPad, aOff); !ok {
		t.Fatal("expected leading literal backtick upgrade ok")
	} else if gotPad := sessPad.NormalizedSource(); gotPad != "Run `` `abc ``" {
		t.Fatalf("expected padded double-backtick span %q, got %q (caret=%d)", "Run `` `abc ``", gotPad, caretPad)
	}
}

func TestP1_12_MixedLineEndingsPreservedOnUntouchedLinesAndLocalContext(t *testing.T) {
	mixed := "# Title\r\n" +
		"para 1\n" +
		"| H1 | H2 |\r\n" +
		"| :--- | :--- |\r\n" +
		"| a1 | b1 |\r\n" +
		"| a2 | b2 |\n" +
		"tail line\r\n"

	sess := NewDocumentSession("/tmp/mixed.md", mixed, ModeLivePreview)
	if sess.LineEnding != LineEndingMixed {
		t.Fatalf("initial LineEnding=%v, want Mixed", sess.LineEnding)
	}

	// Edit paragraph line 1 (LF line) -> CRLF lines 0, 2, 3, 4, 6 remain CRLF verbatim.
	pStart := strings.Index(sess.NormalizedSource(), "para 1")
	if !sess.ApplyEdit(pStart, pStart+len("para 1"), "para ONE") {
		t.Fatal("ApplyEdit paragraph failed")
	}
	disk := sess.SerializedString()
	wantParts := []string{
		"# Title\r\n",
		"para ONE\n",
		"| H1 | H2 |\r\n",
		"| :--- | :--- |\r\n",
		"| a1 | b1 |\r\n",
		"| a2 | b2 |\n",
		"tail line\r\n",
	}
	for _, want := range wantParts {
		if !strings.Contains(disk, want) {
			t.Fatalf("paragraph edit corrupted line endings; missing %q in %q", want, disk)
		}
	}

	// Edit table cell inside row 1 (CRLF line) -> all untouched lines preserve original CRLF/LF.
	if _, _, ok := ApplyTableCellEdit(sess, 2, 1, 1, "B1_EDIT"); !ok {
		t.Fatal("ApplyTableCellEdit failed")
	}
	disk = sess.SerializedString()
	for _, want := range []string{
		"# Title\r\n",
		"para ONE\n",
		"| H1 | H2 |\r\n",
		"| a1 | B1_EDIT |\r\n",
		"| a2 | b2 |\n",
		"tail line\r\n",
	} {
		if !strings.Contains(disk, want) {
			t.Fatalf("table cell edit corrupted line endings; missing %q in %q", want, disk)
		}
	}

	// MoveLinesDown on LF body line 1 via Editor keeps CRLF line 0 and table CRLF untouched.
	t.Run("MyGo_Upstream_LineEndsMade_MultiLineContext", func(t *testing.T) {
		docCRLF := "# Top\r\nmid\nbottom\r\n"
		s2 := NewDocumentSession("/tmp/mixed-insert.md", docCRLF, ModeSource)
		insPos := strings.Index(s2.NormalizedSource(), "mid") + len("mid")
		s2.ApplyEdit(insPos, insPos, "\nnewL")
		out := s2.SerializedString()
		if !strings.HasPrefix(out, "# Top\r\n") {
			t.Fatalf("untouched leading CRLF line corrupted: %q", out)
		}
		if !strings.HasSuffix(out, "bottom\r\n") {
			t.Fatalf("untouched trailing CRLF line corrupted: %q", out)
		}
		// Per mygo@v1.0.0-beta.10 ui/editor/lineends.go lineEnds.made, the inserted break inherits
		// endLine's ending ('\n' for mid) while untouched lines stay byte-for-byte unchanged.
		if !strings.Contains(out, "mid\nnewL\n") {
			t.Fatalf("unexpected local break context after multi-line insert: %q", out)
		}
	})
}
