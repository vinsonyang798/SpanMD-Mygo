package fs

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

const (
	// DefaultPollInterval is the fallback polling period for WSL2 9P UNC paths.
	DefaultPollInterval = 750 * time.Millisecond
	MinPollInterval     = 500 * time.Millisecond
	MaxPollInterval     = 1000 * time.Millisecond
)

type statSnapshot struct {
	exists  bool
	isDir   bool
	size    int64
	modNano int64
}

func captureStat(path string) (statSnapshot, error) {
	info, err := os.Stat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return statSnapshot{exists: false}, nil
		}
		return statSnapshot{}, err
	}
	return statSnapshot{
		exists:  true,
		isDir:   info.IsDir(),
		size:    info.Size(),
		modNano: info.ModTime().UnixNano(),
	}, nil
}

func captureDirStats(root string, maxEntries int) map[string]statSnapshot {
	out := make(map[string]statSnapshot)
	walkPollDir(root, 1, DefaultMaxDepth, maxEntries, out)
	return out
}

func walkPollDir(dir string, depth, maxDepth, maxEntries int, out map[string]statSnapshot) {
	if depth > maxDepth || len(out) >= maxEntries {
		return
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, entry := range entries {
		if len(out) >= maxEntries {
			break
		}
		name := entry.Name()
		isSym := entry.Type()&os.ModeSymlink != 0
		isDir := !isSym && entry.IsDir()
		if isDir && (isHiddenName(name) || isHardPrunedDir(name)) {
			continue
		}
		if !isDir && isHiddenName(name) && name != ".gitignore" {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			continue
		}
		full := filepath.Join(dir, name)
		out[full] = statSnapshot{
			exists:  true,
			isDir:   isDir,
			size:    info.Size(),
			modNano: info.ModTime().UnixNano(),
		}
		if isDir && depth < maxDepth && len(out) < maxEntries {
			walkPollDir(full, depth+1, maxDepth, maxEntries, out)
		}
	}
}

// WatchByPoll polls path metadata at interval (defaulting to DefaultPollInterval when <= 0)
// for filesystems where OS directory notifications drop events (such as WSL2 9P UNC mounts).
func WatchByPoll(ctx context.Context, path string, interval time.Duration) (<-chan WatchEvent, func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	target := NormalizePathSync(path)
	if target == "" {
		return nil, nil, &FsError{Op: "WatchByPoll", Path: path, Err: ErrInvalidPath}
	}
	initial, err := captureStat(target)
	if err != nil {
		return nil, nil, classifyIOErr("WatchByPoll", target, err)
	}
	if !initial.exists {
		return nil, nil, classifyIOErr("WatchByPoll", target, os.ErrNotExist)
	}
	if interval <= 0 {
		interval = DefaultPollInterval
	}

	var dirState map[string]statSnapshot
	if initial.isDir {
		dirState = captureDirStats(target, DefaultMaxEntries)
	}

	watchCtx, cancel := context.WithCancel(ctx)
	events := make(chan WatchEvent, 64)
	done := make(chan struct{})

	send := func(ev WatchEvent) bool {
		select {
		case events <- ev:
			return true
		case <-watchCtx.Done():
			return false
		}
	}

	go func() {
		defer close(done)
		defer close(events)

		ticker := time.NewTicker(interval)
		defer ticker.Stop()

		prev := initial
		for {
			select {
			case <-watchCtx.Done():
				return
			case <-ticker.C:
				cur, err := captureStat(target)
				if err != nil {
					continue
				}
				if !initial.isDir {
					switch {
					case prev.exists && !cur.exists:
						if !send(WatchEvent{Path: target, Op: WatchRemoved}) {
							return
						}
					case !prev.exists && cur.exists:
						if !send(WatchEvent{Path: target, Op: WatchCreated}) {
							return
						}
					case prev.exists && cur.exists && (prev.size != cur.size || prev.modNano != cur.modNano):
						if !send(WatchEvent{Path: target, Op: WatchModified}) {
							return
						}
					}
					prev = cur
					continue
				}

				if !cur.exists {
					if prev.exists {
						if !send(WatchEvent{Path: target, Op: WatchRemoved}) {
							return
						}
					}
					prev = cur
					continue
				}

				nextDir := captureDirStats(target, DefaultMaxEntries)
				for p, oldSnap := range dirState {
					newSnap, ok := nextDir[p]
					if !ok {
						if !send(WatchEvent{Path: p, Op: WatchRemoved}) {
							return
						}
						continue
					}
					if !newSnap.isDir && (oldSnap.size != newSnap.size || oldSnap.modNano != newSnap.modNano) {
						if !send(WatchEvent{Path: p, Op: WatchModified}) {
							return
						}
					}
				}
				for p := range nextDir {
					if _, ok := dirState[p]; !ok {
						if !send(WatchEvent{Path: p, Op: WatchCreated}) {
							return
						}
					}
				}
				dirState = nextDir
				prev = cur
			}
		}
	}()

	var stopOnce sync.Once
	stop := func() {
		stopOnce.Do(func() {
			cancel()
			<-done
		})
	}
	return events, stop, nil
}

// ClampPollInterval keeps user-configured polling periods within the 500-1000 ms spec window.
func ClampPollInterval(d time.Duration) time.Duration {
	if d <= 0 {
		return DefaultPollInterval
	}
	if d < MinPollInterval {
		return MinPollInterval
	}
	if d > MaxPollInterval {
		return MaxPollInterval
	}
	return d
}

var _ = fmt.Sprintf
