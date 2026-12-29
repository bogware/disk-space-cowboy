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
	"sync/atomic"
	"time"

	"github.com/bogware/disk-space-cowboy/internal/plan"
	"github.com/bogware/disk-space-cowboy/internal/scan"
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
	// Depth and Except shape a clear (see plan.Clear).
	Depth  int      `json:"depth,omitempty"`
	Except []string `json:"except,omitempty"`
	Size   int64    `json:"size"`
	// Held is everything in the area the finding covers, including what it
	// leaves (e.g. recent sessions), when the detector measured it.
	Held   int64  `json:"held,omitempty"`
	Safety string `json:"safety"`
	Note   string `json:"note,omitempty"`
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
	// SavedScan, Records and Progress come from Options.
	SavedScan func(root string) *scan.Result
	Records   func() []*scan.State
	Scratch   []ScratchRule
	Progress  *Progress
	// TempDir is the user's temp folder (os.TempDir() when empty).
	TempDir string
	// Idle comes from Options.
	Idle map[string]time.Duration

	mu    sync.Mutex
	notes []string
}

// note records a line for Report.Notes.
func (c *Context) note(format string, args ...any) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.notes = append(c.notes, fmt.Sprintf(format, args...))
}

// Options selects detectors.
type Options struct {
	Only  []string // detector IDs or categories; empty = all applicable
	Roots []string // for dev-artifact detectors
	// Guard, when set, drops findings it protects and leaves protected items
	// out of the size of clears that contain them.
	Guard *plan.Guard
	// Under, when set, keeps only findings whose path lies inside one of
	// these folders; findings without a path (tool commands) are left out.
	Under []string
	// SavedScan, when set, returns a recent saved scan covering a root, so
	// build artifacts can be found without walking the disk again.
	SavedScan func(root string) *scan.Result
	// Records, when set, returns the per-folder records of recent complete
	// scans, searched for caches outside their usual places.
	Records func() []*scan.State
	// Scratch lists the declared scratch folders.
	Scratch []ScratchRule
	// Progress, when set, counts the folders searched for build artifacts.
	Progress *Progress
	// Idle sets, per protection set ID, how long its items must sit
	// untouched before they are offered; missing entries use the set's default.
	Idle map[string]time.Duration
}

// Progress exposes live counters for a spinner.
type Progress struct {
	Dirs atomic.Int64
}

// Report is the result of running detectors.
type Report struct {
	Findings []Finding `json:"findings"`
	// Protected holds findings left out because a protection covers them.
	Protected []Finding `json:"protected,omitempty"`
	// Waiting holds areas measured with nothing to offer yet, such as a
	// Claude Code scratchpad whose sessions are all in recent use.
	Waiting  []Finding         `json:"waiting,omitempty"`
	Errors   map[string]string `json:"errors,omitempty"`
	Total    int64             `json:"total"`
	Duration time.Duration     `json:"duration_ns"`
	// Notes explain how the report was made, e.g. which saved scan it used.
	Notes []string `json:"notes,omitempty"`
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
	c.SavedScan = opts.SavedScan
	c.Records = opts.Records
	c.Scratch = opts.Scratch
	c.Progress = opts.Progress
	c.Idle = opts.Idle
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
				if f.Size <= 0 && f.Advice == "" && f.Held <= 0 {
					continue
				}
				f.Detector = d.ID
				if guarded(opts.Guard, &f) {
					rep.Protected = append(rep.Protected, f)
					continue
				}
				if f.Size <= 0 && f.Advice == "" {
					if f.Held > 0 {
						rep.Waiting = append(rep.Waiting, f)
					}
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
	rep.Notes = c.notes
	rep.Findings = dropStrayOverlaps(rep.Findings)
	if len(opts.Under) > 0 {
		rep.Findings = Under(rep.Findings, opts.Under)
		rep.Protected = Under(rep.Protected, opts.Under)
		rep.Waiting = Under(rep.Waiting, opts.Under)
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

// dropStrayOverlaps leaves a cache to the detector that knows its usual
// place (or the build output it holds to dev-artifacts) when stray-caches
// found it too.
func dropStrayOverlaps(fs []Finding) []Finding {
	var others []Finding
	for _, f := range fs {
		if f.Detector != "stray-caches" && f.Path != "" {
			others = append(others, f)
		}
	}
	out := fs[:0]
	for _, f := range fs {
		if f.Detector == "stray-caches" && nestedIn(f.Path, others) {
			continue
		}
		out = append(out, f)
	}
	return out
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
			f.Note = joinNote(protectedNote(g, f.Path), f.Note)
			return true
		}
		if kept := g.KeptWithin(f.Path); len(kept) > 0 || g.Shelters(f.Path) {
			f.Size = clearOf(*f).Size(f.Path, g)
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
			f.Note = joinNote(protectedNote(g, f.Path), f.Note)
			return true
		}
	}
	return false
}

func joinNote(a, b string) string {
	if a == "" || b == "" {
		return a + b
	}
	return a + "; " + b
}

// clearOf returns the clear a finding describes.
func clearOf(f Finding) plan.Clear {
	return plan.Clear{OlderThan: f.OlderThan, Depth: f.Depth, Except: f.Except}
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
			_, err = p.AddClearSpec(g, f.Path, reason, f.Detector, clearOf(f), f.Size)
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

// Under returns the findings whose path is one of dirs or lies inside one.
// Findings without a path, such as tool commands, are dropped.
func Under(findings []Finding, dirs []string) []Finding {
	var out []Finding
	for _, f := range findings {
		if f.Path == "" {
			continue
		}
		for _, d := range dirs {
			if Within(f.Path, d) {
				out = append(out, f)
				break
			}
		}
	}
	return out
}

// Within reports whether path is dir or lies inside it. Paths compare
// case-insensitively on Windows and macOS.
func Within(path, dir string) bool {
	path, dir = filepath.Clean(path), filepath.Clean(dir)
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		path, dir = strings.ToLower(path), strings.ToLower(dir)
	}
	if path == dir {
		return true
	}
	if !strings.HasSuffix(dir, string(filepath.Separator)) {
		dir += string(filepath.Separator)
	}
	return strings.HasPrefix(path, dir)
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
