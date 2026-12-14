//go:build !windows

package scan

func readDir(dir string, needDev bool) ([]dirEntry, error) { return readDirGeneric(dir, needDev) }
