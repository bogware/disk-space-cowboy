// Package vdisk finds the virtual disks behind WSL distributions and Docker
// Desktop on Windows. These .vhdx files grow as the Linux side writes data
// but never shrink by themselves, so they often hold tens of gigabytes the
// Linux side has already freed. Compacting one needs WSL shut down and
// Administrator rights.
package vdisk

import (
	"bytes"
	"context"
	"encoding/json"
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
	// AppData is the roaming %APPDATA%, where Docker Desktop keeps its
	// settings, including a disk location moved off the default.
	AppData string
	// Distros lists registered WSL distributions.
	Distros func() ([]Distro, error)
	// Running lists the distributions running now.
	Running func(ctx context.Context) ([]string, error)
	// Used asks a running distribution how many bytes its root uses.
	Used func(ctx context.Context, distro string) (int64, error)
	Stat func(string) (os.FileInfo, error)
}

// dockerFiles are Docker Desktop's disks inside its WSL data folder, newest
// layout first. Older versions registered some as WSL distributions too.
var dockerFiles = []struct{ rel, name string }{
	{"disk/docker_data.vhdx", "Docker Desktop data"},
	{"data/ext4.vhdx", "Docker Desktop data"},
	{"main/ext4.vhdx", "Docker Desktop"},
	{"distro/ext4.vhdx", "Docker Desktop"},
}

// dockerSettings are Docker Desktop's settings files under %APPDATA% and the
// key each uses for a disk location chosen in Settings > Resources > Advanced.
var dockerSettings = []struct{ rel, key string }{
	{"Docker/settings-store.json", "CustomWslDistroDir"},
	{"Docker/settings.json", "customWslDistroDir"}, // before Docker Desktop 4.34
}

// DockerWSLDirs returns the folders that can hold Docker Desktop's disks: the
// location set in its settings first, then the default under localAppData,
// where a disk left behind by a failed move can still take space.
func DockerWSLDirs(localAppData, appData string) []string {
	var dirs []string
	if appData != "" {
		for _, s := range dockerSettings {
			data, err := os.ReadFile(filepath.Join(appData, filepath.FromSlash(s.rel)))
			if err != nil {
				continue
			}
			var m map[string]any
			if json.Unmarshal(data, &m) != nil {
				continue
			}
			if dir, _ := m[s.key].(string); dir != "" && filepath.IsAbs(dir) {
				dirs = append(dirs, filepath.Clean(dir))
				break
			}
		}
	}
	if localAppData != "" {
		dirs = append(dirs, filepath.Join(localAppData, "Docker", "wsl"))
	}
	return dirs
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
	for _, dir := range DockerWSLDirs(env.LocalAppData, env.AppData) {
		for _, f := range dockerFiles {
			add(f.name, "docker", filepath.Join(dir, filepath.FromSlash(f.rel)))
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
		"Optional, and where most of the win comes from: free space inside first. For Docker, `docker system prune --all` " +
			"(dscowboy clean docker does this). Inside a distribution, delete what you don't need, then run `sudo fstrim -av`.",
		"Quit Docker Desktop if it is running (from its tray icon or with `docker desktop stop`; closing the window only hides it), " +
			"then run `wsl --shutdown`.",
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
