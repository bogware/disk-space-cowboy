// Package vdisk finds the virtual disks behind WSL distributions and Docker
// Desktop on Windows. These .vhdx files grow as the Linux side writes data
// but never shrink by themselves, so they often hold tens of gigabytes the
// Linux side has already freed. Compacting one needs WSL shut down and
// Administrator rights.
package vdisk

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode/utf16"
)

// Disk is one virtual disk file.
type Disk struct {
	Name string `json:"name"`
	// Kind is "wsl" for a WSL distribution or "docker" for Docker Desktop.
	Kind string `json:"kind"`
	Path string `json:"path"`
	// Size is the file's size on the Windows side.
	Size int64 `json:"size"`
	// Used is how much the Linux side is using, or -1 when unknown (it is
	// only measured for distributions that are already running).
	Used    int64 `json:"used"`
	Running bool  `json:"running"`
}

// Reclaimable estimates what compacting would free, or -1 when unknown.
func (d Disk) Reclaimable() int64 {
	if d.Used < 0 || d.Used >= d.Size {
		return -1
	}
	return d.Size - d.Used
}

// Distro is a registered WSL distribution.
type Distro struct {
	Name     string
	BasePath string
	VhdFile  string
	Version  int
}

// Env is what Find needs from the system; DefaultEnv wires the real one.
type Env struct {
	LocalAppData string
	// Distros lists registered WSL distributions.
	Distros func() ([]Distro, error)
	// Running lists the distributions running now.
	Running func(ctx context.Context) ([]string, error)
	// Used asks a running distribution how many bytes its root uses.
	Used func(ctx context.Context, distro string) (int64, error)
	Stat func(string) (os.FileInfo, error)
}

// dockerFiles are Docker Desktop's disks under %LOCALAPPDATA%, newest
// layout first. Older versions registered some as WSL distributions too.
var dockerFiles = []struct{ rel, name string }{
	{"Docker/wsl/disk/docker_data.vhdx", "Docker Desktop data"},
	{"Docker/wsl/data/ext4.vhdx", "Docker Desktop data"},
	{"Docker/wsl/main/ext4.vhdx", "Docker Desktop"},
	{"Docker/wsl/distro/ext4.vhdx", "Docker Desktop"},
}

// Find lists the virtual disks it can see, largest first.
func Find(ctx context.Context, env Env) ([]Disk, error) {
	stat := env.Stat
	if stat == nil {
		stat = os.Stat
	}
	seen := map[string]bool{}
	var out []Disk
	add := func(name, kind, path string) {
		key := strings.ToLower(filepath.Clean(path))
		if seen[key] {
			return
		}
		fi, err := stat(path)
		if err != nil || !fi.Mode().IsRegular() {
			return
		}
		seen[key] = true
		out = append(out, Disk{Name: name, Kind: kind, Path: filepath.Clean(path), Size: fi.Size(), Used: -1})
	}
	var errs []string
	if env.Distros != nil {
		ds, err := env.Distros()
		if err != nil {
			errs = append(errs, "listing WSL distributions: "+err.Error())
		}
		for _, d := range ds {
			if d.Version == 1 || d.BasePath == "" {
				continue // WSL 1 keeps files directly on NTFS, no disk image
			}
			vhd := d.VhdFile
			if vhd == "" {
				vhd = "ext4.vhdx"
			}
			kind := "wsl"
			if strings.HasPrefix(strings.ToLower(d.Name), "docker-desktop") {
				kind = "docker"
			}
			add(d.Name, kind, filepath.Join(cleanBase(d.BasePath), vhd))
		}
	}
	if env.LocalAppData != "" {
		for _, f := range dockerFiles {
			add(f.name, "docker", filepath.Join(env.LocalAppData, filepath.FromSlash(f.rel)))
		}
	}
	if len(out) > 0 && env.Running != nil {
		running, _ := env.Running(ctx)
		for i := range out {
			for _, r := range running {
				if strings.EqualFold(r, out[i].Name) {
					out[i].Running = true
				}
			}
			if out[i].Running && out[i].Kind == "wsl" && env.Used != nil {
				if u, err := env.Used(ctx, out[i].Name); err == nil && u > 0 {
					out[i].Used = u
				}
			}
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Size > out[j].Size })
	var err error
	if len(errs) > 0 {
		err = fmt.Errorf("%s", strings.Join(errs, "; "))
	}
	return out, err
}

// cleanBase strips the \\?\ prefix WSL stores in BasePath.
func cleanBase(p string) string {
	p = strings.TrimPrefix(p, `\\?\UNC\`)
	return strings.TrimPrefix(p, `\\?\`)
}

// ValidPath reports whether path is something Compact may be pointed at:
// an absolute .vhdx path that a diskpart script can quote.
func ValidPath(path string) error {
	if !filepath.IsAbs(path) || !strings.EqualFold(filepath.Ext(path), ".vhdx") {
		return fmt.Errorf("not an absolute .vhdx path: %s", path)
	}
	if strings.ContainsAny(path, "\"\r\n") {
		return fmt.Errorf("path contains characters diskpart cannot take: %s", path)
	}
	return nil
}

// DiskpartScript is the diskpart script that compacts path.
func DiskpartScript(path string) string {
	return fmt.Sprintf("select vdisk file=\"%s\"\r\nattach vdisk readonly\r\ncompact vdisk\r\ndetach vdisk\r\n", path)
}

// Steps explains how to compact disks by hand.
func Steps(disks []Disk) []string {
	steps := []string{
		"Optional, and where most of the win comes from: free space inside first. For Docker, `docker system prune` " +
			"(dscowboy clean docker does this). Inside a distribution, delete what you don't need, then run `sudo fstrim -av`.",
		"Quit Docker Desktop if it is running, then run `wsl --shutdown`.",
		"Open a terminal as Administrator and run `diskpart`, then for each disk:",
	}
	for _, d := range disks {
		steps = append(steps, fmt.Sprintf("    select vdisk file=\"%s\"\n    attach vdisk readonly\n    compact vdisk\n    detach vdisk", d.Path))
	}
	steps = append(steps, "Type `exit` to leave diskpart. (On Windows Pro with Hyper-V you can use `Optimize-VHD -Path <file> -Mode Full` instead.)")
	return steps
}

// decodeWSL handles wsl.exe's UTF-16LE output (older builds ignore WSL_UTF8).
func decodeWSL(b []byte) string {
	if len(b) >= 2 && bytes.IndexByte(b, 0) >= 0 {
		b = bytes.TrimPrefix(b, []byte{0xff, 0xfe})
		u := make([]uint16, len(b)/2)
		for i := range u {
			u[i] = uint16(b[2*i]) | uint16(b[2*i+1])<<8
		}
		return string(utf16.Decode(u))
	}
	return string(b)
}
