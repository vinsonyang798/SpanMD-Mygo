//go:build unix

package fs

import (
	iofs "io/fs"
	"syscall"
)

func fileLinkCount(info iofs.FileInfo, _ string) uint64 {
	if info == nil {
		return 1
	}
	if st, ok := info.Sys().(*syscall.Stat_t); ok && st.Nlink > 0 {
		return uint64(st.Nlink)
	}
	return 1
}
