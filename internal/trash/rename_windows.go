//go:build windows

package trash

import "golang.org/x/sys/windows"

// renameNoReplace moves from to to, failing if to exists.
func renameNoReplace(from, to string) error {
	f, err := windows.UTF16PtrFromString(from)
	if err != nil {
		return err
	}
	t, err := windows.UTF16PtrFromString(to)
	if err != nil {
		return err
	}
	// No MOVEFILE_REPLACE_EXISTING: an existing destination is an error.
	return windows.MoveFileEx(f, t, 0)
}
