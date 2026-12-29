// Package cli wires dscowboy's commands.
package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"

	"golang.org/x/term"

	"github.com/bogware/disk-space-cowboy/internal/approve"
	"github.com/bogware/disk-space-cowboy/internal/config"
	"github.com/bogware/disk-space-cowboy/internal/junk"
	"github.com/bogware/disk-space-cowboy/internal/plan"
	"github.com/bogware/disk-space-cowboy/internal/scan"
	"github.com/bogware/disk-space-cowboy/internal/ui"
	"github.com/bogware/disk-space-cowboy/internal/vdisk"
)

// Exit codes.
const (
	ExitOK       = 0
	ExitFailure  = 1
	ExitUsage    = 2
	ExitPartial  = 3
	ExitDeclined = 4
)

// ExitError carries a process exit code.
type ExitError struct {
	Code int
	Err  error
}

func (e *ExitError) Error() string {
	if e.Err == nil {
		return fmt.Sprintf("exit %d", e.Code)
	}
	return e.Err.Error()
}

func (e *ExitError) Unwrap() error { return e.Err }

// silentExit exits with code without printing an error.
func silentExit(code int) error { return &ExitError{Code: code} }

// App holds shared state for commands.
type App struct {
	Cfg      *config.Config
	CfgPath  string
	Persona  ui.Persona
	JSON     bool
	Out      io.Writer
	Err      io.Writer
	In       io.Reader
	StateDir string
	CacheDir string
	Version  string
	// Include lists protection sets switched off for this run (--include).
	Include []string

	once  sync.Once
	guard *plan.Guard
}

// Guard returns the path guard with user and dscowboy paths protected.
func (a *App) Guard() *plan.Guard {
	a.once.Do(func() {
		var extra []string
		for _, p := range a.Cfg.ProtectedPaths {
			if abs, err := expandPath(p); err == nil {
				extra = append(extra, abs)
			}
		}
		a.guard = plan.NewGuard(extra...)
		a.guard.ProtectTree(a.StateDir)
		a.guard.ProtectTree(filepath.Dir(a.CfgPath))
		for _, set := range config.ProtectSets {
			if !a.SetProtected(set.ID) {
				continue
			}
			for _, p := range set.Paths() {
				a.guard.ProtectNamed(p, set.Name)
			}
		}
	})
	return a.guard
}

// SetProtected reports whether a protection set is on for this run.
func (a *App) SetProtected(id string) bool {
	for _, inc := range a.Include {
		if inc == id {
			return false
		}
	}
	return a.Cfg.Protected(id)
}

// ScanCache returns the scan cache.
func (a *App) ScanCache() *scan.Cache {
	return &scan.Cache{Dir: a.CacheDir, TTL: a.Cfg.ScanCacheTTL(), Snapshots: a.Snapshots()}
}

// Snapshots returns the scan history used by grew and scan --diff.
func (a *App) Snapshots() *scan.Snapshots {
	return &scan.Snapshots{Dir: filepath.Join(a.StateDir, "snapshots")}
}

// Plans returns the plan store.
func (a *App) Plans() *plan.Store { return plan.NewStore(a.StateDir) }

// Journal returns the action journal.
func (a *App) Journal() *plan.Journal { return plan.NewJournal(a.StateDir) }

// Executor returns a plan executor that invalidates caches after changes.
func (a *App) Executor() *plan.Executor {
	e := plan.NewExecutor(a.Guard(), a.Journal())
	e.AllowCommand = junk.KnownCommand
	if vdisk.Supported {
		e.Compact = vdisk.Compact
	}
	cache := a.ScanCache()
	e.AfterChange = func(paths []string) {
		_ = cache.Changed(paths)
		_ = cache.Clear()
	}
	plans := a.Plans()
	e.Checkpoint = func(p *plan.Plan) { _ = plans.Save(p) }
	return e
}

// Interactive reports whether stdin and stdout are terminals.
func (a *App) Interactive() bool {
	in, ok := a.In.(*os.File)
	if !ok || !term.IsTerminal(int(in.Fd())) {
		return false
	}
	out, ok := a.Out.(*os.File)
	return ok && term.IsTerminal(int(out.Fd()))
}

// printJSON writes v as indented JSON.
func (a *App) printJSON(v any) error {
	enc := json.NewEncoder(a.Out)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

// say prints persona flavor text (never in JSON mode).
func (a *App) say(line string) {
	if a.JSON || line == "" || a.Persona == ui.PersonaOff {
		return
	}
	fmt.Fprintln(a.Out, ui.Paint(ui.S.Persona, line))
}

// warnf prints a warning to stderr.
func (a *App) warnf(format string, args ...any) {
	fmt.Fprintf(a.Err, "%s %s\n", ui.Paint(ui.S.Warn, "warning:"), fmt.Sprintf(format, args...))
}

// progressEvery is how often progress is printed when stderr isn't a terminal.
var progressEvery = 30 * time.Second

// ErrNotInteractive is returned when approval is impossible.
var ErrNotInteractive = errors.New("approval needs an interactive terminal")

// reviewAndApply saves p, asks the human to approve it and executes the
// approved actions. It is the single entry point for destructive CLI flows.
func (a *App) reviewAndApply(p *plan.Plan, dryRun bool) error {
	if len(p.Actions) == 0 {
		for _, n := range p.Notes {
			fmt.Fprintf(a.Out, "%s %s\n", ui.Paint(ui.S.Warn, "note:"), n)
		}
		fmt.Fprintln(a.Out, "Nothing to clean up.")
		return nil
	}
	if err := a.Plans().Save(p); err != nil {
		return fmt.Errorf("save plan: %w", err)
	}
	if a.JSON {
		return a.printJSON(p)
	}
	if dryRun {
		approve.Render(a.Out, p)
		fmt.Fprintf(a.Out, "\nDry run: nothing changed. Apply later with `dscowboy plan apply %s`.\n", p.ID)
		return nil
	}
	if !a.Interactive() {
		approve.Render(a.Out, p)
		fmt.Fprintf(a.Out, "\nPlan saved as %s. %s; run `dscowboy plan apply %s` from a terminal.\n",
			p.ID, ErrNotInteractive.Error(), p.ID)
		return silentExit(ExitDeclined)
	}
	return a.approveAndRun(p)
}

func (a *App) approveAndRun(p *plan.Plan) error {
	view := p.Remaining()
	if len(view.Actions) < len(p.Actions) && !a.JSON {
		fmt.Fprintf(a.Out, "%d action(s) of this plan already ran; showing the rest.\n", len(p.Actions)-len(view.Actions))
	}
	rd := approve.NewStdinReader(a.In, a.Out)
	rd.Ctx = contextBackground()
	ids, err := approve.Ask(a.Out, rd, view)
	if errors.Is(err, approve.ErrCancelled) || errors.Is(err, io.EOF) {
		fmt.Fprintln(a.Out, "\nCancelled. Nothing was changed.")
		return silentExit(ExitDeclined)
	}
	if err != nil {
		return err
	}
	if len(ids) == 0 {
		p.Status = plan.StatusDeclined
		_ = a.Plans().Save(p)
		fmt.Fprintln(a.Out, "Declined. Nothing was changed.")
		return silentExit(ExitDeclined)
	}
	fmt.Fprintln(a.Out)
	rep := a.Executor().Apply(contextBackground(), p, ids, nil)
	_ = a.Plans().Save(p)
	approve.RenderReport(a.Out, p, rep)
	if rep.Freed > 0 {
		a.say(ui.Flavor(a.Persona, "applied", ui.Bytes(rep.Freed)))
	}
	switch {
	case rep.OK == 0 && (rep.Failed > 0 || rep.Skipped > 0):
		return silentExit(ExitFailure)
	case rep.Failed > 0 || rep.Skipped > 0:
		return silentExit(ExitPartial)
	}
	return nil
}

// spinner shows a live status line on stderr while work runs.
type spinner struct {
	stop chan struct{}
	done chan struct{}
}

func (a *App) startSpinner(status func() string) *spinner {
	s := &spinner{stop: make(chan struct{}), done: make(chan struct{})}
	if a.JSON {
		close(s.done)
		return s
	}
	f, ok := a.Err.(*os.File)
	if !ok || !term.IsTerminal(int(f.Fd())) {
		// Redirected output (a log, another program): no animation, but a
		// plain progress line now and then so a long run doesn't look hung.
		go func() {
			defer close(s.done)
			t := time.NewTicker(progressEvery)
			defer t.Stop()
			for {
				select {
				case <-s.stop:
					return
				case <-t.C:
					fmt.Fprintf(a.Err, "%s %s\n", time.Now().Format("15:04:05"), status())
				}
			}
		}()
		return s
	}
	go func() {
		defer close(s.done)
		frames := []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}
		t := time.NewTicker(100 * time.Millisecond)
		defer t.Stop()
		for i := 0; ; i++ {
			select {
			case <-s.stop:
				fmt.Fprint(f, "\r\033[K")
				return
			case <-t.C:
				fmt.Fprintf(f, "\r\033[K%s %s", ui.Paint(ui.S.Accent, frames[i%len(frames)]), status())
			}
		}
	}()
	return s
}

func (s *spinner) Stop() {
	select {
	case <-s.stop:
	default:
		close(s.stop)
	}
	<-s.done
}
