package fs

import (
	"context"
	"errors"
	"fmt"
	iofs "io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo"
)

var (
	atomicTmpSeq atomic.Uint64
	pasteNameMu  sync.Mutex
)

type LocalFs struct {
	PollInterval time.Duration
	dirOpenHook  func(dirAbs string)
}

func NewLocalFs() *LocalFs {
	return &LocalFs{PollInterval: DefaultPollInterval}
}

func (l *LocalFs) pollInterval() time.Duration {
	if l != nil && l.PollInterval > 0 {
		return l.PollInterval
	}
	return DefaultPollInterval
}

func (l *LocalFs) NormalizePath(ctx context.Context, p string) string {
	if ctx != nil && ctx.Err() != nil {
		return p
	}
	return NormalizePathSync(p)
}

func (l *LocalFs) Metadata(ctx context.Context, p string) (bool, int64, error) {
	if err := ctx.Err(); err != nil {
		return false, 0, err
	}
	norm := NormalizePathSync(p)
	info, err := os.Stat(norm)
	if err != nil {
		return false, 0, classifyIOErr("Metadata", norm, err)
	}
	return info.IsDir(), info.Size(), nil
}

func (l *LocalFs) ReadDocument(ctx context.Context, p string) (string, LineEnding, string, error) {
	if err := ctx.Err(); err != nil {
		return "", "", "", err
	}
	norm := NormalizePathSync(p)
	raw, err := readRegularFileBounded(norm, DefaultMaxDocumentBytes)
	if err != nil {
		return "", "", "", classifyIOErr("ReadDocument", norm, err)
	}
	if !utf8.Valid(raw) {
		return "", "", "", &FsError{Op: "ReadDocument", Path: norm, Err: ErrInvalidUTF8}
	}
	content := string(raw)
	return content, DetectLineEnding(content), norm, nil
}

func (l *LocalFs) WriteDocument(ctx context.Context, p string, content string, expectedEnding LineEnding) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	encoded := expectedEnding.Apply(content)
	_, err := atomicWriteBytes(p, []byte(encoded))
	return err
}

func (l *LocalFs) ReadBytes(ctx context.Context, p string) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	norm := NormalizePathSync(p)
	data, err := readRegularFileBounded(norm, DefaultMaxBinaryBytes)
	if err != nil {
		return nil, classifyIOErr("ReadBytes", norm, err)
	}
	return data, nil
}

func (l *LocalFs) WriteBytes(ctx context.Context, p string, data []byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	_, err := atomicWriteBytes(p, data)
	return err
}

func (l *LocalFs) Rename(ctx context.Context, oldPath, newPath string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	src := NormalizePathSync(oldPath)
	dst := NormalizePathSync(newPath)
	if src == "" || dst == "" {
		return &FsError{Op: "Rename", Path: oldPath, Err: fmt.Errorf("%w: empty source or target path", ErrInvalidPath)}
	}
	srcInfo, err := os.Lstat(src)
	if err != nil {
		return classifyIOErr("Rename", src, err)
	}
	if src == dst {
		return nil
	}
	if dstInfo, statErr := os.Lstat(dst); statErr == nil && !os.SameFile(srcInfo, dstInfo) {
		return classifyIOErr("Rename", dst, os.ErrExist)
	} else if statErr != nil && !os.IsNotExist(statErr) {
		return classifyIOErr("Rename", dst, statErr)
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return classifyIOErr("Rename", filepath.Dir(dst), err)
	}
	if err := os.Rename(src, dst); err != nil {
		return classifyIOErr("Rename", dst, err)
	}
	return nil
}

func (l *LocalFs) SavePastedImage(ctx context.Context, docPath string, pngBytes []byte) (string, string, error) {
	if err := ctx.Err(); err != nil {
		return "", "", err
	}
	if len(pngBytes) == 0 || strings.TrimSpace(docPath) == "" {
		return "", "", &FsError{Op: "SavePastedImage", Path: docPath, Err: fmt.Errorf("%w: empty PNG payload or document path", ErrInvalidPath)}
	}
	normDoc := NormalizePathSync(docPath)
	docDir := normDoc
	if info, err := os.Stat(normDoc); err != nil || !info.IsDir() {
		docDir = filepath.Dir(normDoc)
	}
	if docDir == "" {
		return "", "", &FsError{Op: "SavePastedImage", Path: docPath, Err: fmt.Errorf("%w: cannot determine document directory", ErrInvalidPath)}
	}

	assetsDir := filepath.Join(docDir, "assets")
	if err := os.MkdirAll(assetsDir, 0o755); err != nil {
		return "", "", classifyIOErr("SavePastedImage", assetsDir, err)
	}

	tmpPath, err := writeSyncedTempFile(assetsDir, 0o644, pngBytes)
	if err != nil {
		return "", "", classifyIOErr("SavePastedImage", assetsDir, err)
	}
	defer func() {
		if tmpPath != "" {
			_ = os.Remove(tmpPath)
		}
	}()

	tsMs := time.Now().UnixMilli()
	shortHash := shortContentHash(pngBytes)

	var filename, candidate string
	linked := false
	for suffix := uint64(0); ; suffix++ {
		filename = pasteImageFilename(tsMs, shortHash, suffix)
		candidate = filepath.Join(assetsDir, filename)
		linkErr := os.Link(tmpPath, candidate)
		if linkErr == nil {
			linked = true
			_ = os.Remove(tmpPath)
			tmpPath = ""
			break
		}
		if errors.Is(linkErr, os.ErrExist) {
			continue
		}
		break
	}
	if !linked {
		pasteNameMu.Lock()
		defer pasteNameMu.Unlock()
		for suffix := uint64(0); ; suffix++ {
			filename = pasteImageFilename(tsMs, shortHash, suffix)
			candidate = filepath.Join(assetsDir, filename)
			if _, statErr := os.Lstat(candidate); os.IsNotExist(statErr) {
				break
			}
		}
		if err := os.Rename(tmpPath, candidate); err != nil {
			return "", "", classifyIOErr("SavePastedImage", candidate, err)
		}
		tmpPath = ""
	}
	return NormalizePathSync(candidate), "./assets/" + filename, nil
}

func pasteImageFilename(tsMs int64, shortHash uint32, suffix uint64) string {
	if suffix == 0 {
		return fmt.Sprintf("paste-%d-%08x.png", tsMs, shortHash)
	}
	return fmt.Sprintf("paste-%d-%08x-%d.png", tsMs, shortHash, suffix)
}

func shortContentHash(data []byte) uint32 {
	const (
		fnvOffset uint64 = 0xcbf29ce484222325
		fnvPrime  uint64 = 0x0100000001b3
	)
	h := fnvOffset
	for _, b := range data {
		h ^= uint64(b)
		h *= fnvPrime
	}
	return uint32((h >> 32) ^ h)
}

func writeSyncedTempFile(parent string, mode iofs.FileMode, data []byte) (string, error) {
	seq := atomicTmpSeq.Add(1)
	tmpPath := filepath.Join(parent, fmt.Sprintf(".spanmd-tmp-%d-%d", os.Getpid(), seq))

	f, err := os.OpenFile(tmpPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return "", err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		_ = os.Remove(tmpPath)
		return "", err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		_ = os.Remove(tmpPath)
		return "", err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return "", err
	}
	return tmpPath, nil
}

func writeInPlaceSynced(target string, mode iofs.FileMode, data []byte) error {
	f, err := os.OpenFile(target, os.O_WRONLY|os.O_TRUNC, mode)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

func atomicWriteBytes(p string, data []byte) (string, error) {
	target := NormalizePathSync(p)
	if target == "" {
		return "", &FsError{Op: "atomicWriteBytes", Path: p, Err: ErrInvalidPath}
	}
	parent := filepath.Dir(target)
	if parent == "" {
		return "", &FsError{Op: "atomicWriteBytes", Path: target, Err: ErrInvalidPath}
	}
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return "", classifyIOErr("atomicWriteBytes", parent, err)
	}

	hasExisting := false
	isHardLinked := false
	mode := iofs.FileMode(0o644)
	if info, err := os.Stat(target); err == nil {
		if !info.Mode().IsRegular() {
			return "", &FsError{Op: "atomicWriteBytes", Path: target, Err: ErrNonRegularFile}
		}
		mode = info.Mode().Perm()
		hasExisting = true
		isHardLinked = fileLinkCount(info, target) > 1
	}

	if hasExisting && isHardLinked {
		if err := writeInPlaceSynced(target, mode, data); err != nil {
			return "", classifyIOErr("atomicWriteBytes", target, err)
		}
		return target, nil
	}

	tmpPath, err := writeSyncedTempFile(parent, mode, data)
	if err != nil {
		return "", classifyIOErr("atomicWriteBytes", target, err)
	}
	if hasExisting {
		if err := os.Chmod(tmpPath, mode); err != nil {
			_ = os.Remove(tmpPath)
			return "", classifyIOErr("atomicWriteBytes", target, err)
		}
	}
	if err := os.Rename(tmpPath, target); err != nil {
		_ = os.Remove(tmpPath)
		return "", classifyIOErr("atomicWriteBytes", target, err)
	}
	return target, nil
}

func (l *LocalFs) ListDir(ctx context.Context, root string, opts ListDirOptions) ([]DirEntry, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	opts = opts.normalized()
	normRoot := NormalizePathSync(root)
	info, err := os.Stat(normRoot)
	if err != nil {
		return nil, classifyIOErr("ListDir", normRoot, err)
	}
	if !info.IsDir() {
		return nil, &FsError{Op: "ListDir", Path: normRoot, Err: fmt.Errorf("%w: expected directory, got file", ErrInvalidPath)}
	}
	if l != nil && l.dirOpenHook != nil {
		l.dirOpenHook(normRoot)
	}
	if _, err := os.ReadDir(normRoot); err != nil {
		return nil, classifyIOErr("ListDir", normRoot, err)
	}

	matcher := newGitignoreMatcherForRoot(normRoot)
	remaining := opts.MaxEntries
	return l.walkDir(ctx, normRoot, "", 1, opts.MaxDepth, &remaining, matcher)
}

func readDirSkipUnreadable(dirAbs string) []os.DirEntry {
	entries, err := os.ReadDir(dirAbs)
	if err != nil {
		return nil
	}
	return entries
}

func (l *LocalFs) walkDir(
	ctx context.Context,
	dirAbs string,
	relPrefix string,
	depth int,
	maxDepth int,
	remaining *int,
	matcher *gitignoreMatcher,
) ([]DirEntry, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if depth > maxDepth || *remaining <= 0 {
		return nil, nil
	}
	if l != nil && l.dirOpenHook != nil && relPrefix != "" {
		l.dirOpenHook(dirAbs)
	}
	dirEntries := readDirSkipUnreadable(dirAbs)

	type rawChild struct {
		entry   DirEntry
		relPath string
	}
	var children []rawChild
	for _, de := range dirEntries {
		if de.Type()&os.ModeIrregular != 0 {
			continue
		}
		name := de.Name()
		isDir := de.IsDir()
		relSlash := name
		if relPrefix != "" {
			relSlash = relPrefix + "/" + name
		}
		if matcher.isIgnored(relSlash, name, isDir) {
			continue
		}
		children = append(children, rawChild{
			entry: DirEntry{
				Path:  filepath.Join(dirAbs, name),
				Name:  name,
				IsDir: isDir,
			},
			relPath: relSlash,
		})
	}

	sort.Slice(children, func(i, j int) bool {
		a, b := children[i].entry, children[j].entry
		if a.IsDir != b.IsDir {
			return a.IsDir
		}
		la, lb := strings.ToLower(a.Name), strings.ToLower(b.Name)
		if la != lb {
			return la < lb
		}
		return a.Name < b.Name
	})

	out := make([]DirEntry, 0, len(children))
	for _, child := range children {
		if *remaining <= 0 {
			break
		}
		*remaining--
		item := child.entry
		if item.IsDir && depth < maxDepth && *remaining > 0 {
			subMatcher := matcher.cloneWithDir(item.Path, child.relPath)
			subChildren, err := l.walkDir(ctx, item.Path, child.relPath, depth+1, maxDepth, remaining, subMatcher)
			if err != nil {
				return nil, err
			}
			item.Children = subChildren
		}
		out = append(out, item)
	}
	return out, nil
}

func (l *LocalFs) ResolveAsset(ctx context.Context, docPath string, rawLink string) (ResolvedAsset, error) {
	if err := ctx.Err(); err != nil {
		return ResolvedAsset{}, err
	}
	unwrapped := StripMarkdownLinkWrappers(rawLink)
	if IsDataURI(unwrapped) {
		return ResolvedAsset{Kind: AssetDataURI, RawURI: unwrapped}, nil
	}
	if IsExternalURI(unwrapped) {
		return ResolvedAsset{Kind: AssetExternal, RawURI: unwrapped}, nil
	}

	withoutScheme := unwrapped
	if stripped, ok := StripFileScheme(unwrapped); ok {
		withoutScheme = stripped
	}
	cleaned := StripQueryAndFragment(withoutScheme)
	if cleaned == "" {
		return ResolvedAsset{Kind: AssetExternal, RawURI: unwrapped}, nil
	}

	decoded := PercentDecode(cleaned)
	candidates := []string{cleaned}
	if decoded != cleaned {
		candidates = append(candidates, decoded)
	}

	logicalDoc := normalizeLexical(docPath)
	isWSL := IsWslUncPath(docPath)
	logicalDir := filepath.Dir(logicalDoc)
	if isWSL {
		logicalDir = wslUncDir(logicalDoc)
	}
	if logicalDir == "" {
		logicalDir = "."
	}
	canonicalDoc := NormalizePathSync(docPath)
	canonicalDir := filepath.Dir(canonicalDoc)
	if isWSL {
		canonicalDir = wslUncDir(canonicalDoc)
	}
	if canonicalDir == "" {
		canonicalDir = logicalDir
	}

	for _, cand := range candidates {
		isRawUnencoded := cand != decoded
		if IsWslUncPath(cand) {
			normCand := NormalizePathSync(cand)
			if isRawUnencoded {
				if _, err := os.Stat(normCand); err != nil {
					continue
				}
			}
			return ResolvedAsset{Kind: AssetLocal, LocalPath: normCand}, nil
		}
		if isWSL && (strings.HasPrefix(cand, "/") || strings.HasPrefix(cand, `\`)) {
			if wslPath, ok := ResolveWslRootRelativeAsset(docPath, cand); ok {
				if isRawUnencoded {
					if _, err := os.Stat(wslPath); err != nil {
						continue
					}
				}
				return ResolvedAsset{Kind: AssetLocal, LocalPath: wslPath}, nil
			}
		}

		if filepath.IsAbs(cand) || strings.HasPrefix(cand, "/") {
			if _, err := os.Stat(cand); err == nil {
				return ResolvedAsset{Kind: AssetLocal, LocalPath: NormalizePathSync(cand)}, nil
			}
			if strings.HasPrefix(cand, "/") {
				relFromRoot := strings.TrimPrefix(cand, "/")
				for _, base := range []string{logicalDir, canonicalDir} {
					if repoRoot, ok := FindRepoRoot(base); ok {
						repoCandidate := filepath.Join(repoRoot, filepath.FromSlash(relFromRoot))
						if _, err := os.Stat(repoCandidate); err == nil {
							return ResolvedAsset{Kind: AssetLocal, LocalPath: NormalizePathSync(repoCandidate)}, nil
						}
					}
				}
			}
		} else {
			if isWSL {
				uncRoot, _, _ := ParseWslUncRoot(logicalDoc)
				combined := strings.TrimRight(logicalDir, `\`) + `\` + strings.ReplaceAll(cand, "/", `\`)
				wslRel := normalizeWslUncPath(uncRoot, combined)
				if isRawUnencoded {
					if _, err := os.Stat(wslRel); err != nil {
						continue
					}
				}
				return ResolvedAsset{Kind: AssetLocal, LocalPath: wslRel}, nil
			}
			logicalCandidate := filepath.Join(logicalDir, filepath.FromSlash(cand))
			if _, err := os.Stat(logicalCandidate); err == nil {
				return ResolvedAsset{Kind: AssetLocal, LocalPath: NormalizePathSync(logicalCandidate)}, nil
			}
			if canonicalDir != logicalDir {
				canonicalCandidate := filepath.Join(canonicalDir, filepath.FromSlash(cand))
				if _, err := os.Stat(canonicalCandidate); err == nil {
					return ResolvedAsset{Kind: AssetLocal, LocalPath: NormalizePathSync(canonicalCandidate)}, nil
				}
			}
		}
	}

	preferred := decoded
	if IsWslUncPath(preferred) {
		return ResolvedAsset{Kind: AssetLocal, LocalPath: NormalizePathSync(preferred)}, nil
	}
	if isWSL {
		if strings.HasPrefix(preferred, "/") || strings.HasPrefix(preferred, `\`) {
			if wslPath, ok := ResolveWslRootRelativeAsset(docPath, preferred); ok {
				return ResolvedAsset{Kind: AssetLocal, LocalPath: wslPath}, nil
			}
		}
		uncRoot, _, _ := ParseWslUncRoot(logicalDoc)
		combined := strings.TrimRight(logicalDir, `\`) + `\` + strings.ReplaceAll(preferred, "/", `\`)
		return ResolvedAsset{Kind: AssetLocal, LocalPath: normalizeWslUncPath(uncRoot, combined)}, nil
	}

	var fallback string
	if filepath.IsAbs(preferred) {
		fallback = NormalizePathSync(preferred)
	} else {
		fallback = NormalizePathSync(filepath.Join(logicalDir, filepath.FromSlash(preferred)))
	}
	return ResolvedAsset{Kind: AssetLocal, LocalPath: fallback}, nil
}

func (l *LocalFs) Watch(ctx context.Context, p string) (<-chan WatchEvent, func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	if IsWslUncPath(p) {
		return WatchByPoll(ctx, p, l.pollInterval())
	}

	target := NormalizePathSync(p)
	info, err := os.Stat(target)
	if err != nil {
		return nil, nil, classifyIOErr("Watch", target, err)
	}
	isDir := info.IsDir()

	watchCtx, cancel := context.WithCancel(ctx)

	// Start mygo.WatchFiles from a worker goroutine so callers running on the OS main
	// thread before mygo.App.Run do not hit needsApp()'s main-thread check.
	type startRes struct {
		w   *mygo.FileWatcher
		err error
	}
	started := make(chan startRes, 1)
	go func() {
		w, err := mygo.WatchFiles(watchCtx, target, mygo.FileWatchOptions{
			Recursive: isDir,
			Debounce:  20 * time.Millisecond,
			MaxDelay:  100 * time.Millisecond,
			Ignore: func(rel string, entryIsDir bool) bool {
				if !entryIsDir || rel == "." {
					return false
				}
				return isHardPrunedDir(path.Base(rel))
			},
		})
		started <- startRes{w: w, err: err}
	}()

	res := <-started
	if res.err != nil {
		cancel()
		return nil, nil, &FsError{Op: "Watch", Path: target, Err: fmt.Errorf("%w: %v", ErrWatch, res.err)}
	}
	watcher := res.w

	events := make(chan WatchEvent, 64)
	done := make(chan struct{})

	go func() {
		defer close(done)
		defer close(events)
		defer func() { _ = watcher.Close() }()

		sendEvent := func(we WatchEvent) bool {
			select {
			case events <- we:
				return true
			case <-watchCtx.Done():
				return false
			}
		}

		for {
			batch, err := watcher.Next(watchCtx)
			if err != nil {
				return
			}
			for _, ev := range batch {
				evPath := target
				if isDir && ev.Path != "" && ev.Path != "." {
					evPath = filepath.Join(target, filepath.FromSlash(ev.Path))
				}
				switch ev.Op {
				case mygo.FileCreate:
					if !sendEvent(WatchEvent{Path: evPath, Op: WatchCreated}) {
						return
					}
				case mygo.FileRemove:
					if !sendEvent(WatchEvent{Path: evPath, Op: WatchRemoved}) {
						return
					}
				case mygo.FileWrite:
					if !sendEvent(WatchEvent{Path: evPath, Op: WatchModified}) {
						return
					}
				case mygo.FileRename:
					if isDir && ev.OldPath != "" && ev.OldPath != "." {
						oldPath := filepath.Join(target, filepath.FromSlash(ev.OldPath))
						if oldPath != evPath && !sendEvent(WatchEvent{Path: oldPath, Op: WatchRemoved}) {
							return
						}
					}
					op := WatchCreated
					if _, statErr := os.Stat(evPath); statErr != nil && (errors.Is(statErr, os.ErrNotExist) || os.IsNotExist(statErr)) {
						op = WatchRemoved
					}
					if !sendEvent(WatchEvent{Path: evPath, Op: op}) {
						return
					}
				default:
					continue
				}
			}
		}
	}()

	var stopOnce sync.Once
	stop := func() {
		stopOnce.Do(func() {
			cancel()
			_ = watcher.Close()
			<-done
		})
	}
	return events, stop, nil
}
