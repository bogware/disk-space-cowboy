package junk

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/bogware/disk-space-cowboy/internal/config"
	"github.com/bogware/disk-space-cowboy/internal/vdisk"
)

// DefaultContext returns a context wired to the real OS.
func DefaultContext(ctx context.Context) *Context {
	home, _ := os.UserHomeDir()
	c := &Context{
		Ctx:      ctx,
		Home:     home,
		LookPath: exec.LookPath,
		Output:   runOutput,
		Getenv:   os.Getenv,
	}
	if vdisk.Supported {
		c.VDisks = func(ctx context.Context) ([]vdisk.Disk, error) {
			return vdisk.Find(ctx, vdisk.DefaultEnv(c.localAppData(), c.roamingAppData()))
		}
	}
	return c
}

func runOutput(ctx context.Context, name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	// Run outside the current project so a go.mod there can't trigger a
	// toolchain download, and don't let a lingering child hold us up.
	cmd.Dir = os.TempDir()
	cmd.Env = append(os.Environ(), "GOTOOLCHAIN=local")
	cmd.WaitDelay = 2 * time.Second
	var out bytes.Buffer
	cmd.Stdout = &out
	err := cmd.Run()
	return strings.TrimSpace(out.String()), err
}

// tempDir returns the user's temp folder.
func (c *Context) tempDir() string {
	if c.TempDir != "" {
		return c.TempDir
	}
	return os.TempDir()
}

// claudeScratchPaths lists Claude Code's temp folders: under TempDir when
// set (tests), else wherever the claude-scratchpad set looks.
func (c *Context) claudeScratchPaths() []string {
	if c.TempDir != "" {
		return config.ClaudeScratchPathsIn(c.TempDir)
	}
	if s := config.LookupProtectSet("claude-scratchpad"); s != nil {
		return s.Paths()
	}
	return nil
}

// idle returns how long items of the protection set id must sit untouched
// before they are offered: Options.Idle, else the set's configured default.
func (c *Context) idle(id string) time.Duration {
	if d := c.Idle[id]; d > 0 {
		return d
	}
	if s := config.LookupProtectSet(id); s != nil && s.IdleDays > 0 {
		return time.Duration(s.IdleDays) * day
	}
	return 30 * day
}

// has reports whether a tool is on PATH.
func (c *Context) has(tool string) bool {
	_, err := c.LookPath(tool)
	return err == nil
}

// localAppData returns %LOCALAPPDATA% on Windows.
func (c *Context) localAppData() string {
	if v := c.Getenv("LOCALAPPDATA"); v != "" {
		return v
	}
	return filepath.Join(c.Home, "AppData", "Local")
}

// roamingAppData returns %APPDATA% on Windows.
func (c *Context) roamingAppData() string {
	if v := c.Getenv("APPDATA"); v != "" {
		return v
	}
	return filepath.Join(c.Home, "AppData", "Roaming")
}

// xdgCache returns $XDG_CACHE_HOME or ~/.cache.
func (c *Context) xdgCache() string {
	if v := c.Getenv("XDG_CACHE_HOME"); v != "" {
		return v
	}
	return filepath.Join(c.Home, ".cache")
}

// xdgData returns $XDG_DATA_HOME or ~/.local/share.
func (c *Context) xdgData() string {
	if v := c.Getenv("XDG_DATA_HOME"); v != "" {
		return v
	}
	return filepath.Join(c.Home, ".local", "share")
}

// macCaches returns ~/Library/Caches.
func (c *Context) macCaches() string { return filepath.Join(c.Home, "Library", "Caches") }

// byOS picks a value for the current OS.
func byOS(windows, darwin, other string) string {
	switch runtime.GOOS {
	case "windows":
		return windows
	case "darwin":
		return darwin
	default:
		return other
	}
}
