package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime/debug"
	"strings"
	"testing"

	spanfs "spanmd/internal/fs"
)

func TestP0_05_InstallCrashLogRecordsFatalPanic(t *testing.T) {
	if os.Getenv("SPANMD_TEST_CRASH_SUBPROCESS") == "1" {
		_, err := installCrashLog()
		if err != nil {
			os.Exit(2)
		}
		panic("synthetic fatal crash P0-05")
	}

	cacheRoot := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", cacheRoot)
	t.Setenv("HOME", cacheRoot)
	cmd := exec.Command(os.Args[0], "-test.run=^TestP0_05_InstallCrashLogRecordsFatalPanic$")
	cmd.Env = append(os.Environ(),
		"SPANMD_TEST_CRASH_SUBPROCESS=1",
		"XDG_CACHE_HOME="+cacheRoot,
		"HOME="+cacheRoot,
	)
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatalf("expected crash subprocess to exit non-zero, output=%s", out)
	}

	crashDir := spanfs.CrashLogDir("spanmd")
	entries, readErr := os.ReadDir(crashDir)
	if readErr != nil {
		t.Fatalf("read crashDir %s: %v", crashDir, readErr)
	}
	found := false
	for _, de := range entries {
		if !strings.HasPrefix(de.Name(), "crash-") || !strings.HasSuffix(de.Name(), ".log") {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(crashDir, de.Name()))
		if err != nil {
			t.Fatalf("read crash log: %v", err)
		}
		if strings.Contains(string(raw), "synthetic fatal crash P0-05") {
			found = true
		}
	}
	if !found {
		t.Fatalf("no crash log in %s contained panic marker; entries=%v", crashDir, entries)
	}

	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	h, err := installCrashLog()
	if err != nil {
		t.Fatalf("installCrashLog clean check: %v", err)
	}
	_ = debug.SetCrashOutput(nil, debug.CrashOptions{})
	if err := h.Close(); err != nil {
		t.Fatalf("close clean handle: %v", err)
	}
}
