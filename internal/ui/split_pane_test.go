package ui

import (
	"context"
	"fmt"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"spanmd/internal/automation"
	"spanmd/internal/doc"
	spanfs "spanmd/internal/fs"
	"spanmd/internal/render"
)

func mountSplitTester(t *testing.T, model *WorkspaceModel, width, height float32) *ui.Tester {
	t.Helper()
	dispatch := func(action string) {
		_, _ = model.Dispatch(context.Background(), action)
	}
	tt := ui.NewTesterWith(func() {
		ctx := ui.Current()
		ctx.SetTheme(model.Theme.UI)
		RegisterRootShortcuts(dispatch, func() bool {
			return model.Mode().IsEditable()
		}, nil)

		root := ui.Column().
			Focusable().
			Style(
				style.Width(style.Fill),
				style.Height(style.Fill),
				style.Background(model.Theme.CanvasBg),
				style.TextColor(model.Theme.TextColor),
			)
		root.Children(func() {
			BuildSplitPane(ctx, model, dispatch)
		})
	}, width, height, ui.TesterOptions{Dark: true})
	t.Cleanup(tt.Close)
	tt.Frame()
	return tt
}

func TestSplitPaneBidirectionalSyncTypingAndIME(t *testing.T) {
	timer := time.AfterFunc(15*time.Second, func() {
		panic("DEADLOCK DETECTED: TestSplitPaneBidirectionalSyncTypingAndIME exceeded 15s")
	})
	defer timer.Stop()

	svc, err := render.NewEngineService()
	if err != nil {
		t.Fatalf("NewEngineService: %v", err)
	}
	defer func() { _ = svc.Close() }()

	reg := automation.NewRegistry()
	model := NewWorkspaceModel(spanfs.NewDefaultFs(), svc, reg)
	defer model.StopWatching()

	rawDoc := strings.Join([]string{
		"# Block Zero Heading",
		"",
		"First paragraph body alpha.",
		"",
		"## Block Two Target",
		"",
		"Third paragraph body omega.",
	}, "\n")
	model.ApplyLoadedDocument(LoadedDocument{
		Path:       "/virtual/split.md",
		RawContent: rawDoc,
		Ending:     spanfs.LineEndingLF,
	})
	model.SetMode(doc.ModeSplit)

	sess := model.ActiveSession()
	if sess == nil {
		t.Fatalf("expected active session")
	}
	spans := sess.BlockSpans()
	if len(spans) < 4 {
		t.Fatalf("expected >=4 blocks, got %d (%+v)", len(spans), spans)
	}

	tt := mountSplitTester(t, model, 1000, 640)

	if len(tt.Untracked()) != 0 {
		t.Fatalf("unexpected untracked reads on mount: %v", tt.Untracked())
	}
	if len(tt.StaticEffects()) != 0 {
		t.Fatalf("unexpected static effects on mount: %v", tt.StaticEffects())
	}
	if len(tt.OwnedWrites()) != 0 {
		t.Fatalf("unexpected owned writes on mount: %v", tt.OwnedWrites())
	}

	srcRect, okSrc := tt.Find("Source Pane")
	prevRect, okPrev := tt.Find("Preview Pane")
	if !okSrc || !okPrev {
		t.Fatalf("expected both Source Pane (%v) and Preview Pane (%v)", okSrc, okPrev)
	}
	if math.Abs(float64(srcRect.W-prevRect.W)) > 4 || srcRect.W < 400 || prevRect.X < srcRect.X+srcRect.W-2 {
		t.Fatalf("expected 50/50 side-by-side split, got src=%+v prev=%+v", srcRect, prevRect)
	}

	if _, err := model.Dispatch(context.Background(), ActionEditorActivateBlockPrefix+"2"); err != nil {
		t.Fatalf("dispatch activate_block:2: %v", err)
	}
	tt.Frame()

	if got := model.PreviewSyncBlockSig.Peek(); got != 2 {
		t.Fatalf("PreviewSyncBlockSig = %d, want 2", got)
	}
	snap := reg.Snapshot()
	if snap.PreviewSyncBlock == nil || *snap.PreviewSyncBlock != 2 {
		t.Fatalf("snapshot PreviewSyncBlock = %v, want 2", snap.PreviewSyncBlock)
	}
	if snap.CursorLine != spans[2].StartLine {
		t.Fatalf("snapshot CursorLine = %d, want %d", snap.CursorLine, spans[2].StartLine)
	}

	if _, err := model.Dispatch(context.Background(), ActionEditorSetCursorPrefix+"2"); err != nil {
		t.Fatalf("dispatch set_cursor:2: %v", err)
	}
	tt.Frame()
	if got := model.PreviewSyncBlockSig.Peek(); got != 0 {
		t.Fatalf("PreviewSyncBlockSig after moving to block 0 = %d, want 0", got)
	}

	headingEnd := strings.Index(rawDoc, "\n")
	if _, err := model.Dispatch(context.Background(), fmt.Sprintf("%s%d", ActionEditorSetCursorPrefix, headingEnd)); err != nil {
		t.Fatalf("dispatch set_cursor heading end: %v", err)
	}
	tt.Frame()
	tt.Type(" LiveSyncMarker")
	tt.Frame()

	if !strings.Contains(model.ContentSig.Peek(), "# Block Zero Heading LiveSyncMarker") {
		t.Fatalf("expected typed text in ContentSig, got %q", model.ContentSig.Peek())
	}
	if !tt.HasText("Block Zero Heading LiveSyncMarker") {
		t.Fatalf("expected preview pane to render live typed text, texts=%v", tt.Texts())
	}

	prevBlockBox, okBlock := tt.Find("Preview Block 2")
	if !okBlock {
		t.Fatalf("expected Preview Block 2 in preview pane, texts=%v", tt.Texts())
	}
	if prevBlockBox.X < prevRect.X {
		t.Fatalf("expected Preview Block 2 inside right Preview Pane (%+v), got %+v", prevRect, prevBlockBox)
	}
	var innerHeadingBox ui.Rect
	var okInnerHeading bool
	for _, a := range tt.AccessAll() {
		if strings.Contains(a.Name, "Block Two Target") && a.Bounds.X >= prevRect.X && a.Bounds.W > 0 && a.Bounds.H > 0 {
			innerHeadingBox = a.Bounds
			okInnerHeading = true
			break
		}
	}
	if !okInnerHeading {
		t.Fatalf("expected inner rendered heading 'Block Two Target' inside Preview Pane (%+v), access=%+v", prevRect, tt.AccessAll())
	}
	tt.ClickAt(ui.Point{
		X: innerHeadingBox.X + innerHeadingBox.W*0.5,
		Y: innerHeadingBox.Y + innerHeadingBox.H*0.5,
	})
	tt.Frame()
	if got := model.PreviewSyncBlockSig.Peek(); got != 2 {
		t.Fatalf("PreviewSyncBlockSig after clicking rendered inner text = %d, want 2", got)
	}

	if _, err := model.Dispatch(context.Background(), ActionEditorIMEPreeditPrefix+"shishi"); err != nil {
		t.Fatalf("dispatch ime_preedit: %v", err)
	}
	tt.Frame()
	if got := model.IMEMarkedTextSig.Peek(); got != "shishi" {
		t.Fatalf("IMEMarkedTextSig = %q, want %q", got, "shishi")
	}
	if !tt.HasText("IME: shishi") {
		t.Fatalf("expected IME preedit pill rendered, texts=%v", tt.Texts())
	}
	if snap := reg.Snapshot(); snap.IMEMarkedText == nil || *snap.IMEMarkedText != "shishi" {
		t.Fatalf("snapshot IMEMarkedText = %v, want shishi", snap.IMEMarkedText)
	}

	if _, err := model.Dispatch(context.Background(), ActionEditorIMECommitPrefix+"实时同步 "); err != nil {
		t.Fatalf("dispatch ime_commit: %v", err)
	}
	tt.Frame()
	if got := model.IMEMarkedTextSig.Peek(); got != "" {
		t.Fatalf("expected IMEMarkedTextSig cleared after commit, got %q", got)
	}
	if tt.HasText("IME: shishi") {
		t.Fatalf("expected IME preedit pill hidden after commit, texts=%v", tt.Texts())
	}
	if !strings.Contains(model.ContentSig.Peek(), "实时同步 ") {
		t.Fatalf("expected CJK committed text with trailing space in ContentSig, got %q", model.ContentSig.Peek())
	}
	if !tt.HasText("实时同步") {
		t.Fatalf("expected CJK committed text rendered in preview pane, texts=%v", tt.Texts())
	}

	if len(tt.Untracked()) != 0 {
		t.Fatalf("unexpected untracked reads after interactions: %v", tt.Untracked())
	}
	if len(tt.StaticEffects()) != 0 {
		t.Fatalf("unexpected static effects after interactions: %v", tt.StaticEffects())
	}
	if len(tt.OwnedWrites()) != 0 {
		t.Fatalf("unexpected owned writes after interactions: %v", tt.OwnedWrites())
	}
}

func TestSplitPaneLargeDocFallbackAndCRLF(t *testing.T) {
	timer := time.AfterFunc(15*time.Second, func() {
		panic("DEADLOCK DETECTED: TestSplitPaneLargeDocFallbackAndCRLF exceeded 15s")
	})
	defer timer.Stop()

	svc, err := render.NewEngineService()
	if err != nil {
		t.Fatalf("NewEngineService: %v", err)
	}
	defer func() { _ = svc.Close() }()

	reg := automation.NewRegistry()
	model := NewWorkspaceModel(spanfs.NewDefaultFs(), svc, reg)
	defer model.StopWatching()

	var sb strings.Builder
	for i := range 70 {
		fmt.Fprintf(&sb, "## Heading %d\r\n\r\nParagraph %d body.\r\n\r\n", i, i)
	}
	model.ApplyLoadedDocument(LoadedDocument{
		Path:       "/virtual/large-crlf.md",
		RawContent: sb.String(),
		Ending:     spanfs.LineEndingCRLF,
	})
	model.SetMode(doc.ModeSplit)

	sess := model.ActiveSession()
	if sess == nil || len(sess.BlockSpans()) <= splitPerBlockThreshold {
		t.Fatalf("expected >%d blocks in large doc, got %d", splitPerBlockThreshold, sess.BlockCount())
	}

	tt := mountSplitTester(t, model, 900, 600)
	if !tt.HasText("Heading 0") {
		t.Fatalf("expected Heading 0 rendered in large-doc fallback preview, texts=%v", tt.Texts())
	}
	if tt.HasText("Heading 69") {
		t.Fatalf("expected Heading 69 culled offscreen by virtualized ui.List in SplitPane")
	}
	if len(tt.Untracked()) != 0 || len(tt.StaticEffects()) != 0 || len(tt.OwnedWrites()) != 0 {
		t.Fatalf("unexpected reactive diagnostics untracked=%v static=%v owned=%v",
			tt.Untracked(), tt.StaticEffects(), tt.OwnedWrites())
	}
}

func TestReadPaneLargeDocVirtualization(t *testing.T) {
	timer := time.AfterFunc(15*time.Second, func() {
		panic("DEADLOCK DETECTED: TestReadPaneLargeDocVirtualization exceeded 15s")
	})
	defer timer.Stop()

	svc, err := render.NewEngineService()
	if err != nil {
		t.Fatalf("NewEngineService: %v", err)
	}
	defer func() { _ = svc.Close() }()

	reg := automation.NewRegistry()
	model := NewWorkspaceModel(spanfs.NewDefaultFs(), svc, reg)
	defer model.StopWatching()

	var sb strings.Builder
	for i := range 70 {
		fmt.Fprintf(&sb, "## Heading %d\n\nParagraph %d body.\n\n", i, i)
	}
	model.ApplyLoadedDocument(LoadedDocument{
		Path:       "/virtual/large-read.md",
		RawContent: sb.String(),
		Ending:     spanfs.LineEndingLF,
	})
	model.SetMode(doc.ModeRead)

	sess := model.ActiveSession()
	if sess == nil || sess.BlockCount() <= splitPerBlockThreshold {
		t.Fatalf("expected >%d blocks in large doc, got %d", splitPerBlockThreshold, sess.BlockCount())
	}

	tt := ui.NewTesterWith(func() {
		ctx := ui.Current()
		ctx.SetTheme(model.Theme.UI)
		ui.Column().
			Style(
				style.Width(style.Fill),
				style.Height(style.Fill),
				style.Background(model.Theme.CanvasBg),
				style.TextColor(model.Theme.TextColor),
			).
			Children(func() {
				BuildReadPane(ctx, model)
			})
	}, 900, 600, ui.TesterOptions{Dark: true})
	defer tt.Close()
	tt.Frame()

	if !model.LargeDocSig.Peek() {
		t.Fatalf("expected LargeDocSig=true for >%d blocks", splitPerBlockThreshold)
	}
	if !tt.HasText("Heading 0") {
		t.Fatalf("expected Heading 0 rendered in virtualized ReadPane, texts=%v", tt.Texts())
	}
	if tt.HasText("Heading 69") {
		t.Fatalf("expected Heading 69 culled offscreen by virtualized ui.List in ReadPane")
	}
	if len(tt.Untracked()) != 0 || len(tt.StaticEffects()) != 0 || len(tt.OwnedWrites()) != 0 {
		t.Fatalf("unexpected reactive diagnostics untracked=%v static=%v owned=%v",
			tt.Untracked(), tt.StaticEffects(), tt.OwnedWrites())
	}
}
