//go:build windows

package vdisk

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// Supported reports whether this system can have WSL or Docker Desktop disks.
const Supported = true

// DefaultEnv reads the real registry and runs wsl.exe.
func DefaultEnv(localAppData, appData string) Env {
	return Env{LocalAppData: localAppData, AppData: appData, Distros: registeredDistros, Running: runningDistros, Used: usedBytes}
}

// dockerDesktopProcesses are the processes that keep Docker Desktop's disks
// open. Closing the Docker Desktop window leaves them running in the tray.
var dockerDesktopProcesses = []string{"Docker Desktop.exe", "com.docker.backend.exe"}

// DockerDesktopRunning reports whether Docker Desktop is running for any
// user. It looks at processes because `docker desktop status` can report
// "stopped" while the app and its engine are up.
func DockerDesktopRunning() bool {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return false
	}
	defer func() { _ = windows.CloseHandle(snap) }()
	var e windows.ProcessEntry32
	e.Size = uint32(unsafe.Sizeof(e))
	for err = windows.Process32First(snap, &e); err == nil; err = windows.Process32Next(snap, &e) {
		name := windows.UTF16ToString(e.ExeFile[:])
		for _, p := range dockerDesktopProcesses {
			if strings.EqualFold(name, p) {
				return true
			}
		}
	}
	return false
}

func registeredDistros() ([]Distro, error) {
	k, err := registry.OpenKey(registry.CURRENT_USER, `Software\Microsoft\Windows\CurrentVersion\Lxss`, registry.ENUMERATE_SUB_KEYS)
	if err != nil {
		if errors.Is(err, registry.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	defer func() { _ = k.Close() }()
	names, err := k.ReadSubKeyNames(-1)
	if err != nil {
		return nil, err
	}
	var out []Distro
	for _, n := range names {
		sk, err := registry.OpenKey(k, n, registry.QUERY_VALUE)
		if err != nil {
			continue
		}
		var d Distro
		d.Name, _, _ = sk.GetStringValue("DistributionName")
		d.BasePath, _, _ = sk.GetStringValue("BasePath")
		d.VhdFile, _, _ = sk.GetStringValue("VhdFileName")
		if v, _, err := sk.GetIntegerValue("Version"); err == nil {
			d.Version = int(v)
		}
		_ = sk.Close()
		if d.Name != "" {
			out = append(out, d)
		}
	}
	return out, nil
}

func wsl(ctx context.Context, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "wsl.exe", args...)
	cmd.Env = append(os.Environ(), "WSL_UTF8=1")
	cmd.WaitDelay = time.Second
	var out bytes.Buffer
	cmd.Stdout = &out
	err := cmd.Run()
	return decodeWSL(out.Bytes()), err
}

func runningDistros(ctx context.Context) ([]string, error) {
	if _, err := exec.LookPath("wsl.exe"); err != nil {
		return nil, nil
	}
	out, err := wsl(ctx, "--list", "--running", "--quiet")
	if err != nil {
		return nil, nil // exits non-zero when nothing is running
	}
	var names []string
	for _, l := range strings.Split(out, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			names = append(names, l)
		}
	}
	return names, nil
}

func usedBytes(ctx context.Context, distro string) (int64, error) {
	out, err := wsl(ctx, "--distribution", distro, "--exec", "df", "-B1", "--output=used", "/")
	if err != nil {
		return 0, err
	}
	lines := strings.Fields(out)
	if len(lines) == 0 {
		return 0, fmt.Errorf("no output from df")
	}
	return strconv.ParseInt(lines[len(lines)-1], 10, 64)
}

// IsElevated reports whether this process runs as Administrator.
func IsElevated() bool { return windows.GetCurrentProcessToken().IsElevated() }

// InUse reports whether something (WSL, Docker Desktop) has path open.
func InUse(path string) bool {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return false
	}
	h, err := windows.CreateFile(p, windows.GENERIC_READ, 0, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		return errors.Is(err, windows.ERROR_SHARING_VIOLATION) || errors.Is(err, windows.ERROR_LOCK_VIOLATION)
	}
	_ = windows.CloseHandle(h)
	return false
}

// Compact compacts the disk at path with diskpart and returns its new size.
// It needs Administrator rights and the disk not in use. Once diskpart has
// started it is not interrupted, and the disk is always detached afterwards.
func Compact(ctx context.Context, path string) (int64, error) {
	if err := ValidPath(path); err != nil {
		return 0, err
	}
	if !IsElevated() {
		return 0, errors.New("compacting needs an Administrator terminal")
	}
	if _, err := os.Stat(path); err != nil {
		return 0, err
	}
	if InUse(path) {
		return 0, errors.New("the disk is in use: quit Docker Desktop and run `wsl --shutdown`, then try again")
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	out, err := diskpart(DiskpartScript(path))
	if err != nil {
		_, _ = diskpart(fmt.Sprintf("select vdisk file=\"%s\"\r\ndetach vdisk\r\n", path))
		return 0, fmt.Errorf("diskpart failed: %v%s", err, tail(out))
	}
	fi, err := os.Stat(path)
	if err != nil {
		return 0, err
	}
	return fi.Size(), nil
}

func diskpart(script string) (string, error) {
	dir, err := os.MkdirTemp("", "dscowboy-diskpart-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(dir)
	f := filepath.Join(dir, "compact.txt")
	if err := os.WriteFile(f, []byte(script), 0o600); err != nil {
		return "", err
	}
	cmd := exec.Command("diskpart.exe", "/s", f)
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	err = cmd.Run()
	return decodeWSL(out.Bytes()), err
}

func tail(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	if len(lines) > 4 {
		lines = lines[len(lines)-4:]
	}
	t := strings.TrimSpace(strings.Join(lines, " "))
	if t == "" {
		return ""
	}
	return ": " + t
}
