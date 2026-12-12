//go:build darwin || freebsd || netbsd || openbsd || dragonfly

package approve

import (
	"os"

	"golang.org/x/sys/unix"
)

// flushTerminalInput discards keys typed before the prompt appeared, so a
// stray "a" or "y" typed while waiting can't answer an approval.
func flushTerminalInput(f *os.File) {
	const fread = 0x1 // FREAD from <sys/fcntl.h>
	_ = unix.IoctlSetPointerInt(int(f.Fd()), unix.TIOCFLUSH, fread)
}
