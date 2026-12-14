//go:build windows

package scan

import (
	"os"

	"golang.org/x/sys/windows"
)

// makeSparse marks f as a sparse file (FSCTL_SET_SPARSE), so later holes
// take no space.
func makeSparse(f *os.File) error {
	var n uint32
	return windows.DeviceIoControl(windows.Handle(f.Fd()), windows.FSCTL_SET_SPARSE, nil, 0, nil, 0, &n, nil)
}
