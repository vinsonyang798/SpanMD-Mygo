package doc

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/ui/editor"
)

func BenchmarkDocParse200KB(b *testing.B) {
	src := makeLargeMarkdownFixture(200 * 1024)
	b.SetBytes(int64(len(src)))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		sess := NewDocumentSession("bench-200kb.md", src, ModeSource)
		if sess.BlockCount() == 0 || len(sess.Outline) == 0 {
			b.Fatalf("empty parse result: blocks=%d outline=%d", sess.BlockCount(), len(sess.Outline))
		}
	}
}

func BenchmarkDocIncrementalAST200KB(b *testing.B) {
	src := makeLargeMarkdownFixture(200 * 1024)
	sess := NewDocumentSession("bench-200kb.md", src, ModeSource)

	midAnchor := strings.Index(src[len(src)/2:], "正文段落")
	if midAnchor < 0 {
		b.Fatal("mid-document anchor not found")
	}
	editPos := len(src)/2 + midAnchor

	toggle := true
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if toggle {
			sess.AST.Edit(editPos, editPos, "x")
		} else {
			sess.AST.Edit(editPos, editPos+1, "")
		}
		sess.refreshDerived(false)
		if sess.BlockCount() == 0 {
			b.Fatal("empty BlockCount after AST.Edit")
		}
		toggle = !toggle
	}
}

func BenchmarkDocIncrementalEdit200KB(b *testing.B) {
	src := makeLargeMarkdownFixture(200 * 1024)
	sess := NewDocumentSession("bench-200kb.md", src, ModeSource)

	midAnchor := strings.Index(src[len(src)/2:], "正文段落")
	if midAnchor < 0 {
		b.Fatal("mid-document anchor not found")
	}
	editPos := len(src)/2 + midAnchor

	toggle := true
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if toggle {
			if !sess.ApplyEdit(editPos, editPos, "x") {
				b.Fatal("insert edit failed")
			}
		} else {
			if !sess.ApplyEdit(editPos, editPos+1, "") {
				b.Fatal("delete edit failed")
			}
		}
		toggle = !toggle
	}
}

func BenchmarkDocSyncASTViaBufferEdit200KB(b *testing.B) {
	src := makeLargeMarkdownFixture(200 * 1024)
	sess := NewDocumentSession("bench-200kb.md", src, ModeSource)

	midAnchor := strings.Index(src[len(src)/2:], "正文段落")
	if midAnchor < 0 {
		b.Fatal("mid-document anchor not found")
	}
	editPos := len(src)/2 + midAnchor

	toggle := true
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if toggle {
			sess.Buffer.Edit(editor.Edit{Start: editPos, End: editPos, Text: "x"})
		} else {
			sess.Buffer.Edit(editor.Edit{Start: editPos, End: editPos + 1, Text: ""})
		}
		if !sess.SyncASTIfNeeded() {
			b.Fatal("SyncASTIfNeeded returned false after Buffer.Edit")
		}
		toggle = !toggle
	}
}
