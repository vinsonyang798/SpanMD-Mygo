package ui

import (
	"context"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"spanmd/internal/automation"
	"spanmd/internal/doc"
	spanfs "spanmd/internal/fs"
	"spanmd/internal/render"
)

type stormWatchFs struct {
	spanfs.WorkspaceFs
	root      string
	watchCh   chan spanfs.WatchEvent
	mu        sync.Mutex
	entries   []spanfs.DirEntry
	listCalls atomic.Int32
}

func (f *stormWatchFs) ListDir(ctx context.Context, root string, opts spanfs.ListDirOptions) ([]spanfs.DirEntry, error) {
	if root == f.root {
		f.listCalls.Add(1)
		f.mu.Lock()
		out := append([]spanfs.DirEntry(nil), f.entries...)
		f.mu.Unlock()
		return out, nil
	}
	return f.WorkspaceFs.ListDir(ctx, root, opts)
}

func (f *stormWatchFs) Watch(ctx context.Context, path string) (<-chan spanfs.WatchEvent, func(), error) {
	if path == f.root {
		return f.watchCh, func() {}, nil
	}
	return f.WorkspaceFs.Watch(ctx, path)
}

func (f *stormWatchFs) addFile(rel string) string {
	full := filepath.Join(f.root, rel)
	f.mu.Lock()
	f.entries = append(f.entries, spanfs.DirEntry{
		Name:  rel,
		Path:  full,
		IsDir: false,
	})
	f.mu.Unlock()
	return full
}

func makeUI1MDocWithRefs() string {
	unit := strings.Join([]string{
		"## 章节 Heading Alpha",
		"",
		"正文段落含 **Mermaid**、行内公式 $E=mc^2$、常规链接 [Inline](https://example.com) 与任务复选框：",
		"",
		"- [x] 完成 Incremental Cache 与 RefDef 过滤 [SpecRef][spec]",
		"- [ ] 保留 LF/CRLF/MIXED 行尾保真",
		"",
	}, "\n")
	reps := (1240*1024)/len(unit) + 1
	var b strings.Builder
	b.Grow(reps*len(unit) + 512)
	b.WriteString("# UI Scale Document\n\n")
	for i := 0; i < reps; i++ {
		b.WriteString(unit)
	}
	b.WriteString("\n[spec]: https://spanmd.example.org/spec \"SpanMD Spec\"\n")
	b.WriteString("[guide]: https://spanmd.example.org/guide\n")
	return b.String()
}

func TestP1_01_OutlineSigZeroFiresOnNonHeadingTyping(t *testing.T) {
	svc, err := render.NewEngineService()
	if err != nil {
		t.Fatalf("NewEngineService: %v", err)
	}
	defer func() { _ = svc.Close() }()

	reg := automation.NewRegistry()
	model := NewWorkspaceModel(spanfs.NewDefaultFs(), svc, reg)
	defer model.StopWatching()

	rawDoc := strings.Join([]string{
		"# Document Root",
		"",
		"Initial body paragraph.",
		"",
		"## Second Section",
		"",
		"Second body paragraph.",
	}, "\n")
	model.ApplyLoadedDocument(LoadedDocument{
		Path:       "/virtual/outline-debounce.md",
		RawContent: rawDoc,
		Ending:     spanfs.LineEndingLF,
	})
	model.SetMode(doc.ModeSource)

	var fires atomic.Int32
	tt := ui.NewTesterWith(func() {
		ctx := ui.Current()
		ctx.SetTheme(model.Theme.UI)
		ui.Watch(func() uint64 {
			_ = model.OutlineSig.Get()
			fires.Add(1)
			return uint64(len(model.OutlineSig.Peek()))
		}, func(_, _ uint64) {})
		BuildOutlinePanel(model, nil)
	}, 640, 480, ui.TesterOptions{Dark: true})
	defer tt.Close()
	tt.Frame()

	baseline := fires.Load()
	sess := model.ActiveSession()
	if sess == nil {
		t.Fatal("expected active session")
	}
	anchor := strings.Index(rawDoc, "Initial body paragraph.")
	if anchor < 0 {
		t.Fatal("body anchor not found")
	}

	for i := 0; i < 5; i++ {
		off := anchor + i
		sess.Buffer.Edit(editor.Edit{Start: off, End: off, Text: "x"})
		model.SyncFromEditor()
		tt.Frame()
	}
	if got := fires.Load() - baseline; got != 0 {
		t.Fatalf("expected 0 OutlineSig fires during 5 non-heading edits, got %d", got)
	}

	// Verify line offset inside DocumentSession still shifted cleanly (5 lines added before heading 1).
	sess.Buffer.Edit(editor.Edit{Start: anchor, End: anchor, Text: "\n\n\n\n\n"})
	model.SyncFromEditor()
	tt.Frame()
	if got := fires.Load() - baseline; got != 0 {
		t.Fatalf("expected 0 OutlineSig fires after inserting non-heading newlines, got %d", got)
	}
	wantLine := sess.Outline[1].Line
	if err := model.OutlineJump(1); err != nil {
		t.Fatalf("OutlineJump(1): %v", err)
	}
	if gotLine := sess.State.CursorPos().Line; gotLine != wantLine {
		t.Fatalf("OutlineJump(1) landed on line %d, want shifted line %d", gotLine, wantLine)
	}

	// Now actually rename a heading and verify OutlineSig fires cleanly once.
	beforeHeadingEdit := fires.Load()
	hIdx := strings.Index(sess.NormalizedSource(), "Second Section")
	if hIdx < 0 {
		t.Fatal("heading anchor not found")
	}
	sess.Buffer.Edit(editor.Edit{Start: hIdx, End: hIdx + len("Second Section"), Text: "Renamed Section"})
	model.SyncFromEditor()
	tt.Frame()
	if got := fires.Load() - beforeHeadingEdit; got != 1 {
		t.Fatalf("expected 1 OutlineSig fire after heading rename, got %d", got)
	}
	if !tt.HasText("Renamed Section") {
		t.Fatalf("expected updated heading in OutlinePanel, texts=%v", tt.Texts())
	}
}

func TestP1_14_WatchStormCoalescesListDir(t *testing.T) {
	timer := time.AfterFunc(15*time.Second, func() {
		panic("DEADLOCK DETECTED: TestP1_14_WatchStormCoalescesListDir exceeded 15s")
	})
	defer timer.Stop()

	svc, err := render.NewEngineService()
	if err != nil {
		t.Fatalf("NewEngineService: %v", err)
	}
	defer func() { _ = svc.Close() }()

	tmp := t.TempDir()
	readme := filepath.Join(tmp, "README.md")
	if err := os.WriteFile(readme, []byte("# Watch Storm Root\n"), 0o644); err != nil {
		t.Fatalf("write README.md: %v", err)
	}

	fakeFS := &stormWatchFs{
		WorkspaceFs: spanfs.NewDefaultFs(),
		root:        tmp,
		watchCh:     make(chan spanfs.WatchEvent, 64),
		entries: []spanfs.DirEntry{
			{Name: "README.md", Path: readme, IsDir: false},
		},
	}

	reg := automation.NewRegistry()
	model := NewWorkspaceModel(fakeFS, svc, reg)
	mainQ := make(chan func(), 128)
	model.SetMainThreadRunner(func(fn func()) {
		select {
		case mainQ <- fn:
		default:
			go func() { mainQ <- fn }()
		}
	})
	drainMain := func() {
		for {
			select {
			case fn := <-mainQ:
				fn()
			default:
				return
			}
		}
	}
	defer model.StopWatching()

	if err := model.OpenPath(context.Background(), tmp); err != nil {
		t.Fatalf("OpenPath: %v", err)
	}
	fakeFS.listCalls.Store(0)

	// Burst 500 created file events cleanly.
	for i := 0; i < 500; i++ {
		name := fmt.Sprintf("burst-%03d.md", i)
		p := fakeFS.addFile(name)
		fakeFS.watchCh <- spanfs.WatchEvent{Op: spanfs.WatchCreated, Path: p}
	}

	foundFinal := false
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		drainMain()
		for _, row := range model.TreeSig.Peek() {
			if row.Name == "burst-499.md" {
				foundFinal = true
				break
			}
		}
		if foundFinal {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	drainMain()

	if !foundFinal {
		t.Fatalf("coalesced watch storm did not surface burst-499.md in TreeSig (rows=%d)", len(model.TreeSig.Peek()))
	}
	if calls := fakeFS.listCalls.Load(); calls > 8 {
		t.Fatalf("watch storm triggered too many ListDir calls: got %d, want <= 8 for 500 burst events", calls)
	}
}

func TestP1_14_SidebarVirtualized5000Rows(t *testing.T) {
	svc, err := render.NewEngineService()
	if err != nil {
		t.Fatalf("NewEngineService: %v", err)
	}
	defer func() { _ = svc.Close() }()

	reg := automation.NewRegistry()
	model := NewWorkspaceModel(spanfs.NewDefaultFs(), svc, reg)
	defer model.StopWatching()

	entries := make([]spanfs.DirEntry, 0, 5000)
	for i := 0; i < 5000; i++ {
		name := fmt.Sprintf("note-%04d.md", i)
		entries = append(entries, spanfs.DirEntry{
			Name:  name,
			Path:  "/virtual/scale/" + name,
			IsDir: false,
		})
	}
	model.ApplyLoadedDocument(LoadedDocument{
		Path:          "/virtual/scale/note-0000.md",
		RawContent:    "# First Note\n",
		Ending:        spanfs.LineEndingLF,
		WorkspaceRoot: "/virtual/scale",
		Tree:          entries,
	})

	start := time.Now()
	tt := ui.NewTesterWith(func() {
		ctx := ui.Current()
		ctx.SetTheme(model.Theme.UI)
		ui.Row().
			Focusable().
			Style(style.Width(style.Fill), style.Height(style.Fill)).
			Children(func() {
				BuildSidebar(model, func(action string) {
					_, _ = model.Dispatch(context.Background(), action)
				})
				ui.Column().Style(style.Grow(1), style.Height(style.Fill))
			})
	}, 900, 640, ui.TesterOptions{Dark: true})
	defer tt.Close()
	tt.Frame()
	elapsed := time.Since(start)

	if u := tt.Untracked(); len(u) != 0 {
		t.Fatalf("unexpected untracked signal reads in virtualized Sidebar: %v", u)
	}
	if !tt.HasText("note-0000.md") {
		t.Fatalf("expected top visible note-0000.md rendered, texts=%v", tt.Texts())
	}
	if tt.HasText("note-4999.md") {
		t.Fatalf("expected off-screen row note-4999.md culled by virtualized ui.List")
	}
	if elapsed > 120*time.Millisecond {
		t.Fatalf("first frame of 5000-row virtualized sidebar too slow: %v (want <= 120ms)", elapsed)
	}
	t.Logf("Sidebar 5000-row first frame: %v (visible texts=%d)", elapsed, len(tt.Texts()))
}

func TestP1_10_SplitPaneAsymmetricBlockAnchorSync(t *testing.T) {
	timer := time.AfterFunc(20*time.Second, func() {
		panic("DEADLOCK DETECTED: TestP1_10_SplitPaneAsymmetricBlockAnchorSync exceeded 20s")
	})
	defer timer.Stop()

	t.Run("LE64_BlockAnchorAlignment", func(t *testing.T) {
		svc, err := render.NewEngineService()
		if err != nil {
			t.Fatalf("NewEngineService: %v", err)
		}
		defer func() { _ = svc.Close() }()

		model := NewWorkspaceModel(spanfs.NewDefaultFs(), svc, automation.NewRegistry())
		defer model.StopWatching()

		// 8 very long single-line paragraphs (1 line in Source -> many wrapped lines in Preview),
		// followed by 16 multi-line headings + prose blocks. This guarantees severe ratio mismatch.
		longLine := strings.Repeat("asymmetric wrapping text calibration words ", 28)
		var sb strings.Builder
		for i := 0; i < 8; i++ {
			fmt.Fprintf(&sb, "## Wrapped %02d\n\n%s\n\n", i, longLine)
		}
		for i := 8; i < 24; i++ {
			fmt.Fprintf(&sb, "## TallSource %02d\n\n```text\nline a\nline b\nline c\nline d\nline e\nline f\n```\n\n", i)
		}
		model.ApplyLoadedDocument(LoadedDocument{
			Path:       "/virtual/asym-le64.md",
			RawContent: sb.String(),
			Ending:     spanfs.LineEndingLF,
		})
		model.SetMode(doc.ModeSplit)
		sess := model.ActiveSession()
		if sess == nil || sess.BlockCount() > splitPerBlockThreshold {
			t.Fatalf("expected <= %d blocks, got %d", splitPerBlockThreshold, sess.BlockCount())
		}

		tt := mountSplitTester(t, model, 1000, 480)
		tt.Frame()
		prevRect, ok := tt.Find("Preview Pane")
		if !ok {
			t.Fatal("missing Preview Pane")
		}

		// Target block 16: heading "Wrapped" ended around block 15; block 16 is "## TallSource 08".
		targetBlk := 16
		targetLine := sess.LineForBlockIndex(targetBlk)
		sess.State.SetScrollY(sess.State.LineTop(targetLine))
		for range 5 {
			tt.Frame()
		}

		blkLabel := fmt.Sprintf("Preview Block %d", targetBlk)
		blkRect, okBlk := tt.Find(blkLabel)
		if !okBlk {
			t.Fatalf("missing %s after scrolling Source to block %d", blkLabel, targetBlk)
		}
		drift := math.Abs(float64(blkRect.Y - prevRect.Y))
		t.Logf("LE64 block %d top drift = %.1f px (prevTop=%.1f blkTop=%.1f)", targetBlk, drift, prevRect.Y, blkRect.Y)
		if drift > 40 {
			t.Fatalf("LE64 block-anchor drift %.1f px > 40 px (prevRect=%+v blkRect=%+v)", drift, prevRect, blkRect)
		}
	})

	t.Run("GT64_VirtualizedBlockAnchorMounted", func(t *testing.T) {
		svc, err := render.NewEngineService()
		if err != nil {
			t.Fatalf("NewEngineService: %v", err)
		}
		defer func() { _ = svc.Close() }()

		model := NewWorkspaceModel(spanfs.NewDefaultFs(), svc, automation.NewRegistry())
		defer model.StopWatching()

		longLine := strings.Repeat("asymmetric gt64 wrapping calibration words ", 24)
		var sb strings.Builder
		for i := 0; i < 12; i++ {
			fmt.Fprintf(&sb, "## HeavyTop %02d\n\n%s\n\n", i, longLine)
		}
		for i := 12; i < 80; i++ {
			fmt.Fprintf(&sb, "## Section %02d\n\nShort paragraph body %02d.\n\n", i, i)
		}
		model.ApplyLoadedDocument(LoadedDocument{
			Path:       "/virtual/asym-gt64.md",
			RawContent: sb.String(),
			Ending:     spanfs.LineEndingLF,
		})
		model.SetMode(doc.ModeSplit)
		sess := model.ActiveSession()
		if sess == nil || sess.BlockCount() <= splitPerBlockThreshold {
			t.Fatalf("expected > %d blocks, got %d", splitPerBlockThreshold, sess.BlockCount())
		}

		tt := mountSplitTester(t, model, 1000, 480)
		tt.Frame()
		prevRect, ok := tt.Find("Preview Pane")
		if !ok {
			t.Fatal("missing Preview Pane")
		}

		targetBlk := 75
		targetLine := sess.LineForBlockIndex(targetBlk)
		sess.State.SetScrollY(sess.State.LineTop(targetLine))
		for range 6 {
			tt.Frame()
		}

		blkLabel := fmt.Sprintf("Preview Block %d", targetBlk)
		blkRect, okBlk := tt.Find(blkLabel)
		if !okBlk {
			t.Fatalf("GT64 block-anchor sync left %s UNMOUNTED (prevBlkFound=false)", blkLabel)
		}
		drift := math.Abs(float64(blkRect.Y - prevRect.Y))
		t.Logf("GT64 block %d top drift = %.1f px (prevTop=%.1f blkTop=%.1f)", targetBlk, drift, prevRect.Y, blkRect.Y)
		if drift > 60 {
			t.Fatalf("GT64 block-anchor drift %.1f px > 60 px (prevRect=%+v blkRect=%+v)", drift, prevRect, blkRect)
		}
	})
}

func TestP2_01_RefDefFilterSkipsCheckboxesAndInlineLinks(t *testing.T) {
	raw := strings.Join([]string{
		"# Title",
		"",
		"- [x] Task item with bracket",
		"",
		"Paragraph with [inline](https://example.com) and escaped \\[tag\\].",
		"",
		"Paragraph using [real link][spec].",
		"",
		"[spec]: https://spanmd.example.org/spec \"Spec\"",
	}, "\n")
	sess := doc.NewDocumentSession("ref-filter.md", raw, doc.ModeSplit)
	items := buildPreviewBlockItems(sess, raw)
	if len(items) != 4 {
		t.Fatalf("expected 4 blocks, got %d (%+v)", len(items), items)
	}
	var sawCheckbox, sawInline, sawRefLink bool
	for _, it := range items {
		if strings.Contains(it.Text, "- [x]") {
			sawCheckbox = true
			if strings.Contains(it.Text, "[spec]:") {
				t.Fatalf("checkbox block needlessly appended refDefs: %q", it.Text)
			}
		}
		if strings.Contains(it.Text, "[inline]") {
			sawInline = true
			if strings.Contains(it.Text, "[spec]:") {
				t.Fatalf("inline link block needlessly appended refDefs: %q", it.Text)
			}
		}
		if strings.Contains(it.Text, "[real link][spec]") {
			sawRefLink = true
			if !strings.Contains(it.Text, "[spec]: https://spanmd.example.org/spec") {
				t.Fatalf("ref link block missing refDefs: %q", it.Text)
			}
		}
	}
	if !sawCheckbox || !sawInline || !sawRefLink {
		t.Fatalf("missing test assertions: checkbox=%v inline=%v ref=%v", sawCheckbox, sawInline, sawRefLink)
	}
}

func TestP1_ExplicitSVGSnapInvariantUnderFractionalScroll(t *testing.T) {
	mygoSnapInt := func(r ui.Rect, scale float32) (int, int) {
		x0 := math.Floor(float64(r.X*scale) + 0.5)
		y0 := math.Floor(float64(r.Y*scale) + 0.5)
		x1 := math.Floor(float64((r.X+r.W)*scale) + 0.5)
		y1 := math.Floor(float64((r.Y+r.H)*scale) + 0.5)
		return int(x1 - x0), int(y1 - y0)
	}

	scales := []float32{1.0, 1.25, 1.5, 1.75, 2.0, 4.0 / 3.0}
	offsets := []float32{0, 17.3, 118.66785, 237.4192, 512.999, 1024.125}
	for _, scale := range scales {
		const sw, sh float32 = 381.4, 143.7
		base := snapFittedSVGRect(ui.Rect{X: 40, Y: 100, W: 381.4, H: 143.7}, sw, sh, scale, ui.Contain)
		wantW, wantH := mygoSnapInt(base, scale)
		if wantW <= 0 || wantH <= 0 {
			t.Fatalf("scale=%v: invalid snapped size (%d, %d)", scale, wantW, wantH)
		}
		for _, offY := range offsets {
			for _, offX := range []float32{0, 0.33, 0.5, 0.77} {
				cur := snapFittedSVGRect(ui.Rect{X: 40 + offX, Y: 100 - offY, W: 381.4, H: 143.7}, sw, sh, scale, ui.Contain)
				gotW, gotH := mygoSnapInt(cur, scale)
				if gotW != wantW || gotH != wantH {
					t.Fatalf("scale=%v off=(%.3f,%.5f): snapped size (%d,%d) drifted from baseline (%d,%d)",
						scale, offX, offY, gotW, gotH, wantW, wantH)
				}
			}
		}
	}
}

func BenchmarkPreviewBlockItems1M(b *testing.B) {
	svc, err := render.NewEngineService()
	if err != nil {
		b.Fatalf("NewEngineService: %v", err)
	}
	defer func() { _ = svc.Close() }()

	model := NewWorkspaceModel(spanfs.NewDefaultFs(), svc, automation.NewRegistry())
	defer model.StopWatching()

	raw := makeUI1MDocWithRefs()
	model.ApplyLoadedDocument(LoadedDocument{
		Path:       "/virtual/bench-1m-blocks.md",
		RawContent: raw,
		Ending:     spanfs.LineEndingLF,
	})
	sess := model.ActiveSession()
	tailStart := int(float64(len(raw)) * 0.85)
	rel := strings.Index(raw[tailStart:], "正文段落")
	if rel < 0 {
		b.Fatal("paragraph anchor not found")
	}
	editPos := tailStart + rel
	for editPos < len(raw) && !utf8.RuneStart(raw[editPos]) {
		editPos++
	}

	_ = model.PreviewBlockItems(sess, raw)
	toggle := true
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if toggle {
			sess.Buffer.Edit(editor.Edit{Start: editPos, End: editPos, Text: "x"})
		} else {
			sess.Buffer.Edit(editor.Edit{Start: editPos, End: editPos + 1, Text: ""})
		}
		sess.SyncASTIfNeeded()
		items := model.PreviewBlockItems(sess, sess.NormalizedSource())
		if len(items) == 0 {
			b.Fatal("empty preview block items")
		}
		toggle = !toggle
	}
}

func BenchmarkSyncFromEditor1M(b *testing.B) {
	svc, err := render.NewEngineService()
	if err != nil {
		b.Fatalf("NewEngineService: %v", err)
	}
	defer func() { _ = svc.Close() }()

	model := NewWorkspaceModel(spanfs.NewDefaultFs(), svc, automation.NewRegistry())
	defer model.StopWatching()

	raw := makeUI1MDocWithRefs()
	model.ApplyLoadedDocument(LoadedDocument{
		Path:       "/virtual/bench-1m-sync.md",
		RawContent: raw,
		Ending:     spanfs.LineEndingLF,
	})
	model.SetMode(doc.ModeSplit)
	sess := model.ActiveSession()
	tailStart := int(float64(len(raw)) * 0.85)
	rel := strings.Index(raw[tailStart:], "正文段落")
	if rel < 0 {
		b.Fatal("paragraph anchor not found")
	}
	editPos := tailStart + rel
	for editPos < len(raw) && !utf8.RuneStart(raw[editPos]) {
		editPos++
	}

	toggle := true
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if toggle {
			sess.Buffer.Edit(editor.Edit{Start: editPos, End: editPos, Text: "x"})
		} else {
			sess.Buffer.Edit(editor.Edit{Start: editPos, End: editPos + 1, Text: ""})
		}
		model.SyncFromEditor()
		toggle = !toggle
	}
}

func TestWatchRunOnMainNeverRacesWithoutExplicitRunner(t *testing.T) {
	t.Run("TesterWithoutExplicitMainRunnerAndCloseOrder", func(t *testing.T) {
		svc, err := render.NewEngineService()
		if err != nil {
			t.Fatalf("NewEngineService: %v", err)
		}
		defer func() { _ = svc.Close() }()

		dir := t.TempDir()
		docPath := filepath.Join(dir, "doc.md")
		if err := os.WriteFile(docPath, []byte("# Title\n"), 0o644); err != nil {
			t.Fatal(err)
		}

		model := NewWorkspaceModel(spanfs.NewDefaultFs(), svc, automation.NewRegistry())
		defer model.StopWatching()

		if err := model.OpenPath(context.Background(), docPath); err != nil {
			t.Fatalf("OpenPath: %v", err)
		}
		model.SetMode(doc.ModeSource)

		shell := NewShell(model, nil)
		tt := ui.NewTesterWith(shell.Build, 960, 640, ui.TesterOptions{Dark: true})
		defer tt.Close()
		tt.Frame()

		if err := os.WriteFile(filepath.Join(dir, "extra.md"), []byte("# Extra\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		time.Sleep(85 * time.Millisecond)
		tt.Frame()
	})

	t.Run("HeadlessConcurrentDiskWriteAndInsertText", func(t *testing.T) {
		svc, err := render.NewEngineService()
		if err != nil {
			t.Fatalf("NewEngineService: %v", err)
		}
		defer func() { _ = svc.Close() }()

		dir := t.TempDir()
		docPath := filepath.Join(dir, "reload.md")
		if err := os.WriteFile(docPath, []byte("original\n"), 0o644); err != nil {
			t.Fatal(err)
		}

		model := NewWorkspaceModel(spanfs.NewDefaultFs(), svc, automation.NewRegistry())
		defer model.StopWatching()
		if err := model.OpenPath(context.Background(), docPath); err != nil {
			t.Fatalf("OpenPath: %v", err)
		}
		model.SetMode(doc.ModeSource)

		if err := os.WriteFile(docPath, []byte("external disk update\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if !model.InsertText("UNSAVED ") {
			t.Fatal("InsertText failed")
		}
		time.Sleep(40 * time.Millisecond)
		if got := model.ActiveSession().SerializedString(); got != "UNSAVED original\n" {
			t.Fatalf("unexpected buffer content %q", got)
		}
	})
}
