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
)

// DefaultContext returns a context wired to the real OS.
func DefaultContext(ctx context.Context) *Context {
	home, _ := os.UserHomeDir()
	return &Context{
		Ctx:      ctx,
		Home:     home,
		LookPath: exec.LookPath,
		Output:   runOutput,
		Getenv:   os.Getenv,
	}
}

func runOutput(ctx context.Context, name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	var out bytes.Buffer
	cmd.Stdout = &out
	err := cmd.Run()
	return strings.TrimSpace(out.String()), err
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

// appData returns %APPDATA% on Windows.
func (c *Context) appData() string {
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
