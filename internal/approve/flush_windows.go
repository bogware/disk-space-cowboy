//go:build windows

package approve

import (
	"os"

	"golang.org/x/sys/windows"
)

// flushTerminalInput discards keys typed before the prompt appeared, so a
// stray "a" or "y" typed while waiting can't answer an approval.
func flushTerminalInput(f *os.File) {
	_ = windows.FlushConsoleInputBuffer(windows.Handle(f.Fd()))
}
