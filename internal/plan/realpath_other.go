//go:build !windows

package plan

import "path/filepath"

// realPath resolves symlinks in p.
func realPath(p string) (string, error) { return filepath.EvalSymlinks(p) }
