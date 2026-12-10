package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"spanmd/internal/automation"
)

func TestSpmdctlCLIStub(t *testing.T) {
	t.Run("version", func(t *testing.T) {
		var out, errOut bytes.Buffer
		code := run([]string{"--version"}, &out, &errOut)
		if code != 0 {
			t.Fatalf("expected exit 0, got %d", code)
		}
		if got := out.String(); got != "spmdctl 0.1.0-dev\n" {
			t.Fatalf("unexpected version output: %q", got)
		}
	})

	t.Run("help", func(t *testing.T) {
		var out, errOut bytes.Buffer
		code := run([]string{"--help"}, &out, &errOut)
		if code != 0 {
			t.Fatalf("expected exit 0, got %d", code)
		}
		got := out.String()
		for _, want := range []string{"--sock", "SPANMD_SOCK", "ping", "state", "bounds", "action", "capture"} {
			if !strings.Contains(got, want) {
				t.Fatalf("help output missing %q: %q", want, got)
			}
		}
	})

	t.Run("invalid flag or missing command exits 2", func(t *testing.T) {
		for _, args := range [][]string{
			{"--bogus"},
			{"--sock"},
			{"--sock="},
			{},
			{"bogus-cmd"},
			{"ping", "extra"},
			{"state", "extra"},
			{"bounds", "a", "b"},
			{"action"},
			{"capture"},
		} {
			var out, errOut bytes.Buffer
			if code := run(args, &out, &errOut); code != 2 {
				t.Fatalf("args %v: expected exit 2, got %d", args, code)
			}
			if errOut.Len() == 0 {
				t.Fatalf("args %v: expected stderr error output", args)
			}
		}
	})
}

func TestSpmdctlEndToEnd(t *testing.T) {
	tmp := t.TempDir()
	endpoint := filepath.Join(tmp, "spmdctl-e2e.sock")

	pngBuf := func() []byte {
		img := image.NewRGBA(image.Rect(0, 0, 20, 12))
		for y := 0; y < 12; y++ {
			for x := 0; x < 20; x++ {
				img.SetRGBA(x, y, color.RGBA{R: 32, G: 178, B: 170, A: 255})
			}
		}
		var b bytes.Buffer
		if err := png.Encode(&b, img); err != nil {
			t.Fatalf("png.Encode: %v", err)
		}
		return b.Bytes()
	}()

	reg := automation.NewRegistry()
	filePath := "/workspace/notes.md"
	reg.UpdateState(func(s *automation.AppStateSnapshot) {
		s.WindowTitle = "notes.md [Read] - SpanMD"
		s.ActiveFile = &filePath
		s.LineEnding = "CRLF"
		s.EditorMode = "read"
		s.BlockCount = 4
		s.OpenTabs = []string{filePath}
		s.OutlineCount = 2
	})
	reg.BeginFrame()
	reg.RecordBounds(automation.SemanticEditorCanvas, "document", automation.LogicalBounds{
		X: 10, Y: 20, Width: 640, Height: 480,
	})
	reg.RecordBounds(automation.SemanticStatusbarRoot, "status", automation.LogicalBounds{
		X: 0, Y: 700, Width: 640, Height: 24,
	})
	reg.CommitFrame()
	reg.SetActionDispatcher(func(_ context.Context, action string) (any, error) {
		if action == automation.ActionWindowForceRepaint {
			seq := reg.CommitFrame()
			return map[string]any{"dispatched": action, "frame_seq": seq, "settled": true}, nil
		}
		return nil, fmt.Errorf("unsupported: %s", action)
	})

	bridge, err := automation.StartBridge(automation.BridgeConfig{
		Endpoint: endpoint,
		Registry: reg,
		CaptureFunc: func(context.Context) (*automation.CapturePayload, error) {
			return &automation.CapturePayload{PNG: pngBuf, Width: 20, Height: 12}, nil
		},
	})
	if err != nil {
		t.Fatalf("StartBridge: %v", err)
	}
	defer func() { _ = bridge.Close() }()

	// 1. Missing socket endpoint exits 1 cleanly.
	{
		var out, errOut bytes.Buffer
		code := runWithEnv([]string{"state"}, func(string) string { return "" }, &out, &errOut)
		if code != 1 || !strings.Contains(errOut.String(), "SPANMD_SOCK") {
			t.Fatalf("expected exit 1 with SPANMD_SOCK hint, got code=%d stderr=%q", code, errOut.String())
		}
	}

	// 2. ping via SPANMD_SOCK env fallback.
	{
		var out, errOut bytes.Buffer
		code := runWithEnv([]string{"ping"}, func(k string) string {
			if k == automation.EnvAutomationSock {
				return endpoint
			}
			return ""
		}, &out, &errOut)
		if code != 0 {
			t.Fatalf("ping env fallback failed code=%d stderr=%s", code, errOut.String())
		}
		if !strings.Contains(out.String(), `"pong": true`) {
			t.Fatalf("unexpected ping output: %s", out.String())
		}
	}

	// 3. state (--sock before subcommand) returns 23-key JSON.
	{
		var out, errOut bytes.Buffer
		code := runWithEnv([]string{"--sock", endpoint, "state"}, nil, &out, &errOut)
		if code != 0 {
			t.Fatalf("state failed code=%d stderr=%s", code, errOut.String())
		}
		var m map[string]any
		if err := json.Unmarshal(out.Bytes(), &m); err != nil {
			t.Fatalf("decode state JSON: %v", err)
		}
		if len(m) != 23 || m["line_ending"] != "CRLF" || m["window_title"] != "notes.md [Read] - SpanMD" {
			t.Fatalf("unexpected state map (%d keys): %v", len(m), m)
		}
	}

	// 4. bounds list + single bounds (--sock after subcommand and --sock= forms).
	{
		var out, errOut bytes.Buffer
		code := runWithEnv([]string{"bounds", "--sock=" + endpoint}, nil, &out, &errOut)
		if code != 0 {
			t.Fatalf("bounds list failed: code=%d stderr=%s", code, errOut.String())
		}
		var recs []automation.ElementRecord
		if err := json.Unmarshal(out.Bytes(), &recs); err != nil || len(recs) != 2 {
			t.Fatalf("unexpected bounds list: err=%v out=%s", err, out.String())
		}

		out.Reset()
		errOut.Reset()
		code = runWithEnv([]string{"bounds", "editor.canvas", "--sock", endpoint}, nil, &out, &errOut)
		if code != 0 {
			t.Fatalf("bounds editor.canvas failed: code=%d stderr=%s", code, errOut.String())
		}
		var rec automation.ElementRecord
		if err := json.Unmarshal(out.Bytes(), &rec); err != nil || rec.Bounds.Width != 640 {
			t.Fatalf("unexpected single bounds: err=%v rec=%+v", err, rec)
		}
	}

	// 5. bounds missing.id returns exit 1 and names missing.id.
	{
		var out, errOut bytes.Buffer
		code := runWithEnv([]string{"--sock", endpoint, "bounds", "missing.id"}, nil, &out, &errOut)
		if code != 1 || !strings.Contains(errOut.String(), "missing.id") {
			t.Fatalf("expected exit 1 with missing.id, got code=%d stderr=%q", code, errOut.String())
		}
	}

	// 6. action window.force_repaint + unsupported action.
	{
		var out, errOut bytes.Buffer
		code := runWithEnv([]string{"--sock", endpoint, "action", "window.force_repaint"}, nil, &out, &errOut)
		if code != 0 || !strings.Contains(out.String(), `"frame_seq": 2`) {
			t.Fatalf("action force_repaint failed: code=%d out=%s err=%s", code, out.String(), errOut.String())
		}

		out.Reset()
		errOut.Reset()
		code = runWithEnv([]string{"--sock", endpoint, "action", "nope"}, nil, &out, &errOut)
		if code != 1 || !strings.Contains(errOut.String(), "nope") {
			t.Fatalf("expected unsupported action failure, got code=%d stderr=%q", code, errOut.String())
		}
	}

	// 7. capture writes valid PNG bytes on disk and emits JSON metadata.
	{
		outPNG := filepath.Join(tmp, "nested", "shot.png")
		var out, errOut bytes.Buffer
		code := runWithEnv([]string{"capture", outPNG, "--sock", endpoint}, nil, &out, &errOut)
		if code != 0 {
			t.Fatalf("capture failed: code=%d stderr=%s", code, errOut.String())
		}
		diskBytes, err := os.ReadFile(outPNG)
		if err != nil {
			t.Fatalf("read captured PNG: %v", err)
		}
		if !automation.HasPNGSignature(diskBytes) || !bytes.Equal(diskBytes, pngBuf) {
			t.Fatalf("captured PNG bytes mismatch len=%d", len(diskBytes))
		}
		if !strings.Contains(out.String(), `"width": 20`) || !strings.Contains(out.String(), `"height": 12`) {
			t.Fatalf("unexpected capture summary JSON: %s", out.String())
		}
	}
}
