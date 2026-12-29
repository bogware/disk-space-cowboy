//go:build !windows

package scan

import "time"

func readDir(dir string, needDev bool) ([]dirEntry, time.Time, error) {
	return readDirGeneric(dir, needDev)
}
