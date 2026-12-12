//go:build !windows && !linux && !darwin && !freebsd && !netbsd && !openbsd && !dragonfly

package approve

import "os"

func flushTerminalInput(*os.File) {}
