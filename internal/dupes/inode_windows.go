//go:build windows

package dupes

import "io/fs"

func inode(fs.FileInfo) ([2]uint64, bool) { return [2]uint64{}, false }
