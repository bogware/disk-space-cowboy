//go:build !windows

package vdisk

import (
	"context"
	"errors"
)

// Supported reports whether this system can have WSL or Docker Desktop disks.
const Supported = false

// DefaultEnv finds nothing outside Windows: Docker Desktop on macOS keeps a
// sparse disk image that gives space back by itself.
func DefaultEnv(string) Env { return Env{} }

// IsElevated is always false outside Windows.
func IsElevated() bool { return false }

// InUse is always false outside Windows.
func InUse(string) bool { return false }

// Compact is only available on Windows.
func Compact(context.Context, string) (int64, error) {
	return 0, errors.New("compacting virtual disks is only supported on Windows")
}
