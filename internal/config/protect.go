package config

import (
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
)

// ProtectSet is a named group of paths that dscowboy keeps away from by
// default. Each set can be switched off in the config (protect.<id>: false),
// for one run with --include <id>, or for one cleanup by naming its detector
// (which has the set's ID), as in `dscowboy clean claude-scratchpad`.
type ProtectSet struct {
	ID          string
	Name        string
	Description string
	// Default is whether the set is protected when the config says nothing.
	Default bool
	// IdleDays is how long the set's items must sit untouched before a
	// cleanup that includes the set offers them (config: idle_days.<id>).
	IdleDays int
	// Paths resolves the set's files and folders on this machine.
	Paths func() []string
}

// ProtectSets lists the built-in sets.
var ProtectSets = []ProtectSet{
	{
		ID:   "claude-sessions",
		Name: "Claude Code sessions",
		Description: "Claude Code conversation transcripts, checkpoints and prompt history " +
			"(what --resume and rewind need). Claude Code prunes old ones itself (cleanupPeriodDays).",
		Default:  true,
		IdleDays: 30,
		Paths:    claudeSessionPaths,
	},
	{
		ID:   "claude-scratchpad",
		Name: "Claude Code scratchpad",
		Description: "Claude Code's temp folders: session scratchpads, background task output, " +
			"extracted skills and screenshots. Each session's folder is cleared whole or kept whole.",
		Default:  true,
		IdleDays: 5,
		Paths:    claudeScratchPaths,
	},
}

// LookupProtectSet returns the set with id, or nil.
func LookupProtectSet(id string) *ProtectSet {
	for i := range ProtectSets {
		if ProtectSets[i].ID == id {
			return &ProtectSets[i]
		}
	}
	return nil
}

// ProtectSetIDs returns the IDs of all sets.
func ProtectSetIDs() []string {
	ids := make([]string, 0, len(ProtectSets))
	for _, s := range ProtectSets {
		ids = append(ids, s.ID)
	}
	return ids
}

// Protected reports whether the set id is on, applying its default.
func (c *Config) Protected(id string) bool {
	if v, ok := c.Protect[id]; ok {
		return v
	}
	if s := LookupProtectSet(id); s != nil {
		return s.Default
	}
	return false
}

// Idle returns how many days the set id's items must sit untouched before a
// cleanup offers them: idle_days.<id> from the config, else the set's default.
func (c *Config) Idle(id string) int {
	if n := c.IdleDays[id]; n > 0 {
		return n
	}
	if s := LookupProtectSet(id); s != nil && s.IdleDays > 0 {
		return s.IdleDays
	}
	return 30
}

// ClaudeConfigDir returns Claude Code's config folder ($CLAUDE_CONFIG_DIR or ~/.claude).
func ClaudeConfigDir() string {
	if v := os.Getenv("CLAUDE_CONFIG_DIR"); v != "" {
		return v
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".claude")
}

func claudeSessionPaths() []string {
	dir := ClaudeConfigDir()
	if dir == "" {
		return nil
	}
	return []string{
		filepath.Join(dir, "projects"),
		filepath.Join(dir, "file-history"),
		filepath.Join(dir, "sessions"),
		filepath.Join(dir, "history.jsonl"),
	}
}

func claudeScratchPaths() []string {
	bases := []string{os.TempDir()}
	if runtime.GOOS != "windows" {
		bases = append(bases, "/tmp")
	}
	return ClaudeScratchPathsIn(bases...)
}

// ClaudeScratchPathsIn lists Claude Code's temp folders in the given temp
// folders: <tmp>/claude, which holds a folder per session in each of its
// subfolders, and <tmp>/claude-* (e.g. browser screenshots).
func ClaudeScratchPathsIn(tmps ...string) []string {
	var bases []string
	for _, t := range tmps {
		bases = append(bases, filepath.Clean(t))
	}
	seen := map[string]bool{}
	var out []string
	add := func(p string) {
		key := p
		if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
			key = strings.ToLower(p)
		}
		if !seen[key] {
			seen[key] = true
			out = append(out, p)
		}
	}
	for _, b := range bases {
		add(filepath.Join(b, "claude"))
		matches, _ := filepath.Glob(filepath.Join(b, "claude-*"))
		sort.Strings(matches)
		for _, m := range matches {
			add(m)
		}
	}
	return out
}
