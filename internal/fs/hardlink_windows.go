//go:build windows

package fs

import (
	iofs "io/fs"
	"syscall"
)

const fileReadAttributes = 0x0080

func fileLinkCount(_ iofs.FileInfo, path string) uint64 {
	if path == "" {
		return 1
	}
	p16, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return 1
	}
	h, err := syscall.CreateFile(
		p16,
		fileReadAttributes,
		syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE|syscall.FILE_SHARE_DELETE,
		nil,
		syscall.OPEN_EXISTING,
		syscall.FILE_ATTRIBUTE_NORMAL,
		0,
	)
	if err != nil {
		return 1
	}
	defer func() { _ = syscall.CloseHandle(h) }()

	var data syscall.ByHandleFileInformation
	if err := syscall.GetFileInformationByHandle(h, &data); err != nil || data.NumberOfLinks == 0 {
		return 1
	}
	return uint64(data.NumberOfLinks)
}
