//go:build !windows

package scan

import (
	"io/fs"
	"syscall"
)

func deviceID(info fs.FileInfo) (uint64, bool) {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, false
	}
	return uint64(st.Dev), true //nolint:unconvert // Dev is int32 on darwin
}

func inodeID(info fs.FileInfo) ([2]uint64, uint64, bool) {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return [2]uint64{}, 0, false
	}
	return [2]uint64{uint64(st.Dev), uint64(st.Ino)}, uint64(st.Nlink), true //nolint:unconvert
}

// SkipEntry reports whether a directory entry must not be scanned or acted on:
// symlinks and special files.
func SkipEntry(_ string, e fs.DirEntry) bool {
	return e.Type()&(fs.ModeSymlink|fs.ModeIrregular|fs.ModeDevice|fs.ModeNamedPipe|fs.ModeSocket|fs.ModeCharDevice) != 0
}

// CloudOnly reports whether a file is a cloud placeholder without local data.
func CloudOnly(fs.FileInfo) bool { return false }
