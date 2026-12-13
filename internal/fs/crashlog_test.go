package fs

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestP0_05_OpenCrashLogCreatesPrunesAndCleansEmpty(t *testing.T) {
	dir := t.TempDir()

	base := time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)
	for i := 0; i < 12; i++ {
		p := filepath.Join(dir, fmt.Sprintf("crash-%02d.log", i))
		if err := os.WriteFile(p, []byte("panic trace"), 0o600); err != nil {
			t.Fatalf("seed non-empty log: %v", err)
		}
		ts := base.Add(time.Duration(i) * time.Minute)
		if err := os.Chtimes(p, ts, ts); err != nil {
			t.Fatalf("chtimes: %v", err)
		}
	}
	emptyOld := filepath.Join(dir, "crash-empty.log")
	if err := os.WriteFile(emptyOld, nil, 0o600); err != nil {
		t.Fatalf("seed empty log: %v", err)
	}

	h, err := openCrashLogInDir(dir, base.Add(20*time.Minute))
	if err != nil {
		t.Fatalf("openCrashLogInDir: %v", err)
	}
	if _, statErr := os.Stat(emptyOld); !os.IsNotExist(statErr) {
		t.Fatalf("stale 0-byte crash log %s should be pruned, statErr=%v", emptyOld, statErr)
	}
	if _, statErr := os.Stat(h.Path); statErr != nil {
		t.Fatalf("new crash log missing: %v", statErr)
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	if len(entries) != maxRetainedCrashLogs {
		t.Fatalf("retained crash logs = %d, want %d", len(entries), maxRetainedCrashLogs)
	}

	if err := h.Close(); err != nil {
		t.Fatalf("Close empty handle: %v", err)
	}
	if _, statErr := os.Stat(h.Path); !os.IsNotExist(statErr) {
		t.Fatalf("empty crash log %s should be removed on clean Close(), statErr=%v", h.Path, statErr)
	}

	h2, err := openCrashLogInDir(dir, base.Add(25*time.Minute))
	if err != nil {
		t.Fatalf("openCrashLogInDir h2: %v", err)
	}
	if _, err := h2.File().WriteString("fatal runtime crash\n"); err != nil {
		t.Fatalf("write h2: %v", err)
	}
	if err := h2.Close(); err != nil {
		t.Fatalf("Close non-empty h2: %v", err)
	}
	if info, statErr := os.Stat(h2.Path); statErr != nil || info.Size() == 0 {
		t.Fatalf("non-empty crash log must be preserved, statErr=%v", statErr)
	}
}

func TestConfigDir_ReturnsAppSubdir(t *testing.T) {
	dir := ConfigDir("spanmd")
	if dir == "" {
		t.Fatalf("ConfigDir returned empty string")
	}
	if filepath.Base(dir) != "spanmd" {
		t.Fatalf("ConfigDir(spanmd) = %q, want base spanmd", dir)
	}
	if def := ConfigDir("  "); filepath.Base(def) != "spanmd" {
		t.Fatalf("ConfigDir(blank) = %q, want base spanmd", def)
	}
}
