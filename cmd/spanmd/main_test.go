package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestRunVersionHelpAndFlags(t *testing.T) {
	t.Run("version", func(t *testing.T) {
		var out, errOut bytes.Buffer
		code := run([]string{"--version"}, &out, &errOut)
		if code != 0 {
			t.Fatalf("expected exit 0, got %d (stderr=%q)", code, errOut.String())
		}
		if got := out.String(); got != "spanmd 0.1.0-dev\n" {
			t.Fatalf("unexpected version output: %q", got)
		}
		if errOut.Len() != 0 {
			t.Fatalf("unexpected stderr: %q", errOut.String())
		}
	})

	t.Run("help", func(t *testing.T) {
		var out, errOut bytes.Buffer
		code := run([]string{"--help"}, &out, &errOut)
		if code != 0 {
			t.Fatalf("expected exit 0, got %d", code)
		}
		got := out.String()
		if !strings.Contains(got, "--automation-sock") || !strings.Contains(got, "[file-or-dir]") {
			t.Fatalf("help output missing expected options: %q", got)
		}
	})

	t.Run("unknown flag exits 2", func(t *testing.T) {
		var out, errOut bytes.Buffer
		code := run([]string{"--unknown-flag"}, &out, &errOut)
		if code != 2 {
			t.Fatalf("expected exit 2, got %d", code)
		}
		if !strings.Contains(errOut.String(), "unknown flag") {
			t.Fatalf("expected unknown flag message on stderr, got %q", errOut.String())
		}
	})

	t.Run("no args prints stub notice", func(t *testing.T) {
		var out, errOut bytes.Buffer
		code := run(nil, &out, &errOut)
		if code != 0 {
			t.Fatalf("expected exit 0, got %d", code)
		}
		if !strings.Contains(out.String(), "PR-08") {
			t.Fatalf("expected stub notice mentioning PR-08, got %q", out.String())
		}
	})
}
