package automation

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

func strPtr(s string) *string { return &s }
func intPtr(i int) *int       { return &i }

func makeTestPNG(t testing.TB, w, h int, c color.RGBA) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, c)
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("png.Encode: %v", err)
	}
	return buf.Bytes()
}

type mockMyGoServer struct {
	endpoint string
	ln       net.Listener

	mu           sync.RWMutex
	tree         MyGoTreeResult
	pngData      []byte
	idleCalls    atomic.Int64
	treeCalls    atomic.Int64
	captureCalls atomic.Int64

	wg        sync.WaitGroup
	closeOnce sync.Once
}

func startMockMyGoServer(t testing.TB, endpoint string, pngBytes []byte) *mockMyGoServer {
	t.Helper()
	ln, _, isFS, err := listenEndpoint(endpoint)
	if err != nil {
		t.Fatalf("listenEndpoint mock mygo: %v", err)
	}
	_ = isFS
	s := &mockMyGoServer{
		endpoint: endpoint,
		ln:       ln,
		pngData:  pngBytes,
		tree: MyGoTreeResult{
			Window: 1,
			Focus:  "1",
			Nodes: []MyGoNode{
				{
					ID:     "1",
					Role:   "document",
					Key:    SemanticEditorCanvas,
					Bounds: MyGoRect{X: 240, Y: 36, Width: 1040, Height: 736},
				},
				{
					ID:     "2",
					Role:   "status",
					Key:    SemanticStatusbarRoot,
					Bounds: MyGoRect{X: 0, Y: 772, Width: 1280, Height: 28},
				},
				{
					ID:     "3",
					Role:   "button",
					Key:    42,
					Bounds: MyGoRect{X: 0, Y: 0, Width: 10, Height: 10},
				},
			},
		},
	}
	s.wg.Add(1)
	go s.serve()
	return s
}

func (s *mockMyGoServer) serve() {
	defer s.wg.Done()
	for {
		conn, err := s.ln.Accept()
		if err != nil {
			return
		}
		s.wg.Add(1)
		go func(c net.Conn) {
			defer s.wg.Done()
			defer func() { _ = c.Close() }()
			r := bufio.NewReaderSize(c, 64*1024)
			for {
				line, err := readNDJSONLine(r, MaxMessageBytes)
				if err != nil {
					return
				}
				var req mygoRPCRequest
				if err := json.Unmarshal(line, &req); err != nil {
					resp := mygoRPCResponse{Error: &MyGoError{Code: "parse_error", Message: err.Error()}}
					b, _ := json.Marshal(resp)
					_, _ = c.Write(append(b, '\n'))
					continue
				}
				resp := s.handle(req)
				b, _ := json.Marshal(resp)
				if _, err := c.Write(append(b, '\n')); err != nil {
					return
				}
			}
		}(conn)
	}
}

func (s *mockMyGoServer) handle(req mygoRPCRequest) mygoRPCResponse {
	switch req.Method {
	case "windows":
		res, _ := json.Marshal(map[string]any{
			"windows": []MyGoWindowInfo{
				{
					ID:      1,
					Title:   "README.md [Read] - SpanMD",
					Kind:    "content",
					Focused: true,
					Visible: true,
					Bounds:  MyGoRect{X: 0, Y: 0, Width: 1280, Height: 800},
				},
			},
		})
		return mygoRPCResponse{ID: req.ID, Result: res}
	case "tree":
		s.treeCalls.Add(1)
		s.mu.RLock()
		res, _ := json.Marshal(s.tree)
		s.mu.RUnlock()
		return mygoRPCResponse{ID: req.ID, Result: res}
	case "idle":
		s.idleCalls.Add(1)
		return mygoRPCResponse{ID: req.ID, Result: json.RawMessage(`{}`)}
	case "capture":
		s.captureCalls.Add(1)
		s.mu.RLock()
		pngBytes := s.pngData
		s.mu.RUnlock()
		cfg, _ := png.DecodeConfig(bytes.NewReader(pngBytes))
		res, _ := json.Marshal(CapturePayload{
			PNG:    pngBytes,
			Width:  cfg.Width,
			Height: cfg.Height,
		})
		return mygoRPCResponse{ID: req.ID, Result: res}
	default:
		return mygoRPCResponse{
			ID:    req.ID,
			Error: &MyGoError{Code: "unknown_method", Message: req.Method},
		}
	}
}

func (s *mockMyGoServer) setTree(tr MyGoTreeResult) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.tree = tr
}

func (s *mockMyGoServer) close() {
	s.closeOnce.Do(func() {
		_ = s.ln.Close()
		s.wg.Wait()
		_ = os.Remove(s.endpoint)
	})
}

func TestProtocolSerializationGoldenOracleParity(t *testing.T) {
	ids := CanonicalSemanticIDs()
	if len(ids) != 9 {
		t.Fatalf("expected 9 canonical semantic IDs, got %d", len(ids))
	}
	expectedIDs := []string{
		"workspace.sidebar",
		"workspace.outline",
		"tabs.bar",
		"editor.canvas",
		"editor.mode_badge",
		"statusbar.root",
		"editor.source_pane",
		"editor.preview_pane",
		"editor.active_block",
	}
	for _, want := range expectedIDs {
		if !IsCanonicalSemanticID(want) {
			t.Fatalf("IsCanonicalSemanticID(%q) = false", want)
		}
	}
	if IsCanonicalSemanticID("missing.id") {
		t.Fatalf("IsCanonicalSemanticID(missing.id) should be false")
	}

	reqCases := []struct {
		req  Request
		want string
	}{
		{Request{Cmd: CmdPing}, `{"cmd":"ping"}`},
		{Request{Cmd: CmdGetState}, `{"cmd":"get_state"}`},
		{Request{Cmd: CmdListBounds}, `{"cmd":"list_bounds"}`},
		{Request{Cmd: CmdGetBounds, SemanticID: SemanticEditorCanvas}, `{"cmd":"get_bounds","semantic_id":"editor.canvas"}`},
		{Request{Cmd: CmdDispatchAction, Action: ActionWindowForceRepaint}, `{"cmd":"dispatch_action","action":"window.force_repaint"}`},
		{Request{Cmd: CmdCapture}, `{"cmd":"capture"}`},
	}
	for _, tc := range reqCases {
		b, err := json.Marshal(tc.req)
		if err != nil {
			t.Fatalf("Marshal(%+v): %v", tc.req, err)
		}
		if string(b) != tc.want {
			t.Fatalf("Marshal(%+v) = %s, want %s", tc.req, b, tc.want)
		}
	}

	snap := DefaultAppStateSnapshot()
	snap.WindowTitle = "README.md [Read] - SpanMD"
	raw, err := json.Marshal(snap)
	if err != nil {
		t.Fatalf("Marshal snapshot: %v", err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("Unmarshal snapshot map: %v", err)
	}

	requiredKeys := []string{
		"window_title",
		"active_file",
		"line_ending",
		"editor_mode",
		"cursor_line",
		"cursor_col",
		"block_count",
		"dirty",
		"frame_seq",
		"last_error",
		"open_tabs",
		"outline_count",
		"scroll_offset_y",
		"search_open",
		"search_query",
		"search_match_count",
		"search_active_match",
		"selection_len",
		"can_undo",
		"can_redo",
		"active_block_index",
		"ime_marked_text",
		"preview_sync_block",
	}
	if len(m) != len(requiredKeys) {
		t.Fatalf("AppStateSnapshot key count = %d, want %d; got keys: %v", len(m), len(requiredKeys), m)
	}
	for _, k := range requiredKeys {
		if _, ok := m[k]; !ok {
			t.Fatalf("AppStateSnapshot missing JSON key %q", k)
		}
	}
	if tabs, ok := m["open_tabs"].([]any); !ok || len(tabs) != 0 {
		t.Fatalf("open_tabs must serialize as [], got %#v", m["open_tabs"])
	}
	if zeroRaw, err := json.Marshal(AppStateSnapshot{}); err != nil || !strings.Contains(string(zeroRaw), `"open_tabs":[]`) {
		t.Fatalf("zero AppStateSnapshot must emit open_tabs:[], got %s (err=%v)", zeroRaw, err)
	}
}

func TestExtractSemanticBoundsFiltersStructKeys(t *testing.T) {
	tree := &MyGoTreeResult{
		Window: 1,
		Nodes: []MyGoNode{
			{ID: "1", Role: "heading", Key: "&{{0 0 2 1 false false 0 false } 1 1 0x156d4424f180}", Bounds: MyGoRect{X: 10, Y: 10, Width: 200, Height: 30}},
			{ID: "2", Role: "image", Key: "{data:image/png;base64,iVBORw0KGgo= Inline Orange  false}", Bounds: MyGoRect{X: 10, Y: 50, Width: 48, Height: 28}},
			{ID: "3", Role: "generic", Key: "", Bounds: MyGoRect{Width: 10, Height: 10}},
			{ID: "4", Role: "generic", Key: 42, Bounds: MyGoRect{Width: 10, Height: 10}},
			{ID: "5", Role: "region", Key: SemanticEditorCanvas, Bounds: MyGoRect{X: 0, Y: 36, Width: 1040, Height: 736}},
			{ID: "6", Role: "region", Key: SemanticSearchBar, Bounds: MyGoRect{X: 100, Y: 40, Width: 300, Height: 32}},
			{ID: "7", Role: "region", Key: "editor.preview.block.0", Bounds: MyGoRect{X: 20, Y: 80, Width: 600, Height: 48}},
		},
	}
	got := ExtractSemanticBounds(tree)
	if len(got) != 3 {
		t.Fatalf("expected 3 filtered semantic bounds, got %d: %+v", len(got), got)
	}
	if got[0].SemanticID != SemanticEditorCanvas || got[1].SemanticID != "editor.preview.block.0" || got[2].SemanticID != SemanticSearchBar {
		t.Fatalf("unexpected sorted semantic IDs: %+v", got)
	}
}

func TestRegistryDoubleBufferedFramesAndConcurrentReaders(t *testing.T) {
	reg := NewRegistry()

	reg.BeginFrame()
	reg.RecordBounds(SemanticWorkspaceSidebar, "panel", LogicalBounds{X: 0, Y: 36, Width: 240, Height: 736})
	reg.RecordBounds(SemanticEditorCanvas, "document", LogicalBounds{X: 240, Y: 36, Width: 1040, Height: 736})
	if len(reg.ListBounds()) != 0 {
		t.Fatalf("published bounds must stay empty before CommitFrame")
	}
	if seq1 := reg.CommitFrame(); seq1 != 1 {
		t.Fatalf("first CommitFrame = %d, want 1", seq1)
	}
	if len(reg.ListBounds()) != 2 {
		t.Fatalf("expected 2 bounds after CommitFrame")
	}

	reg.BeginFrame()
	if len(reg.ListBounds()) != 2 {
		t.Fatalf("BeginFrame must not clear published bounds")
	}
	reg.RecordBounds(SemanticEditorCanvas, "document", LogicalBounds{X: 0, Y: 36, Width: 1280, Height: 736})
	if got, ok := reg.GetBounds(SemanticEditorCanvas); !ok || got.Bounds.X != 240 {
		t.Fatalf("mid-frame GetBounds must still show Frame 1 bounds, got %+v ok=%v", got, ok)
	}
	if seq2 := reg.CommitFrame(); seq2 != 2 {
		t.Fatalf("second CommitFrame = %d, want 2", seq2)
	}
	if _, ok := reg.GetBounds(SemanticWorkspaceSidebar); ok {
		t.Fatalf("unmounted sidebar must be pruned on CommitFrame")
	}

	var done atomic.Bool
	start := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(2)

	go func() {
		defer wg.Done()
		<-start
		for i := 1; i <= 400; i++ {
			reg.BeginFrame()
			reg.RecordBounds(SemanticEditorCanvas, "document", LogicalBounds{
				X: 0, Y: 0, Width: float32(800 + i), Height: 600,
			})
			reg.RecordBounds(SemanticStatusbarRoot, "status", LogicalBounds{
				X: 0, Y: 600, Width: float32(800 + i), Height: 24,
			})
			reg.CommitFrame()
		}
		done.Store(true)
	}()

	go func() {
		defer wg.Done()
		<-start
		for !done.Load() {
			list := reg.ListBounds()
			if len(list) == 0 {
				t.Errorf("concurrent reader observed empty bounds during frame swap")
				return
			}
			rec, ok := reg.GetBounds(SemanticEditorCanvas)
			if !ok || !rec.Bounds.IsNonEmpty() {
				t.Errorf("concurrent reader observed missing/empty editor.canvas: %+v ok=%v", rec, ok)
				return
			}
		}
	}()

	close(start)
	wg.Wait()
	if got := reg.Snapshot().FrameSeq; got != 402 {
		t.Fatalf("expected FrameSeq 402, got %d", got)
	}
}

func TestBridgeWithMockMyGoAutomationServer(t *testing.T) {
	tmp := t.TempDir()
	mygoSock := filepath.Join(tmp, "mygo.sock")
	spanmdSock := filepath.Join(tmp, "spanmd.sock")

	if err := os.WriteFile(spanmdSock, []byte("stale"), 0o600); err != nil {
		t.Fatalf("write stale sock: %v", err)
	}

	pngBytes := makeTestPNG(t, 16, 16, color.RGBA{R: 32, G: 178, B: 170, A: 255})
	mygoSrv := startMockMyGoServer(t, mygoSock, pngBytes)
	defer mygoSrv.close()

	client := NewMyGoClient(mygoSock)
	defer func() { _ = client.Close() }()

	reg := NewRegistry()
	reg.UpdateState(func(s *AppStateSnapshot) {
		s.WindowTitle = "README.md [Read] - SpanMD"
		s.ActiveFile = strPtr("/workspace/README.md")
		s.LineEnding = "LF"
		s.EditorMode = "read"
		s.BlockCount = 9
		s.OpenTabs = []string{"/workspace/README.md"}
		s.OutlineCount = 4
		s.ActiveBlockIndex = intPtr(1)
	})
	reg.BeginFrame()
	reg.RecordBounds(SemanticEditorModeBadge, "badge", LogicalBounds{X: 1120, Y: 4, Width: 72, Height: 24})
	reg.RecordBounds(SemanticEditorCanvas, "document", LogicalBounds{X: 10, Y: 10, Width: 200, Height: 200})
	reg.CommitFrame()

	bridge, err := StartBridge(BridgeConfig{
		Endpoint: spanmdSock,
		Registry: reg,
		MyGo:     client,
	})
	if err != nil {
		t.Fatalf("StartBridge: %v", err)
	}
	defer func() { _ = bridge.Close() }()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	resp, err := SendRequest(ctx, spanmdSock, Request{Cmd: CmdPing})
	if err != nil || resp.Status != StatusOK {
		t.Fatalf("ping failed: resp=%+v err=%v", resp, err)
	}
	var ping PingPayload
	if err := json.Unmarshal(resp.Data, &ping); err != nil || !ping.Pong || ping.ProtocolVersion != ProtocolVersion {
		t.Fatalf("bad ping payload: %s err=%v", resp.Data, err)
	}

	resp, err = SendRequest(ctx, spanmdSock, Request{Cmd: CmdGetState})
	if err != nil || resp.Status != StatusOK {
		t.Fatalf("get_state failed: resp=%+v err=%v", resp, err)
	}
	var snap AppStateSnapshot
	if err := json.Unmarshal(resp.Data, &snap); err != nil {
		t.Fatalf("decode state: %v", err)
	}
	if snap.WindowTitle != "README.md [Read] - SpanMD" || snap.ActiveFile == nil || *snap.ActiveFile != "/workspace/README.md" {
		t.Fatalf("unexpected state snapshot: %+v", snap)
	}

	resp, err = SendRequest(ctx, spanmdSock, Request{Cmd: CmdListBounds})
	if err != nil || resp.Status != StatusOK {
		t.Fatalf("list_bounds failed: resp=%+v err=%v", resp, err)
	}
	var records []ElementRecord
	if err := json.Unmarshal(resp.Data, &records); err != nil {
		t.Fatalf("decode list_bounds: %v", err)
	}
	if len(records) != 3 {
		t.Fatalf("expected 3 merged bounds records, got %d: %+v", len(records), records)
	}
	if records[0].SemanticID != SemanticEditorCanvas || records[0].Bounds.Width != 1040 {
		t.Fatalf("expected live MyGo bounds to override editor.canvas width 1040, got %+v", records[0])
	}
	if records[1].SemanticID != SemanticEditorModeBadge || records[2].SemanticID != SemanticStatusbarRoot {
		t.Fatalf("unexpected sorted semantic order: %+v", records)
	}

	resp, err = SendRequest(ctx, spanmdSock, Request{Cmd: CmdGetBounds, SemanticID: "missing.id"})
	if err != nil {
		t.Fatalf("SendRequest get_bounds missing: %v", err)
	}
	if resp.Status != StatusError || !strings.Contains(resp.Message, "missing.id") {
		t.Fatalf("expected error containing missing.id, got %+v", resp)
	}

	beforeIdle := mygoSrv.idleCalls.Load()
	resp, err = SendRequest(ctx, spanmdSock, Request{Cmd: CmdDispatchAction, Action: ActionWindowForceRepaint})
	if err != nil || resp.Status != StatusOK {
		t.Fatalf("dispatch fallback force_repaint: resp=%+v err=%v", resp, err)
	}
	if mygoSrv.idleCalls.Load() != beforeIdle+1 {
		t.Fatalf("expected window.force_repaint to invoke MyGo Idle once")
	}
	if reg.Snapshot().FrameSeq != 2 {
		t.Fatalf("expected frame_seq 2 after fallback repaint, got %d", reg.Snapshot().FrameSeq)
	}

	reg.SetActionDispatcher(func(_ context.Context, action string) (any, error) {
		if action == ActionWindowForceRepaint {
			seq := reg.CommitFrame()
			return map[string]any{"dispatched": action, "frame_seq": seq}, nil
		}
		return nil, fmt.Errorf("unknown action: %s", action)
	})
	resp, err = SendRequest(ctx, spanmdSock, Request{Cmd: CmdDispatchAction, Action: ActionWindowForceRepaint})
	if err != nil || resp.Status != StatusOK {
		t.Fatalf("custom dispatcher force_repaint: resp=%+v err=%v", resp, err)
	}
	if reg.Snapshot().FrameSeq != 3 || mygoSrv.idleCalls.Load() != beforeIdle+2 {
		t.Fatalf("expected frame_seq=3 and idleCalls=%d, got seq=%d idle=%d", beforeIdle+2, reg.Snapshot().FrameSeq, mygoSrv.idleCalls.Load())
	}

	resp, err = SendRequest(ctx, spanmdSock, Request{Cmd: CmdCapture})
	if err != nil || resp.Status != StatusOK {
		t.Fatalf("capture failed: resp=%+v err=%v", resp, err)
	}
	var capPayload CapturePayload
	if err := json.Unmarshal(resp.Data, &capPayload); err != nil {
		t.Fatalf("decode capture payload: %v", err)
	}
	if !HasPNGSignature(capPayload.PNG) || capPayload.Width != 16 || capPayload.Height != 16 {
		t.Fatalf("unexpected capture payload dims=%dx%d sig=%v", capPayload.Width, capPayload.Height, HasPNGSignature(capPayload.PNG))
	}
	if mygoSrv.idleCalls.Load() < beforeIdle+3 || mygoSrv.captureCalls.Load() != 1 {
		t.Fatalf("expected capture to call Idle + Capture")
	}

	conn, err := dialEndpoint(ctx, spanmdSock)
	if err != nil {
		t.Fatalf("dial persistent: %v", err)
	}
	_, err = conn.Write([]byte("{\"cmd\":\"ping\"}\n{bad-json}\n{\"cmd\":\"get_state\"}\n"))
	if err != nil {
		_ = conn.Close()
		t.Fatalf("write persistent batch: %v", err)
	}
	pr := bufio.NewReader(conn)
	l1, err := readNDJSONLine(pr, MaxMessageBytes)
	if err != nil || !strings.Contains(string(l1), `"status":"ok"`) {
		_ = conn.Close()
		t.Fatalf("persistent line 1 = %q err=%v", l1, err)
	}
	l2, err := readNDJSONLine(pr, MaxMessageBytes)
	if err != nil || !strings.Contains(string(l2), `"status":"error"`) {
		_ = conn.Close()
		t.Fatalf("persistent line 2 = %q err=%v", l2, err)
	}
	l3, err := readNDJSONLine(pr, MaxMessageBytes)
	if err != nil || !strings.Contains(string(l3), `"frame_seq":3`) {
		_ = conn.Close()
		t.Fatalf("persistent line 3 = %q err=%v", l3, err)
	}
	_ = conn.Close()

	wins, err := client.Windows(ctx)
	if err != nil || len(wins) != 1 || wins[0].Title != "README.md [Read] - SpanMD" {
		t.Fatalf("client.Windows = %+v err=%v", wins, err)
	}
	mygoSrv.setTree(MyGoTreeResult{
		Window: 1,
		Nodes: []MyGoNode{
			{ID: "9", Role: "region", Key: SemanticSearchBar, Bounds: MyGoRect{X: 100, Y: 40, Width: 360, Height: 34}},
		},
	})
	resp, err = SendRequest(ctx, spanmdSock, Request{Cmd: CmdGetBounds, SemanticID: SemanticSearchBar})
	if err != nil || resp.Status != StatusOK {
		t.Fatalf("expected updated search.bar bounds, got resp=%+v err=%v", resp, err)
	}

	if err := bridge.Close(); err != nil {
		t.Fatalf("bridge.Close: %v", err)
	}
	if _, err := os.Stat(spanmdSock); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected Unix socket %s removed on Close, stat err=%v", spanmdSock, err)
	}
}

func TestBootstrapMyGoEnv(t *testing.T) {
	if p := ParseAutomationSockArg([]string{"spanmd", "--", "--automation-sock", "/tmp/after.sock"}, func(string) string { return "/tmp/env.sock" }); p != "/tmp/env.sock" {
		t.Fatalf("ParseAutomationSockArg passed `--`, got %q", p)
	}
	if p := ParseAutomationSockArg([]string{"spanmd", "--automation-sock=/tmp/eq.sock"}, func(string) string { return "" }); p != "/tmp/eq.sock" {
		t.Fatalf("ParseAutomationSockArg = form got %q", p)
	}
	if p := ParseAutomationSockArg([]string{"spanmd", "--automation-sock", "/tmp/sp.sock"}, func(string) string { return "" }); p != "/tmp/sp.sock" {
		t.Fatalf("ParseAutomationSockArg space form got %q", p)
	}

	longPath := "/" + strings.Repeat("deepdir/", 15) + "spanmd.sock"
	derivedLong := DeriveMyGoSocketPath(longPath)
	if len(derivedLong) >= 98 {
		t.Fatalf("expected hashed derived socket < 98 bytes, got %d (%s)", len(derivedLong), derivedLong)
	}
	if d := DeriveMyGoSocketPath("/run/user/1000/spanmd.sock"); d != "/run/user/1000/spanmd.mygo.sock" {
		t.Fatalf("unexpected normal derived path: %q", d)
	}

	t.Setenv(EnvMyGoAutomation, "/tmp/preset.mygo.sock")
	gotPreset, err := BootstrapMyGoEnv([]string{"spanmd", "--automation-sock", "/tmp/a.sock"})
	if err != nil || gotPreset != "/tmp/preset.mygo.sock" {
		t.Fatalf("BootstrapMyGoEnv preset = (%q, %v), want (/tmp/preset.mygo.sock, nil)", gotPreset, err)
	}
}

func runBootstrapSubproc(t *testing.T, extraEnv map[string]string, args ...string) (string, error) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	cmdArgs := append([]string{"-test.run=^TestBootstrapRealUnixExec$"}, args...)
	cmd := exec.Command(exe, cmdArgs...)

	var cleanEnv []string
	for _, entry := range os.Environ() {
		if strings.HasPrefix(entry, EnvMyGoAutomation+"=") ||
			strings.HasPrefix(entry, EnvAutomationSock+"=") ||
			strings.HasPrefix(entry, "SPANMD_AUTOMATION_BOOTSTRAPPED=") {
			continue
		}
		cleanEnv = append(cleanEnv, entry)
	}
	extraEnv["SPANMD_TEST_BOOTSTRAP_SUBPROC"] = "1"
	cmd.Env = withEnvVars(cleanEnv, extraEnv)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func TestMain(m *testing.M) {
	if os.Getenv("SPANMD_TEST_BOOTSTRAP_SUBPROC") == "1" {
		mygoSock, err := BootstrapMyGoEnv(os.Args)
		if err != nil {
			fmt.Fprintf(os.Stderr, "bootstrap error: %v\n", err)
			os.Exit(1)
		}
		fmt.Printf("MYGO=%s\nARGS=%s\n", mygoSock, strings.Join(os.Args[1:], "|"))
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func TestBootstrapRealUnixExec(t *testing.T) {
	if runtime.GOOS == "windows" {
		return
	}

	tmp := t.TempDir()

	out, err := runBootstrapSubproc(t, map[string]string{})
	if err != nil {
		t.Fatalf("noop subprocess failed: %v\n%s", err, out)
	}
	if !strings.Contains(out, "MYGO=\n") {
		t.Fatalf("expected empty MYGO in noop run, got:\n%s", out)
	}

	sock1 := filepath.Join(tmp, "sub1.sock")
	out, err = runBootstrapSubproc(t, map[string]string{}, "--automation-sock", sock1)
	if err != nil {
		t.Fatalf("space-flag exec subprocess failed: %v\n%s", err, out)
	}
	want1 := "MYGO=" + DeriveMyGoSocketPath(sock1)
	if !strings.Contains(out, want1) || !strings.Contains(out, "--automation-sock|"+sock1) {
		t.Fatalf("unexpected space-flag output (want %s):\n%s", want1, out)
	}

	sock2 := filepath.Join(tmp, "sub2.sock")
	out, err = runBootstrapSubproc(t, map[string]string{}, "--automation-sock="+sock2)
	if err != nil {
		t.Fatalf("eq-flag exec subprocess failed: %v\n%s", err, out)
	}
	want2 := "MYGO=" + DeriveMyGoSocketPath(sock2)
	if !strings.Contains(out, want2) || !strings.Contains(out, "--automation-sock="+sock2) {
		t.Fatalf("unexpected eq-flag output (want %s):\n%s", want2, out)
	}

	sock3 := filepath.Join(tmp, "sub3.sock")
	out, err = runBootstrapSubproc(t, map[string]string{EnvAutomationSock: sock3})
	if err != nil {
		t.Fatalf("env fallback subprocess failed: %v\n%s", err, out)
	}
	want3 := "MYGO=" + DeriveMyGoSocketPath(sock3)
	if !strings.Contains(out, want3) {
		t.Fatalf("unexpected env fallback output (want %s):\n%s", want3, out)
	}

	out, err = runBootstrapSubproc(t, map[string]string{
		EnvAutomationSock:                sock3,
		"SPANMD_AUTOMATION_BOOTSTRAPPED": "1",
	})
	if err == nil || !strings.Contains(out, "loop prevented") {
		t.Fatalf("expected bootstrap loop prevention error, got err=%v output:\n%s", err, out)
	}
}

func TestLiveBridgeHelper(t *testing.T) {
	if os.Getenv("SPANMD_RUN_LIVE_BRIDGE_HELPER") != "1" {
		return
	}
	spanmdSock := strings.TrimSpace(os.Getenv(EnvAutomationSock))
	if spanmdSock == "" {
		t.Fatalf("%s must be set", EnvAutomationSock)
	}
	mygoSock := DeriveMyGoSocketPath(spanmdSock)
	pngBytes := makeTestPNG(t, 32, 24, color.RGBA{R: 32, G: 178, B: 170, A: 255})
	mygoSrv := startMockMyGoServer(t, mygoSock, pngBytes)
	defer mygoSrv.close()

	client := NewMyGoClient(mygoSock)
	defer func() { _ = client.Close() }()

	reg := NewRegistry()
	reg.UpdateState(func(s *AppStateSnapshot) {
		s.WindowTitle = "README.md [Read] - SpanMD"
		s.ActiveFile = strPtr("/workspace/README.md")
		s.LineEnding = "LF"
		s.EditorMode = "read"
		s.BlockCount = 12
		s.OpenTabs = []string{"/workspace/README.md"}
		s.OutlineCount = 4
		s.ActiveBlockIndex = intPtr(0)
	})
	reg.BeginFrame()
	reg.RecordBounds(SemanticWorkspaceSidebar, "panel", LogicalBounds{X: 0, Y: 36, Width: 240, Height: 736})
	reg.RecordBounds(SemanticWorkspaceOutline, "tree", LogicalBounds{X: 0, Y: 400, Width: 240, Height: 372})
	reg.RecordBounds(SemanticTabsBar, "tablist", LogicalBounds{X: 240, Y: 0, Width: 1040, Height: 36})
	reg.RecordBounds(SemanticEditorModeBadge, "badge", LogicalBounds{X: 1120, Y: 6, Width: 72, Height: 24})
	reg.CommitFrame()

	bridge, err := StartBridge(BridgeConfig{
		Endpoint: spanmdSock,
		Registry: reg,
		MyGo:     client,
	})
	if err != nil {
		t.Fatalf("StartBridge live helper: %v", err)
	}

	fmt.Println("READY")
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	<-sigCh
	_ = bridge.Close()
}

func startBenchBridge(b *testing.B) (*Bridge, *mockMyGoServer, string) {
	b.Helper()
	tmp := b.TempDir()
	mygoSock := filepath.Join(tmp, "bench-mygo.sock")
	spanmdSock := filepath.Join(tmp, "bench-spanmd.sock")
	mygoSrv := startMockMyGoServer(b, mygoSock, makeTestPNG(b, 16, 16, color.RGBA{R: 12, G: 34, B: 56, A: 255}))
	client := NewMyGoClient(mygoSock)

	reg := NewRegistry()
	reg.UpdateState(func(s *AppStateSnapshot) {
		s.WindowTitle = "bench.md [Read] - SpanMD"
		s.ActiveFile = strPtr("/workspace/bench.md")
		s.LineEnding = "LF"
		s.EditorMode = "read"
		s.BlockCount = 64
		s.OpenTabs = []string{"/workspace/bench.md"}
		s.OutlineCount = 8
	})
	reg.BeginFrame()
	reg.RecordBounds(SemanticEditorModeBadge, "badge", LogicalBounds{X: 1120, Y: 6, Width: 72, Height: 24})
	reg.CommitFrame()

	bridge, err := StartBridge(BridgeConfig{
		Endpoint: spanmdSock,
		Registry: reg,
		MyGo:     client,
	})
	if err != nil {
		mygoSrv.close()
		b.Fatalf("StartBridge bench: %v", err)
	}
	b.Cleanup(func() {
		_ = bridge.Close()
		_ = client.Close()
		mygoSrv.close()
	})
	return bridge, mygoSrv, spanmdSock
}

func BenchmarkBridgeStateRPC(b *testing.B) {
	_, _, endpoint := startBenchBridge(b)
	ctx := context.Background()
	req := Request{Cmd: CmdGetState}

	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		resp, err := SendRequest(ctx, endpoint, req)
		if err != nil || resp.Status != StatusOK {
			b.Fatalf("state RPC failed: resp=%+v err=%v", resp, err)
		}
	}
}

func BenchmarkBridgeBoundsRPC(b *testing.B) {
	_, _, endpoint := startBenchBridge(b)
	ctx := context.Background()
	req := Request{Cmd: CmdGetBounds, SemanticID: SemanticEditorCanvas}

	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		resp, err := SendRequest(ctx, endpoint, req)
		if err != nil || resp.Status != StatusOK {
			b.Fatalf("bounds RPC failed: resp=%+v err=%v", resp, err)
		}
	}
}

func TestRegistrySetStateMonotonicFrameSeqAndNonNilListBounds(t *testing.T) {
	reg := NewRegistry()

	emptyBounds := reg.ListBounds()
	if emptyBounds == nil || len(emptyBounds) != 0 {
		t.Fatalf("ListBounds on fresh registry = %#v, want non-nil empty slice", emptyBounds)
	}
	rawJSON, err := json.Marshal(emptyBounds)
	if err != nil || string(rawJSON) != "[]" {
		t.Fatalf("json.Marshal(ListBounds) = (%q, %v), want []", rawJSON, err)
	}

	reg.CommitFrame()
	reg.CommitFrame()
	reg.CommitFrame()
	if got := reg.Snapshot().FrameSeq; got != 3 {
		t.Fatalf("FrameSeq after 3 CommitFrame calls = %d, want 3", got)
	}

	reg.SetState(AppStateSnapshot{FrameSeq: 1, EditorMode: "source"})
	if got := reg.Snapshot().FrameSeq; got != 3 {
		t.Fatalf("SetState(FrameSeq=1) regressed FrameSeq to %d, want 3", got)
	}
	if mode := reg.Snapshot().EditorMode; mode != "source" {
		t.Fatalf("EditorMode = %q, want source", mode)
	}

	reg.SetState(AppStateSnapshot{FrameSeq: 10, EditorMode: "read"})
	if got := reg.Snapshot().FrameSeq; got != 10 {
		t.Fatalf("SetState(FrameSeq=10) = %d, want 10", got)
	}
}

func TestSendRequestDistinguishesDialErrorFromPostDialError(t *testing.T) {
	tmp := t.TempDir()
	missingSock := filepath.Join(tmp, "missing-spanmd.sock")
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	if _, err := SendRequest(ctx, missingSock, Request{Cmd: CmdPing}); err == nil || !IsDialError(err) {
		t.Fatalf("missing socket must return DialError, got err=%v (IsDialError=%v)", err, IsDialError(err))
	}

	dropSock := filepath.Join(tmp, "drop-after-accept.sock")
	ln, _, _, err := listenEndpoint(dropSock)
	if err != nil {
		t.Fatalf("listenEndpoint: %v", err)
	}
	defer func() {
		_ = ln.Close()
		_ = os.Remove(dropSock)
	}()

	go func() {
		conn, acceptErr := ln.Accept()
		if acceptErr == nil {
			_ = conn.Close()
		}
	}()

	_, err = SendRequest(ctx, dropSock, Request{Cmd: CmdPing})
	if err == nil {
		t.Fatal("expected error when server closes accepted connection without response")
	}
	if IsDialError(err) {
		t.Fatalf("accepted connection closing mid-RPC must NOT classify as DialError, got %v", err)
	}
}
