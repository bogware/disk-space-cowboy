//go:build !windows

package disk

import (
	"strconv"
	"syscall"
)

func volumeKey(path string) string {
	var st syscall.Stat_t
	if err := syscall.Stat(path, &st); err != nil {
		return ""
	}
	return strconv.FormatUint(uint64(st.Dev), 10) //nolint:unconvert // Dev is int32 on darwin
}
