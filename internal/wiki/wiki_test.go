package wiki

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestScanLinks_RespectsCodeAndExactByteOffsets(t *testing.T) {
	src := strings.Join([]string{
		"# Home",
		"",
		"Link [[Target Note#Section One|Alias Text]] and ![[Embed#Part]].",
		"Relative [Doc Link](sub/other%20note.md#frag) and ext [Web](https://example.com) and img ![Pic](a.png).",
		"Inline `[[InCode]]` and escaped \\[[NotALink]].",
		"```markdown",
		"[[InFence]] and [FenceLink](other.md)",
		"```",
		"Trailing [[#Local Sec]].",
	}, "\r\n")

	links := ScanLinks(src)
	if len(links) != 4 {
		t.Fatalf("got %d links (%+v), want 4", len(links), links)
	}

	if got := src[links[0].TargetStart:links[0].TargetEnd]; got != "Target Note" {
		t.Fatalf("link[0] target slice = %q, want %q", got, "Target Note")
	}
	if links[0].Kind != LinkWiki || links[0].Heading != "Section One" || links[0].Alias != "Alias Text" {
		t.Fatalf("unexpected link[0]: %+v", links[0])
	}

	if got := src[links[1].TargetStart:links[1].TargetEnd]; got != "Embed" {
		t.Fatalf("link[1] target slice = %q, want %q", got, "Embed")
	}
	if links[1].Kind != LinkEmbed || links[1].Heading != "Part" {
		t.Fatalf("unexpected link[1]: %+v", links[1])
	}

	if got := src[links[2].TargetStart:links[2].TargetEnd]; got != "sub/other%20note.md" {
		t.Fatalf("link[2] target slice = %q, want %q", got, "sub/other%20note.md")
	}
	if links[2].Kind != LinkMarkdown || links[2].Heading != "frag" || links[2].Alias != "Doc Link" {
		t.Fatalf("unexpected link[2]: %+v", links[2])
	}

	if links[3].Kind != LinkWiki || links[3].RawTarget != "" || links[3].Heading != "Local Sec" {
		t.Fatalf("unexpected link[3]: %+v", links[3])
	}
}

func TestExtractSection_RespectsHeadingHierarchyAndCodeFences(t *testing.T) {
	src := strings.Join([]string{
		"# Doc Title",
		"",
		"## Alpha One",
		"First line.",
		"```sh",
		"## Not A Heading",
		"```",
		"### Sub Section",
		"Still inside Alpha One.",
		"## Beta Two",
		"Outside Alpha One.",
	}, "\n")

	sec, ok := ExtractSection(src, "alpha-one")
	if !ok {
		t.Fatalf("expected ExtractSection(alpha-one) to match ## Alpha One")
	}
	if !strings.Contains(sec, "First line.") || !strings.Contains(sec, "## Not A Heading") || !strings.Contains(sec, "Still inside Alpha One.") {
		t.Fatalf("section missing expected content:\n%s", sec)
	}
	if strings.Contains(sec, "Beta Two") || strings.Contains(sec, "Outside Alpha One.") {
		t.Fatalf("section leaked next equal-level heading:\n%s", sec)
	}
}

func TestGraph_ResolveBacklinksAndLiveOverlay(t *testing.T) {
	root := filepath.FromSlash("/vault")
	noteA := filepath.Join(root, "docs", "alpha.md")
	noteB := filepath.Join(root, "docs", "beta.md")
	noteSubB := filepath.Join(root, "sub", "beta.md")
	noteC := filepath.Join(root, "notes", "gamma.md")

	g := BuildGraph(root, []DocSource{
		{Path: noteA, Content: "# Alpha\n\nSee [[beta]] and [Gamma](../notes/gamma.md#intro).\n"},
		{Path: noteB, Content: "# Beta Local\n\nLocal beta.\n"},
		{Path: noteSubB, Content: "# Beta Sub\n\nNested beta.\n"},
		{Path: noteC, Content: "# Gamma Title\n\n## Intro\nHello.\n"},
	})

	// Same-directory sibling "docs/beta.md" wins over "sub/beta.md".
	resolved, ok := g.ResolveTarget(noteA, "beta")
	if !ok || resolved.Path != noteB {
		t.Fatalf("ResolveTarget(alpha, beta) = (%+v, %v), want %q", resolved, ok, noteB)
	}

	// Explicit path selects "sub/beta.md".
	resolvedSub, ok := g.ResolveTarget(noteA, "sub/beta")
	if !ok || resolvedSub.Path != noteSubB {
		t.Fatalf("ResolveTarget(alpha, sub/beta) = (%+v, %v), want %q", resolvedSub, ok, noteSubB)
	}

	// Relative markdown link resolves cleanly.
	resolvedC, ok := g.ResolveTarget(noteA, "../notes/gamma.md")
	if !ok || resolvedC.Path != noteC {
		t.Fatalf("ResolveTarget(alpha, ../notes/gamma.md) = (%+v, %v), want %q", resolvedC, ok, noteC)
	}

	blB := g.Backlinks(noteB)
	if len(blB) != 1 || blB[0].FromPath != noteA {
		t.Fatalf("Backlinks(beta) = %+v, want 1 backlink from alpha", blB)
	}

	// Live unsaved overlay adds a backlink without touching disk.
	liveG := g.WithLive(noteSubB, "# Beta Sub\n\nLive ref to [[Gamma Title]].\n")
	blC := liveG.Backlinks(noteC)
	if len(blC) != 2 || blC[0].FromPath != noteA || blC[1].FromPath != noteSubB {
		t.Fatalf("live Backlinks(gamma) = %+v, want [alpha, sub/beta]", blC)
	}
}

func TestExpandForPreview_FastPathZeroAllocAndEmbedCycleGuard(t *testing.T) {
	plain := "# Plain\n\nNo wiki syntax at all, just [Link](other.md).\n"
	allocs := testing.AllocsPerRun(100, func() {
		out := ExpandForPreview(plain, "/vault/a.md", nil, nil)
		if out != plain {
			t.Fatalf("unexpected change on plain text")
		}
	})
	if allocs != 0 {
		t.Fatalf("ExpandForPreview fast path allocated %.0f times, want 0", allocs)
	}

	docs := map[string]string{
		"/vault/a.md": "# A\n\nSee [[b#Detail|Bee]] and embed:\n\n![[b#Detail]]\n\n`[[KeepRaw]]`\n",
		"/vault/b.md": "# B\n\n## Detail\nFrom B section.\n\n![[a]]\n",
	}
	resolve := func(_ string, target string) (string, bool) {
		p := "/vault/" + target + ".md"
		_, ok := docs[p]
		return p, ok
	}
	read := func(p string) (string, bool) {
		v, ok := docs[p]
		return v, ok
	}

	expanded := ExpandForPreview(docs["/vault/a.md"], "/vault/a.md", resolve, read)
	if !strings.Contains(expanded, "[Bee](spanmd-wiki:open?") {
		t.Fatalf("missing clickable wikilink expansion:\n%s", expanded)
	}
	if !strings.Contains(expanded, "> From B section.") {
		t.Fatalf("missing section embed content:\n%s", expanded)
	}
	if !strings.Contains(expanded, "embed cycle skipped") {
		t.Fatalf("missing cyclic embed guard:\n%s", expanded)
	}
	if !strings.Contains(expanded, "`[[KeepRaw]]`") {
		t.Fatalf("inline code mutated during expansion:\n%s", expanded)
	}
}

func TestGraph_PlanRenameFileEdits_PreservesSyntaxAndMixedLineEndings(t *testing.T) {
	root := "/vault"
	oldTarget := "/vault/docs/Old Note.md"
	newTarget := "/vault/docs/New Note.md"
	other := "/vault/docs/sibling.md"
	ref := "/vault/index.md"

	refContent := "# Index\r\n" +
		"Wiki: [[Old Note#Part|My Alias]]\n" +
		"Embed: ![[docs/Old Note#Part]]\r\n" +
		"MD: [Link](docs/Old%20Note.md#part)\n" +
		"```\r\n[[Old Note]]\r\n```\n"

	g := BuildGraph(root, []DocSource{
		{Path: oldTarget, Content: "# Old\n\nSee [Sib](sibling.md).\n"},
		{Path: other, Content: "# Sibling\n"},
		{Path: ref, Content: refContent},
	})

	edits := g.PlanRenameFileEdits(ref, refContent, oldTarget, newTarget)
	if len(edits) != 3 {
		t.Fatalf("PlanRenameFileEdits got %d edits (%+v), want 3", len(edits), edits)
	}
	updated := ApplyByteEdits(refContent, edits)
	want := "# Index\r\n" +
		"Wiki: [[New Note#Part|My Alias]]\n" +
		"Embed: ![[docs/New Note#Part]]\r\n" +
		"MD: [Link](docs/New%20Note.md#part)\n" +
		"```\r\n[[Old Note]]\r\n```\n"
	if updated != want {
		t.Fatalf("lossless rename mismatch:\ngot:\n%q\nwant:\n%q", updated, want)
	}

	// Verify moved document also rewrites outgoing relative markdown links when moved across dirs.
	movedOld := "See [Sib](sibling.md) and [[sibling]].\n"
	movedEdits := g.PlanRenameFileEdits(oldTarget, movedOld, oldTarget, "/vault/archive/New Note.md")
	movedUpdated := ApplyByteEdits(movedOld, movedEdits)
	if !strings.Contains(movedUpdated, "[Sib](../docs/sibling.md)") {
		t.Fatalf("moved doc did not rewrite outgoing relative markdown link: %q", movedUpdated)
	}
}
