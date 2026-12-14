package vdisk

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func sized(t *testing.T, path string, size int64) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(size); err != nil {
		t.Fatal(err)
	}
	f.Close()
}

func TestFindListsWSLAndDockerDisks(t *testing.T) {
	dir := t.TempDir()
	la := filepath.Join(dir, "LocalAppData")
	ubuntu := filepath.Join(dir, "distros", "Ubuntu")
	sized(t, filepath.Join(ubuntu, "ext4.vhdx"), 3000)
	sized(t, filepath.Join(dir, "distros", "Custom", "disk.vhdx"), 1000)
	dockerData := filepath.Join(la, "Docker", "wsl", "disk", "docker_data.vhdx")
	sized(t, dockerData, 5000)
	dockerMain := filepath.Join(la, "Docker", "wsl", "main", "ext4.vhdx")
	sized(t, dockerMain, 100)

	env := Env{
		LocalAppData: la,
		Distros: func() ([]Distro, error) {
			return []Distro{
				{Name: "Ubuntu", BasePath: `\\?\` + ubuntu, Version: 2},
				{Name: "Custom", BasePath: filepath.Join(dir, "distros", "Custom"), VhdFile: "disk.vhdx", Version: 2},
				{Name: "Legacy", BasePath: filepath.Join(dir, "distros", "Legacy"), Version: 1},
				{Name: "Gone", BasePath: filepath.Join(dir, "distros", "Gone"), Version: 2},
				// Docker's own distro is registered too; it must not be listed twice.
				{Name: "docker-desktop", BasePath: filepath.Dir(dockerMain), Version: 2},
			}, nil
		},
		Running: func(context.Context) ([]string, error) { return []string{"ubuntu", "docker-desktop"}, nil },
		Used: func(_ context.Context, name string) (int64, error) {
			if name != "Ubuntu" {
				t.Errorf("usage asked of %q; only running WSL distros should be asked", name)
			}
			return 1200, nil
		},
	}
	disks, err := Find(context.Background(), env)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, d := range disks {
		names = append(names, d.Name+"/"+d.Kind)
	}
	want := "Docker Desktop data/docker,Ubuntu/wsl,Custom/wsl,docker-desktop/docker"
	if got := strings.Join(names, ","); got != want {
		t.Fatalf("disks = %s\nwant    %s", got, want)
	}
	u := disks[1]
	if !u.Running || u.Used != 1200 || u.Reclaimable() != 1800 {
		t.Fatalf("Ubuntu: %+v reclaimable %d", u, u.Reclaimable())
	}
	if disks[0].Used != -1 || disks[0].Reclaimable() != -1 {
		t.Fatalf("Docker data usage should be unknown: %+v", disks[0])
	}
	if disks[2].Running {
		t.Fatal("Custom is not running")
	}
}

func TestFindFollowsMovedDockerDisk(t *testing.T) {
	dir := t.TempDir()
	la := filepath.Join(dir, "LocalAppData")
	appData := filepath.Join(dir, "AppData")
	moved := filepath.Join(dir, "D", "Docker2", "DockerDesktopWSL")
	sized(t, filepath.Join(moved, "disk", "docker_data.vhdx"), 4000)
	// A copy left behind by a move that failed halfway.
	sized(t, filepath.Join(la, "Docker", "wsl", "disk", "docker_data.vhdx"), 9000)
	settings, _ := json.Marshal(map[string]any{"AutoStart": false, "CustomWslDistroDir": moved})
	if err := os.MkdirAll(filepath.Join(appData, "Docker"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(appData, "Docker", "settings-store.json"), settings, 0o644); err != nil {
		t.Fatal(err)
	}

	if got := DockerWSLDirs(la, appData); len(got) != 2 || got[0] != moved {
		t.Fatalf("dirs = %v, want the configured folder first", got)
	}
	disks, err := Find(context.Background(), Env{LocalAppData: la, AppData: appData})
	if err != nil || len(disks) != 2 {
		t.Fatalf("disks = %+v, %v (want the moved disk and the leftover)", disks, err)
	}
	var paths []string
	for _, d := range disks {
		paths = append(paths, d.Path)
	}
	if !strings.Contains(strings.Join(paths, "|"), filepath.Join(moved, "disk", "docker_data.vhdx")) {
		t.Fatalf("moved disk not found: %v", paths)
	}

	// Settings that don't parse, or a relative path, fall back to the default.
	if err := os.WriteFile(filepath.Join(appData, "Docker", "settings-store.json"), []byte(`{"CustomWslDistroDir":"rel\\dir"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := DockerWSLDirs(la, appData); len(got) != 1 {
		t.Fatalf("relative setting accepted: %v", got)
	}
}

func TestFindWithNothingInstalled(t *testing.T) {
	disks, err := Find(context.Background(), Env{LocalAppData: t.TempDir()})
	if err != nil || len(disks) != 0 {
		t.Fatalf("got %v, %v", disks, err)
	}
}

func TestValidPathAndScript(t *testing.T) {
	abs := filepath.Join(t.TempDir(), "ext4.vhdx")
	if err := ValidPath(abs); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"ext4.vhdx", filepath.Join(t.TempDir(), "x.vhd"), filepath.Join(t.TempDir(), "a\"b.vhdx"),
		filepath.Join(t.TempDir(), "a\r\ndetach.vhdx"), filepath.Join(t.TempDir(), "notes.txt")} {
		if ValidPath(bad) == nil {
			t.Errorf("ValidPath(%q) should fail", bad)
		}
	}
	s := DiskpartScript(`C:\d\ext4.vhdx`)
	if !strings.Contains(s, `select vdisk file="C:\d\ext4.vhdx"`) || !strings.Contains(s, "attach vdisk readonly") ||
		!strings.HasSuffix(s, "detach vdisk\r\n") {
		t.Fatalf("script:\n%s", s)
	}
}

func TestDecodeWSL(t *testing.T) {
	utf16le := []byte{0xff, 0xfe, 'U', 0, 'b', 0, '\r', 0, '\n', 0, 'D', 0}
	if got := decodeWSL(utf16le); got != "Ub\r\nD" {
		t.Fatalf("decode = %q", got)
	}
	if got := decodeWSL([]byte("Ubuntu\n")); got != "Ubuntu\n" {
		t.Fatalf("utf-8 passthrough = %q", got)
	}
}

func TestStepsNameEveryDisk(t *testing.T) {
	steps := strings.Join(Steps([]Disk{{Path: `C:\a\ext4.vhdx`}, {Path: `D:\b\docker_data.vhdx`}}), "\n")
	for _, want := range []string{"wsl --shutdown", `C:\a\ext4.vhdx`, `D:\b\docker_data.vhdx`, "compact vdisk", "Administrator"} {
		if !strings.Contains(steps, want) {
			t.Errorf("steps missing %q", want)
		}
	}
}
