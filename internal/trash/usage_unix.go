//go:build !windows

package trash

import (
	"io/fs"
	"path/filepath"
)

// dirUsage sums file sizes below dir and counts its top-level items.
func dirUsage(dir string) (bytes int64, items int64, err error) {
	err = filepath.WalkDir(dir, func(p string, d fs.DirEntry, werr error) error {
		if werr != nil {
			if p == dir {
				return werr
			}
			return nil
		}
		if filepath.Dir(p) == dir {
			items++
		}
		if d.Type().IsRegular() {
			if info, e := d.Info(); e == nil {
				bytes += info.Size()
			}
		}
		return nil
	})
	return bytes, items, err
}
