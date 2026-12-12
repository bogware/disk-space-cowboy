//go:build windows

package dupes

import (
	"io/fs"

	"golang.org/x/sys/windows"
)

// fileID returns the volume serial number and file index of path, which are
// equal for every name of one file (hard links, junctioned or subst'd
// aliases). The handle has no data access, so cloud files are not downloaded.
func fileID(path string, _ fs.FileInfo) ([2]uint64, bool) {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return [2]uint64{}, false
	}
	h, err := windows.CreateFile(name, 0,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return [2]uint64{}, false
	}
	defer func() { _ = windows.CloseHandle(h) }()
	var d windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &d); err != nil {
		return [2]uint64{}, false
	}
	return [2]uint64{uint64(d.VolumeSerialNumber), uint64(d.FileIndexHigh)<<32 | uint64(d.FileIndexLow)}, true
}
