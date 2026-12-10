//go:build unix

package automation

import (
	"errors"
	"net"
	"os"
	"syscall"
)

const envBootstrapped = "SPANMD_AUTOMATION_BOOTSTRAPPED"

type execFunc func(argv0 string, argv []string, envv []string) error

// BootstrapMyGoEnv ensures MYGO_AUTOMATION is visible in the process environment before
// MyGo's plugins/automation init() runs, re-execing the current binary once via syscall.Exec
// when --automation-sock or SPANMD_SOCK is supplied without MYGO_AUTOMATION.
func BootstrapMyGoEnv(args []string) (string, error) {
	return bootstrapMyGoEnv(args, os.Getenv, os.Environ, os.Executable, syscall.Exec)
}

func bootstrapMyGoEnv(
	args []string,
	getenv func(string) string,
	environ func() []string,
	executable func() (string, error),
	execFn execFunc,
) (string, error) {
	if mygoSock := getenv(EnvMyGoAutomation); mygoSock != "" {
		return mygoSock, nil
	}
	spanmdSock := ParseAutomationSockArg(args, getenv)
	if spanmdSock == "" {
		return "", nil
	}
	if getenv(envBootstrapped) == "1" {
		return "", errors.New("automation bootstrap loop prevented: MYGO_AUTOMATION still unset")
	}

	derived := DeriveMyGoSocketPath(spanmdSock)
	if derived == "" {
		return "", nil
	}
	exe, err := executable()
	if err != nil {
		return "", err
	}
	env := withEnvVars(environ(), map[string]string{
		EnvMyGoAutomation: derived,
		envBootstrapped:   "1",
	})
	if len(args) == 0 {
		args = []string{exe}
	}
	if err := execFn(exe, args, env); err != nil {
		return "", err
	}
	return derived, nil
}

func listenUnixEndpoint(addr string) (net.Listener, error) {
	ln, err := net.Listen("unix", addr)
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(addr, 0o600); err != nil {
		_ = ln.Close()
		return nil, err
	}
	return ln, nil
}
