package fs

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func BenchmarkListDir(b *testing.B) {
	root := b.TempDir()

	// Create 2,000 visible Markdown files across 20 directories (100 files each).
	for d := 0; d < 20; d++ {
		dir := filepath.Join(root, fmt.Sprintf("section_%02d", d))
		if err := os.MkdirAll(dir, 0o755); err != nil {
			b.Fatal(err)
		}
		for f := 0; f < 100; f++ {
			if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("doc_%03d.md", f)), []byte("# Doc\n"), 0o644); err != nil {
				b.Fatal(err)
			}
		}
	}

	// Create 10,000 ignored files inside node_modules and .git that must never be entered or stat'd.
	for i := 0; i < 100; i++ {
		nmDir := filepath.Join(root, "node_modules", fmt.Sprintf("pkg_%03d", i))
		if err := os.MkdirAll(nmDir, 0o755); err != nil {
			b.Fatal(err)
		}
		for j := 0; j < 90; j++ {
			if err := os.WriteFile(filepath.Join(nmDir, fmt.Sprintf("f_%02d.js", j)), []byte("x"), 0o644); err != nil {
				b.Fatal(err)
			}
		}
	}
	gitDir := filepath.Join(root, ".git", "objects")
	if err := os.MkdirAll(gitDir, 0o755); err != nil {
		b.Fatal(err)
	}
	for i := 0; i < 1000; i++ {
		if err := os.WriteFile(filepath.Join(gitDir, fmt.Sprintf("obj_%04d", i)), []byte("o"), 0o644); err != nil {
			b.Fatal(err)
		}
	}

	var ignoredOpens atomic.Int64
	fsys := &LocalFs{
		PollInterval: DefaultPollInterval,
		dirOpenHook: func(dir string) {
			base := filepath.Base(dir)
			if base == "node_modules" || base == ".git" || strings.HasPrefix(base, "pkg_") || base == "objects" {
				ignoredOpens.Add(1)
			}
		},
	}

	ctx := context.Background()
	opts := DefaultListDirOptions()

	// Warm check that visible count == 2020 and zero ignored entries appear.
	checkEntries, err := fsys.ListDir(ctx, root, opts)
	if err != nil {
		b.Fatal(err)
	}
	visible := countBenchEntries(checkEntries)
	if visible != 2020 {
		b.Fatalf("expected 2020 visible entries, got %d", visible)
	}
	if ignoredOpens.Load() != 0 {
		b.Fatalf("ListDir entered %d ignored directories", ignoredOpens.Load())
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		entries, err := fsys.ListDir(ctx, root, opts)
		if err != nil {
			b.Fatal(err)
		}
		if len(entries) != 20 {
			b.Fatalf("unexpected top dir count %d", len(entries))
		}
	}
	b.StopTimer()
	if ignoredOpens.Load() != 0 {
		b.Fatalf("ListDir entered %d ignored directories during benchmark", ignoredOpens.Load())
	}
}

func countBenchEntries(entries []DirEntry) int {
	n := 0
	for _, e := range entries {
		n += 1 + countBenchEntries(e.Children)
	}
	return n
}

func BenchmarkReadWrite200KB(b *testing.B) {
	tmp := b.TempDir()
	docPath := filepath.Join(tmp, "large_mixed.md")

	var sb strings.Builder
	sb.Grow(220 * 1024)
	chunk := "# SpanMD 性能基准测试\r\n\nMixed endings with CJK and inline math $E=mc^2$.\r\n"
	for sb.Len() < 200*1024 {
		sb.WriteString(chunk)
	}
	payload := sb.String()
	if err := os.WriteFile(docPath, []byte(payload), 0o644); err != nil {
		b.Fatal(err)
	}

	ctx := context.Background()
	fsys := NewDefaultFs()

	b.Run("ReadDocument200KB", func(b *testing.B) {
		b.SetBytes(int64(len(payload)))
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			got, ending, _, err := fsys.ReadDocument(ctx, docPath)
			if err != nil {
				b.Fatal(err)
			}
			if ending != LineEndingMixed || len(got) != len(payload) {
				b.Fatalf("unexpected readback len=%d ending=%q", len(got), ending)
			}
		}
	})

	b.Run("WriteDocument200KB", func(b *testing.B) {
		b.SetBytes(int64(len(payload)))
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			if err := fsys.WriteDocument(ctx, docPath, payload, LineEndingMixed); err != nil {
				b.Fatal(err)
			}
		}
	})
}
