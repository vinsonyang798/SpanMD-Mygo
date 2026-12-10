package fs

import (
	"context"
	"errors"
	"fmt"
	"os"
)

var (
	// ErrNotFound indicates a requested file or directory does not exist.
	ErrNotFound = errors.New("path not found")
	// ErrInvalidPath indicates an invalid, empty, or wrong-kind path or argument.
	ErrInvalidPath = errors.New("invalid path")
	// ErrInvalidUTF8 indicates a document contains invalid UTF-8 byte sequences.
	ErrInvalidUTF8 = errors.New("invalid UTF-8 content")
	// ErrWatch indicates a filesystem watcher setup or runtime failure.
	ErrWatch = errors.New("watch error")
)

// FsError wraps a filesystem operation error with its sentinel category and path.
type FsError struct {
	Op   string
	Path string
	Err  error
}

func (e *FsError) Error() string {
	if e.Path == "" {
		return fmt.Sprintf("fs %s: %v", e.Op, e.Err)
	}
	return fmt.Sprintf("fs %s %q: %v", e.Op, e.Path, e.Err)
}

func (e *FsError) Unwrap() error {
	return e.Err
}

func classifyIOErr(op, path string, err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, os.ErrNotExist) || os.IsNotExist(err) {
		return &FsError{Op: op, Path: path, Err: fmt.Errorf("%w: %v", ErrNotFound, err)}
	}
	return &FsError{Op: op, Path: path, Err: err}
}

// LineEnding identifies the line-ending style detected from or written to a document.
type LineEnding string

const (
	LineEndingLF    LineEnding = "LF"
	LineEndingCRLF  LineEnding = "CRLF"
	LineEndingMixed LineEnding = "MIXED" // Preserved verbatim per Invariant I2.
)

const (
	DefaultMaxDepth   = 6
	DefaultMaxEntries = 5000
)

// ListDirOptions bounds directory traversal depth and entry count.
type ListDirOptions struct {
	MaxDepth   int // Defaults to DefaultMaxDepth (6) when <= 0.
	MaxEntries int // Defaults to DefaultMaxEntries (5000) when <= 0.
}

// DefaultListDirOptions returns the standard workspace tree traversal bounds.
func DefaultListDirOptions() ListDirOptions {
	return ListDirOptions{
		MaxDepth:   DefaultMaxDepth,
		MaxEntries: DefaultMaxEntries,
	}
}

// SingleFileParentListDirOptions returns shallow bounds for listing an open file's parent directory.
func SingleFileParentListDirOptions() ListDirOptions {
	return ListDirOptions{
		MaxDepth:   2,
		MaxEntries: 500,
	}
}

func (o ListDirOptions) normalized() ListDirOptions {
	if o.MaxDepth <= 0 {
		o.MaxDepth = DefaultMaxDepth
	}
	if o.MaxEntries <= 0 {
		o.MaxEntries = DefaultMaxEntries
	}
	return o
}

// DirEntry represents a single visible file or directory in a workspace tree.
type DirEntry struct {
	Path     string     `json:"path"`
	Name     string     `json:"name"`
	IsDir    bool       `json:"is_dir"`
	Children []DirEntry `json:"children,omitempty"`
}

// AssetKind classifies a resolved Markdown link or image target.
type AssetKind uint8

const (
	AssetLocal AssetKind = iota
	AssetDataURI
	AssetExternal
)

// ResolvedAsset is the normalized target produced by ResolveAsset.
type ResolvedAsset struct {
	Kind      AssetKind
	LocalPath string // Populated for AssetLocal (normalized / WSL-mapped / symlink-resolved).
	RawURI    string // Populated for AssetDataURI and AssetExternal.
}

// WatchOp classifies a filesystem watch notification.
type WatchOp uint8

const (
	WatchCreated WatchOp = iota
	WatchModified
	WatchRemoved
)

// WatchEvent describes a change on a watched file or directory.
type WatchEvent struct {
	Path string
	Op   WatchOp
}

// WorkspaceFs is the sole asynchronous boundary between UI/Doc layers and disk/WSL2 (Invariant I3).
type WorkspaceFs interface {
	NormalizePath(ctx context.Context, path string) string
	Metadata(ctx context.Context, path string) (isDir bool, size int64, err error)
	ReadDocument(ctx context.Context, path string) (content string, ending LineEnding, normalizedPath string, err error)
	WriteDocument(ctx context.Context, path string, content string, expectedEnding LineEnding) error
	ReadBytes(ctx context.Context, path string) ([]byte, error)
	WriteBytes(ctx context.Context, path string, data []byte) error
	// SavePastedImage writes PNG bytes to <docDir>/assets/paste-<ts>-<hash>.png and returns (absPath, "./assets/...").
	SavePastedImage(ctx context.Context, docPath string, pngBytes []byte) (absPath, relMarkdownLink string, err error)
	ListDir(ctx context.Context, root string, opts ListDirOptions) ([]DirEntry, error)
	ResolveAsset(ctx context.Context, docPath string, rawLink string) (ResolvedAsset, error)
	Watch(ctx context.Context, path string) (events <-chan WatchEvent, stop func(), err error)
}

// NewDefaultFs returns the default WorkspaceFs implementation routing WSL UNC paths to PollWatcher.
func NewDefaultFs() WorkspaceFs {
	return &LocalFs{PollInterval: DefaultPollInterval}
}
