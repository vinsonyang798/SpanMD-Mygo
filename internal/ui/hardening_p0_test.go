package ui

import (
	"bytes"
	"context"
	"encoding/binary"
	"hash/crc32"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
	"weak"

	"github.com/egoist/mygo/ui"
	"golang.org/x/image/riff"

	"spanmd/internal/automation"
	spanfs "spanmd/internal/fs"
	"spanmd/internal/render"
)

type lsbBitWriter struct {
	buf    []byte
	acc    uint64
	nBits  uint
}

func (w *lsbBitWriter) write(val uint32, n uint) {
	w.acc |= uint64(val) << w.nBits
	w.nBits += n
	for w.nBits >= 8 {
		w.buf = append(w.buf, byte(w.acc&0xff))
		w.acc >>= 8
		w.nBits -= 8
	}
}

func (w *lsbBitWriter) bytes() []byte {
	if w.nBits > 0 {
		w.buf = append(w.buf, byte(w.acc&0xff))
		w.acc = 0
		w.nBits = 0
	}
	return w.buf
}

func buildMinimalVP8LChunkBody1x1() []byte {
	var bw lsbBitWriter
	bw.write(0x2f, 8) // VP8L signature
	bw.write(0, 14)   // width - 1 = 0
	bw.write(0, 14)   // height - 1 = 0
	bw.write(0, 1)    // alpha is used = 0
	bw.write(0, 3)    // version = 0
	bw.write(0, 1)    // no transform
	bw.write(0, 1)    // no color cache
	bw.write(0, 1)    // no meta huffman
	// 5 single-symbol Huffman codes: G, R, B, A, Dist
	for _, sym := range []uint32{0xaa, 0x55, 0x22, 0xff, 0x00} {
		bw.write(1, 1)   // simple code
		bw.write(0, 1)   // 1 symbol
		bw.write(1, 1)   // 8-bit symbol
		bw.write(sym, 8) // symbol
	}
	return bw.bytes()
}

func wrapRIFFWebP(chunks ...struct {
	id   riff.FourCC
	body []byte
}) []byte {
	var body bytes.Buffer
	body.Write(fccWEBP[:])
	for _, c := range chunks {
		writeRIFFChunk(&body, c.id, c.body)
	}
	var out bytes.Buffer
	out.Write([]byte("RIFF"))
	var sz [4]byte
	binary.LittleEndian.PutUint32(sz[:], uint32(body.Len()))
	out.Write(sz[:])
	out.Write(body.Bytes())
	return out.Bytes()
}

func TestP0_02_PixelBombRejectedWithoutDecoding(t *testing.T) {
	// Valid 33-byte PNG signature + IHDR claiming 65536x65536
	var pngBomb bytes.Buffer
	pngBomb.Write([]byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'})
	var ihdr [13]byte
	binary.BigEndian.PutUint32(ihdr[0:4], 65536)
	binary.BigEndian.PutUint32(ihdr[4:8], 65536)
	ihdr[8] = 8
	ihdr[9] = 6
	var lenBuf [4]byte
	binary.BigEndian.PutUint32(lenBuf[:], 13)
	pngBomb.Write(lenBuf[:])
	pngBomb.Write([]byte("IHDR"))
	pngBomb.Write(ihdr[:])
	crc := crc32.ChecksumIEEE(append([]byte("IHDR"), ihdr[:]...))
	binary.BigEndian.PutUint32(lenBuf[:], crc)
	pngBomb.Write(lenBuf[:])

	if _, err := decodeBoundedBitmap(pngBomb.Bytes()); err == nil || !strings.Contains(err.Error(), "exceed") {
		t.Fatalf("PNG pixel bomb decodeBoundedBitmap err=%v, want dimension/pixel limit error", err)
	}

	var vp8x [10]byte
	vp8x[0] = 0x02 // animation flag
	writeLE24(vp8x[4:7], 32767)
	writeLE24(vp8x[7:10], 32767)
	webpBomb := wrapRIFFWebP(struct {
		id   riff.FourCC
		body []byte
	}{id: fccVP8X, body: vp8x[:]})
	if _, err := decodeBoundedBitmap(webpBomb); err == nil || !strings.Contains(err.Error(), "exceed") {
		t.Fatalf("WebP pixel bomb decodeBoundedBitmap err=%v, want dimension/pixel limit error", err)
	}
}

func TestP0_02_StaticAndAnimatedWebPDecodeAndAssetExtWhitelist(t *testing.T) {
	vp8lBody := buildMinimalVP8LChunkBody1x1()
	staticWebP := wrapRIFFWebP(struct {
		id   riff.FourCC
		body []byte
	}{id: fccVP8L, body: vp8lBody})

	src, err := decodeBoundedBitmap(staticWebP)
	if err != nil {
		t.Fatalf("static WebP decode failed: %v", err)
	}
	w, h := ui.ImageSize(src)
	if w != 1 || h != 1 {
		t.Fatalf("static WebP size = %vx%v, want 1x1", w, h)
	}

	var vp8x [10]byte
	vp8x[0] = 0x02 // animation bit
	writeLE24(vp8x[4:7], 5)
	writeLE24(vp8x[7:10], 5) // 6x6 canvas
	var anim [6]byte
	var anmf bytes.Buffer
	var hdr [16]byte
	writeLE24(hdr[0:3], 1) // frameX = 2
	writeLE24(hdr[3:6], 1) // frameY = 2
	writeLE24(hdr[6:9], 0) // frameW = 1
	writeLE24(hdr[9:12], 0) // frameH = 1
	anmf.Write(hdr[:])
	writeRIFFChunk(&anmf, fccVP8L, vp8lBody)

	animWebP := wrapRIFFWebP(
		struct {
			id   riff.FourCC
			body []byte
		}{id: fccVP8X, body: vp8x[:]},
		struct {
			id   riff.FourCC
			body []byte
		}{id: riff.FourCC{'A', 'N', 'I', 'M'}, body: anim[:]},
		struct {
			id   riff.FourCC
			body []byte
		}{id: fccANMF, body: anmf.Bytes()},
	)

	animSrc, err := decodeBoundedBitmap(animWebP)
	if err != nil {
		t.Fatalf("animated WebP decode failed: %v", err)
	}
	aw, ah := ui.ImageSize(animSrc)
	if aw != 6 || ah != 6 {
		t.Fatalf("animated WebP canvas size = %vx%v, want 6x6", aw, ah)
	}

	if isWatchedAssetExt(".bmp") || isWatchedAssetExt(".ico") {
		t.Fatalf(".bmp and .ico should not be in isWatchedAssetExt fake whitelist")
	}
	if !isWatchedAssetExt(".webp") || !isWatchedAssetExt(".svg") {
		t.Fatalf(".webp and .svg should remain watched asset extensions")
	}
}

func TestP0_02_DataURIExceedingMaxCapRejected(t *testing.T) {
	huge := "data:image/png;base64," + strings.Repeat("A", int(MaxImageFileBytes)*4/3+2048)
	if _, err := decodeDataURIImage(huge, "#ffffff"); err == nil {
		t.Fatal("oversized data URI should be rejected before decoding")
	}
}

func TestP0_06_NewShellNilModelSafe(t *testing.T) {
	sh := NewShell(nil, nil)
	sh.Dispatch("mode.read")

	tt := ui.NewTesterWith(sh.Build, 640, 480, ui.TesterOptions{Dark: true})
	defer tt.Close()
	tt.Frame()
}

func TestP0_07_ExternalDeleteAndRenameMarksDirtyAndPreservesBuffer(t *testing.T) {
	dir := t.TempDir()
	notePath := filepath.Join(dir, "note.md")
	movedPath := filepath.Join(dir, "moved.md")
	original := "# Important Note\n\nKeep me safe.\n"
	if err := os.WriteFile(notePath, []byte(original), 0o644); err != nil {
		t.Fatalf("write note.md: %v", err)
	}

	svc, err := render.NewEngineService()
	if err != nil {
		t.Fatalf("NewEngineService: %v", err)
	}
	defer func() { _ = svc.Close() }()

	reg := automation.NewRegistry()
	model := NewWorkspaceModel(spanfs.NewDefaultFs(), svc, reg)
	drainMain := attachTesterMainQueue(model)
	defer func() {
		model.StopWatching()
		drainMain()
	}()

	ctx := context.Background()
	if err := model.OpenPath(ctx, dir); err != nil {
		t.Fatalf("OpenPath dir: %v", err)
	}

	if err := os.Rename(notePath, movedPath); err != nil {
		t.Fatalf("Rename note.md: %v", err)
	}

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		drainMain()
		snap := model.SyncSnapshot()
		if snap.Dirty && snap.LastError != nil && strings.Contains(*snap.LastError, "removed or renamed") {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}

	sess := model.ActiveSession()
	if sess == nil || !sess.Dirty || !sess.MissingOnDisk {
		t.Fatalf("expected active session Dirty=true and MissingOnDisk=true after external rename/delete")
	}
	if got := sess.SerializedString(); got != original {
		t.Fatalf("in-memory buffer altered: got %q want %q", got, original)
	}
	snap := model.SyncSnapshot()
	if snap.LastError == nil || !strings.Contains(*snap.LastError, "removed or renamed") {
		t.Fatalf("expected missing-on-disk error surfaced, got %v", snap.LastError)
	}

	if err := model.SaveCurrent(ctx); err != nil {
		t.Fatalf("SaveCurrent restore: %v", err)
	}
	restored, err := os.ReadFile(notePath)
	if err != nil || string(restored) != original {
		t.Fatalf("SaveCurrent did not restore file: content=%q err=%v", string(restored), err)
	}
	snap = model.SyncSnapshot()
	if snap.Dirty || snap.LastError != nil || sess.MissingOnDisk {
		t.Fatalf("after SaveCurrent restore expected clean non-error state, dirty=%v missing=%v err=%v", snap.Dirty, sess.MissingOnDisk, snap.LastError)
	}

	// Allow mygo.WatchFiles (Debounce 20ms / MaxDelay 100ms) to snapshot the recreated file before external removal.
	time.Sleep(150 * time.Millisecond)
	drainMain()

	if err := os.Remove(notePath); err != nil {
		t.Fatalf("Remove note.md: %v", err)
	}
	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		drainMain()
		snap = model.SyncSnapshot()
		if snap.Dirty && snap.LastError != nil && strings.Contains(*snap.LastError, "removed or renamed") {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	sess = model.ActiveSession()
	if sess == nil || !sess.Dirty || sess.SerializedString() != original {
		t.Fatalf("after os.Remove expected Dirty=true and preserved buffer, sess=%v", sess)
	}
}

func TestP0_07_ExternalParentDirRenameMarksDescendantTabDirty(t *testing.T) {
	dir := t.TempDir()
	subDir := filepath.Join(dir, "sub")
	renamedDir := filepath.Join(dir, "sub2")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatalf("mkdir sub: %v", err)
	}
	rootReadme := filepath.Join(dir, "README.md")
	if err := os.WriteFile(rootReadme, []byte("# Root\n"), 0o644); err != nil {
		t.Fatalf("write README: %v", err)
	}
	subNote := filepath.Join(subDir, "note.md")
	original := "# Nested\n\nStill in memory.\n"
	if err := os.WriteFile(subNote, []byte(original), 0o644); err != nil {
		t.Fatalf("write sub/note.md: %v", err)
	}

	svc, err := render.NewEngineService()
	if err != nil {
		t.Fatalf("NewEngineService: %v", err)
	}
	defer func() { _ = svc.Close() }()

	model := NewWorkspaceModel(spanfs.NewDefaultFs(), svc, automation.NewRegistry())
	drainMain := attachTesterMainQueue(model)
	defer func() {
		model.StopWatching()
		drainMain()
	}()

	ctx := context.Background()
	if err := model.OpenPath(ctx, dir); err != nil {
		t.Fatalf("OpenPath dir: %v", err)
	}
	if err := model.OpenPath(ctx, subNote); err != nil {
		t.Fatalf("OpenPath sub/note.md: %v", err)
	}

	if err := os.Rename(subDir, renamedDir); err != nil {
		t.Fatalf("Rename sub dir: %v", err)
	}

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		drainMain()
		snap := model.SyncSnapshot()
		if snap.Dirty && snap.LastError != nil && strings.Contains(*snap.LastError, "removed or renamed") {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}

	sess := model.ActiveSession()
	if sess == nil || !sess.Dirty || sess.SerializedString() != original {
		t.Fatalf("parent dir rename failed to mark descendant tab dirty/preserved")
	}
	snap := model.SyncSnapshot()
	if snap.LastError == nil || !strings.Contains(*snap.LastError, "removed or renamed") {
		t.Fatalf("expected missing-on-disk error surfaced, got %v", snap.LastError)
	}
}

func TestP2_02_CloseTabClearsCachedSessionAndMemory(t *testing.T) {
	dir := t.TempDir()
	bigPath := filepath.Join(dir, "big.md")
	otherPath := filepath.Join(dir, "other.md")
	bigContent := strings.Repeat("## Heading Section\n\nSome paragraph content for testing GC retention.\n\n", 16000)
	if err := os.WriteFile(bigPath, []byte(bigContent), 0o644); err != nil {
		t.Fatalf("write big.md: %v", err)
	}
	if err := os.WriteFile(otherPath, []byte("# Other\n"), 0o644); err != nil {
		t.Fatalf("write other.md: %v", err)
	}

	svc, err := render.NewEngineService()
	if err != nil {
		t.Fatalf("NewEngineService: %v", err)
	}
	defer func() { _ = svc.Close() }()

	model := NewWorkspaceModel(spanfs.NewDefaultFs(), svc, automation.NewRegistry())
	drainMain := attachTesterMainQueue(model)
	defer func() {
		model.StopWatching()
		drainMain()
	}()

	ctx := context.Background()
	if err := model.OpenPath(ctx, bigPath); err != nil {
		t.Fatalf("OpenPath big.md: %v", err)
	}
	bigSess := model.ActiveSession()
	if bigSess == nil {
		t.Fatal("expected active big.md session")
	}
	weakBig := weak.Make(bigSess)
	_ = model.PreviewBlockItems(bigSess, bigSess.NormalizedSource())
	model.SyncSnapshot()

	if err := model.OpenPath(ctx, otherPath); err != nil {
		t.Fatalf("OpenPath other.md: %v", err)
	}
	// OpenPath activates otherPath; big.md is at index 0.
	if !model.CloseTabIndex(0) {
		t.Fatal("CloseTabIndex(0) returned false")
	}
	drainMain()

	model.mu.Lock()
	cBlocks := model.cachedBlocksSess
	cContent := model.cachedContentSess
	cStr := model.cachedContentStr
	cItems := model.cachedBlocks
	model.mu.Unlock()
	if cBlocks == bigSess || len(cItems) > 0 && cBlocks == bigSess {
		t.Fatalf("cachedBlocksSess retained closed session")
	}
	if cContent == bigSess || cStr == bigContent {
		t.Fatalf("cachedContentSess/Str retained closed session")
	}
	bigSess = nil

	for i := 0; i < 4; i++ {
		runtime.GC()
		if weakBig.Value() == nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if weakBig.Value() != nil {
		t.Fatalf("closed DocumentSession leaked strong reference after CloseTabIndex + GC")
	}
}
