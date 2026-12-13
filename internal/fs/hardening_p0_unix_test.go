//go:build unix

package fs

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestP0_01_ReadDocumentRejectsFIFOWithoutBlocking(t *testing.T) {
	dir := t.TempDir()
	fifoPath := filepath.Join(dir, "pipe.md")
	if err := syscall.Mkfifo(fifoPath, 0o600); err != nil {
		t.Fatalf("mkfifo: %v", err)
	}

	fsys := NewLocalFs()
	type readResult struct {
		err error
	}
	done := make(chan readResult, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_, _, _, err := fsys.ReadDocument(ctx, fifoPath)
		done <- readResult{err: err}
	}()

	select {
	case res := <-done:
		if !errors.Is(res.err, ErrNonRegularFile) {
			t.Fatalf("ReadDocument on FIFO got err=%v, want ErrNonRegularFile", res.err)
		}
	case <-time.After(500 * time.Millisecond):
		t.Fatal("ReadDocument blocked on FIFO instead of returning ErrNonRegularFile")
	}

	if _, err := fsys.ReadBytes(context.Background(), fifoPath); !errors.Is(err, ErrNonRegularFile) {
		t.Fatalf("ReadBytes on FIFO got err=%v, want ErrNonRegularFile", err)
	}
}

func TestP0_01_ReadRegularFileBoundedRejectsOversize(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "big.md")
	if err := os.WriteFile(p, []byte(strings.Repeat("x", 128)), 0o644); err != nil {
		t.Fatalf("writeFile: %v", err)
	}
	if _, err := readRegularFileBounded(p, 64); !errors.Is(err, ErrFileTooLarge) {
		t.Fatalf("readRegularFileBounded oversize err=%v, want ErrFileTooLarge", err)
	}
	data, err := readRegularFileBounded(p, 128)
	if err != nil || len(data) != 128 {
		t.Fatalf("readRegularFileBounded exact fit len=%d err=%v", len(data), err)
	}
}

func TestP0_03_WriteDocumentPreservesHardLinkInode(t *testing.T) {
	dir := t.TempDir()
	a := filepath.Join(dir, "a.md")
	b := filepath.Join(dir, "b.md")
	if err := os.WriteFile(a, []byte("initial\n"), 0o644); err != nil {
		t.Fatalf("write a: %v", err)
	}
	if err := os.Link(a, b); err != nil {
		t.Fatalf("link b: %v", err)
	}

	single := filepath.Join(dir, "single.md")
	if err := os.WriteFile(single, []byte("solo\n"), 0o644); err != nil {
		t.Fatalf("write single: %v", err)
	}

	statABefore, err := os.Stat(a)
	if err != nil {
		t.Fatalf("stat a: %v", err)
	}
	statSingleBefore, err := os.Stat(single)
	if err != nil {
		t.Fatalf("stat single: %v", err)
	}

	fsys := NewLocalFs()
	ctx := context.Background()
	if err := fsys.WriteDocument(ctx, a, "updated\nline2", LineEndingCRLF); err != nil {
		t.Fatalf("WriteDocument hard-linked: %v", err)
	}
	if err := fsys.WriteDocument(ctx, single, "solo-updated\n", LineEndingLF); err != nil {
		t.Fatalf("WriteDocument single: %v", err)
	}

	statAAfter, err := os.Stat(a)
	if err != nil {
		t.Fatalf("stat a after: %v", err)
	}
	statBAfter, err := os.Stat(b)
	if err != nil {
		t.Fatalf("stat b after: %v", err)
	}
	if !os.SameFile(statABefore, statAAfter) || !os.SameFile(statAAfter, statBAfter) {
		t.Fatalf("hard-linked write replaced inode instead of updating in place")
	}
	gotB, err := os.ReadFile(b)
	if err != nil {
		t.Fatalf("read b: %v", err)
	}
	if string(gotB) != "updated\r\nline2" {
		t.Fatalf("hard-linked peer content=%q, want updated CRLF content", string(gotB))
	}

	statSingleAfter, err := os.Stat(single)
	if err != nil {
		t.Fatalf("stat single after: %v", err)
	}
	if os.SameFile(statSingleBefore, statSingleAfter) {
		t.Fatalf("single-link atomic write unexpectedly reused old inode instead of temp+rename")
	}
}

func TestP0_04_ListDirAndPollSurviveSpecialFilesAndWinSymlinkGodebug(t *testing.T) {
	goModBytes, err := os.ReadFile(filepath.Join("..", "..", "go.mod"))
	if err != nil {
		t.Fatalf("read go.mod: %v", err)
	}
	if !strings.Contains(string(goModBytes), "godebug winsymlink=0") {
		t.Fatalf("go.mod missing godebug winsymlink=0 directive")
	}

	dir := t.TempDir()
	docPath := filepath.Join(dir, "note.md")
	if err := os.WriteFile(docPath, []byte("# Note\n"), 0o644); err != nil {
		t.Fatalf("write note.md: %v", err)
	}
	fifoPath := filepath.Join(dir, "named.pipe")
	if err := syscall.Mkfifo(fifoPath, 0o600); err != nil {
		t.Fatalf("mkfifo: %v", err)
	}
	ln, err := net.Listen("unix", filepath.Join(dir, "ipc.sock"))
	if err != nil {
		t.Fatalf("listen unix: %v", err)
	}
	defer func() { _ = ln.Close() }()

	fsys := NewLocalFs()
	entries, err := fsys.ListDir(context.Background(), dir, DefaultListDirOptions())
	if err != nil {
		t.Fatalf("ListDir failed with special files: %v", err)
	}
	foundNote := false
	for _, e := range entries {
		if e.Name == "note.md" {
			foundNote = true
		}
	}
	if !foundNote {
		t.Fatalf("ListDir missing note.md in %+v", entries)
	}
	polled := captureDirStats(dir, DefaultMaxEntries)
	if _, ok := polled[docPath]; !ok {
		t.Fatalf("captureDirStats missing note.md")
	}
}

func TestP0_07_WatchClassifiesRenameAwayAsWatchRemoved(t *testing.T) {
	dir := t.TempDir()
	docPath := filepath.Join(dir, "note.md")
	renamedPath := filepath.Join(dir, "moved.md")
	if err := os.WriteFile(docPath, []byte("# Initial\n"), 0o644); err != nil {
		t.Fatalf("write note.md: %v", err)
	}

	fsys := NewLocalFs()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	events, stop, err := fsys.Watch(ctx, dir)
	if err != nil {
		t.Fatalf("Watch: %v", err)
	}
	defer stop()

	if err := os.Rename(docPath, renamedPath); err != nil {
		t.Fatalf("Rename: %v", err)
	}

	deadline := time.After(3 * time.Second)
	for {
		select {
		case ev, ok := <-events:
			if !ok {
				t.Fatal("watch channel closed before WatchRemoved observed")
			}
			if filepath.Clean(ev.Path) == filepath.Clean(docPath) && ev.Op == WatchRemoved {
				return
			}
		case <-deadline:
			t.Fatalf("timed out waiting for WatchRemoved on renamed file %s", docPath)
		}
	}
}
