//go:build !windows && !linux

package ioprio

// macOS needs setiopolicy_np (cgo) to change I/O priority; other systems
// have no portable call.
func background() (func(), bool) { return func() {}, false }
