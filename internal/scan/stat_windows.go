//go:build windows

package scan

import (
	"io/fs"
	"os"
	"syscall"
)

// On Windows, mount points and junctions are never descended into (see
// SkipEntry), so a device check is unnecessary.
func deviceID(fs.FileInfo) (uint64, bool) { return 0, false }

// The scanner gets file IDs while listing folders (see readdir_windows.go);
// a FileInfo carries none, so the os.ReadDir fallback counts sizes per name.
func inodeID(fs.FileInfo) ([2]uint64, uint64, bool) { return [2]uint64{}, 0, false }

// diskSize is used only by the os.ReadDir fallback, which has no allocation
// size; the listing in readdir_windows.go accounts for sparse files.
func diskSize(info fs.FileInfo) int64 { return info.Size() }

// SkipEntry reports whether a directory entry must not be scanned or acted on.
// Symlinks and junctions/mount points are skipped. Other reparse points (Go
// reports them as irregular), such as OneDrive cloud files, are real content
// and are scanned.
func SkipEntry(full string, e fs.DirEntry) bool {
	t := e.Type()
	if t&(fs.ModeSymlink|fs.ModeDevice|fs.ModeNamedPipe|fs.ModeSocket|fs.ModeCharDevice) != 0 {
		return true
	}
	if t&fs.ModeIrregular != 0 {
		// Junctions and mount points resolve with Readlink; cloud files do not.
		if _, err := os.Readlink(full); err == nil {
			return true
		}
	}
	return false
}

const (
	fileAttributeOffline            = 0x00001000
	fileAttributeRecallOnOpen       = 0x00040000
	fileAttributeRecallOnDataAccess = 0x00400000
)

// CloudOnly reports whether a file is a cloud placeholder (online-only) whose
// data is not stored locally.
func CloudOnly(info fs.FileInfo) bool {
	d, ok := info.Sys().(*syscall.Win32FileAttributeData)
	if !ok {
		return false
	}
	return d.FileAttributes&(fileAttributeOffline|fileAttributeRecallOnOpen|fileAttributeRecallOnDataAccess) != 0
}

// HasData reports whether an entry that SkipEntry let through holds file
// content: a regular file, or (on Windows) a non-directory reparse point such
// as a hydrated OneDrive file, which Go reports as irregular.
func HasData(info fs.FileInfo) bool {
	t := info.Mode().Type()
	return t == 0 || t == fs.ModeIrregular
}
