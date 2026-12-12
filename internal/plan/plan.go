// Package plan implements dscowboy's human-in-the-loop safety model:
// every change to the disk is a Plan of concrete Actions that a person
// approves before an Executor carries it out and records it in a Journal.
package plan

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"
)

// Kind is the type of change an action makes.
type Kind string

// Action kinds.
const (
	KindTrash      Kind = "trash"       // move to OS trash (reversible)
	KindDelete     Kind = "delete"      // permanent removal (irreversible)
	KindCommand    Kind = "command"     // run a built-in cleanup command
	KindEmptyTrash Kind = "empty-trash" // permanently empty the OS trash
	KindClear      Kind = "clear"       // delete a directory's contents, keep the directory
	// KindCompact compacts a WSL or Docker Desktop virtual disk so Windows
	// gets back space the Linux side already freed. Nothing inside changes.
	KindCompact Kind = "compact-vdisk"
)

// Reversible reports whether the kind can be undone by dscowboy.
func (k Kind) Reversible() bool { return k == KindTrash }

// Fingerprint captures an item's state at planning time so the executor can
// refuse to act if it changed before approval.
type Fingerprint struct {
	Size    int64     `json:"size"`
	ModTime time.Time `json:"mod_time"`
	IsDir   bool      `json:"is_dir"`
}

// Action is one concrete change.
type Action struct {
	ID          int          `json:"id"`
	Kind        Kind         `json:"kind"`
	Path        string       `json:"path,omitempty"`
	Command     []string     `json:"command,omitempty"`
	Size        int64        `json:"size"`
	Reason      string       `json:"reason,omitempty"`
	Category    string       `json:"category,omitempty"`
	Fingerprint *Fingerprint `json:"fingerprint,omitempty"`
	// OlderThan limits a clear action to entries not modified within this window.
	OlderThan time.Duration `json:"older_than_ns,omitempty"`
	// Keep is the copy that must survive when this action removes a
	// duplicate; the executor refuses if it is gone or is the same file.
	Keep string `json:"keep,omitempty"`
	// Done marks an action that already ran successfully.
	Done bool `json:"done,omitempty"`
}

// Describe returns a one-line description of what the action does.
func (a Action) Describe() string {
	switch a.Kind {
	case KindCommand:
		return fmt.Sprintf("run %q", joinArgs(a.Command))
	case KindEmptyTrash:
		return "empty the trash"
	case KindCompact:
		return "compact " + a.Path
	case KindClear:
		if a.OlderThan > 0 {
			return fmt.Sprintf("%s%c* (older than %s)", a.Path, filepath.Separator, roundDur(a.OlderThan))
		}
		return fmt.Sprintf("%s%c*", a.Path, filepath.Separator)
	default:
		return a.Path
	}
}

// Status values for a plan.
const (
	StatusPending  = "pending"
	StatusApplied  = "applied"
	StatusPartial  = "partial"
	StatusDeclined = "declined"
	StatusFailed   = "failed"
)

// Plan is a reviewable set of actions.
type Plan struct {
	ID        string    `json:"id"`
	CreatedAt time.Time `json:"created_at"`
	Title     string    `json:"title"`
	Source    string    `json:"source"`
	Status    string    `json:"status"`
	Actions   []Action  `json:"actions"`
	// Notes carries advice that is not an action, e.g. items that need
	// elevated privileges and the command to run them yourself.
	Notes     []string  `json:"notes,omitempty"`
	AppliedAt time.Time `json:"applied_at,omitzero"`
}

// New creates an empty pending plan.
func New(title, source string) *Plan {
	return &Plan{
		ID:        newID(),
		CreatedAt: time.Now(),
		Title:     title,
		Source:    source,
		Status:    StatusPending,
	}
}

// Remaining returns a copy of p holding only actions that have not run yet.
// Action IDs are kept, so approvals map back to p.
func (p *Plan) Remaining() *Plan {
	cp := *p
	cp.Actions = nil
	for _, a := range p.Actions {
		if !a.Done {
			cp.Actions = append(cp.Actions, a)
		}
	}
	return &cp
}

// TotalSize sums the expected reclaimable bytes.
func (p *Plan) TotalSize() int64 {
	var n int64
	for _, a := range p.Actions {
		n += a.Size
	}
	return n
}

// Action returns the action with id, or nil.
func (p *Plan) Action(id int) *Action {
	for i := range p.Actions {
		if p.Actions[i].ID == id {
			return &p.Actions[i]
		}
	}
	return nil
}

// AddPath measures path, checks it against the guard and appends an action.
// size < 0 means "measure it".
func (p *Plan) AddPath(g *Guard, kind Kind, path, reason, category string, size int64) (*Action, error) {
	if kind != KindTrash && kind != KindDelete {
		return nil, fmt.Errorf("AddPath: kind must be trash or delete")
	}
	abs := Canonical(path)
	if err := g.Check(abs); err != nil {
		return nil, err
	}
	for _, a := range p.Actions {
		if a.Path != "" && (a.Path == abs || isWithin(abs, a.Path) || isWithin(a.Path, abs)) {
			return nil, fmt.Errorf("%s overlaps another item in this plan (%s)", abs, a.Path)
		}
	}
	info, err := os.Lstat(abs)
	if err != nil {
		return nil, err
	}
	fp := &Fingerprint{Size: info.Size(), ModTime: info.ModTime(), IsDir: info.IsDir()}
	if size < 0 {
		size = info.Size()
		if info.IsDir() {
			size = DirSize(abs)
		}
	}
	p.Actions = append(p.Actions, Action{
		ID:          len(p.Actions) + 1,
		Kind:        kind,
		Path:        abs,
		Size:        size,
		Reason:      reason,
		Category:    category,
		Fingerprint: fp,
	})
	return &p.Actions[len(p.Actions)-1], nil
}

// AddClear appends an action deleting the contents of dir (entries older than
// olderThan when > 0) while keeping dir itself.
func (p *Plan) AddClear(g *Guard, dir, reason, category string, olderThan time.Duration, size int64) (*Action, error) {
	abs := Canonical(dir)
	if err := g.CheckContents(abs); err != nil {
		return nil, err
	}
	for _, a := range p.Actions {
		if a.Path != "" && (a.Path == abs || isWithin(abs, a.Path) || isWithin(a.Path, abs)) {
			return nil, fmt.Errorf("%s overlaps another item in this plan (%s)", abs, a.Path)
		}
	}
	info, err := os.Lstat(abs)
	if err != nil {
		return nil, err
	}
	if info.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 {
		return nil, fmt.Errorf("%s is a link; clear the folder it points to instead", abs)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("%s is not a directory", abs)
	}
	if size < 0 {
		size = ClearableSizeGuarded(abs, olderThan, g)
	}
	p.Actions = append(p.Actions, Action{
		ID: len(p.Actions) + 1, Kind: KindClear, Path: abs, Size: size, Reason: reason,
		Category: category, OlderThan: olderThan,
		Fingerprint: &Fingerprint{IsDir: true, ModTime: info.ModTime()},
	})
	return &p.Actions[len(p.Actions)-1], nil
}

// ClearableSize sums what a clear action on dir would remove.
func ClearableSize(dir string, olderThan time.Duration) int64 {
	return ClearableSizeGuarded(dir, olderThan, nil)
}

// ClearableSizeGuarded is ClearableSize leaving out what g protects.
func ClearableSizeGuarded(dir string, olderThan time.Duration, g *Guard) int64 {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0
	}
	cut := time.Now().Add(-olderThan)
	var total int64
	for _, e := range entries {
		p := filepath.Join(dir, e.Name())
		if g.Covered(p) {
			continue
		}
		info, err := os.Lstat(p)
		if err != nil {
			continue
		}
		if info.IsDir() && info.Mode()&(os.ModeSymlink|os.ModeIrregular) == 0 && g.Shelters(p) {
			total += ClearableSizeGuarded(p, olderThan, g)
			continue
		}
		if ok, size := clearable(p, info, olderThan, cut); ok {
			total += size
		}
	}
	return total
}

// clearable decides whether a clear may remove the entry p, and its size.
// It keeps anything modified within olderThan (for folders: anything inside
// them), sockets, pipes and devices (live IPC endpoints such as ssh-agent or
// tmux), Windows junctions and other reparse points, and items owned by
// another user.
func clearable(p string, info os.FileInfo, olderThan time.Duration, cut time.Time) (bool, int64) {
	m := info.Mode()
	switch {
	case m&os.ModeSymlink != 0:
		// The link itself, never its target.
		return olderThan <= 0 || !info.ModTime().After(cut), 0
	case m&(os.ModeSocket|os.ModeNamedPipe|os.ModeDevice|os.ModeCharDevice|os.ModeIrregular) != 0:
		return false, 0
	}
	if ownedByOther(info) {
		return false, 0
	}
	if olderThan > 0 && info.ModTime().After(cut) {
		return false, 0
	}
	if !info.IsDir() {
		return true, info.Size()
	}
	var size int64
	ok := true
	_ = filepath.WalkDir(p, func(q string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		fi, err := d.Info()
		if err != nil {
			return nil
		}
		if olderThan > 0 && fi.ModTime().After(cut) {
			ok = false
			return filepath.SkipAll
		}
		mm := fi.Mode()
		if mm&(os.ModeSocket|os.ModeNamedPipe|os.ModeDevice|os.ModeCharDevice) != 0 || ownedByOther(fi) {
			ok = false
			return filepath.SkipAll
		}
		if t := mm.Type(); t == 0 || t == fs.ModeIrregular {
			size += fi.Size()
		}
		return nil
	})
	return ok, size
}

func roundDur(d time.Duration) string {
	if d >= 24*time.Hour && d%(24*time.Hour) == 0 {
		if d == 24*time.Hour {
			return "1 day"
		}
		return fmt.Sprintf("%d days", int(d.Hours()/24))
	}
	if d >= 48*time.Hour {
		return fmt.Sprintf("%d days", int(d.Hours()/24))
	}
	return d.Round(time.Hour).String()
}

// AddCommand appends a built-in command action. argv must come from compiled-in
// detectors, never from model output.
func (p *Plan) AddCommand(argv []string, size int64, reason, category string) *Action {
	p.Actions = append(p.Actions, Action{
		ID:       len(p.Actions) + 1,
		Kind:     KindCommand,
		Command:  append([]string(nil), argv...),
		Size:     size,
		Reason:   reason,
		Category: category,
	})
	return &p.Actions[len(p.Actions)-1]
}

// AddCompact appends an action that compacts the virtual disk at path.
// size is the expected gain, or 0 when unknown.
func (p *Plan) AddCompact(path string, size int64, reason string) *Action {
	p.Actions = append(p.Actions, Action{
		ID:       len(p.Actions) + 1,
		Kind:     KindCompact,
		Path:     path,
		Size:     size,
		Reason:   reason,
		Category: "containers",
	})
	return &p.Actions[len(p.Actions)-1]
}

// AddEmptyTrash appends an action that empties the OS trash.
func (p *Plan) AddEmptyTrash(size int64, reason string) *Action {
	p.Actions = append(p.Actions, Action{
		ID:       len(p.Actions) + 1,
		Kind:     KindEmptyTrash,
		Size:     size,
		Reason:   reason,
		Category: "trash",
	})
	return &p.Actions[len(p.Actions)-1]
}

// DirSize returns the total size of regular files below dir without
// following symlinks. Unreadable entries are skipped.
func DirSize(dir string) int64 {
	var total int64
	_ = filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		// Regular files, plus non-directory reparse points such as hydrated
		// OneDrive files (Go reports those as irregular; links are skipped
		// because WalkDir does not descend into them and they have no size).
		if t := d.Type(); t == 0 || t == fs.ModeIrregular {
			if info, e := d.Info(); e == nil {
				total += info.Size()
			}
		}
		return nil
	})
	return total
}

func newID() string {
	var b [3]byte
	_, _ = rand.Read(b[:])
	return time.Now().Format("20060102-150405") + "-" + hex.EncodeToString(b[:])
}

func joinArgs(a []string) string {
	s := ""
	for i, x := range a {
		if i > 0 {
			s += " "
		}
		s += x
	}
	return s
}
