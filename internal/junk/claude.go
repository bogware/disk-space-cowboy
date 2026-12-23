package junk

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/bogware/disk-space-cowboy/internal/config"
	"github.com/bogware/disk-space-cowboy/internal/plan"
	"github.com/bogware/disk-space-cowboy/internal/ui"
)

// claudeExtraMin is the smallest tmp/claude-* folder worth its own row.
const claudeExtraMin = 1 << 20

// tempFinding clears the temp folder, leaving Claude Code's folders to the
// claude-scratchpad detector and its idle rule.
func tempFinding(c *Context) []Finding {
	tmp := filepath.Clean(c.tempDir())
	if !isDir(tmp) {
		return nil
	}
	var except []string
	for _, p := range config.ClaudeScratchPathsIn(tmp) {
		if _, err := os.Lstat(p); err == nil && Within(p, tmp) && !Within(tmp, p) {
			except = append(except, p)
		}
	}
	size := plan.Clear{OlderThan: day, Except: except}.Size(tmp, nil)
	if size <= 0 {
		return nil
	}
	return []Finding{{Name: "Temporary files", Path: tmp, Kind: plan.KindClear, OlderThan: day, Except: except,
		Size: size, Safety: Safe, Note: "files in use are skipped"}}
}

// claudeScratch offers Claude Code's temp folders. tmp/claude holds a
// folder per session inside each of its subfolders (s/<id>, <hash>/<id>,
// <project>/<id>); each session's folder is removed whole once nothing in
// it has changed for the idle period, and kept whole otherwise.
func claudeScratch(c *Context) ([]Finding, error) {
	idle := c.idle("claude-scratchpad")
	var out []Finding
	for _, p := range c.claudeScratchPaths() {
		info, err := os.Lstat(p)
		if err != nil || !info.IsDir() || info.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 {
			continue
		}
		depth := 1
		if strings.EqualFold(filepath.Base(p), "claude") {
			depth = 2
		}
		st := plan.Clear{OlderThan: idle, Depth: depth}.Stats(p, nil)
		if st.Total <= 0 || (depth == 1 && st.Total < claudeExtraMin) {
			continue
		}
		out = append(out, Finding{Name: "Claude Code scratchpad", Path: filepath.Clean(p), Kind: plan.KindClear,
			OlderThan: idle, Depth: depth, Size: st.Size, Held: st.Total, Safety: Review,
			Note: idleNote(st, idle, depth == 2)})
	}
	return out, nil
}

// claudeSessions offers transcripts of projects with no new session in the
// idle period (30 days by default).
func claudeSessions(c *Context) ([]Finding, error) {
	dir := c.Getenv("CLAUDE_CONFIG_DIR")
	if dir == "" {
		dir = filepath.Join(c.Home, ".claude")
	}
	projects := filepath.Join(dir, "projects")
	if !isDir(projects) {
		return nil, nil
	}
	idle := c.idle("claude-sessions")
	st := plan.Clear{OlderThan: idle}.Stats(projects, nil)
	if st.Total <= 0 {
		return nil, nil
	}
	note := fmt.Sprintf("projects with no new session in %s; --resume can't reopen them", days(idle))
	if st.Removed == 0 {
		note = fmt.Sprintf("every project had a session in the last %s", days(idle))
	}
	return []Finding{{Name: "Claude Code transcripts", Path: filepath.Clean(projects), Kind: plan.KindClear,
		OlderThan: idle, Size: st.Size, Held: st.Total, Safety: Review, Note: note}}, nil
}

// idleNote says how many units a clear removes and keeps.
func idleNote(st plan.ClearStats, idle time.Duration, sessions bool) string {
	unit := "item"
	if sessions {
		unit = "session folder"
	}
	if st.Removed == 0 {
		return fmt.Sprintf("all %d %s(s) used within %s", st.Kept, unit, days(idle))
	}
	note := fmt.Sprintf("%d %s(s) untouched for %s", st.Removed, unit, days(idle))
	if st.Kept > 0 {
		note += fmt.Sprintf("; %d newer kept whole (%s)", st.Kept, ui.Bytes(st.Total-st.Size))
	}
	return note
}

// days words a whole number of days.
func days(d time.Duration) string {
	n := int(d / day)
	if n == 1 {
		return "1 day"
	}
	return fmt.Sprintf("%d days", n)
}
