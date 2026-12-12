// Package trash moves files to the operating system's trash (Windows Recycle
// Bin, macOS Trash, freedesktop.org XDG Trash) and restores them.
//
// Each successful Trash call returns a Record carrying enough information for
// Restore to put the item back where it was.
package trash

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// Record describes a trashed item.
type Record struct {
	Original    string `json:"original"`
	TrashedPath string `json:"trashed_path,omitempty"`
	MetaPath    string `json:"meta_path,omitempty"`
	Method      string `json:"method"`
	// Unverified is set when the item left its place but its trash entry
	// could not be found, so it may have been deleted permanently.
	Unverified bool `json:"unverified,omitempty"`
}

// ErrUnsupported is returned when the item cannot be moved to a trash on this
// volume (for example a network share without a Recycle Bin).
var ErrUnsupported = errors.New("no trash available for this location")

// Trash moves path to the OS trash. path must be absolute.
func Trash(path string) (Record, error) {
	if !filepath.IsAbs(path) {
		return Record{}, fmt.Errorf("trash: path must be absolute: %s", path)
	}
	if _, err := os.Lstat(path); err != nil {
		return Record{}, err
	}
	return trash(filepath.Clean(path))
}

// Restore moves a trashed item back to its original location. It refuses to
// overwrite anything that now exists at the original path.
func Restore(r Record) error {
	if r.TrashedPath == "" {
		return fmt.Errorf("location in trash unknown for %s: restore it from the %s instead", r.Original, osTrashName)
	}
	if _, err := os.Lstat(r.Original); err == nil {
		return fmt.Errorf("cannot restore %s: something already exists there", r.Original)
	}
	if _, err := os.Lstat(r.TrashedPath); err != nil {
		return fmt.Errorf("cannot restore %s: no longer in trash (emptied?)", r.Original)
	}
	if err := os.MkdirAll(filepath.Dir(r.Original), 0o755); err != nil {
		return err
	}
	if err := renameNoReplace(r.TrashedPath, r.Original); err != nil {
		return fmt.Errorf("restore %s: %w", r.Original, err)
	}
	if r.MetaPath != "" {
		_ = os.Remove(r.MetaPath)
	}
	return nil
}

// Name is the user-facing name of the OS trash.
func Name() string { return osTrashName }
