package cli

import (
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/bogware/disk-space-cowboy/internal/dupes"
	"github.com/bogware/disk-space-cowboy/internal/plan"
	"github.com/bogware/disk-space-cowboy/internal/ui"
)

func newDupesCmd(app *App) *cobra.Command {
	var (
		minSize string
		keep    string
		mkPlan  bool
		dryRun  bool
		count   int
		exclude []string
		explain bool
		fresh   bool
		link    bool
		idle    int
	)
	cmd := &cobra.Command{
		Use:     "dupes [path...]",
		Aliases: []string{"duplicates"},
		Short:   "Find duplicate files (and optionally plan their removal)",
		Long: `Finds identical files by size, partial hash, then full SHA-256. Hard links
are not counted as duplicates.

Hashes are remembered between runs and reused while a file's size and
modification time are unchanged, so a repeat or an interrupted search is much
faster; --fresh reads every file again. On spinning hard disks files are read
one at a time, which is far faster there than reading many at once.

With --plan, every copy except one per group goes into a plan for the OS trash.
--keep chooses the survivor: oldest (default), newest, shortest (path), or
path:<dir> to prefer copies inside a folder.

With --link, every copy is kept and the space is still saved: each copy on the
same drive as the survivor is replaced by a hard link to it, so one file has
all the names. Use it for copies that are only read (disk images, datasets,
models): a change to any name then shows in all of them. Groups with a copy
changed in the last --idle-days (30) are left out, and each pair is compared
byte for byte again just before it is linked. Needs NTFS, APFS, ext4 or similar.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			min, err := ui.ParseBytes(minSize)
			if err != nil {
				return err
			}
			if strings.HasPrefix(keep, "path:") {
				dir, err := expandPath(strings.TrimPrefix(keep, "path:"))
				if err != nil {
					return err
				}
				keep = "path:" + dir
			}
			rule, err := dupes.ParseKeep(keep)
			if err != nil {
				return err
			}
			if idle < 0 {
				return &ExitError{Code: ExitUsage, Err: fmt.Errorf("--idle-days must be 0 or more")}
			}
			if len(args) == 0 {
				args = []string{"."}
			}
			var roots []string
			for _, a := range args {
				p, err := expandPath(a)
				if err != nil {
					return err
				}
				roots = append(roots, p)
			}
			prog := &dupes.Progress{}
			prog.Stage.Store("scanning")
			sp := app.startSpinner(func() string {
				return fmt.Sprintf("Looking for duplicates: %s, %s files, %s hashed", prog.Stage.Load(),
					ui.Count(prog.Files.Load()), ui.Count(prog.Hashed.Load()))
			})
			// Hashes are kept between runs, so a repeat or an interrupted
			// search doesn't read unchanged files again.
			cache := dupes.OpenHashCache(filepath.Join(app.CacheDir, "dupes-hashes.json.gz"))
			cache.Rehash = fresh
			res, err := dupes.Find(cmd.Context(), dupes.Options{Roots: roots, MinSize: min,
				Exclude: append(append([]string(nil), app.Cfg.Scan.Exclude...), exclude...), Progress: prog, Cache: cache})
			sp.Stop()
			if err != nil {
				return err
			}
			if link {
				p := plan.New(fmt.Sprintf("Link duplicate copies to one file (keep %s)", rule), "cli")
				skips, errs := dupes.AddLinksToPlan(p, app.Guard(), res.Groups, rule, time.Duration(idle)*24*time.Hour)
				for _, e := range errs {
					app.warnf("%v", e)
				}
				if skips.Recent > 0 {
					p.Notes = append(p.Notes, fmt.Sprintf("%d copies left out: their group changed in the last %d days (--idle-days).", skips.Recent, idle))
				}
				if skips.Elsewhere > 0 {
					p.Notes = append(p.Notes, fmt.Sprintf("%d copies left out: on another drive than the copy kept; hard links can't cross drives.", skips.Elsewhere))
				}
				return app.reviewAndApply(p, dryRun)
			}
			if mkPlan {
				p := plan.New(fmt.Sprintf("Remove duplicate copies (keep %s)", rule), "cli")
				for _, e := range dupes.AddToPlan(p, app.Guard(), res.Groups, rule) {
					app.warnf("%v", e)
				}
				return app.reviewAndApply(p, dryRun)
			}
			if app.JSON {
				return app.printJSON(res)
			}
			renderDupes(app, res, count)
			if explain {
				view := *res
				if len(view.Groups) > 25 {
					view.Groups = view.Groups[:25]
				}
				return app.explain(cmd.Context(), "duplicate files report", view)
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&minSize, "min-size", "1MB", "ignore files smaller than this")
	cmd.Flags().StringVar(&keep, "keep", "oldest", "which copy survives: oldest, newest, shortest, path:<dir>")
	cmd.Flags().BoolVar(&mkPlan, "plan", false, "build a plan to trash the extra copies")
	cmd.Flags().BoolVar(&link, "link", false, "plan to replace extra copies with hard links to the survivor instead (same drive)")
	cmd.Flags().IntVar(&idle, "idle-days", 30, "with --link: leave out groups with a copy changed within this many days")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "with --plan or --link: show and save the plan without running it")
	cmd.Flags().IntVarP(&count, "count", "n", 20, "groups to show")
	cmd.Flags().StringSliceVar(&exclude, "exclude", nil, "glob patterns to skip")
	cmd.Flags().BoolVar(&explain, "explain", false, "ask the AI to explain the results")
	cmd.Flags().BoolVar(&fresh, "fresh", false, "hash every file again instead of reusing hashes of unchanged files")
	return cmd
}

func renderDupes(app *App, res *dupes.Result, count int) {
	notes := func() {
		if len(res.Spinning) > 0 {
			fmt.Fprintln(app.Out, ui.Paint(ui.S.Muted, fmt.Sprintf("Read one file at a time on spinning disks: %s.", strings.Join(res.Spinning, ", "))))
		}
		if res.Reused > 0 {
			fmt.Fprintln(app.Out, ui.Paint(ui.S.Muted, fmt.Sprintf("%s hash(es) reused from earlier runs (--fresh reads every file again).", ui.Count(res.Reused))))
		}
	}
	if len(res.Groups) == 0 {
		fmt.Fprintf(app.Out, "No duplicates among %s files (%s).\n", ui.Count(res.Scanned), res.Duration.Round(time.Millisecond))
		notes()
		app.say(ui.Flavor(app.Persona, "nothing-found"))
		return
	}
	for i, g := range res.Groups {
		if i >= count {
			fmt.Fprintf(app.Out, "%s\n", ui.Paint(ui.S.Muted, fmt.Sprintf("… and %d more group(s)", len(res.Groups)-count)))
			break
		}
		fmt.Fprintf(app.Out, "%s %s × %d  %s\n", ui.Paint(ui.S.Size, ui.Bytes(g.Wasted)+" wasted"),
			ui.Bytes(g.Size), len(g.Files), ui.Paint(ui.S.Muted, g.Hash[:12]))
		for _, f := range g.Files {
			fmt.Fprintf(app.Out, "    %s  %s\n", ui.Paint(ui.S.Muted, f.ModTime.Format("2006-01-02")), ui.Paint(ui.S.Path, f.Path))
		}
	}
	fmt.Fprintf(app.Out, "\n%s in %d duplicate group(s) across %s files %s\n", ui.Paint(ui.S.Size, ui.Bytes(res.Wasted)+" wasted"),
		len(res.Groups), ui.Count(res.Scanned), ui.Paint(ui.S.Muted, "("+res.Duration.Round(time.Millisecond).String()+")"))
	if res.Aliases > 0 {
		fmt.Fprintln(app.Out, ui.Paint(ui.S.Muted, fmt.Sprintf("%d hard-linked name(s) left out: they share storage, so removing one frees nothing.", res.Aliases)))
	}
	notes()
	fmt.Fprintln(app.Out, ui.Paint(ui.S.Muted, "Next: re-run with --plan to review trashing the extra copies."))
	app.say(ui.Flavor(app.Persona, "dupes-found", ui.Bytes(res.Wasted)))
}
