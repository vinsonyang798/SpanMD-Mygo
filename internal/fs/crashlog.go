package fs

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const maxRetainedCrashLogs = 10

// CrashLogHandle manages an open process crash output log file that is pruned if empty on clean exit.
type CrashLogHandle struct {
	file *os.File
	Path string
}

// CrashLogDir returns the platform cache directory for crash output files.
func CrashLogDir(appName string) string {
	app := strings.TrimSpace(appName)
	if app == "" {
		app = "spanmd"
	}
	base, err := os.UserCacheDir()
	if err != nil || strings.TrimSpace(base) == "" {
		base = os.TempDir()
	}
	return filepath.Join(base, app, "crashes")
}

// ConfigDir returns the platform user configuration directory for appName, falling back to TempDir.
func ConfigDir(appName string) string {
	app := strings.TrimSpace(appName)
	if app == "" {
		app = "spanmd"
	}
	base, err := os.UserConfigDir()
	if err != nil || strings.TrimSpace(base) == "" {
		base = os.TempDir()
	}
	return filepath.Join(base, app)
}

// OpenCrashLog creates a crash output file inside CrashLogDir(appName) and prunes stale logs.
func OpenCrashLog(appName string, now time.Time) (*CrashLogHandle, error) {
	return openCrashLogInDir(CrashLogDir(appName), now)
}

func openCrashLogInDir(dir string, now time.Time) (*CrashLogHandle, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, classifyIOErr("OpenCrashLog", dir, err)
	}
	pruneCrashLogs(dir, maxRetainedCrashLogs-1)

	if now.IsZero() {
		now = time.Now()
	}
	stamp := now.Format("20060102-150405")
	pid := os.Getpid()
	for seq := 0; seq < 100; seq++ {
		name := fmt.Sprintf("crash-%s-%d.log", stamp, pid)
		if seq > 0 {
			name = fmt.Sprintf("crash-%s-%d-%d.log", stamp, pid, seq)
		}
		target := filepath.Join(dir, name)
		f, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0o600)
		if err == nil {
			return &CrashLogHandle{file: f, Path: target}, nil
		}
		if !os.IsExist(err) {
			return nil, classifyIOErr("OpenCrashLog", target, err)
		}
	}
	fallback := filepath.Join(dir, fmt.Sprintf("crash-%s-%d.log", stamp, pid))
	f, err := os.OpenFile(fallback, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return nil, classifyIOErr("OpenCrashLog", fallback, err)
	}
	return &CrashLogHandle{file: f, Path: fallback}, nil
}

// File returns the underlying open *os.File suitable for runtime/debug.SetCrashOutput.
func (h *CrashLogHandle) File() *os.File {
	if h == nil {
		return nil
	}
	return h.file
}

// Close releases the handle and deletes the log file if zero bytes were recorded.
func (h *CrashLogHandle) Close() error {
	if h == nil || h.file == nil {
		return nil
	}
	f := h.file
	p := h.Path
	h.file = nil
	info, statErr := f.Stat()
	closeErr := f.Close()
	if statErr == nil && info.Size() == 0 && p != "" {
		_ = os.Remove(p)
	}
	return closeErr
}

func pruneCrashLogs(dir string, maxKeep int) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	type crashEntry struct {
		path    string
		modNano int64
	}
	var nonEmpty []crashEntry
	for _, de := range entries {
		name := de.Name()
		if de.IsDir() || !strings.HasPrefix(name, "crash-") || !strings.HasSuffix(name, ".log") {
			continue
		}
		info, err := de.Info()
		if err != nil {
			continue
		}
		full := filepath.Join(dir, name)
		if info.Size() == 0 {
			_ = os.Remove(full)
			continue
		}
		nonEmpty = append(nonEmpty, crashEntry{path: full, modNano: info.ModTime().UnixNano()})
	}
	if len(nonEmpty) <= maxKeep {
		return
	}
	sort.Slice(nonEmpty, func(i, j int) bool {
		if nonEmpty[i].modNano != nonEmpty[j].modNano {
			return nonEmpty[i].modNano > nonEmpty[j].modNano
		}
		return nonEmpty[i].path > nonEmpty[j].path
	})
	for _, stale := range nonEmpty[maxKeep:] {
		_ = os.Remove(stale.path)
	}
}
