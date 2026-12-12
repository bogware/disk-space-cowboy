//go:build !windows && !linux && !darwin

package trash

import "os"

// renameNoReplace moves from to to, failing if to exists (best effort).
func renameNoReplace(from, to string) error {
	if _, err := os.Lstat(to); err == nil {
		return os.ErrExist
	}
	return os.Rename(from, to)
}
