package config

import (
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
)

// ProtectSet is a named group of paths that dscowboy keeps away from by
// default. Each set can be switched off in the config (protect.<id>: false)
// or for one run with --include <id>.
type ProtectSet struct {
	ID          string
	Name        string
	Description string
	// Default is whether the set is protected when the config says nothing.
	Default bool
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
		Default: true,
		Paths:   claudeSessionPaths,
	},
	{
		ID:   "claude-scratchpad",
		Name: "Claude Code scratchpad",
		Description: "Claude Code's temp folders: session scratchpads, background task output, " +
			"extracted skills and screenshots. Otherwise cleared with temp files.",
		Default: true,
		Paths:   claudeScratchPaths,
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
	bases := []string{filepath.Clean(os.TempDir())}
	if runtime.GOOS != "windows" && bases[0] != "/tmp" {
		bases = append(bases, "/tmp")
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
