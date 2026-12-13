package fs

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf16"
)

func recvWatchEvent(t *testing.T, ch <-chan WatchEvent, timeout time.Duration) (WatchEvent, bool) {
	t.Helper()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case ev, ok := <-ch:
		if !ok {
			return WatchEvent{}, false
		}
		return ev, true
	case <-timer.C:
		return WatchEvent{}, false
	}
}

func drainWatchEvents(ch <-chan WatchEvent, quietWindow time.Duration) {
	timer := time.NewTimer(quietWindow)
	defer timer.Stop()
	for {
		select {
		case _, ok := <-ch:
			if !ok {
				return
			}
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			timer.Reset(quietWindow)
		case <-timer.C:
			return
		}
	}
}

func countEntries(entries []DirEntry) int {
	total := 0
	for _, e := range entries {
		total += 1 + countEntries(e.Children)
	}
	return total
}

func findEntry(entries []DirEntry, name string) (DirEntry, bool) {
	for _, e := range entries {
		if e.Name == name {
			return e, true
		}
	}
	return DirEntry{}, false
}

func TestLineEndingDetectAndApplyFidelity(t *testing.T) {
	if got := DetectLineEnding(""); got != LineEndingLF {
		t.Fatalf("empty text ending = %q, want LF", got)
	}
	if got := DetectLineEnding("single line"); got != LineEndingLF {
		t.Fatalf("single line ending = %q, want LF", got)
	}
	if got := DetectLineEnding("a\nb\nc\n"); got != LineEndingLF {
		t.Fatalf("LF text ending = %q, want LF", got)
	}
	if got := DetectLineEnding("a\r\nb\r\nc\r\n"); got != LineEndingCRLF {
		t.Fatalf("CRLF text ending = %q, want CRLF", got)
	}
	if got := DetectLineEnding("a\r\nb\nc\r\n"); got != LineEndingMixed {
		t.Fatalf("mixed text ending = %q, want MIXED", got)
	}
	if got := DetectLineEnding("a\nb\r\nc\n"); got != LineEndingMixed {
		t.Fatalf("mixed LF-majority text ending = %q, want MIXED", got)
	}

	lfText := "# 标题\n正文 **bold** `code`\n"
	if got := LineEndingLF.Apply(lfText); got != lfText {
		t.Fatalf("LF apply mismatch: %q", got)
	}
	crlfText := "# 标题\r\n正文 **bold** `code`\r\n"
	if got := LineEndingCRLF.Apply(crlfText); got != crlfText {
		t.Fatalf("CRLF apply mismatch: %q", got)
	}

	mixed := "line1\r\nline2\nline3"
	if got := LineEndingMixed.Apply(mixed); got != mixed {
		t.Fatalf("MIXED apply altered mixed lines: got %q, want %q", got, mixed)
	}
	if got := LineEndingCRLF.Apply(mixed); got != "line1\r\nline2\r\nline3" {
		t.Fatalf("CRLF apply on mixed = %q", got)
	}
	if got := LineEndingLF.Apply(mixed); got != "line1\nline2\nline3" {
		t.Fatalf("LF apply on mixed = %q", got)
	}
	if got := LineEndingCRLF.Apply("no newline"); got != "no newline" {
		t.Fatalf("CRLF apply on single line = %q", got)
	}

	loneCR := "a\rb\nc\r\nd"
	if got := LineEndingLF.Apply(loneCR); got != "a\rb\nc\nd" {
		t.Fatalf("LF apply on lone CR = %q", got)
	}
	if got := LineEndingCRLF.Apply(loneCR); got != "a\rb\r\nc\r\nd" {
		t.Fatalf("CRLF apply on lone CR = %q", got)
	}

	if allocs := testing.AllocsPerRun(20, func() {
		_ = LineEndingLF.Apply(lfText)
		_ = LineEndingCRLF.Apply(crlfText)
		_ = LineEndingMixed.Apply(mixed)
	}); allocs != 0 {
		t.Fatalf("unchanged Apply allocated %v times, want 0", allocs)
	}

	for _, le := range []LineEnding{LineEndingLF, LineEndingCRLF, LineEndingMixed} {
		raw, err := json.Marshal(le)
		if err != nil {
			t.Fatalf("json.Marshal(%q): %v", le, err)
		}
		var roundtrip LineEnding
		if err := json.Unmarshal(raw, &roundtrip); err != nil || roundtrip != le {
			t.Fatalf("json roundtrip for %q -> %s / %q (%v)", le, raw, roundtrip, err)
		}
	}
}

func TestParseWslUncRootsAndRootRelativeAsset(t *testing.T) {
	cases := []struct {
		input      string
		wantRoot   string
		wantDistro string
		wantOK     bool
	}{
		{`\\wsl.localhost\Ubuntu\home\yang\README.md`, `\\wsl.localhost\Ubuntu`, "Ubuntu", true},
		{`\\?\UNC\wsl.localhost\Arch\docs\spec.md`, `\\wsl.localhost\Arch`, "Arch", true},
		{`\\wsl$\Ubuntu-24.04\home\dev\notes.md`, `\\wsl$\Ubuntu-24.04`, "Ubuntu-24.04", true},
		{`C:\Users\dev\README.md`, "", "", false},
		{`/home/yang/README.md`, "", "", false},
	}
	for _, tc := range cases {
		root, distro, ok := ParseWslUncRoot(tc.input)
		if ok != tc.wantOK || root != tc.wantRoot || distro != tc.wantDistro {
			t.Fatalf("ParseWslUncRoot(%q) = (%q, %q, %v), want (%q, %q, %v)",
				tc.input, root, distro, ok, tc.wantRoot, tc.wantDistro, tc.wantOK)
		}
	}

	ctx := context.Background()
	fsys := NewDefaultFs()
	resolved, err := fsys.ResolveAsset(ctx, `\\?\UNC\wsl.localhost\Ubuntu\home\yang\docs\note.md`, "/assets/fig.png")
	if err != nil {
		t.Fatalf("ResolveAsset WSL root-relative: %v", err)
	}
	if resolved.Kind != AssetLocal || resolved.LocalPath != `\\wsl.localhost\Ubuntu\assets\fig.png` {
		t.Fatalf("WSL root-relative ResolveAsset = %+v, want Local \\\\wsl.localhost\\Ubuntu\\assets\\fig.png", resolved)
	}

	var buf bytes.Buffer
	buf.Write([]byte{0xFF, 0xFE})
	for _, r := range utf16.Encode([]rune("Ubuntu\r\nArch\r\n\r\n")) {
		_ = binary.Write(&buf, binary.LittleEndian, r)
	}
	distros := DecodeWslOutput(buf.Bytes())
	if len(distros) != 2 || distros[0] != "Ubuntu" || distros[1] != "Arch" {
		t.Fatalf("DecodeWslOutput UTF-16LE = %v, want [Ubuntu Arch]", distros)
	}

	gotDistros, err := listWslDistrosWith(ctx, func(runCtx context.Context) ([]byte, error) {
		dl, hasDL := runCtx.Deadline()
		if !hasDL || time.Until(dl) > 2100*time.Millisecond {
			t.Fatalf("expected <=2s timeout deadline on wsl runner")
		}
		return buf.Bytes(), nil
	})
	if err != nil || len(gotDistros) != 2 {
		t.Fatalf("listWslDistrosWith = (%v, %v)", gotDistros, err)
	}
}

func TestReadWriteLFCRLFAndMixedRoundTrip(t *testing.T) {
	ctx := context.Background()
	fsys := NewDefaultFs()
	tmp := t.TempDir()

	lfPath := filepath.Join(tmp, "lf_doc.md")
	lfOriginal := "# SpanMD 中文文档\n\n| Col A | Col B |\n| :--- | :--- |\n| 1 | $E=mc^2$ |\n\n<!-- untouched -->\n"
	if err := os.WriteFile(lfPath, []byte(lfOriginal), 0o644); err != nil {
		t.Fatal(err)
	}
	content, ending, normPath, err := fsys.ReadDocument(ctx, lfPath)
	if err != nil {
		t.Fatal(err)
	}
	if ending != LineEndingLF || content != lfOriginal || normPath == "" {
		t.Fatalf("ReadDocument LF mismatch: ending=%q path=%q", ending, normPath)
	}
	if err := fsys.WriteDocument(ctx, lfPath, content, ending); err != nil {
		t.Fatal(err)
	}
	if disk, _ := os.ReadFile(lfPath); string(disk) != lfOriginal {
		t.Fatalf("LF disk round-trip mismatch")
	}

	crlfPath := filepath.Join(tmp, "crlf_doc.md")
	crlfOriginal := "# Windows Doc\r\n\r\nLine one\r\nLine two\r\n"
	if err := os.WriteFile(crlfPath, []byte(crlfOriginal), 0o644); err != nil {
		t.Fatal(err)
	}
	content, ending, _, err = fsys.ReadDocument(ctx, crlfPath)
	if err != nil || ending != LineEndingCRLF || content != crlfOriginal {
		t.Fatalf("ReadDocument CRLF = (%q, %v)", ending, err)
	}
	if err := fsys.WriteDocument(ctx, crlfPath, "# Windows Doc\n\nLine one\nLine two\n", LineEndingCRLF); err != nil {
		t.Fatal(err)
	}
	if disk, _ := os.ReadFile(crlfPath); string(disk) != crlfOriginal {
		t.Fatalf("CRLF write from LF-normalized mismatch: %q", disk)
	}

	mixedPath := filepath.Join(tmp, "mixed_doc.md")
	mixedOriginal := "# Mixed\r\nline-lf\nline-crlf\r\nuntouched-lf\n"
	if err := os.WriteFile(mixedPath, []byte(mixedOriginal), 0o644); err != nil {
		t.Fatal(err)
	}
	content, ending, _, err = fsys.ReadDocument(ctx, mixedPath)
	if err != nil || ending != LineEndingMixed {
		t.Fatalf("ReadDocument MIXED = (%q, %v)", ending, err)
	}
	if err := fsys.WriteDocument(ctx, mixedPath, content, ending); err != nil {
		t.Fatal(err)
	}
	if disk, _ := os.ReadFile(mixedPath); string(disk) != mixedOriginal {
		t.Fatalf("MIXED round-trip mutated bytes: got %q, want %q", disk, mixedOriginal)
	}

	entries, _ := os.ReadDir(tmp)
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".spanmd-tmp-") {
			t.Fatalf("leftover temp file: %s", e.Name())
		}
	}

	if _, _, _, err := fsys.ReadDocument(ctx, filepath.Join(tmp, "nope.md")); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing file err = %v, want ErrNotFound", err)
	}
	binPath := filepath.Join(tmp, "binary.md")
	if err := os.WriteFile(binPath, []byte{0xff, 0xfe, 0x00, 0x80}, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := fsys.ReadDocument(ctx, binPath); !errors.Is(err, ErrInvalidUTF8) {
		t.Fatalf("invalid UTF-8 err = %v, want ErrInvalidUTF8", err)
	}
}

func TestReadWriteBytesAndMetadata(t *testing.T) {
	ctx := context.Background()
	fsys := NewDefaultFs()
	tmp := t.TempDir()

	assetPath := filepath.Join(tmp, "nested", "assets", "clip.png")
	payload := []byte("\x89PNG\r\n\x1a\nfake-image-bytes")
	if err := fsys.WriteBytes(ctx, assetPath, payload); err != nil {
		t.Fatal(err)
	}
	norm := fsys.NormalizePath(ctx, assetPath)
	loaded, err := fsys.ReadBytes(ctx, norm)
	if err != nil || !bytes.Equal(loaded, payload) {
		t.Fatalf("ReadBytes = (%q, %v)", loaded, err)
	}

	payloadV2 := []byte("\x89PNG\r\n\x1a\nupdated-image-bytes")
	if err := fsys.WriteBytes(ctx, assetPath, payloadV2); err != nil {
		t.Fatal(err)
	}
	loadedV2, err := fsys.ReadBytes(ctx, norm)
	if err != nil || !bytes.Equal(loadedV2, payloadV2) {
		t.Fatalf("ReadBytes v2 = (%q, %v)", loadedV2, err)
	}

	isDir, sz, err := fsys.Metadata(ctx, norm)
	if err != nil || isDir || sz != int64(len(payloadV2)) {
		t.Fatalf("Metadata file = (%v, %d, %v)", isDir, sz, err)
	}
	isDir, _, err = fsys.Metadata(ctx, tmp)
	if err != nil || !isDir {
		t.Fatalf("Metadata dir = (%v, %v)", isDir, err)
	}
}

func TestSavePastedImageCreatesAssetsUniqueNamesAndValidPNG(t *testing.T) {
	tinyPNG := []byte{
		0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A, 0x00, 0x00, 0x00, 0x0D, 0x49, 0x48, 0x44,
		0x52, 0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x01, 0x08, 0x06, 0x00, 0x00, 0x00, 0x1F,
		0x15, 0xC4, 0x89, 0x00, 0x00, 0x00, 0x0D, 0x49, 0x44, 0x41, 0x54, 0x78, 0x9C, 0x63, 0x60,
		0x00, 0x02, 0x00, 0x00, 0x05, 0x00, 0x01, 0xE2, 0x26, 0x05, 0x9B, 0x00, 0x00, 0x00, 0x00,
		0x49, 0x45, 0x4E, 0x44, 0xAE, 0x42, 0x60, 0x82,
	}

	ctx := context.Background()
	fsys := NewDefaultFs()
	tmp := t.TempDir()
	docPath := filepath.Join(tmp, "notes", "draft.md")
	if err := fsys.WriteDocument(ctx, docPath, "# Draft\n", LineEndingLF); err != nil {
		t.Fatal(err)
	}

	if _, _, err := fsys.SavePastedImage(ctx, docPath, nil); !errors.Is(err, ErrInvalidPath) {
		t.Fatalf("empty PNG err = %v, want ErrInvalidPath", err)
	}

	abs1, rel1, err := fsys.SavePastedImage(ctx, docPath, tinyPNG)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(rel1, "./assets/paste-") || !strings.HasSuffix(rel1, ".png") {
		t.Fatalf("unexpected rel link %q", rel1)
	}
	if data, err := fsys.ReadBytes(ctx, abs1); err != nil || !bytes.Equal(data, tinyPNG) {
		t.Fatalf("pasted PNG readback failed: %v", err)
	}

	resolved, err := fsys.ResolveAsset(ctx, docPath, rel1)
	if err != nil || resolved.Kind != AssetLocal || resolved.LocalPath != abs1 {
		t.Fatalf("ResolveAsset pasted image = %+v (want %q), err=%v", resolved, abs1, err)
	}

	abs2, rel2, err := fsys.SavePastedImage(ctx, docPath, tinyPNG)
	if err != nil {
		t.Fatal(err)
	}
	if abs1 == abs2 || rel1 == rel2 {
		t.Fatalf("immediate second paste collided: %q vs %q", abs1, abs2)
	}
}

func TestSavePastedImageConcurrentUniqueNames(t *testing.T) {
	tinyPNG := []byte{
		0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A, 0x00, 0x00, 0x00, 0x0D, 0x49, 0x48, 0x44,
		0x52, 0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x01, 0x08, 0x06, 0x00, 0x00, 0x00, 0x1F,
		0x15, 0xC4, 0x89, 0x00, 0x00, 0x00, 0x0D, 0x49, 0x44, 0x41, 0x54, 0x78, 0x9C, 0x63, 0x60,
		0x00, 0x02, 0x00, 0x00, 0x05, 0x00, 0x01, 0xE2, 0x26, 0x05, 0x9B, 0x00, 0x00, 0x00, 0x00,
		0x49, 0x45, 0x4E, 0x44, 0xAE, 0x42, 0x60, 0x82,
	}

	ctx := context.Background()
	fsys := NewDefaultFs()
	tmp := t.TempDir()
	docPath := filepath.Join(tmp, "notes", "concurrent.md")
	if err := fsys.WriteDocument(ctx, docPath, "# Concurrent\n", LineEndingLF); err != nil {
		t.Fatal(err)
	}

	const workers = 16
	type result struct {
		abs string
		rel string
		err error
	}
	results := make([]result, workers)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			abs, rel, err := fsys.SavePastedImage(ctx, docPath, tinyPNG)
			results[idx] = result{abs: abs, rel: rel, err: err}
		}(i)
	}
	close(start)
	wg.Wait()

	seenAbs := make(map[string]bool, workers)
	seenRel := make(map[string]bool, workers)
	for i, r := range results {
		if r.err != nil {
			t.Fatalf("worker %d SavePastedImage failed: %v", i, r.err)
		}
		if !strings.HasPrefix(r.rel, "./assets/paste-") || !strings.HasSuffix(r.rel, ".png") {
			t.Fatalf("worker %d unexpected rel %q", i, r.rel)
		}
		if seenAbs[r.abs] || seenRel[r.rel] {
			t.Fatalf("worker %d collided on path (%q, %q)", i, r.abs, r.rel)
		}
		seenAbs[r.abs] = true
		seenRel[r.rel] = true

		gotBytes, err := fsys.ReadBytes(ctx, r.abs)
		if err != nil || !bytes.Equal(gotBytes, tinyPNG) {
			t.Fatalf("worker %d readback mismatch: err=%v len=%d", i, err, len(gotBytes))
		}
	}

	entries, err := os.ReadDir(filepath.Join(tmp, "notes", "assets"))
	if err != nil {
		t.Fatalf("ReadDir assets: %v", err)
	}
	if len(entries) != workers {
		t.Fatalf("expected %d files in assets/, got %d", workers, len(entries))
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".spanmd-tmp-") {
			t.Fatalf("leftover temp file in assets/: %s", entry.Name())
		}
	}
}

func TestWriteThroughSymlinkPreservesSymlink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink privileges vary on Windows")
	}
	ctx := context.Background()
	fsys := NewDefaultFs()
	tmp := t.TempDir()

	realPath := filepath.Join(tmp, "real.md")
	linkPath := filepath.Join(tmp, "link.md")
	if err := os.WriteFile(realPath, []byte("initial\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(realPath, linkPath); err != nil {
		t.Fatal(err)
	}

	content, _, _, err := fsys.ReadDocument(ctx, linkPath)
	if err != nil || content != "initial\n" {
		t.Fatalf("ReadDocument symlink = (%q, %v)", content, err)
	}
	if err := fsys.WriteDocument(ctx, linkPath, "updated\n", LineEndingLF); err != nil {
		t.Fatal(err)
	}
	linfo, err := os.Lstat(linkPath)
	if err != nil || linfo.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("expected symlink preserved at %q, err=%v", linkPath, err)
	}
	disk, _ := os.ReadFile(realPath)
	if string(disk) != "updated\n" {
		t.Fatalf("real target content = %q, want updated\\n", disk)
	}
}

func TestListDirRespectsGitignoreAndSortsCleanly(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()

	var opened []string
	fsys := &LocalFs{
		PollInterval: DefaultPollInterval,
		dirOpenHook:  func(dir string) { opened = append(opened, dir) },
	}

	if err := os.WriteFile(filepath.Join(tmp, ".gitignore"), []byte("ignored_dir/\n*.log\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{
		"ignored_dir/secret.md",
		"node_modules/pkg/index.js",
		"target/debug/spanmd",
		".git/objects/x",
	} {
		full := filepath.Join(tmp, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte("ignored"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	_ = os.WriteFile(filepath.Join(tmp, "app.log"), []byte("log"), 0o644)

	_ = os.MkdirAll(filepath.Join(tmp, "docs"), 0o755)
	_ = os.WriteFile(filepath.Join(tmp, "docs", "zebra.md"), []byte("# Z\n"), 0o644)
	_ = os.WriteFile(filepath.Join(tmp, "docs", "Alpha.md"), []byte("# A\n"), 0o644)
	_ = os.MkdirAll(filepath.Join(tmp, "assets"), 0o755)
	_ = os.WriteFile(filepath.Join(tmp, "assets", "logo.png"), []byte("png"), 0o644)
	_ = os.WriteFile(filepath.Join(tmp, "README.md"), []byte("# Root\n"), 0o644)
	_ = os.WriteFile(filepath.Join(tmp, "notes.md"), []byte("# Notes\n"), 0o644)

	if runtime.GOOS != "windows" {
		_ = os.Symlink(filepath.Join(tmp, "README.md"), filepath.Join(tmp, "alias.md"))
		_ = os.Symlink(tmp, filepath.Join(tmp, "loop_dir"))
	}

	entries, err := fsys.ListDir(ctx, tmp, ListDirOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) < 2 || !entries[0].IsDir || entries[0].Name != "assets" || !entries[1].IsDir || entries[1].Name != "docs" {
		t.Fatalf("top entries ordering mismatch: %+v", entries)
	}
	for _, banned := range []string{".git", "node_modules", "target", "ignored_dir", "app.log"} {
		if _, ok := findEntry(entries, banned); ok {
			t.Fatalf("ignored entry %q leaked into ListDir", banned)
		}
	}
	for _, dir := range opened {
		base := filepath.Base(dir)
		if base == ".git" || base == "node_modules" || base == "target" || base == "ignored_dir" {
			t.Fatalf("ListDir opened ignored directory %q", dir)
		}
	}
	docs, ok := findEntry(entries, "docs")
	if !ok || len(docs.Children) != 2 || docs.Children[0].Name != "Alpha.md" || docs.Children[1].Name != "zebra.md" {
		t.Fatalf("docs children mismatch: %+v", docs)
	}
	if _, err := fsys.ListDir(ctx, filepath.Join(tmp, "README.md"), ListDirOptions{}); !errors.Is(err, ErrInvalidPath) {
		t.Fatalf("ListDir on file err = %v, want ErrInvalidPath", err)
	}
}

func TestListDirSkipsUnreadableSubdirectories(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("chmod 0000 permissions only enforced for non-root Unix users")
	}
	ctx := context.Background()
	fsys := NewDefaultFs()
	tmp := t.TempDir()

	_ = os.MkdirAll(filepath.Join(tmp, "docs"), 0o755)
	_ = os.WriteFile(filepath.Join(tmp, "docs", "guide.md"), []byte("# Guide\n"), 0o644)
	_ = os.WriteFile(filepath.Join(tmp, "README.md"), []byte("# Root\n"), 0o644)

	inaccessible := filepath.Join(tmp, "inaccessible")
	_ = os.MkdirAll(inaccessible, 0o755)
	_ = os.WriteFile(filepath.Join(inaccessible, "secret.md"), []byte("# Secret\n"), 0o644)
	if err := os.Chmod(inaccessible, 0o000); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chmod(inaccessible, 0o755) }()

	entries, err := fsys.ListDir(ctx, tmp, ListDirOptions{})
	_ = os.Chmod(inaccessible, 0o755)
	if err != nil {
		t.Fatalf("ListDir aborted on unreadable subdir: %v", err)
	}
	docs, ok := findEntry(entries, "docs")
	if !ok || len(docs.Children) != 1 || docs.Children[0].Name != "guide.md" {
		t.Fatalf("docs entry mismatch: %+v", docs)
	}
	if inacc, ok := findEntry(entries, "inaccessible"); ok && len(inacc.Children) > 0 {
		t.Fatalf("unreadable dir children leaked: %+v", inacc.Children)
	}
}

func TestResolveAssetHandlesExternalRelativeRootPercentAndSymlinks(t *testing.T) {
	ctx := context.Background()
	fsys := NewDefaultFs()
	tmp := t.TempDir()

	_ = os.MkdirAll(filepath.Join(tmp, ".git"), 0o755)
	_ = os.MkdirAll(filepath.Join(tmp, "docs", "sub"), 0o755)
	_ = os.MkdirAll(filepath.Join(tmp, "assets"), 0o755)

	doc := filepath.Join(tmp, "docs", "sub", "guide.md")
	_ = os.WriteFile(doc, []byte("# Guide\n"), 0o644)
	img := filepath.Join(tmp, "assets", "my image.png")
	_ = os.WriteFile(img, []byte("png"), 0o644)
	canonImg := fsys.NormalizePath(ctx, img)

	for _, ext := range []string{"https://example.com/a.png", "HTTP://example.com/b.png", "#heading-anchor", "mailto:test@example.com"} {
		res, err := fsys.ResolveAsset(ctx, doc, ext)
		if err != nil || res.Kind != AssetExternal || res.RawURI != ext || res.LocalPath != "" {
			t.Fatalf("ResolveAsset(%q) = (%+v, %v)", ext, res, err)
		}
	}

	pngDataURI := "data:image/png;base64,iVBORw0KGgo="
	if res, err := fsys.ResolveAsset(ctx, doc, pngDataURI); err != nil || res.Kind != AssetDataURI || res.RawURI != pngDataURI || res.LocalPath != "" {
		t.Fatalf("data URI = (%+v, %v)", res, err)
	}
	if res, err := fsys.ResolveAsset(ctx, doc, "<DATA:image/svg+xml;utf8,<svg/>>"); err != nil || res.Kind != AssetDataURI || res.RawURI != "DATA:image/svg+xml;utf8,<svg/>" || res.LocalPath != "" {
		t.Fatalf("angled data URI = (%+v, %v)", res, err)
	}

	for _, link := range []string{
		"../../assets/my%20image.png?v=2#dark",
		"<../../assets/my image.png>",
		"/assets/my%20image.png",
		canonImg,
		"file://" + canonImg,
	} {
		res, err := fsys.ResolveAsset(ctx, doc, link)
		if err != nil || res.Kind != AssetLocal || res.LocalPath != canonImg || res.RawURI != "" {
			t.Fatalf("ResolveAsset(%q) = (%+v, %v), want Local %q with empty RawURI", link, res, err, canonImg)
		}
	}

	if runtime.GOOS != "windows" {
		symImg := filepath.Join(tmp, "docs", "sub", "linked.png")
		_ = os.Symlink(img, symImg)
		if res, err := fsys.ResolveAsset(ctx, doc, "./linked.png"); err != nil || res.Kind != AssetLocal || res.LocalPath != canonImg || res.RawURI != "" {
			t.Fatalf("ResolveAsset symlink = (%+v, %v)", res, err)
		}
	}

	expectedFuture := filepath.Join(fsys.NormalizePath(ctx, filepath.Join(tmp, "docs", "sub")), "next.png")
	if res, err := fsys.ResolveAsset(ctx, doc, "./future/../next.png"); err != nil || res.Kind != AssetLocal || res.LocalPath != expectedFuture || res.RawURI != "" {
		t.Fatalf("ResolveAsset future = (%+v, %v), want %q", res, err, expectedFuture)
	}
}

func TestWatchDetectsInPlaceWritesAndRepeatedAtomicRenames(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	fsys := NewDefaultFs()
	tmp := t.TempDir()

	doc := filepath.Join(tmp, "watched.md")
	sibling := filepath.Join(tmp, "other.md")
	_ = os.WriteFile(doc, []byte("# v0\n"), 0o644)
	_ = os.WriteFile(sibling, []byte("# sibling\n"), 0o644)
	expectedPath := fsys.NormalizePath(ctx, doc)

	events, stop, err := fsys.Watch(ctx, doc)
	if err != nil {
		t.Fatal(err)
	}
	defer stop()

	time.Sleep(50 * time.Millisecond)

	_, _ = os.ReadFile(doc)
	_ = os.WriteFile(sibling, []byte("# sibling updated\n"), 0o644)
	if spurious, ok := recvWatchEvent(t, events, 150*time.Millisecond); ok {
		t.Fatalf("unexpected watch event for read/sibling: %+v", spurious)
	}

	_ = os.WriteFile(doc, []byte("# v1 in-place\n"), 0o644)
	ev1, ok := recvWatchEvent(t, events, 3*time.Second)
	if !ok || ev1.Path != expectedPath || ev1.Op != WatchModified {
		t.Fatalf("expected WatchModified for %q, got %+v (ok=%v)", expectedPath, ev1, ok)
	}
	drainWatchEvents(events, 80*time.Millisecond)

	tmp1 := filepath.Join(tmp, ".watched.md.tmp1")
	_ = os.WriteFile(tmp1, []byte("# v2 atomic\n"), 0o644)
	if err := os.Rename(tmp1, doc); err != nil {
		t.Fatal(err)
	}
	ev2, ok := recvWatchEvent(t, events, 3*time.Second)
	if !ok || ev2.Path != expectedPath || (ev2.Op != WatchModified && ev2.Op != WatchCreated) {
		t.Fatalf("expected first atomic rename event for %q, got %+v (ok=%v)", expectedPath, ev2, ok)
	}
	drainWatchEvents(events, 80*time.Millisecond)

	if err := fsys.WriteDocument(ctx, doc, "# v3 atomic via WorkspaceFs\n", LineEndingLF); err != nil {
		t.Fatal(err)
	}
	ev3, ok := recvWatchEvent(t, events, 3*time.Second)
	if !ok || ev3.Path != expectedPath || (ev3.Op != WatchModified && ev3.Op != WatchCreated) {
		t.Fatalf("expected second atomic save event for %q, got %+v (ok=%v)", expectedPath, ev3, ok)
	}

	stop()
	for {
		if _, open := <-events; !open {
			break
		}
	}
}

func TestWatchDirectoryEmitsEventsAndSkipsIgnoredDirs(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	fsys := NewDefaultFs()
	tmp := t.TempDir()
	_ = os.MkdirAll(filepath.Join(tmp, ".git"), 0o755)

	events, stop, err := fsys.Watch(ctx, tmp)
	if err != nil {
		t.Fatal(err)
	}
	defer stop()

	time.Sleep(50 * time.Millisecond)

	_ = os.WriteFile(filepath.Join(tmp, ".git", "index"), []byte("gitdata"), 0o644)
	if spurious, ok := recvWatchEvent(t, events, 150*time.Millisecond); ok {
		t.Fatalf("expected .git write to be ignored, got %+v", spurious)
	}

	added := filepath.Join(tmp, "added.md")
	_ = os.WriteFile(added, []byte("# Added\n"), 0o644)
	ev, ok := recvWatchEvent(t, events, 3*time.Second)
	if !ok || filepath.Base(ev.Path) != "added.md" {
		t.Fatalf("expected added.md event, got %+v (ok=%v)", ev, ok)
	}
}

func TestNormalizePathResolvesCanonicalSymlinksAndFuturePaths(t *testing.T) {
	ctx := context.Background()
	fsys := NewDefaultFs()
	tmp := t.TempDir()

	sub := filepath.Join(tmp, "a", "b")
	_ = os.MkdirAll(sub, 0o755)
	realPath := filepath.Join(sub, "doc.md")
	_ = os.WriteFile(realPath, []byte("# ok\n"), 0o644)
	canonReal := fsys.NormalizePath(ctx, realPath)

	dotted := filepath.Join(tmp, "a", "b", "..", "b", ".", "doc.md")
	if got := fsys.NormalizePath(ctx, dotted); got != canonReal {
		t.Fatalf("NormalizePath dotted = %q, want %q", got, canonReal)
	}

	future := filepath.Join(tmp, "a", "b", "..", "b", "new.md")
	expectedFuture := filepath.Join(fsys.NormalizePath(ctx, sub), "new.md")
	if got := fsys.NormalizePath(ctx, future); got != expectedFuture {
		t.Fatalf("NormalizePath future = %q, want %q", got, expectedFuture)
	}

	if runtime.GOOS != "windows" {
		link := filepath.Join(tmp, "link.md")
		_ = os.Symlink(realPath, link)
		if got := fsys.NormalizePath(ctx, link); got != canonReal {
			t.Fatalf("NormalizePath symlink = %q, want %q", got, canonReal)
		}
	}
}

func TestListDirRespectsDepthAndEntryBounds(t *testing.T) {
	ctx := context.Background()
	fsys := NewDefaultFs()
	tmp := t.TempDir()

	deep := filepath.Join(tmp, "d1", "d2", "d3", "d4")
	_ = os.MkdirAll(deep, 0o755)
	_ = os.WriteFile(filepath.Join(tmp, "d1", "l1.md"), []byte("1"), 0o644)
	_ = os.WriteFile(filepath.Join(tmp, "d1", "d2", "l2.md"), []byte("2"), 0o644)
	_ = os.WriteFile(filepath.Join(tmp, "d1", "d2", "d3", "l3.md"), []byte("3"), 0o644)
	_ = os.WriteFile(filepath.Join(deep, "l4.md"), []byte("4"), 0o644)
	for i := 0; i < 10; i++ {
		_ = os.WriteFile(filepath.Join(tmp, "file_"+string(rune('0'+i))+".md"), []byte("x"), 0o644)
	}

	shallow, err := fsys.ListDir(ctx, tmp, SingleFileParentListDirOptions())
	if err != nil {
		t.Fatal(err)
	}
	d1, ok := findEntry(shallow, "d1")
	if !ok {
		t.Fatal("d1 missing")
	}
	if _, ok := findEntry(d1.Children, "l1.md"); !ok {
		t.Fatal("d1/l1.md missing")
	}
	d2, ok := findEntry(d1.Children, "d2")
	if !ok || len(d2.Children) != 0 {
		t.Fatalf("expected depth > 2 children pruned under MaxDepth=2, got %+v", d2)
	}

	capped, err := fsys.ListDir(ctx, tmp, ListDirOptions{MaxDepth: 6, MaxEntries: 5})
	if err != nil {
		t.Fatal(err)
	}
	if n := countEntries(capped); n <= 0 || n > 5 {
		t.Fatalf("capped entry count = %d, want 1..5", n)
	}

	defaults := DefaultListDirOptions()
	if defaults.MaxDepth != 6 || defaults.MaxEntries != 5000 {
		t.Fatalf("unexpected defaults: %+v", defaults)
	}
}

func TestPollWatcherDetectsCreateModifyRemoveAndStopsCleanly(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	tmp := t.TempDir()

	target := filepath.Join(tmp, "wsl_polled.md")
	_ = os.WriteFile(target, []byte("v1\n"), 0o644)

	events, stop, err := WatchByPoll(ctx, target, 25*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	defer stop()

	time.Sleep(35 * time.Millisecond)
	_ = os.WriteFile(target, []byte("v2 longer content\n"), 0o644)
	ev1, ok := recvWatchEvent(t, events, 2*time.Second)
	if !ok || ev1.Op != WatchModified {
		t.Fatalf("expected WatchModified from PollWatcher, got %+v (ok=%v)", ev1, ok)
	}

	_ = os.Remove(target)
	ev2, ok := recvWatchEvent(t, events, 2*time.Second)
	if !ok || ev2.Op != WatchRemoved {
		t.Fatalf("expected WatchRemoved from PollWatcher, got %+v (ok=%v)", ev2, ok)
	}

	_ = os.WriteFile(target, []byte("v3 recreated\n"), 0o644)
	ev3, ok := recvWatchEvent(t, events, 2*time.Second)
	if !ok || ev3.Op != WatchCreated {
		t.Fatalf("expected WatchCreated from PollWatcher, got %+v (ok=%v)", ev3, ok)
	}

	stop()
	stop()
	for {
		if _, open := <-events; !open {
			break
		}
	}
}

func TestLiveFsExternalHarness(t *testing.T) {
	wsDir := os.Getenv("SPANMD_FS_LIVE_DIR")
	if wsDir == "" {
		t.Skip("SPANMD_FS_LIVE_DIR not set")
	}
	readyFile := os.Getenv("SPANMD_FS_LIVE_READY")
	doneFile := os.Getenv("SPANMD_FS_LIVE_DONE")

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	fsys := NewDefaultFs()
	lfDoc := filepath.Join(wsDir, "lf.md")
	crlfDoc := filepath.Join(wsDir, "crlf.md")
	mixedDoc := filepath.Join(wsDir, "mixed.md")
	linkDoc := filepath.Join(wsDir, "link.md")
	polledDoc := filepath.Join(wsDir, "polled.md")

	for _, p := range []string{lfDoc, crlfDoc, mixedDoc} {
		c, e, _, err := fsys.ReadDocument(ctx, p)
		if err != nil {
			t.Fatalf("ReadDocument(%q): %v", p, err)
		}
		if err := fsys.WriteDocument(ctx, p, c, e); err != nil {
			t.Fatalf("WriteDocument(%q): %v", p, err)
		}
	}
	if err := fsys.WriteDocument(ctx, linkDoc, "# symlink updated\n", LineEndingLF); err != nil {
		t.Fatalf("WriteDocument symlink: %v", err)
	}

	dirEvents, stopDir, err := fsys.Watch(ctx, wsDir)
	if err != nil {
		t.Fatal(err)
	}
	defer stopDir()

	pollEvents, stopPoll, err := WatchByPoll(ctx, polledDoc, 50*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	defer stopPoll()

	time.Sleep(80 * time.Millisecond)
	if err := os.WriteFile(readyFile, []byte("ready\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	var gotInPlace, gotAtomic, gotPoll bool
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) && !(gotInPlace && gotAtomic && gotPoll) {
		select {
		case ev, ok := <-dirEvents:
			if !ok {
				t.Fatal("dirEvents closed unexpectedly")
			}
			rel, _ := filepath.Rel(wsDir, ev.Path)
			relSlash := filepath.ToSlash(rel)
			if strings.HasPrefix(relSlash, ".git") || strings.HasPrefix(relSlash, "node_modules") {
				t.Fatalf("ignored path leaked watch event: %s", relSlash)
			}
			if ev.Path == fsys.NormalizePath(ctx, lfDoc) && (ev.Op == WatchModified || ev.Op == WatchCreated) {
				if !gotInPlace {
					gotInPlace = true
				} else {
					gotAtomic = true
				}
			}
		case ev, ok := <-pollEvents:
			if !ok {
				t.Fatal("pollEvents closed unexpectedly")
			}
			if ev.Path == fsys.NormalizePath(ctx, polledDoc) && ev.Op == WatchModified {
				gotPoll = true
			}
		case <-time.After(100 * time.Millisecond):
		}
	}

	if !gotInPlace || !gotAtomic || !gotPoll {
		t.Fatalf("missing expected external watch events: inPlace=%v atomic=%v poll=%v", gotInPlace, gotAtomic, gotPoll)
	}
	if doneFile != "" {
		_ = os.WriteFile(doneFile, []byte("done\n"), 0o644)
	}
}

func TestBatch2_PR02_1_GitignoreTrailingDoubleStarNegation(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()

	if err := os.WriteFile(filepath.Join(tmp, ".gitignore"), []byte("foo/**\n!foo/keep.md\nbar/**\n!bar/sub/\n!bar/sub/ok.md\nignored_dir/\na/**/b\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{
		"foo/keep.md",
		"foo/drop.md",
		"foo/nested/drop2.md",
		"bar/sub/ok.md",
		"bar/sub/no.md",
		"ignored_dir/secret.md",
		"a/b",
		"a/x/b",
		"a/keep.md",
	} {
		full := filepath.Join(tmp, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte("data"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	var opened []string
	fsys := &LocalFs{
		PollInterval: DefaultPollInterval,
		dirOpenHook:  func(dir string) { opened = append(opened, filepath.Base(dir)) },
	}
	entries, err := fsys.ListDir(ctx, tmp, ListDirOptions{})
	if err != nil {
		t.Fatalf("ListDir: %v", err)
	}

	collectRel := func(list []DirEntry) map[string]bool {
		got := make(map[string]bool)
		var walk func([]DirEntry)
		walk = func(items []DirEntry) {
			for _, it := range items {
				rel, err := filepath.Rel(tmp, it.Path)
				if err == nil {
					got[filepath.ToSlash(rel)] = true
				}
				walk(it.Children)
			}
		}
		walk(list)
		return got
	}
	rels := collectRel(entries)

	for _, want := range []string{"foo", "foo/keep.md", "bar", "bar/sub", "bar/sub/ok.md", "a", "a/keep.md"} {
		if !rels[want] {
			t.Fatalf("expected %q to be included, got rels=%v", want, rels)
		}
	}
	for _, banned := range []string{"foo/drop.md", "foo/nested", "foo/nested/drop2.md", "bar/sub/no.md", "ignored_dir", "ignored_dir/secret.md", "a/b", "a/x/b"} {
		if rels[banned] {
			t.Fatalf("expected %q to remain ignored, got rels=%v", banned, rels)
		}
	}
	for _, d := range opened {
		if d == "ignored_dir" {
			t.Fatalf("plain ignored_dir/ should remain pruned without opening directory")
		}
	}
}

func TestBatch2_PR02_2_ListDirSubdirRespectsAncestorGitignore(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()

	if err := os.MkdirAll(filepath.Join(tmp, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tmp, ".gitignore"), []byte("*.secret.md\nignored_sub/\n/docs/anchored_drop.md\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{
		"docs/public.md",
		"docs/private.secret.md",
		"docs/anchored_drop.md",
		"docs/ignored_sub/hidden.md",
	} {
		full := filepath.Join(tmp, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte("# doc\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	var opened []string
	fsys := &LocalFs{
		PollInterval: DefaultPollInterval,
		dirOpenHook:  func(dir string) { opened = append(opened, filepath.Base(dir)) },
	}
	entries, err := fsys.ListDir(ctx, filepath.Join(tmp, "docs"), ListDirOptions{})
	if err != nil {
		t.Fatalf("ListDir(docs): %v", err)
	}
	if len(entries) != 1 || entries[0].Name != "public.md" {
		t.Fatalf("subdir ListDir leaked ancestor-ignored entries: got=%+v, want [public.md]", entries)
	}
	for _, d := range opened {
		if d == "ignored_sub" {
			t.Fatalf("ListDir opened ancestor-ignored subdirectory ignored_sub")
		}
	}
}

func TestBatch2_PR02_3_ResolveAssetWslUncPaths(t *testing.T) {
	ctx := context.Background()
	fsys := NewDefaultFs()

	for _, docPath := range []string{
		`\\wsl.localhost\Ubuntu\home\yang\docs\note.md`,
		`\\?\UNC\wsl.localhost\Ubuntu\home\yang\docs\note.md`,
	} {
		cases := []struct {
			raw  string
			want string
		}{
			{`./images/arch.png`, `\\wsl.localhost\Ubuntu\home\yang\docs\images\arch.png`},
			{`fig.png`, `\\wsl.localhost\Ubuntu\home\yang\docs\fig.png`},
			{`../shared/my%20pic.png`, `\\wsl.localhost\Ubuntu\home\yang\shared\my pic.png`},
			{`/assets/my%20image.png`, `\\wsl.localhost\Ubuntu\assets\my image.png`},
			{`\\wsl.localhost\Arch\assets\fig.png`, `\\wsl.localhost\Arch\assets\fig.png`},
			{`file:////wsl.localhost/Ubuntu/assets/fig.png`, `\\wsl.localhost\Ubuntu\assets\fig.png`},
			{`file://wsl.localhost/Arch/assets/my%20fig.png`, `\\wsl.localhost\Arch\assets\my fig.png`},
		}
		for _, tc := range cases {
			got, err := fsys.ResolveAsset(ctx, docPath, tc.raw)
			if err != nil {
				t.Fatalf("ResolveAsset(%q, %q) err=%v", docPath, tc.raw, err)
			}
			if got.Kind != AssetLocal || got.LocalPath != tc.want {
				t.Fatalf("ResolveAsset(%q, %q) = (%v, %q), want Local %q", docPath, tc.raw, got.Kind, got.LocalPath, tc.want)
			}
		}
	}
}

func TestBatch2_PR02_4_WatchByPollTracksNestedSubdirsAndGitignore(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	tmp := t.TempDir()
	nestedDir := filepath.Join(tmp, "sub", "nested")
	if err := os.MkdirAll(nestedDir, 0o755); err != nil {
		t.Fatal(err)
	}
	nestedFile := NormalizePathSync(filepath.Join(nestedDir, "note.md"))
	addedFile := NormalizePathSync(filepath.Join(nestedDir, "added.md"))
	giFile := NormalizePathSync(filepath.Join(tmp, ".gitignore"))
	if err := os.WriteFile(nestedFile, []byte("v1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(giFile, []byte("*.tmp\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	events, stop, err := WatchByPoll(ctx, tmp, 25*time.Millisecond)
	if err != nil {
		t.Fatalf("WatchByPoll: %v", err)
	}
	defer stop()

	time.Sleep(40 * time.Millisecond)
	if err := os.WriteFile(nestedFile, []byte("v2 updated\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(addedFile, []byte("new\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(giFile, []byte("*.tmp\n*.log\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	gotNestedMod, gotNestedCreate, gotGIMod := false, false, false
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && !(gotNestedMod && gotNestedCreate && gotGIMod) {
		ev, ok := recvWatchEvent(t, events, 300*time.Millisecond)
		if !ok {
			continue
		}
		if ev.Path == nestedFile && ev.Op == WatchModified {
			gotNestedMod = true
		}
		if ev.Path == addedFile && ev.Op == WatchCreated {
			gotNestedCreate = true
		}
		if ev.Path == giFile && ev.Op == WatchModified {
			gotGIMod = true
		}
	}
	if !gotNestedMod || !gotNestedCreate || !gotGIMod {
		t.Fatalf("WatchByPoll missed nested/gitignore events: nestedMod=%v nestedCreate=%v gitignoreMod=%v",
			gotNestedMod, gotNestedCreate, gotGIMod)
	}
}

func TestBatch2_PR02_5_AtomicWritePreservesExistingFileMode(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX permission bits checked on Unix")
	}

	ctx := context.Background()
	tmp := t.TempDir()
	fsys := NewDefaultFs()

	for _, tc := range []struct {
		name string
		mode os.FileMode
	}{
		{"group_writable_0664.md", 0o664},
		{"executable_script_0755.sh", 0o755},
	} {
		p := filepath.Join(tmp, tc.name)
		if err := os.WriteFile(p, []byte("before\n"), tc.mode); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(p, tc.mode); err != nil {
			t.Fatal(err)
		}
		if err := fsys.WriteDocument(ctx, p, "after\n", LineEndingLF); err != nil {
			t.Fatalf("WriteDocument(%s): %v", tc.name, err)
		}
		info, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		if got := info.Mode().Perm(); got != tc.mode {
			t.Fatalf("mode changed for %s: got %#o, want %#o", tc.name, got, tc.mode)
		}
	}
}

func TestTrimUnescapedTrailingSpacesInGitignore(t *testing.T) {
	if got := trimUnescapedTrailingSpaces(`foo   `); got != `foo` {
		t.Fatalf("trimUnescapedTrailingSpaces(%q) = %q, want %q", `foo   `, got, `foo`)
	}
	if got := trimUnescapedTrailingSpaces(`foo\ `); got != `foo\ ` {
		t.Fatalf("trimUnescapedTrailingSpaces(%q) = %q, want %q", `foo\ `, got, `foo\ `)
	}
	if got := trimUnescapedTrailingSpaces(`foo\\ `); got != `foo\\` {
		t.Fatalf("trimUnescapedTrailingSpaces(%q) = %q, want %q", `foo\\ `, got, `foo\\`)
	}
	if got := trimUnescapedTrailingSpaces(`foo\  `); got != `foo\ ` {
		t.Fatalf("trimUnescapedTrailingSpaces(%q) = %q, want %q", `foo\  `, got, `foo\ `)
	}
}

func TestClampPollInterval(t *testing.T) {
	cases := []struct {
		in   time.Duration
		want time.Duration
	}{
		{in: -10 * time.Millisecond, want: DefaultPollInterval},
		{in: 0, want: DefaultPollInterval},
		{in: 100 * time.Millisecond, want: MinPollInterval},
		{in: 499 * time.Millisecond, want: MinPollInterval},
		{in: 500 * time.Millisecond, want: 500 * time.Millisecond},
		{in: 650 * time.Millisecond, want: 650 * time.Millisecond},
		{in: 1000 * time.Millisecond, want: 1000 * time.Millisecond},
		{in: 1001 * time.Millisecond, want: MaxPollInterval},
		{in: 5 * time.Second, want: MaxPollInterval},
	}
	for _, tc := range cases {
		if got := ClampPollInterval(tc.in); got != tc.want {
			t.Fatalf("ClampPollInterval(%v) = %v, want %v", tc.in, got, tc.want)
		}
	}
}

func TestLocalFs_Rename(t *testing.T) {
	ctx := context.Background()
	fsys := NewDefaultFs()
	tmp := t.TempDir()

	src := filepath.Join(tmp, "notes", "old.md")
	if err := os.MkdirAll(filepath.Dir(src), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(src, []byte("# Title\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := fsys.Rename(ctx, "", src); err == nil {
		t.Fatalf("expected error on empty source path")
	}
	if err := fsys.Rename(ctx, src, src); err != nil {
		t.Fatalf("same-path rename failed: %v", err)
	}

	existing := filepath.Join(tmp, "notes", "existing.md")
	if err := os.WriteFile(existing, []byte("keep\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := fsys.Rename(ctx, src, existing); err == nil || !errors.Is(err, os.ErrExist) {
		t.Fatalf("expected ErrExist when renaming onto distinct existing file, got %v", err)
	}

	dst := filepath.Join(tmp, "archive", "nested", "renamed.md")
	if err := fsys.Rename(ctx, src, dst); err != nil {
		t.Fatalf("Rename(%q, %q) failed: %v", src, dst, err)
	}
	if _, err := os.Lstat(src); !os.IsNotExist(err) {
		t.Fatalf("expected source %q removed, lstat err=%v", src, err)
	}
	got, err := os.ReadFile(dst)
	if err != nil || string(got) != "# Title\n" {
		t.Fatalf("renamed content=(%q, %v), want %q", string(got), err, "# Title\n")
	}
}
