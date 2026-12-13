package doc

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/ui/markdown"
)

func TestBatch5_PR09_2_SlugifyHeadingMatchesMyGoMarkdownSlug(t *testing.T) {
	cases := []string{
		"editor.paste_image_b64",
		"Phase 1 — Setup",
		"A/B Testing - v2",
		"第一章 init()",
		"中文_标题 — 末尾",
	}
	for _, heading := range cases {
		s := NewDocumentSession("slug_case.md", "# "+heading+"\n", ModeRead)
		if len(s.Outline) != 1 || s.Outline[0].AnchorID != markdown.Slug(heading) {
			t.Fatalf("heading %q outline = %+v, want AnchorID=%q", heading, s.Outline, markdown.Slug(heading))
		}
	}

	src := strings.Join([]string{
		"# Foo",
		"",
		"## Foo-1",
		"",
		"### Foo",
		"",
		"## editor.paste_image_b64",
		"",
		"## Phase 1 — Setup",
		"",
		"## 重复 标题",
		"",
		"### 重复 标题",
		"",
	}, "\n")
	sess := NewDocumentSession("slug_parity.md", src, ModeRead)
	wantAnchors := []string{
		"foo",
		"foo-1",
		"foo-2",
		"editorpaste_image_b64",
		"phase-1--setup",
		"重复-标题",
		"重复-标题-1",
	}
	if len(sess.Outline) != len(wantAnchors) {
		t.Fatalf("len(Outline) = %d, want %d: %+v", len(sess.Outline), len(wantAnchors), sess.Outline)
	}
	for i, want := range wantAnchors {
		if got := sess.Outline[i].AnchorID; got != want {
			t.Fatalf("Outline[%d] (%q).AnchorID = %q, want %q", i, sess.Outline[i].Title, got, want)
		}
	}
}
