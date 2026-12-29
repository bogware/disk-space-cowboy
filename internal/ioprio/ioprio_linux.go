//go:build linux

package ioprio

import (
	"os"
	"strconv"

	"golang.org/x/sys/unix"
)

const (
	ioprioWhoProcess = 1
	ioprioClassShift = 13
	ioprioClassBE    = 2
	// Lowest best-effort level: unlike the idle class, it still makes
	// progress when other programs keep the disk busy.
	lowest = ioprioClassBE<<ioprioClassShift | 7
)

// background sets the priority on every thread; threads started later
// inherit it from the thread that creates them.
func background() (func(), bool) {
	tids := threads()
	ok := false
	for _, tid := range tids {
		if set(tid, lowest) == nil {
			ok = true
		}
	}
	if !ok {
		return func() {}, false
	}
	return func() {
		for _, tid := range threads() {
			_ = set(tid, 0) // none: follow the CPU priority again
		}
	}, true
}

func threads() []int {
	ents, err := os.ReadDir("/proc/self/task")
	if err != nil {
		return []int{0}
	}
	var out []int
	for _, e := range ents {
		if id, err := strconv.Atoi(e.Name()); err == nil {
			out = append(out, id)
		}
	}
	return out
}

func set(tid, prio int) error {
	_, _, errno := unix.Syscall(unix.SYS_IOPRIO_SET, ioprioWhoProcess, uintptr(tid), uintptr(prio))
	if errno != 0 {
		return errno
	}
	return nil
}
