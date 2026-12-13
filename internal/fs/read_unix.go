//go:build unix

package fs

import (
	"errors"
	"io"
	"os"
	"syscall"
)

func readRegularFileBounded(path string, maxBytes int64) ([]byte, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, ErrNonRegularFile
	}
	if maxBytes > 0 && info.Size() > maxBytes {
		return nil, ErrFileTooLarge
	}

	var fd int
	for {
		fd, err = syscall.Open(path, syscall.O_RDONLY|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
		if errors.Is(err, syscall.EINTR) {
			continue
		}
		if err != nil {
			return nil, err
		}
		break
	}
	f := os.NewFile(uintptr(fd), path)
	defer func() { _ = f.Close() }()

	fstat, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !fstat.Mode().IsRegular() {
		return nil, ErrNonRegularFile
	}
	if maxBytes > 0 && fstat.Size() > maxBytes {
		return nil, ErrFileTooLarge
	}

	var r io.Reader = f
	if maxBytes > 0 {
		r = io.LimitReader(f, maxBytes+1)
	}
	data, err := io.ReadAll(r)
	if err != nil {
		return nil, err
	}
	if maxBytes > 0 && int64(len(data)) > maxBytes {
		return nil, ErrFileTooLarge
	}
	return data, nil
}
