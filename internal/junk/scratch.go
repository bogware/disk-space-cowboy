package junk

import (
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/bogware/disk-space-cowboy/internal/plan"
	"github.com/bogware/disk-space-cowboy/internal/ui"
)

// ScratchRule is a folder of rolling work declared in the config: each entry
// directly inside it goes, whole, once untouched for Idle.
type ScratchRule struct {
	Path string
	Idle time.Duration
}

// findScratch offers the idle entries of each declared scratch folder. The
// age is checked again when the plan runs, so an entry used in between is
// kept.
func findScratch(c *Context) ([]Finding, error) {
	var out []Finding
	for _, r := range c.Scratch {
		info, err := os.Lstat(r.Path)
		if err != nil {
			c.note("Scratch folder %s: %v", r.Path, err)
			continue
		}
		if !info.IsDir() || info.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 {
			c.note("Scratch folder %s is not a folder; skipped", r.Path)
			continue
		}
		idle := r.Idle
		if d := c.Idle["scratch-folders"]; d > 0 {
			idle = d
		}
		st := plan.Clear{OlderThan: idle, Depth: 1}.Stats(r.Path, nil)
		if st.Total <= 0 {
			continue
		}
		out = append(out, Finding{Name: "Scratch: " + filepath.Base(r.Path), Path: filepath.Clean(r.Path),
			Kind: plan.KindClear, OlderThan: idle, Depth: 1, Size: st.Size, Held: st.Total, Safety: Review,
			Note: scratchNote(st, idle)})
	}
	return out, c.Ctx.Err()
}

func entries(n int) string {
	if n == 1 {
		return "1 entry"
	}
	return fmt.Sprintf("%d entries", n)
}

func scratchNote(st plan.ClearStats, idle time.Duration) string {
	if st.Removed == 0 {
		return fmt.Sprintf("%s changed within %s", entries(st.Kept), days(idle))
	}
	note := fmt.Sprintf("%s untouched for %s, each whole", entries(st.Removed), days(idle))
	if st.Kept > 0 {
		note += fmt.Sprintf("; %d newer kept (%s)", st.Kept, ui.Bytes(st.Total-st.Size))
	}
	return note
}
