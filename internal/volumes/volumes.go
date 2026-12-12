// Package volumes lists mounted filesystems with usage, records usage history
// locally and forecasts when a volume will fill up.
package volumes

import (
	"context"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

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

// usageTimeout bounds how long one mount may take to report its usage.
const usageTimeout = 3 * time.Second

// List returns real, mounted volumes sorted by mountpoint. Mounts that don't
// answer within a few seconds (dead network drives) are left out.
func List(ctx context.Context) ([]Volume, error) {
	parts, err := disk.PartitionsWithContext(ctx, false)
	if err != nil && len(parts) == 0 {
		return nil, err
	}
	seen := map[string]bool{}
	var todo []disk.PartitionStat
	for _, p := range parts {
		if pseudoFS[strings.ToLower(p.Fstype)] || seen[p.Mountpoint] || skipMount(p.Mountpoint) {
			continue
		}
		seen[p.Mountpoint] = true
		todo = append(todo, p)
	}
	// Query every mount at once, each with a deadline: a disconnected network
	// drive or hung NFS mount must not stall the whole listing.
	results := make([]*Volume, len(todo))
	var wg sync.WaitGroup
	for i, p := range todo {
		wg.Add(1)
		go func() {
			defer wg.Done()
			done := make(chan *disk.UsageStat, 1)
			go func() {
				u, err := disk.UsageWithContext(ctx, p.Mountpoint)
				if err != nil {
					u = nil
				}
				done <- u
			}()
			var u *disk.UsageStat
			select {
			case u = <-done:
			case <-time.After(usageTimeout):
			case <-ctx.Done():
			}
			if u == nil || u.Total == 0 {
				return
			}
			v := &Volume{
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
			results[i] = v
		}()
	}
	wg.Wait()
	var out []Volume
	for _, v := range results {
		if v != nil {
			out = append(out, *v)
		}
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
		within := cmpPath == cmpMp || strings.HasPrefix(cmpPath, strings.TrimSuffix(cmpMp, string(filepath.Separator))+string(filepath.Separator))
		if within && (best == nil || len(mp) > len(best.Mountpoint)) {
			best = &vols[i]
		}
	}
	return best
}
