//go:build !windows

package dupes

import (
	"io/fs"
	"syscall"
)

// fileID returns the device and inode of a file, equal for every name of one
// file (hard links, bind mounts, firmlinked paths).
func fileID(_ string, info fs.FileInfo) ([2]uint64, bool) {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return [2]uint64{}, false
	}
	return [2]uint64{uint64(st.Dev), uint64(st.Ino)}, true //nolint:unconvert
}
