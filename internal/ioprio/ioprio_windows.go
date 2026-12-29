//go:build windows

package ioprio

import "golang.org/x/sys/windows"

// Background processing mode lowers the I/O (and memory) priority of every
// thread of the process; it needs no privileges.
const (
	processModeBackgroundBegin = 0x00100000
	processModeBackgroundEnd   = 0x00200000
)

func background() (func(), bool) {
	h := windows.CurrentProcess()
	if err := windows.SetPriorityClass(h, processModeBackgroundBegin); err != nil {
		return func() {}, false
	}
	return func() { _ = windows.SetPriorityClass(h, processModeBackgroundEnd) }, true
}
