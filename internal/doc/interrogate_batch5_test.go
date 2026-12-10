package doc

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/ui/markdown"
)

func TestBatch5_PR09_2_SlugifyHeadingMatchesMyGoMarkdownSlug(t *testing.T) {
	cases := []struct {
		heading string
		want    string
	}{
		{"editor.paste_image_b64", markdown.Slug("editor.paste_image_b64")},
		{"Phase 1 — Setup", markdown.Slug("Phase 1 — Setup")},
		{"A/B Testing - v2", markdown.Slug("A/B Testing - v2")},
		{"第一章 init()", markdown.Slug("第一章 init()")},
		{"中文_标题 — 末尾", markdown.Slug("中文_标题 — 末尾")},
	}
	for _, tc := range cases {
		if got := SlugifyHeading(tc.heading); got != tc.want {
			t.Fatalf("SlugifyHeading(%q) = %q, want %q (mygo markdown.Slug parity)", tc.heading, got, tc.want)
		}
	}

	// Verify duplicate and collision-skipping anchor deduplication matches mygo/ui/markdown/view.go:1479-1499.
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
