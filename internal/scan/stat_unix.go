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

// diskSize is the file's length, or the space its blocks occupy when that is
// less: sparse files and transparently compressed ones (APFS, ZFS, btrfs).
func diskSize(info fs.FileInfo) int64 {
	size := info.Size()
	if st, ok := info.Sys().(*syscall.Stat_t); ok && st.Blocks > 0 && st.Blocks*512 < size {
		return st.Blocks * 512
	}
	return size
}

// SkipEntry reports whether a directory entry must not be scanned or acted on:
// symlinks and special files.
func SkipEntry(_ string, e fs.DirEntry) bool {
	return e.Type()&(fs.ModeSymlink|fs.ModeIrregular|fs.ModeDevice|fs.ModeNamedPipe|fs.ModeSocket|fs.ModeCharDevice) != 0
}

// CloudOnly reports whether a file has no local data: a macOS "dataless"
// cloud placeholder (iCloud Drive, File Provider apps), or any file with a
// size but no allocated blocks. Reading such a file would download it.
func CloudOnly(info fs.FileInfo) bool {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok || info.Size() == 0 {
		return false
	}
	return st.Blocks == 0 || dataless(st)
}

// HasData reports whether info is a regular file.
func HasData(info fs.FileInfo) bool { return info.Mode().IsRegular() }
