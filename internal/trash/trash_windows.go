//go:build windows

package trash

import (
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
)

const osTrashName = "Recycle Bin"

var (
	shell32                = windows.NewLazySystemDLL("shell32.dll")
	procSHFileOperationW   = shell32.NewProc("SHFileOperationW")
	procSHEmptyRecycleBinW = shell32.NewProc("SHEmptyRecycleBinW")
	procSHQueryRecycleBinW = shell32.NewProc("SHQueryRecycleBinW")
)

// shFileOpStruct mirrors SHFILEOPSTRUCTW for 64-bit Windows (natural alignment).
type shFileOpStruct struct {
	hwnd                  uintptr
	wFunc                 uint32
	pFrom                 *uint16
	pTo                   *uint16
	fFlags                uint16
	fAnyOperationsAborted int32
	hNameMappings         uintptr
	lpszProgressTitle     *uint16
}

const (
	foDelete           = 0x0003
	fofSilent          = 0x0004
	fofNoConfirmation  = 0x0010
	fofAllowUndo       = 0x0040
	fofNoErrorUI       = 0x0400
	fofWantNukeWarning = 0x4000
)

func trash(path string) (Record, error) {
	vol := filepath.VolumeName(path)
	if vol == "" || strings.HasPrefix(vol, `\\`) {
		return Record{}, fmt.Errorf("%w: %s is on a network path", ErrUnsupported, path)
	}
	root, _ := windows.UTF16PtrFromString(vol + `\`)
	switch windows.GetDriveType(root) {
	case windows.DRIVE_REMOTE:
		return Record{}, fmt.Errorf("%w: %s is on a network drive", ErrUnsupported, path)
	case windows.DRIVE_REMOVABLE:
		// Removable drives have no Recycle Bin: Windows would delete outright.
		return Record{}, fmt.Errorf("%w: %s is on a removable drive, which has no Recycle Bin", ErrUnsupported, path)
	}

	from := utf16.Encode([]rune(path))
	from = append(from, 0, 0) // double-NUL terminated list
	op := shFileOpStruct{
		wFunc: foDelete,
		pFrom: &from[0],
		// FOF_WANTNUKEWARNING makes Windows ask before it would destroy a
		// file that cannot be recycled, so nothing is lost silently.
		fFlags: fofAllowUndo | fofNoConfirmation | fofSilent | fofNoErrorUI | fofWantNukeWarning,
	}
	started := time.Now().Add(-2 * time.Second)
	r, _, _ := procSHFileOperationW.Call(uintptr(unsafe.Pointer(&op)))
	if r != 0 {
		return Record{}, fmt.Errorf("recycle %s: shell error 0x%x", path, r)
	}
	if op.fAnyOperationsAborted != 0 {
		return Record{}, fmt.Errorf("recycle %s: cancelled", path)
	}
	if _, err := os.Lstat(path); err == nil {
		return Record{}, fmt.Errorf("recycle %s: item still present after recycling", path)
	}
	rec := Record{Original: path, Method: "recycle-bin"}
	if r, i, ok := findRecycled(vol, path, started); ok {
		rec.TrashedPath, rec.MetaPath = r, i
	} else {
		rec.Unverified = true
	}
	return rec, nil
}

// findRecycled locates the $R/$I pair the shell created for original by
// parsing the $I metadata files in the user's Recycle Bin folder.
func findRecycled(vol, original string, since time.Time) (rPath, iPath string, ok bool) {
	sid, err := currentSID()
	if err != nil {
		return "", "", false
	}
	dir := filepath.Join(vol+`\`, "$Recycle.Bin", sid)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", "", false
	}
	var best time.Time
	for _, e := range entries {
		name := e.Name()
		if !strings.HasPrefix(name, "$I") {
			continue
		}
		p := filepath.Join(dir, name)
		orig, deleted, err := parseIFile(p)
		if err != nil || !strings.EqualFold(orig, original) || deleted.Before(since) {
			continue
		}
		if deleted.After(best) {
			best = deleted
			rPath = filepath.Join(dir, "$R"+name[2:])
			iPath = p
			ok = true
		}
	}
	return rPath, iPath, ok
}

// parseIFile decodes a Recycle Bin $I metadata file (format v1 or v2).
func parseIFile(p string) (string, time.Time, error) {
	b, err := os.ReadFile(p)
	if err != nil {
		return "", time.Time{}, err
	}
	if len(b) < 24 {
		return "", time.Time{}, fmt.Errorf("short $I file")
	}
	version := binary.LittleEndian.Uint64(b[0:8])
	ft := windows.Filetime{
		LowDateTime:  binary.LittleEndian.Uint32(b[16:20]),
		HighDateTime: binary.LittleEndian.Uint32(b[20:24]),
	}
	deleted := time.Unix(0, ft.Nanoseconds())
	var nameBytes []byte
	switch version {
	case 1:
		nameBytes = b[24:]
	case 2:
		if len(b) < 28 {
			return "", time.Time{}, fmt.Errorf("short $I file")
		}
		n := int(binary.LittleEndian.Uint32(b[24:28]))
		end := 28 + n*2
		if end > len(b) {
			end = len(b)
		}
		nameBytes = b[28:end]
	default:
		return "", time.Time{}, fmt.Errorf("unknown $I version %d", version)
	}
	u := make([]uint16, len(nameBytes)/2)
	for i := range u {
		u[i] = binary.LittleEndian.Uint16(nameBytes[i*2:])
	}
	return windows.UTF16ToString(u), deleted, nil
}

func currentSID() (string, error) {
	tok := windows.GetCurrentProcessToken()
	u, err := tok.GetTokenUser()
	if err != nil {
		return "", err
	}
	return u.User.Sid.String(), nil
}

// shQueryRBInfo mirrors SHQUERYRBINFO.
type shQueryRBInfo struct {
	cbSize      uint32
	_           uint32
	i64Size     int64
	i64NumItems int64
}

// Usage reports bytes and item count in the Recycle Bin for all drives.
func Usage() (bytes int64, items int64, err error) {
	info := shQueryRBInfo{cbSize: uint32(unsafe.Sizeof(shQueryRBInfo{}))}
	r, _, _ := procSHQueryRecycleBinW.Call(0, uintptr(unsafe.Pointer(&info)))
	if r != 0 {
		return 0, 0, fmt.Errorf("query recycle bin: 0x%x", r)
	}
	return info.i64Size, info.i64NumItems, nil
}

// Empty permanently empties the Recycle Bin on all drives.
func Empty() error {
	const (
		sherbNoConfirmation = 0x1
		sherbNoProgressUI   = 0x2
		sherbNoSound        = 0x4
	)
	r, _, _ := procSHEmptyRecycleBinW.Call(0, 0, sherbNoConfirmation|sherbNoProgressUI|sherbNoSound)
	// S_OK, or E_UNEXPECTED (0x8000FFFF) when already empty.
	if r != 0 && uint32(r) != 0x8000FFFF {
		return fmt.Errorf("empty recycle bin: 0x%x", r)
	}
	return nil
}
