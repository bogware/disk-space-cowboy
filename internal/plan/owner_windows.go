//go:build windows

package plan

import "os"

// ownedByOther is not checked on Windows: other users' files are protected by
// ACLs and in-use files are locked.
func ownedByOther(os.FileInfo) bool { return false }
