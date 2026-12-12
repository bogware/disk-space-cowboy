//go:build !windows && !darwin

package scan

import "syscall"

func dataless(*syscall.Stat_t) bool { return false }
