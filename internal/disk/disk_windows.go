//go:build windows

package disk

import (
	"path/filepath"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	ioctlStorageQueryProperty        = 0x2D1400
	storageDeviceSeekPenaltyProperty = 7
	propertyStandardQuery            = 0
)

type storagePropertyQuery struct {
	PropertyID           uint32
	QueryType            uint32
	AdditionalParameters [1]byte
}

type deviceSeekPenaltyDescriptor struct {
	Version           uint32
	Size              uint32
	IncursSeekPenalty byte
}

// volumeName returns "E:" for a path on drive E, or "" for UNC paths.
func volumeName(path string) string {
	abs, err := filepath.Abs(path)
	if err != nil {
		return ""
	}
	v := filepath.VolumeName(abs)
	if len(v) != 2 || v[1] != ':' {
		return ""
	}
	return strings.ToUpper(v)
}

func seekPenalty(path string) (bool, bool) {
	v := volumeName(path)
	if v == "" {
		return false, false
	}
	name, err := windows.UTF16PtrFromString(`\\.\` + v)
	if err != nil {
		return false, false
	}
	// No access rights are needed to query storage properties, so this works
	// without elevation.
	h, err := windows.CreateFile(name, 0, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE,
		nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		return false, false
	}
	defer func() { _ = windows.CloseHandle(h) }()
	q := storagePropertyQuery{PropertyID: storageDeviceSeekPenaltyProperty, QueryType: propertyStandardQuery}
	var d deviceSeekPenaltyDescriptor
	var n uint32
	err = windows.DeviceIoControl(h, ioctlStorageQueryProperty,
		(*byte)(unsafe.Pointer(&q)), uint32(unsafe.Sizeof(q)),
		(*byte)(unsafe.Pointer(&d)), uint32(unsafe.Sizeof(d)), &n, nil)
	// Volumes spanning several disks fail here: their answer is unknown.
	if err != nil || n < uint32(unsafe.Offsetof(d.IncursSeekPenalty))+1 {
		return false, false
	}
	return d.IncursSeekPenalty != 0, true
}

func volumeKey(path string) string { return volumeName(path) }
