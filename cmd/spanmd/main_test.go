package main

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"

	"spanmd/internal/automation"
)

func TestRunVersionHelpAndFlags(t *testing.T) {
	t.Run("version", func(t *testing.T) {
		var out, errOut bytes.Buffer
		called := false
		code := runCLI([]string{"--version"}, nil, &out, &errOut, func(cliOptions) error {
			called = true
			return nil
		})
		if code != 0 || called {
			t.Fatalf("expected exit 0 without launcher, got code=%d called=%v", code, called)
		}
		if got := out.String(); got != "spanmd 0.1.0-dev\n" {
			t.Fatalf("unexpected version output: %q", got)
		}
	})

	t.Run("help", func(t *testing.T) {
		var out, errOut bytes.Buffer
		called := false
		code := runCLI([]string{"--help"}, nil, &out, &errOut, func(cliOptions) error {
			called = true
			return nil
		})
		if code != 0 || called {
			t.Fatalf("expected exit 0 without launcher, got code=%d called=%v", code, called)
		}
		got := out.String()
		if !strings.Contains(got, "--automation-sock") || !strings.Contains(got, "[file-or-dir]") {
			t.Fatalf("help output missing expected options: %q", got)
		}
	})

	t.Run("invalid flags exit 2", func(t *testing.T) {
		for _, args := range [][]string{
			{"--unknown-flag"},
			{"--automation-sock"},
			{"--automation-sock="},
		} {
			var out, errOut bytes.Buffer
			code := runCLI(args, nil, &out, &errOut, func(cliOptions) error { return nil })
			if code != 2 || errOut.Len() == 0 {
				t.Fatalf("args %v: expected exit 2 + stderr, got code=%d stderr=%q", args, code, errOut.String())
			}
		}
	})

	t.Run("parses automation sock forms and positional file target", func(t *testing.T) {
		var out, errOut bytes.Buffer
		var got cliOptions
		code := runCLI(
			[]string{"--automation-sock", "/tmp/a.sock", "/workspace/README.md"},
			nil,
			&out,
			&errOut,
			func(o cliOptions) error {
				got = o
				return nil
			},
		)
		if code != 0 || got.automationSock != "/tmp/a.sock" || got.targetPath != "/workspace/README.md" {
			t.Fatalf("unexpected space-form parse: code=%d got=%+v", code, got)
		}

		code = runCLI(
			[]string{"--automation-sock=/tmp/b.sock", "notes.md"},
			nil,
			&out,
			&errOut,
			func(o cliOptions) error {
				got = o
				return nil
			},
		)
		if code != 0 || got.automationSock != "/tmp/b.sock" || got.targetPath != "notes.md" {
			t.Fatalf("unexpected eq-form parse: code=%d got=%+v", code, got)
		}

		code = runCLI(
			[]string{"folder"},
			func(k string) string {
				if k == automation.EnvAutomationSock {
					return "/tmp/env.sock"
				}
				return ""
			},
			&out,
			&errOut,
			func(o cliOptions) error {
				got = o
				return nil
			},
		)
		if code != 0 || got.automationSock != "/tmp/env.sock" || got.targetPath != "folder" {
			t.Fatalf("unexpected env fallback parse: code=%d got=%+v", code, got)
		}
	})
}

func TestResolveSpacesStorePath(t *testing.T) {
	if got := resolveSpacesStorePath("/tmp/a.sock", nil); got != "" {
		t.Fatalf("automated launch should disable spaces persistence by default, got %q", got)
	}
	if got := resolveSpacesStorePath("", func(string) string { return "off" }); got != "" {
		t.Fatalf("SPANMD_SPACES_FILE=off should return empty, got %q", got)
	}
	if got := resolveSpacesStorePath("", func(string) string { return "NONE" }); got != "" {
		t.Fatalf("SPANMD_SPACES_FILE=NONE should return empty, got %q", got)
	}
	if got := resolveSpacesStorePath("/tmp/a.sock", func(k string) string {
		if k == "SPANMD_SPACES_FILE" {
			return "/tmp/custom-spaces.json"
		}
		return ""
	}); got != "/tmp/custom-spaces.json" {
		t.Fatalf("explicit SPANMD_SPACES_FILE should override, got %q", got)
	}
	def := resolveSpacesStorePath("", nil)
	if !strings.HasSuffix(def, filepath.Join("spanmd", "spaces.json")) {
		t.Fatalf("default store path = %q, want suffix spanmd/spaces.json", def)
	}
}

func TestResolveBookmarksStorePath(t *testing.T) {
	if got := resolveBookmarksStorePath("/tmp/a.sock", nil); got != "" {
		t.Fatalf("automated launch should disable bookmarks persistence by default, got %q", got)
	}
	if got := resolveBookmarksStorePath("", func(string) string { return "off" }); got != "" {
		t.Fatalf("SPANMD_BOOKMARKS_FILE=off should return empty, got %q", got)
	}
	if got := resolveBookmarksStorePath("", func(string) string { return "NONE" }); got != "" {
		t.Fatalf("SPANMD_BOOKMARKS_FILE=NONE should return empty, got %q", got)
	}
	if got := resolveBookmarksStorePath("/tmp/a.sock", func(k string) string {
		if k == "SPANMD_BOOKMARKS_FILE" {
			return "/tmp/custom-bookmarks.json"
		}
		return ""
	}); got != "/tmp/custom-bookmarks.json" {
		t.Fatalf("explicit SPANMD_BOOKMARKS_FILE should override, got %q", got)
	}
	def := resolveBookmarksStorePath("", nil)
	if !strings.HasSuffix(def, filepath.Join("spanmd", "bookmarks.json")) {
		t.Fatalf("default bookmarks path = %q, want suffix spanmd/bookmarks.json", def)
	}
}
