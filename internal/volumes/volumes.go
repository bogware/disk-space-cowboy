// Package volumes lists mounted filesystems with usage, records usage history
// locally and forecasts when a volume will fill up.
package volumes

import (
	"context"
	"runtime"
	"sort"
	"strings"

	"github.com/shirou/gopsutil/v4/disk"
)

// Volume describes one mounted filesystem.
type Volume struct {
	Mountpoint string  `json:"mountpoint"`
	Device     string  `json:"device"`
	FSType     string  `json:"fstype"`
	Total      int64   `json:"total"`
	Used       int64   `json:"used"`
	Free       int64   `json:"free"`
	UsedRatio  float64 `json:"used_ratio"`
	ReadOnly   bool    `json:"read_only,omitempty"`
	// Forecast is filled from history when enough samples exist.
	Forecast *Forecast `json:"forecast,omitempty"`
}

// pseudo filesystems that never hold user data.
var pseudoFS = map[string]bool{
	"proc": true, "sysfs": true, "devtmpfs": true, "devpts": true, "tmpfs": true,
	"cgroup": true, "cgroup2": true, "securityfs": true, "pstore": true, "debugfs": true,
	"tracefs": true, "configfs": true, "fusectl": true, "mqueue": true, "hugetlbfs": true,
	"bpf": true, "autofs": true, "binfmt_misc": true, "squashfs": true, "overlay": true,
	"nsfs": true, "ramfs": true, "rpc_pipefs": true, "efivarfs": true, "devfs": true,
	"nullfs": true, "fdescfs": true, "selinuxfs": true,
}

// List returns real, mounted volumes sorted by mountpoint.
func List(ctx context.Context) ([]Volume, error) {
	parts, err := disk.PartitionsWithContext(ctx, false)
	if err != nil && len(parts) == 0 {
		return nil, err
	}
	seen := map[string]bool{}
	var out []Volume
	for _, p := range parts {
		if pseudoFS[strings.ToLower(p.Fstype)] || seen[p.Mountpoint] {
			continue
		}
		if skipMount(p.Mountpoint) {
			continue
		}
		u, err := disk.UsageWithContext(ctx, p.Mountpoint)
		if err != nil || u.Total == 0 {
			continue
		}
		seen[p.Mountpoint] = true
		v := Volume{
			Mountpoint: p.Mountpoint,
			Device:     p.Device,
			FSType:     p.Fstype,
			Total:      int64(u.Total),
			Used:       int64(u.Used),
			Free:       int64(u.Free),
			UsedRatio:  u.UsedPercent / 100,
		}
		for _, o := range p.Opts {
			if o == "ro" {
				v.ReadOnly = true
			}
		}
		out = append(out, v)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Mountpoint < out[j].Mountpoint })
	return out, nil
}

// skipMount hides OS-internal mounts that clutter the list on macOS and Linux.
func skipMount(mp string) bool {
	switch runtime.GOOS {
	case "darwin":
		// APFS system/VM/preboot volumes share the container with "/".
		return strings.HasPrefix(mp, "/System/Volumes/") && mp != "/System/Volumes/Data"
	case "linux":
		return strings.HasPrefix(mp, "/snap/") || strings.HasPrefix(mp, "/var/lib/docker/") ||
			strings.HasPrefix(mp, "/run/") || strings.HasPrefix(mp, "/boot/efi")
	}
	return false
}

// ForPath returns the volume containing path (longest mountpoint prefix).
func ForPath(vols []Volume, path string) *Volume {
	var best *Volume
	lp := strings.ToLower(path)
	for i := range vols {
		mp := vols[i].Mountpoint
		cmpPath, cmpMp := path, mp
		if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
			cmpPath, cmpMp = lp, strings.ToLower(mp)
		}
		if strings.HasPrefix(cmpPath, cmpMp) && (best == nil || len(mp) > len(best.Mountpoint)) {
			best = &vols[i]
		}
	}
	return best
}
