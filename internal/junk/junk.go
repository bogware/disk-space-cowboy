// Package junk finds reclaimable space: temp files, caches, trash, dev build
// artifacts, container leftovers and stale installers. Detectors are
// read-only; they describe findings that the plan package turns into
// human-approved actions.
package junk

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/bogware/disk-space-cowboy/internal/plan"
	"github.com/bogware/disk-space-cowboy/internal/vdisk"
)

// Safety tiers.
const (
	// Safe findings are regenerable caches and temp data.
	Safe = "safe"
	// Review findings are probably waste but deserve a look first.
	Review = "review"
)

// Finding is one reclaimable item.
type Finding struct {
	ID        string        `json:"id"`
	Detector  string        `json:"detector"`
	Name      string        `json:"name"`
	Path      string        `json:"path,omitempty"`
	Command   []string      `json:"command,omitempty"`
	Kind      plan.Kind     `json:"kind"`
	OlderThan time.Duration `json:"older_than_ns,omitempty"`
	Size      int64         `json:"size"`
	Safety    string        `json:"safety"`
	Note      string        `json:"note,omitempty"`
	// Advice is set when dscowboy will not act itself (needs admin, or the
	// tool should be used directly); it holds the command to run.
	Advice string `json:"advice,omitempty"`
}

// Actionable reports whether the finding can be added to a plan.
func (f Finding) Actionable() bool { return f.Advice == "" && f.Size > 0 }

// Detector finds one class of junk.
type Detector struct {
	ID          string
	Name        string
	Category    string
	Description string
	// OS restricts the detector to these GOOS values (empty = all).
	OS []string
	// NeedsRoots marks detectors that search user-provided directories.
	NeedsRoots bool
	Find       func(c *Context) ([]Finding, error)
}

// Context is passed to detectors.
type Context struct {
	Ctx   context.Context
	Home  string
	Roots []string
	// LookPath is exec.LookPath, replaceable in tests.
	LookPath func(string) (string, error)
	// Output runs a command and returns stdout, used for tool queries such
	// as `go env GOCACHE`. Replaceable in tests.
	Output func(ctx context.Context, name string, args ...string) (string, error)
	Getenv func(string) string
	// VDisks lists WSL and Docker Desktop virtual disks (Windows); nil finds none.
	VDisks func(ctx context.Context) ([]vdisk.Disk, error)
}

// Options selects detectors.
type Options struct {
	Only  []string // detector IDs or categories; empty = all applicable
	Roots []string // for dev-artifact detectors
	// Guard, when set, drops findings it protects and leaves protected items
	// out of the size of clears that contain them.
	Guard *plan.Guard
}

// Report is the result of running detectors.
type Report struct {
	Findings []Finding `json:"findings"`
	// Protected holds findings left out because a protection covers them.
	Protected []Finding         `json:"protected,omitempty"`
	Errors    map[string]string `json:"errors,omitempty"`
	Total     int64             `json:"total"`
	Duration  time.Duration     `json:"duration_ns"`
}

// ByCategory sums actionable finding sizes per detector category.
func (r *Report) ByCategory() map[string]int64 {
	out := map[string]int64{}
	for _, f := range r.Findings {
		if d := Lookup(f.Detector); d != nil && f.Actionable() {
			out[d.Category] += f.Size
		}
	}
	return out
}

// Find returns the finding with id.
func (r *Report) Find(id string) *Finding {
	for i := range r.Findings {
		if r.Findings[i].ID == id {
			return &r.Findings[i]
		}
	}
	return nil
}

// Applicable returns detectors that run on this OS.
func Applicable() []Detector {
	var out []Detector
	for _, d := range registry {
		if len(d.OS) == 0 || contains(d.OS, runtime.GOOS) {
			out = append(out, d)
		}
	}
	return out
}

// Lookup returns a detector by ID.
func Lookup(id string) *Detector {
	for i := range registry {
		if registry[i].ID == id {
			return &registry[i]
		}
	}
	return nil
}

// Run executes the selected detectors concurrently.
func Run(ctx context.Context, opts Options, c *Context) (*Report, error) {
	start := time.Now()
	if c == nil {
		c = DefaultContext(ctx)
	}
	c.Roots = opts.Roots
	var dets []Detector
	for _, d := range Applicable() {
		if len(opts.Only) > 0 && !contains(opts.Only, d.ID) && !contains(opts.Only, d.Category) {
			continue
		}
		if d.NeedsRoots && len(opts.Roots) == 0 {
			continue
		}
		dets = append(dets, d)
	}
	if len(opts.Only) > 0 && len(dets) == 0 {
		return nil, fmt.Errorf("no detector matches %s (see `dscowboy junk --list`)", strings.Join(opts.Only, ", "))
	}
	rep := &Report{Errors: map[string]string{}}
	var mu sync.Mutex
	var wg sync.WaitGroup
	sem := make(chan struct{}, 6)
	for _, d := range dets {
		wg.Add(1)
		go func(d Detector) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			fs, err := d.Find(c)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				rep.Errors[d.ID] = err.Error()
			}
			for _, f := range fs {
				if f.Size <= 0 && f.Advice == "" {
					continue
				}
				f.Detector = d.ID
				if guarded(opts.Guard, &f) {
					rep.Protected = append(rep.Protected, f)
					continue
				}
				if f.Size <= 0 && f.Advice == "" {
					continue
				}
				rep.Findings = append(rep.Findings, f)
			}
		}(d)
	}
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	sort.SliceStable(rep.Findings, func(i, j int) bool {
		if rep.Findings[i].Size != rep.Findings[j].Size {
			return rep.Findings[i].Size > rep.Findings[j].Size
		}
		return rep.Findings[i].Path < rep.Findings[j].Path
	})
	sort.SliceStable(rep.Protected, func(i, j int) bool { return rep.Protected[i].Size > rep.Protected[j].Size })
	counts := map[string]int{}
	for i := range rep.Findings {
		f := &rep.Findings[i]
		counts[f.Detector]++
		f.ID = fmt.Sprintf("%s#%d", f.Detector, counts[f.Detector])
		if f.Actionable() {
			rep.Total += f.Size
		}
	}
	rep.Duration = time.Since(start)
	return rep, nil
}

// guarded applies g to f. It reports true when f is protected as a whole;
// otherwise it trims protected items out of a clear's size and notes them.
func guarded(g *plan.Guard, f *Finding) bool {
	if g == nil || f.Path == "" || f.Advice != "" {
		return false
	}
	switch f.Kind {
	case plan.KindClear:
		if g.CheckContents(f.Path) != nil {
			f.Note = protectedNote(g, f.Path)
			return true
		}
		if kept := g.KeptWithin(f.Path); len(kept) > 0 || g.Shelters(f.Path) {
			f.Size = plan.ClearableSizeGuarded(f.Path, f.OlderThan, g)
			if len(kept) > 0 {
				note := "keeps " + strings.Join(kept, ", ")
				if f.Note != "" {
					note = f.Note + "; " + note
				}
				f.Note = note
			}
		}
	case plan.KindDelete, plan.KindTrash:
		if g.Check(f.Path) != nil {
			f.Note = protectedNote(g, f.Path)
			return true
		}
	}
	return false
}

func protectedNote(g *plan.Guard, path string) string {
	if l := g.Label(path); l != "" {
		return "protected: " + l
	}
	return "protected"
}

// AddToPlan converts findings into plan actions. useTrash forces trash
// instead of permanent deletion for path findings.
func AddToPlan(p *plan.Plan, g *plan.Guard, findings []Finding, useTrash bool) []error {
	var errs []error
	for _, f := range findings {
		if f.Advice != "" {
			where := ""
			if f.Path != "" {
				where = " (" + f.Path + ")"
			}
			p.Notes = append(p.Notes, fmt.Sprintf("%s%s: run `%s` yourself", f.Name, where, f.Advice))
			continue
		}
		reason := f.Name
		if f.Note != "" {
			reason += " — " + f.Note
		}
		if f.Safety == Review {
			reason = "[review] " + reason
		}
		var err error
		switch f.Kind {
		case plan.KindCommand:
			p.AddCommand(f.Command, f.Size, reason, f.Detector)
		case plan.KindEmptyTrash:
			p.AddEmptyTrash(f.Size, reason)
		case plan.KindClear:
			_, err = p.AddClear(g, f.Path, reason, f.Detector, f.OlderThan, f.Size)
		case plan.KindDelete, plan.KindTrash:
			k := f.Kind
			if useTrash {
				k = plan.KindTrash
			}
			_, err = p.AddPath(g, k, f.Path, reason, f.Detector, f.Size)
		default:
			err = fmt.Errorf("finding %s: unsupported kind %q", f.ID, f.Kind)
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", f.ID, err))
		}
	}
	return errs
}

func contains(xs []string, x string) bool {
	for _, v := range xs {
		if strings.EqualFold(v, x) {
			return true
		}
	}
	return false
}

// exists reports whether p exists as a directory.
func isDir(p string) bool {
	info, err := os.Stat(p)
	return err == nil && info.IsDir()
}

// dirFinding builds a clear-contents finding if dir exists and is non-empty.
func dirFinding(dir, name, safety, note string, olderThan time.Duration) []Finding {
	if dir == "" || !isDir(dir) {
		return nil
	}
	size := plan.ClearableSize(dir, olderThan)
	if size <= 0 {
		return nil
	}
	return []Finding{{Name: name, Path: filepath.Clean(dir), Kind: plan.KindClear, OlderThan: olderThan,
		Size: size, Safety: safety, Note: note}}
}
