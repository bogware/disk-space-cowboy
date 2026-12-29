package plan

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/bogware/disk-space-cowboy/internal/trash"
)

// Result is the outcome of one action.
type Result struct {
	ActionID int           `json:"action_id"`
	OK       bool          `json:"ok"`
	Skipped  bool          `json:"skipped,omitempty"`
	Error    string        `json:"error,omitempty"`
	Freed    int64         `json:"freed"`
	Trash    *trash.Record `json:"trash,omitempty"`
}

// Report summarizes an applied plan.
type Report struct {
	PlanID  string   `json:"plan_id"`
	Results []Result `json:"results"`
	Freed   int64    `json:"freed"`
	OK      int      `json:"ok"`
	Failed  int      `json:"failed"`
	Skipped int      `json:"skipped"`
	// Trashed is the part of Freed that went to the OS trash, which still
	// takes space until the trash is emptied.
	Trashed int64 `json:"trashed"`
}

// Executor carries out approved actions. Its function fields exist so tests
// can substitute the OS-touching operations.
type Executor struct {
	Guard      *Guard
	Journal    *Journal
	Trash      func(path string) (trash.Record, error)
	Remove     func(path string) error
	Run        func(ctx context.Context, argv []string) error
	EmptyTrash func() error
	// AllowCommand vets a command action's argv at run time. Commands are
	// only ever produced by compiled-in detectors; this rejects anything else
	// (for example a plan file edited on disk). nil rejects every command.
	AllowCommand func(argv []string) bool
	// Compact compacts a virtual disk and returns its new size. nil means
	// this system cannot (the action is skipped).
	Compact func(ctx context.Context, path string) (int64, error)
	// AfterChange is called once after any action succeeded (e.g. to clear
	// caches), with the paths changed; "" stands for a command, whose
	// changes can't be pinned to a path.
	AfterChange func(paths []string)
	// Checkpoint, if set, is called after each action that ran, so the plan
	// can be saved while a long run is in progress: if it is interrupted,
	// the saved plan knows which actions are done.
	Checkpoint func(*Plan)
}

// NewExecutor returns an executor wired to the real OS.
func NewExecutor(g *Guard, j *Journal) *Executor {
	return &Executor{
		Guard:      g,
		Journal:    j,
		Trash:      trash.Trash,
		Remove:     os.RemoveAll,
		Run:        runCommand,
		EmptyTrash: trash.Empty,
	}
}

// Apply executes the selected action IDs of p in order. It never aborts the
// batch on a single failure. The plan's status is updated.
func (e *Executor) Apply(ctx context.Context, p *Plan, selected []int, progress func(Action, Result)) Report {
	rep := Report{PlanID: p.ID}
	var changed []string
	want := map[int]bool{}
	for _, id := range selected {
		want[id] = true
	}
	for _, a := range p.Actions {
		if !want[a.ID] {
			continue
		}
		var r Result
		switch {
		case a.Done:
			r = Result{ActionID: a.ID, Skipped: true, Error: "already done"}
		case ctx.Err() != nil:
			r = Result{ActionID: a.ID, Skipped: true, Error: "cancelled"}
		default:
			r = e.applyOne(ctx, a)
		}
		if r.OK {
			for i := range p.Actions {
				if p.Actions[i].ID == a.ID {
					p.Actions[i].Done = true
				}
			}
		}
		switch {
		case r.OK:
			rep.OK++
			rep.Freed += r.Freed
		case r.Skipped:
			rep.Skipped++
		default:
			rep.Failed++
		}
		if r.OK && r.Trash != nil {
			rep.Trashed += r.Freed
		}
		if r.OK {
			changed = append(changed, a.Path) // "" for a command
		}
		rep.Results = append(rep.Results, r)
		if e.Journal != nil && !r.Skipped {
			if err := e.Journal.Append(Entry{
				Time: time.Now(), PlanID: p.ID, ActionID: a.ID, Kind: a.Kind, Path: a.Path,
				Command: a.Command, Size: a.Size, OK: r.OK, Error: r.Error, Trash: r.Trash,
			}); err != nil {
				note := "not recorded in the journal (" + err.Error() + ")"
				if a.Kind == KindTrash {
					note += "; restore it from the trash by hand"
				}
				r.Error = strings.TrimPrefix(r.Error+"; "+note, "; ")
				rep.Results[len(rep.Results)-1] = r
			}
		}
		if e.Checkpoint != nil && r.OK {
			if p.Status == StatusPending {
				// Until the run finishes, the plan is partly applied.
				p.Status = StatusPartial
			}
			e.Checkpoint(p)
		}
		if progress != nil {
			progress(a, r)
		}
	}
	switch {
	case rep.OK == 0 && (rep.Failed > 0 || rep.Skipped > 0):
		p.Status = StatusFailed
	case rep.Failed > 0 || rep.Skipped > 0 || len(selected) < len(p.Actions):
		p.Status = StatusPartial
	default:
		p.Status = StatusApplied
	}
	p.AppliedAt = time.Now()
	if rep.OK > 0 && e.AfterChange != nil {
		e.AfterChange(changed)
	}
	return rep
}

func (e *Executor) applyOne(ctx context.Context, a Action) Result {
	r := Result{ActionID: a.ID}
	switch a.Kind {
	case KindTrash, KindDelete:
		if err := e.validatePath(a); err != nil {
			r.Skipped = true
			r.Error = err.Error()
			return r
		}
		if a.Kind == KindTrash {
			rec, err := e.Trash(a.Path)
			if err != nil {
				r.Error = err.Error()
				return r
			}
			r.Trash = &rec
			if rec.Unverified {
				r.Error = "left its folder, but no Recycle Bin entry was found; it may have been deleted permanently"
			}
		} else if err := e.Remove(a.Path); err != nil {
			r.Error = err.Error()
			return r
		}
		r.OK = true
		r.Freed = a.Size
	case KindLink:
		if err := e.validatePath(a); err != nil {
			r.Skipped = true
			r.Error = err.Error()
			return r
		}
		if err := linkOver(ctx, a); err != nil {
			if errors.Is(err, ErrChanged) {
				r.Skipped = true
			}
			r.Error = err.Error()
			return r
		}
		r.OK = true
		r.Freed = a.Size
	case KindClear:
		if err := e.validatePath(a); err != nil {
			r.Skipped = true
			r.Error = err.Error()
			return r
		}
		c := ClearOf(a)
		freed, busy, err := clearDir(ctx, a.Path, c.OlderThan, max(1, c.Depth), c.guard(e.Guard), e.Remove)
		r.Freed = freed
		if err == nil && ctx.Err() != nil {
			err = fmt.Errorf("interrupted after freeing %d bytes", freed)
		}
		switch {
		case err != nil:
			r.Error = err.Error()
		case busy > 0:
			r.OK = true
			r.Error = fmt.Sprintf("%d item(s) in use or locked were left alone", busy)
		default:
			r.OK = true
		}
	case KindCommand:
		if len(a.Command) == 0 {
			r.Error = "empty command"
			return r
		}
		if e.AllowCommand == nil || !e.AllowCommand(a.Command) {
			r.Skipped = true
			r.Error = "not one of dscowboy's built-in cleanup commands; refusing to run it"
			return r
		}
		if _, err := exec.LookPath(a.Command[0]); err != nil {
			r.Skipped = true
			r.Error = fmt.Sprintf("%s not found on PATH", a.Command[0])
			return r
		}
		if err := e.Run(ctx, a.Command); err != nil {
			r.Error = err.Error()
			return r
		}
		r.OK = true
		r.Freed = a.Size
	case KindCompact:
		if e.Compact == nil {
			r.Skipped = true
			r.Error = "compacting virtual disks is not supported here"
			return r
		}
		fi, err := os.Stat(a.Path)
		if err != nil {
			r.Skipped = true
			r.Error = err.Error()
			return r
		}
		after, err := e.Compact(ctx, a.Path)
		if err != nil {
			r.Error = err.Error()
			return r
		}
		r.OK = true
		r.Freed = max(0, fi.Size()-after)
	case KindEmptyTrash:
		if err := e.EmptyTrash(); err != nil {
			r.Error = err.Error()
			return r
		}
		r.OK = true
		r.Freed = a.Size
	default:
		r.Error = fmt.Sprintf("unknown action kind %q", a.Kind)
	}
	return r
}

// clearDir removes entries of dir that clearable allows, treating entries
// depth levels down as the units. Entries that cannot be removed (in use,
// permission) are counted, not fatal. Entries the guard protects are kept;
// directories holding one are cleared around it.
func clearDir(ctx context.Context, dir string, olderThan time.Duration, depth int, g *Guard, remove func(string) error) (freed int64, busy int, err error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0, 0, err
	}
	cut := time.Now().Add(-olderThan)
	for _, en := range entries {
		if ctx.Err() != nil {
			break
		}
		p := filepath.Join(dir, en.Name())
		if g.Covered(p) {
			continue
		}
		info, ierr := os.Lstat(p)
		if ierr != nil {
			continue
		}
		if descend(info, depth, g, p) {
			f, b, _ := clearDir(ctx, p, olderThan, max(1, depth-1), g, remove)
			freed += f
			busy += b
			continue
		}
		ok, size := clearable(p, info, olderThan, cut)
		if !ok {
			continue
		}
		if rerr := remove(p); rerr != nil {
			busy++
			// RemoveAll may have deleted part of a directory.
			if info.IsDir() {
				freed += size - DirSize(p)
			}
			continue
		}
		freed += size
	}
	return freed, busy, nil
}

// ErrChanged is reported when an item changed between planning and execution.
var ErrChanged = errors.New("changed since the plan was made; re-plan to include it")

func (e *Executor) validatePath(a Action) error {
	if e.Guard != nil {
		check := e.Guard.Check
		if a.Kind == KindClear {
			// A clear keeps the folder itself and skips protected items inside.
			check = e.Guard.CheckContents
		}
		if err := check(a.Path); err != nil {
			return err
		}
	}
	info, err := os.Lstat(a.Path)
	if err != nil {
		if os.IsNotExist(err) {
			return fmt.Errorf("already gone")
		}
		return err
	}
	if fp := a.Fingerprint; fp != nil {
		if info.IsDir() != fp.IsDir {
			return ErrChanged
		}
		if !fp.IsDir && (info.Size() != fp.Size || !info.ModTime().Equal(fp.ModTime)) {
			return ErrChanged
		}
		// A folder's time changes when entries are added or removed in it.
		if fp.IsDir && a.Kind != KindClear && !fp.ModTime.IsZero() && !info.ModTime().Equal(fp.ModTime) {
			return ErrChanged
		}
	}
	if a.Keep != "" {
		keep, err := os.Stat(a.Keep)
		if err != nil {
			return fmt.Errorf("the copy being kept (%s) is gone; re-plan", a.Keep)
		}
		if keep.Size() != info.Size() {
			return fmt.Errorf("the copy being kept (%s) changed; re-plan", a.Keep)
		}
		if os.SameFile(keep, info) {
			return fmt.Errorf("%s and the copy being kept are the same file", a.Path)
		}
	}
	return nil
}

// commandTimeout bounds a cleanup command. `wsl --shutdown` takes seconds
// when WSL is healthy and hangs for good when it is stuck, so it gets less.
func commandTimeout(argv []string) time.Duration {
	if strings.EqualFold(strings.TrimSuffix(filepath.Base(argv[0]), ".exe"), "wsl") {
		return 3 * time.Minute
	}
	return 30 * time.Minute
}

func runCommand(ctx context.Context, argv []string) error {
	timeout := commandTimeout(argv)
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(cctx, argv[0], argv[1:]...)
	// Outside any project (a go.mod could otherwise pull a toolchain), never
	// waiting on input, and not held open by a lingering child. WSL_UTF8 asks
	// wsl.exe for UTF-8 instead of UTF-16 output.
	cmd.Dir = os.TempDir()
	cmd.Env = append(os.Environ(), "GOTOOLCHAIN=local", "WSL_UTF8=1")
	cmd.Stdin = nil
	cmd.WaitDelay = 5 * time.Second
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Run(); err != nil {
		return commandError(ctx, cctx, err, out.Bytes(), timeout)
	}
	return nil
}

// commandError explains a failed command. A command killed for taking too
// long or because the user pressed Ctrl+C says so; on Windows it would
// otherwise read only "exit status 1:", since a killed process exits with 1.
func commandError(parent, cctx context.Context, err error, output []byte, timeout time.Duration) error {
	// Older wsl.exe writes UTF-16 whatever WSL_UTF8 says; for the ASCII it
	// prints, dropping the NUL bytes leaves readable text.
	msg := bytes.TrimPrefix(output, []byte{0xff, 0xfe})
	msg = bytes.TrimSpace(bytes.ReplaceAll(msg, []byte{0}, nil))
	if len(msg) > 500 {
		msg = msg[len(msg)-500:]
	}
	switch {
	case parent.Err() != nil:
		err = errors.New("interrupted before it finished")
	case errors.Is(cctx.Err(), context.DeadlineExceeded):
		err = fmt.Errorf("did not finish within %v and was stopped", timeout)
	}
	if len(msg) == 0 {
		return err
	}
	return fmt.Errorf("%v: %s", err, msg)
}

// Undo restores restorable trashed items of planID (or the latest plan).
func Undo(j *Journal, planID string) (restored []Entry, failed map[string]error, err error) {
	if planID == "" {
		planID, err = j.LastRestorablePlan()
		if err != nil {
			return nil, nil, err
		}
		if planID == "" {
			return nil, nil, errors.New("nothing to undo")
		}
	}
	items, err := j.Restorable(planID)
	if err != nil {
		return nil, nil, err
	}
	if len(items) == 0 {
		return nil, nil, fmt.Errorf("nothing to undo for plan %s", planID)
	}
	failed = map[string]error{}
	for _, it := range items {
		if rerr := trash.Restore(*it.Trash); rerr != nil {
			failed[it.Path] = rerr
			continue
		}
		restored = append(restored, it)
		_ = j.Append(Entry{Time: time.Now(), PlanID: it.PlanID, ActionID: it.ActionID, Kind: KindTrash,
			Path: it.Path, Size: it.Size, OK: true, Restored: true})
	}
	return restored, failed, nil
}
