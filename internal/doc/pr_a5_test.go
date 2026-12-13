package doc

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/ui/editor"
)

func TestPR_A5_FindHeadingByAnchor(t *testing.T) {
	sess := NewDocumentSession("note.md", strings.Join([]string{
		"# Top Overview",
		"Body",
		"## Alpha Section",
		"More",
		"### 中文标题 Sub",
		"Tail",
	}, "\n"), ModeLivePreview)

	if idx := FindHeadingByAnchor(sess.Outline, "#top-overview"); idx != 0 {
		t.Fatalf("FindHeadingByAnchor(#top-overview) = %d, want 0", idx)
	}
	if idx := FindHeadingByAnchor(sess.Outline, "Alpha Section"); idx != 1 {
		t.Fatalf("FindHeadingByAnchor(Alpha Section) = %d, want 1", idx)
	}
	if idx := FindHeadingByAnchor(sess.Outline, "alpha-section"); idx != 1 {
		t.Fatalf("FindHeadingByAnchor(alpha-section) = %d, want 1", idx)
	}
	if _, ok := sess.FindHeadingByAnchor("#中文标题-sub"); !ok {
		t.Fatalf("expected Session.FindHeadingByAnchor(#中文标题-sub) to match")
	}
	if idx := FindHeadingByAnchor(sess.Outline, "nonexistent"); idx != -1 {
		t.Fatalf("FindHeadingByAnchor(nonexistent) = %d, want -1", idx)
	}
}

func TestPR_A5_LivePreviewWikiLinksAndEmbeds(t *testing.T) {
	src := strings.Join([]string{
		"# Doc",
		"",
		"Paragraph with **[[Target#Sec|Custom Alias]]** and ![[Card#Part]] inline `[[RawCode]]`.",
		"",
		"Tail line.",
	}, "\n")
	sess := NewDocumentSession("note.md", src, ModeLivePreview)
	proj := NewLivePreviewProjector()

	var opened [][2]string
	// Put cursor on Tail line so paragraph 2 is untouched and folded.
	tailOff := strings.Index(src, "Tail line.")
	res := proj.Project(sess, []editor.Selection{{Anchor: tailOff, Head: tailOff}}, RenderHooks{
		BaseFontSize: 15,
		Dark:         true,
		OnOpenWikiLink: func(target, heading string) {
			opened = append(opened, [2]string{target, heading})
		},
	})

	if len(res.Replacements) < 4 {
		t.Fatalf("expected fold replacements for bold, wikilink, embed, and code; got %d (%+v)", len(res.Replacements), res.Replacements)
	}
	// Verify replacements are strictly non-overlapping and monotonically ordered.
	for i := 1; i < len(res.Replacements); i++ {
		prev := res.Replacements[i-1]
		cur := res.Replacements[i]
		if cur.Start < prev.End {
			t.Fatalf("overlapping or unsorted replacements [%d]=%+v vs [%d]=%+v", i-1, prev, i, cur)
		}
	}

	wikiTargetStart := strings.Index(src, "[[Target#Sec|Custom Alias]]")
	wikiTargetEnd := wikiTargetStart + len("[[Target#Sec|Custom Alias]]")
	foundInteractive := false
	for _, r := range res.Replacements {
		if r.Start >= wikiTargetStart && r.End <= wikiTargetEnd && r.Interactive && r.Label == "Open Target" {
			foundInteractive = true
		}
		rawCodeStart := strings.Index(src, "`[[RawCode]]`")
		if r.Start > rawCodeStart && r.End < rawCodeStart+len("`[[RawCode]]`") {
			t.Fatalf("inline code contents should not have wiki replacements inside %+v", r)
		}
	}
	if !foundInteractive {
		t.Fatalf("missing interactive close replacement badge for [[Target#Sec|Custom Alias]]: %+v", res.Replacements)
	}

	// Place caret inside the wikilink paragraph: replacements for that block must unfold.
	insideOff := wikiTargetStart + 3
	unfolded := proj.Project(sess, []editor.Selection{{Anchor: insideOff, Head: insideOff}}, RenderHooks{
		BaseFontSize: 15,
		OnOpenWikiLink: func(target, heading string) {
			opened = append(opened, [2]string{target, heading})
		},
	})
	for _, r := range unfolded.Replacements {
		if r.Start >= wikiTargetStart && r.End <= wikiTargetEnd {
			t.Fatalf("active block containing cursor should unfold wikilinks verbatim, found replacement %+v", r)
		}
	}
}
