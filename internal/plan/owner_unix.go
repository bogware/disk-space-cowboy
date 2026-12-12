//go:build !windows

package plan

import (
	"os"
	"syscall"
)

// ownedByOther reports whether info belongs to a different user.
func ownedByOther(info os.FileInfo) bool {
	st, ok := info.Sys().(*syscall.Stat_t)
	return ok && int(st.Uid) != os.Getuid()
}
