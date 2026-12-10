//go:build !unix

package automation

import (
	"os"
)

// BootstrapMyGoEnv returns MYGO_AUTOMATION if already configured in the environment.
// Non-Unix platforms do not perform POSIX syscall.Exec self-re-exec.
func BootstrapMyGoEnv(_ []string) (string, error) {
	return os.Getenv(EnvMyGoAutomation), nil
}
