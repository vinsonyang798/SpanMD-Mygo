package automation

import (
	"context"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestBatch7_PR07_2_BareEndpointCrossDirAndWindowsPipe(t *testing.T) {
	tmp := t.TempDir()
	dirA := filepath.Join(tmp, "dirA")
	dirB := filepath.Join(tmp, "dirB")
	if err := os.MkdirAll(dirA, 0o755); err != nil {
		t.Fatalf("mkdir dirA: %v", err)
	}
	if err := os.MkdirAll(dirB, 0o755); err != nil {
		t.Fatalf("mkdir dirB: %v", err)
	}

	bareName := fmt.Sprintf("spanmd-b7-%d.sock", os.Getpid())
	mygoDerived := DeriveMyGoSocketPath(bareName)
	if !filepath.IsAbs(mygoDerived) {
		t.Fatalf("DeriveMyGoSocketPath(%q) = %q is relative (CWD-sensitive); want absolute normalized path", bareName, mygoDerived)
	}

	t.Chdir(dirA)
	bridge, err := StartBridge(BridgeConfig{Endpoint: bareName})
	if err != nil {
		t.Fatalf("StartBridge(%q) in dirA: %v", bareName, err)
	}
	defer func() { _ = bridge.Close() }()

	if _, err := os.Stat(filepath.Join(dirA, bareName)); err == nil {
		t.Fatalf("bare endpoint %q bound CWD-relative inside dirA instead of normalized temp directory", bareName)
	}

	t.Chdir(dirB)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	resp, err := SendRequest(ctx, bareName, Request{Cmd: CmdPing})
	if err != nil {
		t.Fatalf("SendRequest(%q) from dirB failed: %v", bareName, err)
	}
	if resp.Status != StatusOK {
		t.Fatalf("SendRequest ping status = %q (%s), want ok", resp.Status, resp.Message)
	}

	boundPath := bridge.Endpoint()
	if err := bridge.Close(); err != nil {
		t.Fatalf("bridge.Close: %v", err)
	}
	if boundPath != "" && filepath.IsAbs(boundPath) {
		if _, err := os.Stat(boundPath); err == nil {
			t.Fatalf("expected closed socket %q to be unlinked", boundPath)
		}
	}

	t.Run("OSNormalizationTable", func(t *testing.T) {
		if got := defaultSocketEndpointForOS("windows", `C:\Users\u\AppData\Local\Temp`, "", 4242); got != `\\.\pipe\spanmd-4242` {
			t.Fatalf("windows DefaultSocketEndpoint = %q, want %q", got, `\\.\pipe\spanmd-4242`)
		}
		if got := defaultSocketEndpointForOS("linux", "/tmp", "/run/user/1000/", 4242); got != "/run/user/1000/spanmd-4242.sock" {
			t.Fatalf("linux DefaultSocketEndpoint = %q", got)
		}
		cases := []struct {
			goos     string
			tempDir  string
			endpoint string
			wantNet  string
			wantAddr string
			wantFS   bool
		}{
			{"windows", `C:\Temp`, "spanmd-99", "pipe", `\\.\pipe\spanmd-99`, false},
			{"windows", `C:\Temp`, `\\.\pipe\custom-1`, "pipe", `\\.\pipe\custom-1`, false},
			{"windows", `C:\Temp`, `//./pipe/custom-2`, "pipe", `\\.\pipe\custom-2`, false},
			{"windows", `C:\Temp`, "tcp:127.0.0.1:7777", "tcp", "127.0.0.1:7777", false},
			{"windows", `C:\Temp`, `C:\Temp\a.sock`, "unix", `C:\Temp\a.sock`, true},
			{"linux", "/tmp/x", "spanmd-99", "unix", "/tmp/x/spanmd-99", true},
			{"linux", "/tmp/x", "@spanmd-abstract", "unix", "@spanmd-abstract", false},
			{"linux", "/tmp/x", "tcp:127.0.0.1:7777", "tcp", "127.0.0.1:7777", false},
		}
		for _, tc := range cases {
			netw, addr, isFS, err := normalizeEndpointForOS(tc.goos, tc.tempDir, tc.endpoint)
			if err != nil {
				t.Fatalf("%s normalize(%q) unexpected err: %v", tc.goos, tc.endpoint, err)
			}
			if netw != tc.wantNet || addr != tc.wantAddr || isFS != tc.wantFS {
				t.Fatalf("%s normalize(%q) = (%q, %q, %v), want (%q, %q, %v)",
					tc.goos, tc.endpoint, netw, addr, isFS, tc.wantNet, tc.wantAddr, tc.wantFS)
			}
		}
		if d := deriveMyGoSocketPathForOS("windows", `C:\Temp`, `spanmd-99`); !strings.HasPrefix(d, `C:\Temp`) || !strings.HasSuffix(d, ".sock") {
			t.Fatalf("unexpected windows deriveMyGoSocketPathForOS(bare pipe): %q", d)
		}
	})
}

func extractHeredocScriptBatch7(t *testing.T, scriptPath, marker string) string {
	t.Helper()
	raw, err := os.ReadFile(scriptPath)
	if err != nil {
		t.Fatalf("read %s: %v", scriptPath, err)
	}
	text := string(raw)
	start := strings.Index(text, marker)
	if start < 0 {
		t.Fatalf("marker %q not found in %s", marker, scriptPath)
	}
	bodyStart := start + len(marker)
	end := strings.Index(text[bodyStart:], "\nPY\n")
	if end < 0 {
		t.Fatalf("unterminated heredoc after %q in %s", marker, scriptPath)
	}
	outPath := filepath.Join(t.TempDir(), "extracted.py")
	if err := os.WriteFile(outPath, []byte(text[bodyStart:bodyStart+end]), 0o600); err != nil {
		t.Fatalf("write extracted python script: %v", err)
	}
	return outPath
}

func fillRectNRGBA(img *image.NRGBA, x0, y0, x1, y1 int, c color.NRGBA) {
	b := img.Bounds()
	x0 = max(b.Min.X, x0)
	y0 = max(b.Min.Y, y0)
	x1 = min(b.Max.X, x1)
	y1 = min(b.Max.Y, y1)
	for y := y0; y < y1; y++ {
		for x := x0; x < x1; x++ {
			img.SetNRGBA(x, y, c)
		}
	}
}

func writePNGNRGBA(t *testing.T, path string, img *image.NRGBA) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatalf("create %s: %v", path, err)
	}
	if err := png.Encode(f, img); err != nil {
		_ = f.Close()
		t.Fatalf("encode %s: %v", path, err)
	}
	if err := f.Close(); err != nil {
		t.Fatalf("close %s: %v", path, err)
	}
}

func newDarkCanvas(w, h int) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	fillRectNRGBA(img, 0, 0, w, h, color.NRGBA{R: 13, G: 17, B: 23, A: 255})
	return img
}

func TestBatch7_PR13_1_VerifyIMEPopupCatchesUpwardMisalignment(t *testing.T) {
	pyPath := extractHeredocScriptBatch7(
		t,
		filepath.Join("..", "..", "scripts", "verify-ime-dpi-hyprland.sh"),
		"cat > \"${TMPDIR_E2E}/verify_ime_popup.py\" <<'PY'\n",
	)
	tmp := t.TempDir()
	caretColor := color.NRGBA{R: 80, G: 180, B: 255, A: 255}
	popupBg := color.NRGBA{R: 2, G: 2, B: 2, A: 255}
	popupBorder := color.NRGBA{R: 96, G: 96, B: 96, A: 255}
	preeditGlyph := color.NRGBA{R: 220, G: 228, B: 238, A: 255}

	runCheck := func(t *testing.T, beforePath, duringPath, scale, rx, ry, rw, rh, label string) (string, error) {
		t.Helper()
		cmd := exec.Command("python3", pyPath, beforePath, duringPath, scale, rx, ry, rw, rh, label)
		out, err := cmd.CombinedOutput()
		return string(out), err
	}

	t.Run("UpwardShift15DIPFails", func(t *testing.T) {
		before := newDarkCanvas(1440, 900)
		fillRectNRGBA(before, 400, 350, 402, 370, caretColor)
		during := newDarkCanvas(1440, 900)
		// Caret at y=350..370 (ry+rh = 370); popup shifted upward by -15 DIP -> y=355..392.
		fillRectNRGBA(during, 400, 355, 760, 393, popupBorder)
		fillRectNRGBA(during, 401, 356, 759, 392, popupBg)

		bPath := filepath.Join(tmp, "up_before.png")
		dPath := filepath.Join(tmp, "up_during.png")
		writePNGNRGBA(t, bPath, before)
		writePNGNRGBA(t, dPath, during)

		out, err := runCheck(t, bPath, dPath, "1.0", "400", "350", "2", "20", "SyntheticUpward15DIP")
		if err == nil {
			t.Fatalf("expected upward -15 DIP misaligned popup to FAIL verify_ime_popup.py, but it passed:\n%s", out)
		}
	})

	t.Run("Aligned1xWithPreeditGlyphsAndUnderlinePasses", func(t *testing.T) {
		before := newDarkCanvas(1440, 900)
		fillRectNRGBA(before, 400, 350, 402, 370, caretColor)
		during := newDarkCanvas(1440, 900)
		// Sparse inline preedit glyph strokes at y=356..364 + 1px underline at y=368.
		for gx := 402; gx < 560; gx += 12 {
			fillRectNRGBA(during, gx, 356, gx+5, 364, preeditGlyph)
		}
		fillRectNRGBA(during, 400, 368, 560, 369, preeditGlyph)
		// Aligned popup directly at ry+rh = 370..407.
		fillRectNRGBA(during, 400, 370, 780, 408, popupBorder)
		fillRectNRGBA(during, 401, 371, 779, 407, popupBg)

		bPath := filepath.Join(tmp, "ok1x_before.png")
		dPath := filepath.Join(tmp, "ok1x_during.png")
		writePNGNRGBA(t, bPath, before)
		writePNGNRGBA(t, dPath, during)

		out, err := runCheck(t, bPath, dPath, "1.0", "400", "350", "2", "20", "SyntheticAligned1x")
		if err != nil {
			t.Fatalf("expected aligned 1.0x popup with inline preedit to PASS, got err=%v:\n%s", err, out)
		}
	})

	t.Run("Aligned15xTouchingUnderlinePasses", func(t *testing.T) {
		before := newDarkCanvas(1800, 1080)
		fillRectNRGBA(before, 600, 525, 603, 555, caretColor)
		during := newDarkCanvas(1800, 1080)
		// Under 1.5x, preedit underline sits at y=553..554 touching popup top at y=555 (370*1.5).
		fillRectNRGBA(during, 600, 553, 750, 555, preeditGlyph)
		fillRectNRGBA(during, 600, 555, 1240, 612, popupBorder)
		fillRectNRGBA(during, 602, 557, 1238, 610, popupBg)

		bPath := filepath.Join(tmp, "ok15x_before.png")
		dPath := filepath.Join(tmp, "ok15x_during.png")
		writePNGNRGBA(t, bPath, before)
		writePNGNRGBA(t, dPath, during)

		out, err := runCheck(t, bPath, dPath, "1.5", "400", "350", "2", "20", "SyntheticAligned15x")
		if err != nil {
			t.Fatalf("expected aligned 1.5x popup with touching underline to PASS, got err=%v:\n%s", err, out)
		}
	})
}

func TestBatch7_PR13_2_LivePreviewCommitGateRejectsStaleSourceBytes(t *testing.T) {
	scriptPath := filepath.Join("..", "..", "scripts", "verify-ime-dpi-hyprland.sh")
	raw, err := os.ReadFile(scriptPath)
	if err != nil {
		t.Fatalf("read %s: %v", scriptPath, err)
	}
	if strings.Contains(string(raw), `tail -n 2 "${DOC_PATH}" | grep -q "你好"`) {
		t.Fatalf("scripts/verify-ime-dpi-hyprland.sh still uses weak `tail -n 2 | grep -q \"你好\"` check")
	}

	pyPath := extractHeredocScriptBatch7(
		t,
		scriptPath,
		"cat > \"${TMPDIR_E2E}/verify_lp_commit.py\" <<'PY'\n",
	)
	tmp := t.TempDir()
	beforePath := filepath.Join(tmp, "before.md")
	afterPath := filepath.Join(tmp, "after.md")

	beforeDoc := "# Title\n\nTarget line: 你好\n"
	if err := os.WriteFile(beforePath, []byte(beforeDoc), 0o644); err != nil {
		t.Fatal(err)
	}

	// Case 1: zero LivePreview commit (identical stale Step 5 bytes) MUST fail.
	if err := os.WriteFile(afterPath, []byte(beforeDoc), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("python3", pyPath, beforePath, afterPath).CombinedOutput(); err == nil {
		t.Fatalf("expected stale unchanged bytes to FAIL LivePreview commit gate, output:\n%s", string(out))
	}

	// Case 2: CRLF regression MUST fail even with new CJK text.
	crlfDoc := "# Title\r\n\r\nTarget line: 你好中文\r\n"
	if err := os.WriteFile(afterPath, []byte(crlfDoc), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("python3", pyPath, beforePath, afterPath).CombinedOutput(); err == nil {
		t.Fatalf("expected CRLF document to FAIL LivePreview commit gate, output:\n%s", string(out))
	}

	// Case 3: real LivePreview CJK commit appending new ideographs with LF MUST pass.
	committedDoc := "# Title\n\nTarget line: 你好中文测试\n"
	if err := os.WriteFile(afterPath, []byte(committedDoc), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("python3", pyPath, beforePath, afterPath).CombinedOutput(); err != nil {
		t.Fatalf("expected real LivePreview CJK commit to PASS, got err=%v:\n%s", err, string(out))
	}
}
