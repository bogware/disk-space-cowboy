//go:build darwin

package trash

import (
	"os"

	"golang.org/x/sys/unix"
)

// renameNoReplace moves from to to, failing if to exists.
func renameNoReplace(from, to string) error {
	if err := unix.RenamexNp(from, to, unix.RENAME_EXCL); err != nil {
		return &os.LinkError{Op: "rename", Old: from, New: to, Err: err}
	}
	return nil
}
