package main

import (
	"bytes"
	"strings"
	"testing"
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
			{},
			{"bogus-cmd"},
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
