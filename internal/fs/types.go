package fs

import (
	"context"
	"errors"
	"fmt"
	"os"
)

var (
	ErrNotFound       = errors.New("path not found")
	ErrInvalidPath    = errors.New("invalid path")
	ErrInvalidUTF8    = errors.New("invalid UTF-8 content")
	ErrWatch          = errors.New("watch error")
	ErrNonRegularFile = errors.New("non-regular file")
	ErrFileTooLarge   = errors.New("file exceeds maximum allowed size")
)

const (
	DefaultMaxDocumentBytes int64 = 32 << 20
	DefaultMaxBinaryBytes   int64 = 64 << 20
)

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

type ListDirOptions struct {
	MaxDepth   int // Defaults to DefaultMaxDepth (6) when <= 0.
	MaxEntries int // Defaults to DefaultMaxEntries (5000) when <= 0.
}

func DefaultListDirOptions() ListDirOptions {
	return ListDirOptions{
		MaxDepth:   DefaultMaxDepth,
		MaxEntries: DefaultMaxEntries,
	}
}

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

type DirEntry struct {
	Path     string     `json:"path"`
	Name     string     `json:"name"`
	IsDir    bool       `json:"is_dir"`
	Children []DirEntry `json:"children,omitempty"`
}

type AssetKind uint8

const (
	AssetLocal AssetKind = iota
	AssetDataURI
	AssetExternal
)

type ResolvedAsset struct {
	Kind      AssetKind
	LocalPath string
	RawURI    string
}

type WatchOp uint8

const (
	WatchCreated WatchOp = iota
	WatchModified
	WatchRemoved
)

type WatchEvent struct {
	Path string
	Op   WatchOp
}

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
	Rename(ctx context.Context, oldPath, newPath string) error
	Watch(ctx context.Context, path string) (events <-chan WatchEvent, stop func(), err error)
}

func NewDefaultFs() WorkspaceFs {
	return &LocalFs{PollInterval: DefaultPollInterval}
}
