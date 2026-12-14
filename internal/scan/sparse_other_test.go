//go:build !windows

package scan

import "os"

// makeSparse is a no-op: extending a file with Truncate leaves a hole on
// Unix file systems that support them.
func makeSparse(*os.File) error { return nil }
