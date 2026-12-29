//go:build windows

package scan

import (
	"errors"
	"io/fs"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// linkTrackMin is the smallest file remembered by file ID. Listing a folder
// on NTFS gives each file's ID but not its number of hard links, so finding
// the second name of a hard-linked file means remembering every file seen.
// Files below this size are counted per name to keep that memory bounded;
// they are many and small, while the hard links that inflate totals (Git
// objects, package stores, copied disk images) are mostly larger.
const linkTrackMin = 64 << 10

// fileIDBothDirInfo is FILE_ID_BOTH_DIR_INFO.
type fileIDBothDirInfo struct {
	NextEntryOffset uint32
	FileIndex       uint32
	CreationTime    int64
	LastAccessTime  int64
	LastWriteTime   int64
	ChangeTime      int64
	EndOfFile       int64
	AllocationSize  int64
	FileAttributes  uint32
	FileNameLength  uint32
	EaSize          uint32 // the reparse tag, for reparse points
	ShortNameLength int8
	_               int8
	ShortName       [12]uint16
	FileID          uint64
	FileName        [1]uint16
}

const (
	reparseTagNameSurrogate = 0x20000000 // symlinks, junctions, mount points
	cloudAttributes         = fileAttributeOffline | fileAttributeRecallOnOpen | fileAttributeRecallOnDataAccess
)

var errListUnsupported = errors.New("folder listing with file IDs is not supported here")

// readDir lists dir with the file ID of every entry, so hard links can be
// counted once, falling back to os.ReadDir where the file system can't
// (some network shares). It also returns dir's own modification time.
func readDir(dir string, needDev bool) ([]dirEntry, time.Time, error) {
	out, mod, err := readDirIDs(dir)
	if errors.Is(err, errListUnsupported) {
		return readDirGeneric(dir, needDev)
	}
	return out, mod, err
}

func readDirIDs(dir string) (out []dirEntry, mod time.Time, err error) {
	name, err := windows.UTF16PtrFromString(longPath(dir))
	if err != nil {
		return nil, mod, &fs.PathError{Op: "open", Path: dir, Err: err}
	}
	h, err := windows.CreateFile(name, windows.FILE_LIST_DIRECTORY,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return nil, mod, &fs.PathError{Op: "open", Path: dir, Err: err}
	}
	defer func() { _ = windows.CloseHandle(h) }()
	// The folder's own time, from the handle already open: a parent's
	// listing holds a copy that NTFS updates lazily.
	var fi windows.ByHandleFileInformation
	if windows.GetFileInformationByHandle(h, &fi) == nil {
		mod = time.Unix(0, fi.LastWriteTime.Nanoseconds())
	}

	// The buffer must be 8-byte aligned, or Windows fails the call with
	// ERROR_NOACCESS; a []byte (which may live on the stack) isn't always.
	buf := make([]uint64, 8<<10)
	base := unsafe.Pointer(&buf[0])
	for first := true; ; first = false {
		err := windows.GetFileInformationByHandleEx(h, windows.FileIdBothDirectoryInfo, (*byte)(base), uint32(len(buf)*8))
		if errors.Is(err, windows.ERROR_NO_MORE_FILES) {
			return out, mod, nil
		}
		if err != nil {
			if first && (errors.Is(err, windows.ERROR_INVALID_PARAMETER) ||
				errors.Is(err, windows.ERROR_INVALID_FUNCTION) || errors.Is(err, windows.ERROR_NOT_SUPPORTED)) {
				return nil, mod, errListUnsupported
			}
			return out, mod, &fs.PathError{Op: "readdir", Path: dir, Err: err}
		}
		for off := 0; ; {
			e := (*fileIDBothDirInfo)(unsafe.Add(base, off))
			if de, ok := toEntry(e); ok {
				out = append(out, de)
			}
			if e.NextEntryOffset == 0 {
				break
			}
			off += int(e.NextEntryOffset)
		}
	}
}

func toEntry(e *fileIDBothDirInfo) (dirEntry, bool) {
	name := windows.UTF16ToString(unsafe.Slice(&e.FileName[0], e.FileNameLength/2))
	if name == "." || name == ".." {
		return dirEntry{}, false
	}
	a := e.FileAttributes
	de := dirEntry{name: name}
	switch {
	case a&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 && e.EaSize&reparseTagNameSurrogate != 0:
		// Symlinks, junctions and mount points point elsewhere. Other reparse
		// points, such as OneDrive files, are real content.
		de.skip = true
	case a&windows.FILE_ATTRIBUTE_DIRECTORY != 0:
		de.dir = true
		de.mod = time.Unix(0, (e.LastWriteTime-116444736000000000)*100)
	case a&windows.FILE_ATTRIBUTE_DEVICE != 0:
		de.skip = true
	default:
		de.size = e.EndOfFile
		if a&(windows.FILE_ATTRIBUTE_SPARSE_FILE|windows.FILE_ATTRIBUTE_COMPRESSED) != 0 && e.AllocationSize < de.size {
			// A sparse file (e.g. a preallocated, unfinished download) or a
			// compressed one occupies less than its length.
			de.size = e.AllocationSize
		}
		de.mod = time.Unix(0, (e.LastWriteTime-116444736000000000)*100)
		de.cloud = a&cloudAttributes != 0
		if de.size >= linkTrackMin {
			de.id, de.linked = [2]uint64{0, e.FileID}, true
		}
	}
	return de, true
}

// longPath adds the \\?\ prefix Windows needs for paths near MAX_PATH.
func longPath(p string) string {
	if len(p) < 248 || strings.HasPrefix(p, `\\?\`) {
		return p
	}
	if strings.HasPrefix(p, `\\`) {
		return `\\?\UNC\` + p[2:]
	}
	return `\\?\` + p
}
