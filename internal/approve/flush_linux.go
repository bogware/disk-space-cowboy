//go:build linux

package approve

import (
	"os"

	"golang.org/x/sys/unix"
)

// flushTerminalInput discards keys typed before the prompt appeared, so a
// stray "a" or "y" typed while waiting can't answer an approval.
func flushTerminalInput(f *os.File) {
	_ = unix.IoctlSetInt(int(f.Fd()), unix.TCFLSH, unix.TCIFLUSH)
}
