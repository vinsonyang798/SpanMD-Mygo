//go:build !unix && !windows

package fs

import iofs "io/fs"

func fileLinkCount(_ iofs.FileInfo, _ string) uint64 {
	return 1
}
