package cli

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/spf13/cobra"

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
}

func (app *App) runJunk(ctx context.Context, r junkRun) (*junk.Report, error) {
	roots, err := expandPaths(r.roots)
	if err != nil {
		return nil, err
	}
	under, err := expandPaths(r.under)
	if err != nil {
		return nil, err
	}
	prog := &junk.Progress{}
	sp := app.startSpinner(func() string {
		if n := prog.Dirs.Load(); n > 0 {
			return fmt.Sprintf("Checking caches, temp files and leftovers… %s project folders searched", ui.Count(n))
		}
		return "Checking caches, temp files and leftovers…"
	})
	opts := junk.Options{Only: r.only, Roots: roots, Under: under, Guard: app.Guard(), Progress: prog}
	if !r.fresh {
		cache := app.ScanCache()
		opts.SavedScan = func(root string) *scan.Result {
			res, _ := cache.Covering(root, savedScanMaxAge)
			return res
		}
	}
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
		roots   []string
		under   []string
		fresh   bool
		list    bool
		explain bool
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
inside the given folders, e.g. --under E:\ for one drive.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			if list {
				return listDetectors(app)
			}
			rep, err := app.runJunk(cmd.Context(), junkRun{only: args, roots: roots, under: under, fresh: fresh})
			if err != nil {
				return err
			}
			if app.JSON {
				return app.printJSON(rep)
			}
			renderJunk(app, rep)
			if len(roots) == 0 {
				fmt.Fprintln(app.Out, ui.Paint(ui.S.Muted, "Tip: add --root <projects dir> to find node_modules, target/ and other build artifacts."))
			}
			if rep.Total > 0 {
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
	return cmd
}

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
		if f.Note != "" {
			where = ui.Truncate(where, 60) + ui.Paint(ui.S.Muted, " · "+f.Note)
		} else {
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
			fmt.Fprintf(app.Out, "  %9s  %s — %s\n", size, f.Name, ui.Paint(ui.S.Accent, f.Advice))
		}
	}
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
clears and tool commands are permanent either way.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			if all && safeOnly {
				return &ExitError{Code: ExitUsage, Err: errors.New("--all and --safe-only cannot be combined")}
			}
			min, err := ui.ParseBytes(minSize)
			if err != nil {
				return err
			}
			rep, err := app.runJunk(cmd.Context(), junkRun{only: args, roots: roots, under: under, fresh: fresh})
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
	return cmd
}

// renderProtected lists findings a protection kept out of the report.
func renderProtected(app *App, rep *junk.Report) {
	if len(rep.Protected) == 0 {
		return
	}
	fmt.Fprintln(app.Out, "\n"+ui.Paint(ui.S.Header, "Protected (left alone; see `dscowboy protect`)"))
	for _, f := range rep.Protected {
		fmt.Fprintf(app.Out, "  %9s  %s %s\n", ui.Bytes(f.Size), f.Name, ui.Paint(ui.S.Muted, "· "+f.Note))
	}
}
