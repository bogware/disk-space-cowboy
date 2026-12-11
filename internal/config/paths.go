// Package config loads and saves dscowboy's configuration and resolves the
// directories it uses for config, state and cache.
package config

import (
	"os"
	"path/filepath"
	"runtime"
)

const appName = "dscowboy"

// Env vars that override default locations (useful for tests and portable installs).
const (
	EnvConfig   = "DSCOWBOY_CONFIG"
	EnvStateDir = "DSCOWBOY_STATE_DIR"
	EnvCacheDir = "DSCOWBOY_CACHE_DIR"
)

// ConfigPath returns the path of the config file.
func ConfigPath() string {
	if p := os.Getenv(EnvConfig); p != "" {
		return p
	}
	dir, err := os.UserConfigDir()
	if err != nil {
		dir = fallbackHome(".config")
	}
	return filepath.Join(dir, appName, "config.yaml")
}

// StateDir returns the directory for plans, journal, sessions and history.
func StateDir() string {
	if p := os.Getenv(EnvStateDir); p != "" {
		return p
	}
	switch runtime.GOOS {
	case "windows":
		if d := os.Getenv("LOCALAPPDATA"); d != "" {
			return filepath.Join(d, appName)
		}
	case "darwin":
		if d, err := os.UserConfigDir(); err == nil { // ~/Library/Application Support
			return filepath.Join(d, appName)
		}
	default:
		if d := os.Getenv("XDG_STATE_HOME"); d != "" {
			return filepath.Join(d, appName)
		}
		return fallbackHome(filepath.Join(".local", "state", appName))
	}
	return fallbackHome("." + appName)
}

// CacheDir returns the directory for disposable caches (scan cache).
func CacheDir() string {
	if p := os.Getenv(EnvCacheDir); p != "" {
		return p
	}
	d, err := os.UserCacheDir()
	if err != nil || runtime.GOOS == "windows" {
		// On Windows the cache and state roots are both %LocalAppData%;
		// keep the cache in its own subfolder.
		return filepath.Join(StateDir(), "cache")
	}
	return filepath.Join(d, appName)
}

// EnsureDir creates dir with owner-only permissions if missing.
func EnsureDir(dir string) error {
	return os.MkdirAll(dir, 0o700)
}

func fallbackHome(rel string) string {
	home, err := os.UserHomeDir()
	if err != nil {
		home = "."
	}
	return filepath.Join(home, rel)
}
