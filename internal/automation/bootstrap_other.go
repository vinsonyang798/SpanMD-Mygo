//go:build !unix

package automation

import (
	"net"
	"os"
)

// BootstrapMyGoEnv returns MYGO_AUTOMATION if already configured in the environment.
// Non-Unix platforms do not perform POSIX syscall.Exec self-re-exec.
func BootstrapMyGoEnv(_ []string) (string, error) {
	return os.Getenv(EnvMyGoAutomation), nil
}

func listenUnixEndpoint(addr string) (net.Listener, error) {
	return net.Listen("unix", addr)
}
