package cli

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/bogware/disk-space-cowboy/internal/config"
	"github.com/bogware/disk-space-cowboy/internal/junk"
	"github.com/bogware/disk-space-cowboy/internal/plan"
	"github.com/bogware/disk-space-cowboy/internal/scan"
	"github.com/bogware/disk-space-cowboy/internal/ui"
)

// savedScanMaxAge is how old a saved scan may be for junk to locate build
// artifacts in it instead of walking the disk. Any plan that changes the disk
// discards saved scans, and every artifact found is checked on disk.
const savedScanMaxAge = 24 * time.Hour

// junkRun selects what runJunk searches.
type junkRun struct {
	only, roots, under []string
	// fresh walks project folders even when a saved scan covers them.
	fresh bool
	// idleDays, when > 0, overrides idle_days for the protection sets.
	idleDays int
}

// includeNamed lets this run touch a protection set whose detector is named
// outright, as in `dscowboy clean claude-scratchpad`. A category such as
// "temp" never does. It must run before the guard is first built.
func (app *App) includeNamed(args []string) {
	for _, a := range args {
		if config.LookupProtectSet(a) != nil && junk.Lookup(a) != nil && !slices.Contains(app.Include, a) {
			app.Include = append(app.Include, a)
		}
	}
}

// idleWindows returns how long each protection set's items must sit
// untouched: --idle-days when given, else the config.
func (app *App) idleWindows(idleDays int) map[string]time.Duration {
	out := map[string]time.Duration{}
	for _, id := range config.ProtectSetIDs() {
		n := app.Cfg.Idle(id)
		if idleDays > 0 {
			n = idleDays
		}
		out[id] = time.Duration(n) * 24 * time.Hour
	}
	if idleDays > 0 { // otherwise each scratch folder's own
		out["scratch-folders"] = time.Duration(idleDays) * 24 * time.Hour
	}
	return out
}

// junkOptions turns a run's flags into detector options.
func (app *App) junkOptions(r junkRun) (junk.Options, error) {
	roots, err := expandPaths(r.roots)
	if err != nil {
		return junk.Options{}, err
	}
	under, err := expandPaths(r.under)
	if err != nil {
		return junk.Options{}, err
	}
	opts := junk.Options{Only: r.only, Roots: roots, Under: under, Guard: app.Guard(),
		Idle: app.idleWindows(r.idleDays)}
	cache := app.ScanCache()
	opts.Records = cache.Records
	opts.Scratch = app.scratchRules()
	if !r.fresh {
		opts.SavedScan = func(root string) *scan.Result {
			res, _ := cache.Covering(root, savedScanMaxAge)
			return res
		}
	}
	return opts, nil
}

func (app *App) runJunk(ctx context.Context, r junkRun) (*junk.Report, error) {
	opts, err := app.junkOptions(r)
	if err != nil {
		return nil, err
	}
	prog := &junk.Progress{}
	opts.Progress = prog
	sp := app.startSpinner(func() string {
		if n := prog.Dirs.Load(); n > 0 {
			return fmt.Sprintf("Checking caches, temp files and leftovers… %s project folders searched", ui.Count(n))
		}
		return "Checking caches, temp files and leftovers…"
	})
	rep, err := junk.Run(ctx, opts, nil)
	sp.Stop()
	return rep, err
}

func expandPaths(in []string) ([]string, error) {
	var out []string
	for _, r := range in {
		p, err := expandPath(r)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, nil
}

func newJunkCmd(app *App) *cobra.Command {
	var (
		roots    []string
		under    []string
		fresh    bool
		list     bool
		explain  bool
		idleDays int
	)
	cmd := &cobra.Command{
		Use:     "junk [detector|category...]",
		Aliases: []string{"waste"},
		Short:   "Find reclaimable junk: caches, temp, trash, build artifacts, old installers",
		Long: `Runs read-only detectors and reports reclaimable space. Nothing is changed.
Use --root to also search project folders for node_modules, target/, build caches
and other regenerable build artifacts. Then run ` + "`dscowboy clean`" + ` to fix it.

When a scan from the last 24 hours covers a --root folder, build artifacts are
located in that saved scan instead of walking the disk again, and each one is
measured on disk now; --fresh walks the disk anyway. --under keeps only findings
inside the given folders, e.g. --under E:\ for one drive.

Protected sets, such as the Claude Code scratchpad, are listed with their
size but never offered, unless you name their detector (junk
claude-scratchpad), pass --include, or switch the protection off.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			if list {
				return listDetectors(app)
			}
			if idleDays < 0 {
				return &ExitError{Code: ExitUsage, Err: errors.New("--idle-days must be positive")}
			}
			app.includeNamed(args)
			rep, err := app.runJunk(cmd.Context(), junkRun{only: args, roots: roots, under: under, fresh: fresh, idleDays: idleDays})
			if err != nil {
				return err
			}
			if app.JSON {
				return app.printJSON(rep)
			}
			renderJunk(app, rep)
			if len(roots) == 0 && len(args) == 0 {
				fmt.Fprintln(app.Out, ui.Paint(ui.S.Muted, "Tip: add --root <projects dir> to find node_modules, target/ and other build artifacts."))
			}
			switch {
			case rep.Total > 0 && len(args) > 0:
				fmt.Fprintln(app.Out, ui.Paint(ui.S.Muted, fmt.Sprintf("Next: `dscowboy clean %s` reviews a plan for these findings.", strings.Join(args, " "))))
			case rep.Total > 0:
				fmt.Fprintln(app.Out, ui.Paint(ui.S.Muted, "Next: `dscowboy clean` reviews a plan for the safe items; `dscowboy clean --all` includes the rest."))
			}
			if explain {
				return app.explain(cmd.Context(), "junk/reclaimable space report", rep)
			}
			return nil
		},
	}
	cmd.Flags().StringSliceVar(&roots, "root", nil, "project folders to search for build artifacts (repeatable)")
	cmd.Flags().StringSliceVar(&under, "under", nil, "only report findings inside these folders (repeatable)")
	cmd.Flags().BoolVar(&fresh, "fresh", false, "search --root folders on disk even when a recent scan covers them")
	cmd.Flags().BoolVar(&list, "list", false, "list available detectors")
	cmd.Flags().BoolVar(&explain, "explain", false, "ask the AI to explain the results")
	cmd.Flags().IntVar(&idleDays, "idle-days", 0, idleDaysUsage)
	return cmd
}

const idleDaysUsage = "days a Claude Code session or project must sit untouched before it's offered (default: idle_days in the config, 5 for the scratchpad and 30 for transcripts)"

func listDetectors(app *App) error {
	dets := junk.Applicable()
	if app.JSON {
		type d struct {
			ID, Name, Category, Description string
			NeedsRoots                      bool
		}
		var out []d
		for _, x := range dets {
			out = append(out, d{x.ID, x.Name, x.Category, x.Description, x.NeedsRoots})
		}
		return app.printJSON(out)
	}
	t := &ui.Table{Headers: []string{"ID", "CATEGORY", "WHAT"}}
	for _, d := range dets {
		what := d.Name
		if d.NeedsRoots {
			what += ui.Paint(ui.S.Muted, " (needs --root)")
		}
		t.Rows = append(t.Rows, []string{ui.Paint(ui.S.Accent, d.ID), d.Category, what})
	}
	t.Render(app.Out)
	return nil
}

func renderJunk(app *App, rep *junk.Report) {
	for _, n := range rep.Notes {
		fmt.Fprintln(app.Out, ui.Paint(ui.S.Muted, n))
	}
	if len(rep.Findings) == 0 {
		fmt.Fprintln(app.Out, "No reclaimable junk found.")
		renderWaiting(app, rep)
		renderProtected(app, rep)
		app.say(ui.Flavor(app.Persona, "nothing-found"))
		return
	}
	t := &ui.Table{Headers: []string{"SIZE", "SAFETY", "WHAT", "WHERE / NOTE"}, RightAlign: map[int]bool{0: true}}
	var advice []junk.Finding
	for _, f := range rep.Findings {
		if f.Advice != "" {
			advice = append(advice, f)
			continue
		}
		safety := ui.Paint(ui.S.Good, "safe")
		if f.Safety == junk.Review {
			safety = ui.Paint(ui.S.Warn, "review")
		}
		where := f.Path
		if where == "" && len(f.Command) > 0 {
			where = "runs: " + strings.Join(f.Command, " ")
		}
		switch {
		case where == "": // e.g. the OS trash, on every drive
			where = ui.Paint(ui.S.Muted, f.Note)
		case f.Note != "":
			where = ui.Truncate(where, 60) + ui.Paint(ui.S.Muted, " · "+f.Note)
		default:
			where = ui.Truncate(where, 90)
		}
		t.Rows = append(t.Rows, []string{ui.Paint(ui.S.Size, ui.Bytes(f.Size)), safety, f.Name, where})
	}
	t.Render(app.Out)

	cats := rep.ByCategory()
	var names []string
	for k := range cats {
		names = append(names, k)
	}
	sort.Slice(names, func(i, j int) bool { return cats[names[i]] > cats[names[j]] })
	var parts []string
	for _, n := range names {
		if cats[n] > 0 {
			parts = append(parts, fmt.Sprintf("%s %s", n, ui.Bytes(cats[n])))
		}
	}
	fmt.Fprintf(app.Out, "\nReclaimable: %s  %s\n", ui.Paint(ui.S.Size, ui.Bytes(rep.Total)), ui.Paint(ui.S.Muted, "("+strings.Join(parts, " · ")+")"))
	if len(advice) > 0 {
		fmt.Fprintln(app.Out, "\n"+ui.Paint(ui.S.Header, "Needs you (dscowboy won't touch these itself)"))
		for _, f := range advice {
			size := "?" // not measured, e.g. Docker while its engine is stopped
			if f.Size > 0 {
				size = ui.Bytes(f.Size)
			}
			fmt.Fprintf(app.Out, "  %9s  %s%s — %s\n", size, f.Name, ui.Paint(ui.S.Muted, onDrive(f.Path)),
				ui.Paint(ui.S.Accent, f.Advice))
		}
	}
	renderWaiting(app, rep)
	renderProtected(app, rep)
	for id, e := range rep.Errors {
		app.warnf("%s: %s", id, e)
	}
	app.say(ui.Flavor(app.Persona, "junk-found", ui.Bytes(rep.Total)))
}

func newCleanCmd(app *App) *cobra.Command {
	var (
		roots    []string
		under    []string
		fresh    bool
		all      bool
		safeOnly bool
		useTrash bool
		dryRun   bool
		minSize  string
		idleDays int
	)
	cmd := &cobra.Command{
		Use:   "clean [detector|category...]",
		Short: "Build a cleanup plan from junk findings, approve it, run it",
		Long: `Turns junk findings into a plan you review. Nothing happens until you approve.
By default only "safe" (regenerable) findings are included; --all adds the
"review" ones. Naming detectors or categories includes all of their findings,
unless --safe-only is given. --under keeps only findings inside the given
folders, e.g. clean dev-artifacts --root E:\Code --under E:\ --safe-only.

Caches are cleared permanently (moving them to the trash would not free space);
use --trash to send removable files and folders to the OS trash instead. Cache
clears and tool commands are permanent either way.

Protected sets stay out unless named: clean claude-scratchpad clears Claude
Code session folders untouched for 5 days (--idle-days, or idle_days in the
config), each folder whole, after you approve. Sessions in use are kept.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			if all && safeOnly {
				return &ExitError{Code: ExitUsage, Err: errors.New("--all and --safe-only cannot be combined")}
			}
			if idleDays < 0 {
				return &ExitError{Code: ExitUsage, Err: errors.New("--idle-days must be positive")}
			}
			app.includeNamed(args)
			min, err := ui.ParseBytes(minSize)
			if err != nil {
				return err
			}
			rep, err := app.runJunk(cmd.Context(), junkRun{only: args, roots: roots, under: under, fresh: fresh, idleDays: idleDays})
			if err != nil {
				return err
			}
			for _, n := range rep.Notes {
				if !app.JSON {
					fmt.Fprintln(app.Out, ui.Paint(ui.S.Muted, n))
				}
			}
			everything := all || (len(args) > 0 && !safeOnly)
			var picked []junk.Finding
			for _, f := range rep.Findings {
				// Commands report nominal sizes (e.g. simulators); keep them.
				if f.Size < min && f.Advice == "" && f.Kind != plan.KindCommand {
					continue
				}
				if f.Safety == junk.Safe || everything || f.Advice != "" {
					picked = append(picked, f)
				}
			}
			p := plan.New("Cleanup of caches, temp files and leftovers", "cli")
			for _, e := range junk.AddToPlan(p, app.Guard(), picked, useTrash) {
				app.warnf("%v", e)
			}
			for _, f := range rep.Waiting {
				p.Notes = append(p.Notes, waitingText(f))
			}
			if !everything {
				var held int64
				for _, f := range rep.Findings {
					if f.Safety == junk.Review && f.Actionable() {
						held += f.Size
					}
				}
				if held > 0 && !app.JSON {
					fmt.Fprintf(app.Out, "%s more is flagged \"review\"; add --all to include it.\n", ui.Bytes(held))
				}
			}
			return app.reviewAndApply(p, dryRun)
		},
	}
	cmd.Flags().StringSliceVar(&roots, "root", nil, "project folders to search for build artifacts")
	cmd.Flags().StringSliceVar(&under, "under", nil, "only include findings inside these folders (repeatable)")
	cmd.Flags().BoolVar(&fresh, "fresh", false, "search --root folders on disk even when a recent scan covers them")
	cmd.Flags().BoolVar(&all, "all", false, "include findings marked review")
	cmd.Flags().BoolVar(&safeOnly, "safe-only", false, "include only findings marked safe, even for named detectors")
	cmd.Flags().BoolVar(&useTrash, "trash", false, "send files and folders to the OS trash instead of deleting them (cache clears and commands stay permanent)")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "show and save the plan without running it")
	cmd.Flags().StringVar(&minSize, "min-size", "1MB", "skip findings smaller than this")
	cmd.Flags().IntVar(&idleDays, "idle-days", 0, idleDaysUsage)
	return cmd
}

// waitingText describes an area with nothing old enough to offer yet.
func waitingText(f junk.Finding) string {
	return fmt.Sprintf("%s (%s): %s", f.Name, ui.Bytes(f.Held), f.Note)
}

// onDrive names the drive a path is on (Windows), as " (D:)".
func onDrive(path string) string {
	if v := filepath.VolumeName(path); v != "" {
		return " (" + v + ")"
	}
	return ""
}

// renderWaiting lists areas measured with nothing old enough to offer.
func renderWaiting(app *App, rep *junk.Report) {
	if len(rep.Waiting) == 0 {
		return
	}
	fmt.Fprintln(app.Out, "\n"+ui.Paint(ui.S.Header, "Not offered yet (in recent use)"))
	for _, f := range rep.Waiting {
		fmt.Fprintf(app.Out, "  %9s  %s %s\n", ui.Bytes(f.Held), f.Name, ui.Paint(ui.S.Muted, "· "+f.Note))
	}
}

// renderProtected lists findings a protection kept out of the report. A
// protected set shows everything it holds, how much of that is idle, and
// the command that clears the idle part once.
func renderProtected(app *App, rep *junk.Report) {
	if len(rep.Protected) == 0 {
		return
	}
	fmt.Fprintln(app.Out, "\n"+ui.Paint(ui.S.Header, "Protected (left alone; see `dscowboy protect`)"))
	for _, f := range mergeByDetector(rep.Protected) {
		size := f.Size
		if f.Held > 0 {
			size = f.Held
		}
		fmt.Fprintf(app.Out, "  %9s  %s %s\n", ui.Bytes(size), f.Name, ui.Paint(ui.S.Muted, "· "+protectedDetail(f.Note)))
		if f.Held > 0 && f.Size > 0 && config.LookupProtectSet(f.Detector) != nil {
			fmt.Fprintf(app.Out, "  %9s  %s\n", "", ui.Paint(ui.S.Muted, fmt.Sprintf("%s idle; clear it once with ", ui.Bytes(f.Size)))+
				ui.Paint(ui.S.Accent, "dscowboy clean "+f.Detector))
		}
	}
}

// mergeByDetector folds findings of one protection-set detector into its
// largest, so a set reads as one row.
func mergeByDetector(fs []junk.Finding) []junk.Finding {
	var out []junk.Finding
	at := map[string]int{}
	for _, f := range fs {
		if i, ok := at[f.Detector]; ok && config.LookupProtectSet(f.Detector) != nil {
			out[i].Held += f.Held
			out[i].Size += f.Size
			continue
		}
		at[f.Detector] = len(out)
		out = append(out, f)
	}
	return out
}

// protectedDetail drops the "protected: <set>" lead from a note when more
// follows: the section heading already says it.
func protectedDetail(note string) string {
	if strings.HasPrefix(note, "protected") {
		if _, rest, ok := strings.Cut(note, "; "); ok {
			return rest
		}
	}
	return note
}
