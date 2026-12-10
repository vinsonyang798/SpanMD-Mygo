//go:build unix

package automation

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBatch7_PR07_1_BootstrapCreatesMissingParentDir(t *testing.T) {
	tmp := t.TempDir()
	sockPath := filepath.Join(tmp, "nested", "dir", "a.sock")
	derivedWant := DeriveMyGoSocketPath(sockPath)
	expectedEnv := map[string]string{
		EnvAutomationSock: sockPath,
	}

	var seenExec bool
	gotDerived, err := bootstrapMyGoEnv(
		[]string{"spanmd", "--automation-sock", sockPath},
		func(k string) string { return expectedEnv[k] },
		func() []string { return nil },
		func() (string, error) { return "/bin/false", nil },
		func(_ string, _ []string, _ []string) error {
			seenExec = true
			if _, statErr := os.Stat(filepath.Dir(derivedWant)); statErr != nil {
				return fmt.Errorf("parent dir %s missing before exec: %w", filepath.Dir(derivedWant), statErr)
			}
			return nil
		},
	)
	if err != nil {
		t.Fatalf("bootstrapMyGoEnv failed: %v", err)
	}
	if !seenExec {
		t.Fatalf("expected bootstrapMyGoEnv to invoke execFn")
	}
	if gotDerived != derivedWant {
		t.Fatalf("derived socket = %q, want %q", gotDerived, derivedWant)
	}

	// Real subprocess one-shot re-exec with non-existent nested parent directory.
	subSock := filepath.Join(tmp, "subnested", "deep", "b.sock")
	out, subErr := runBootstrapSubproc(t, map[string]string{}, "--automation-sock", subSock)
	if subErr != nil {
		t.Fatalf("real subprocess bootstrap with missing parent dir failed: %v\n%s", subErr, out)
	}
	subDerived := DeriveMyGoSocketPath(subSock)
	if !strings.Contains(out, "MYGO="+subDerived) {
		t.Fatalf("expected MYGO=%s in subprocess output:\n%s", subDerived, out)
	}
	if _, err := os.Stat(filepath.Dir(subDerived)); err != nil {
		t.Fatalf("expected parent dir %q to be created on disk: %v", filepath.Dir(subDerived), err)
	}
}
