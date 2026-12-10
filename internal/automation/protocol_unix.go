//go:build !windows

package automation

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"
)

func dialPlatformEndpoint(ctx context.Context, network, addr string) (net.Conn, error) {
	var d net.Dialer
	return d.DialContext(ctx, network, addr)
}

func listenPlatformEndpoint(network, addr string, isFSUnix bool) (net.Listener, string, bool, error) {
	if network == "tcp" {
		ln, err := net.Listen("tcp", addr)
		if err != nil {
			return nil, "", false, fmt.Errorf("listen automation endpoint %q: %w", addr, err)
		}
		return ln, addr, false, nil
	}
	if isFSUnix {
		parent := filepath.Dir(addr)
		if parent != "" && parent != "." {
			if err := os.MkdirAll(parent, 0o700); err != nil {
				return nil, "", false, fmt.Errorf("create socket parent dir %q: %w", parent, err)
			}
		}
		if fi, statErr := os.Lstat(addr); statErr == nil {
			switch {
			case fi.Mode()&os.ModeSocket != 0:
				probe, dialErr := net.DialTimeout("unix", addr, 50*time.Millisecond)
				if dialErr == nil {
					_ = probe.Close()
					return nil, "", false, fmt.Errorf("another process is listening on %q", addr)
				}
				if rmErr := os.Remove(addr); rmErr != nil && !errors.Is(rmErr, os.ErrNotExist) {
					return nil, "", false, fmt.Errorf("remove stale socket %q: %w", addr, rmErr)
				}
			case !fi.IsDir() && strings.HasSuffix(strings.ToLower(addr), ".sock") && fi.Size() < 1024:
				if rmErr := os.Remove(addr); rmErr != nil && !errors.Is(rmErr, os.ErrNotExist) {
					return nil, "", false, fmt.Errorf("remove stale socket placeholder %q: %w", addr, rmErr)
				}
			default:
				return nil, "", false, fmt.Errorf("%q exists and is not a socket", addr)
			}
		} else if !errors.Is(statErr, os.ErrNotExist) {
			return nil, "", false, fmt.Errorf("stat socket %q: %w", addr, statErr)
		}
		ln, err := net.Listen("unix", addr)
		if err != nil {
			return nil, "", false, fmt.Errorf("listen automation socket %q: %w", addr, err)
		}
		if err := os.Chmod(addr, 0o600); err != nil {
			_ = ln.Close()
			return nil, "", false, fmt.Errorf("chmod automation socket %q: %w", addr, err)
		}
		return ln, addr, true, nil
	}

	ln, err := net.Listen("unix", addr)
	if err != nil {
		return nil, "", false, fmt.Errorf("listen automation socket %q: %w", addr, err)
	}
	return ln, addr, false, nil
}
