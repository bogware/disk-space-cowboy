package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/bogware/disk-space-cowboy/internal/scan"
	"github.com/bogware/disk-space-cowboy/internal/ui"
	"github.com/bogware/disk-space-cowboy/internal/volumes"
)

type scanFlags struct {
	fresh     bool
	refresh   bool
	exclude   []string
	allFS     bool
	explain   bool
	gentle    bool
	diskUse   int
	timeLimit time.Duration
	maxFiles  int64
}

func (f *scanFlags) register(cmd *cobra.Command) {
	cmd.Flags().BoolVar(&f.fresh, "fresh", false, "read everything: ignore cached results and the progress of a stopped scan")
	cmd.Flags().BoolVar(&f.refresh, "refresh", false, "reread only what changed since the last complete scan: fast and light on the disk, may miss changes deep in old folders")
	cmd.Flags().BoolVar(&f.gentle, "gentle", false, "go easy on the disk: one reader, background priority, disk busy at most half the time")
	cmd.Flags().IntVar(&f.diskUse, "disk-use", 0, "keep the disk busy at most this percent of the time (one reader)")
	cmd.Flags().DurationVar(&f.timeLimit, "time-limit", 0, "stop after this long with a partial result; run again to continue")
	cmd.Flags().Int64Var(&f.maxFiles, "max-files", 0, "stop after reading this many files with a partial result; run again to continue")
	cmd.Flags().StringSliceVar(&f.exclude, "exclude", nil, "glob patterns to skip (repeatable)")
	cmd.Flags().BoolVar(&f.allFS, "all-filesystems", false, "cross into other mounted filesystems")
	cmd.Flags().BoolVar(&f.explain, "explain", false, "ask the AI to explain the results (sends a summary to your provider)")
}

// expandPath expands a leading ~ and makes the path absolute.
func expandPath(p string) (string, error) {
	if p == "" {
		p = "."
	}
	if p == "~" || strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		p = filepath.Join(home, p[1:])
	}
	return filepath.Abs(p)
}

// scanOptions builds the scan options for root from config and flags.
func (app *App) scanOptions(root string, f *scanFlags) scan.Options {
	o := scan.Options{
		Root:          root,
		Exclude:       append(append([]string(nil), app.Cfg.Scan.Exclude...), f.exclude...),
		OneFileSystem: app.Cfg.OneFileSystem() && !f.allFS,
		Workers:       app.Cfg.Scan.Workers,
		TimeLimit:     f.timeLimit,
		MaxFiles:      f.maxFiles,
	}
	if f.gentle || app.Cfg.Scan.Gentle {
		o.Workers, o.LowPriority, o.DiskUse = 1, true, 0.5
	}
	if f.diskUse > 0 && f.diskUse < 100 {
		o.Workers, o.LowPriority, o.DiskUse = 1, true, float64(f.diskUse)/100
	}
	return o
}

// expectedBytes guesses how much a scan of root will find, for showing a
// percentage: the last scan's total, or the volume's used space.
func (app *App) expectedBytes(root string, opts scan.Options) int64 {
	if base, err := app.ScanCache().Snapshots.Baseline(opts, root, time.Now(), time.Now()); err == nil && base != nil && base.Tree != nil {
		return base.Tree.Size
	}
	if vols, err := volumes.List(contextBackground()); err == nil {
		for _, v := range vols {
			if samePathCLI(filepath.Clean(v.Mountpoint+string(filepath.Separator)), root) || samePathCLI(v.Mountpoint, root) {
				return v.Used
			}
		}
	}
	return 0
}

func samePathCLI(a, b string) bool {
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		return strings.EqualFold(filepath.Clean(a), filepath.Clean(b))
	}
	return filepath.Clean(a) == filepath.Clean(b)
}

func (app *App) runScan(ctx context.Context, root string, f *scanFlags, staleDays int, staleMin int64) (*scan.Result, bool, error) {
	root, err := expandPath(root)
	if err != nil {
		return nil, false, err
	}
	switch {
	case f.diskUse < 0 || f.diskUse > 100:
		return nil, false, &ExitError{Code: ExitUsage, Err: errors.New("--disk-use takes a percentage from 1 to 100")}
	case f.timeLimit < 0 || f.maxFiles < 0:
		return nil, false, &ExitError{Code: ExitUsage, Err: errors.New("--time-limit and --max-files must be positive")}
	case f.fresh && f.refresh:
		return nil, false, &ExitError{Code: ExitUsage, Err: errors.New("--fresh and --refresh cannot be combined")}
	}
	prog := &scan.Progress{}
	opts := app.scanOptions(root, f)
	opts.Progress = prog
	if staleDays > 0 {
		opts.StaleAfter = time.Duration(staleDays) * 24 * time.Hour
	} else if app.Cfg.StaleDays > 0 {
		opts.StaleAfter = time.Duration(app.Cfg.StaleDays) * 24 * time.Hour
	}
	opts.StaleMinSize = staleMin
	prog.Expected.Store(app.expectedBytes(root, opts))
	sp := app.startSpinner(func() string {
		verb := "Scanning"
		if prog.Resumed.Load() {
			verb = "Continuing scan of"
		}
		line := fmt.Sprintf("%s %s  %s files  %s", verb, ui.Truncate(root, 40), ui.Count(prog.Files.Load()), ui.Bytes(prog.Bytes.Load()))
		if exp := prog.Expected.Load(); exp > 0 {
			line += fmt.Sprintf("  ~%d%%", min(99, prog.Bytes.Load()*100/exp))
		}
		if n := prog.Reused.Load(); n > 0 {
			line += fmt.Sprintf("  (%s folders unchanged)", ui.Count(n))
		}
		return line
	})
	res, cached, err := scan.RunWith(ctx, app.ScanCache(), opts, scan.How{Fresh: f.fresh, Refresh: f.refresh})
	sp.Stop()
	var stopped *scan.StoppedError
	if errors.As(err, &stopped) {
		msg := "Scan stopped."
		if stopped.Saved {
			msg = fmt.Sprintf("Scan stopped after %s files; progress saved. Run the same command again to continue, or add --fresh to start over.",
				ui.Count(stopped.Files))
		}
		fmt.Fprintln(app.Err, msg)
		return nil, false, &ExitError{Code: 130}
	}
	return res, cached, err
}

func (app *App) scanFooter(res *scan.Result, cached bool) {
	src := fmt.Sprintf("scanned in %s", res.Duration.Round(time.Millisecond))
	if res.Sessions > 1 {
		src = fmt.Sprintf("scanned in %s over %d runs", res.Duration.Round(time.Second), res.Sessions)
	}
	if cached {
		src = fmt.Sprintf("cached from %s ago; --fresh to rescan", time.Since(res.Finished()).Round(time.Second))
	}
	fmt.Fprintf(app.Out, "\n%s in %s files, %s folders %s\n", ui.Paint(ui.S.Size, ui.Bytes(res.TotalSize)),
		ui.Count(res.Files), ui.Count(res.Dirs), ui.Paint(ui.S.Muted, "("+src+")"))
	if res.Errors > 0 {
		msg := fmt.Sprintf("%s item(s) could not be read; totals may be low.", ui.Count(res.Errors))
		if len(res.ErrorSamples) > 0 {
			msg += " First: " + ui.Sanitize(res.ErrorSamples[0])
		}
		fmt.Fprintln(app.Out, ui.Paint(ui.S.Muted, msg))
	}
	if len(res.Skipped) > 0 {
		fmt.Fprintln(app.Out, ui.Paint(ui.S.Muted, fmt.Sprintf("%d other filesystem(s) skipped; use --all-filesystems to include them.", len(res.Skipped))))
	}
	for _, n := range scanNotes(res) {
		fmt.Fprintln(app.Out, n)
	}
}

// scanNotes explains how a scan was made when that changes what its
// numbers mean: partial, refreshed, or read gently.
func scanNotes(res *scan.Result) []string {
	var out []string
	if res.Partial {
		out = append(out, ui.Paint(ui.S.Warn, fmt.Sprintf("Partial: stopped at the limit with %s folder(s) not read yet, counted as empty. "+
			"Run the same command again to continue.", ui.Count(res.Pending))))
	}
	if !res.RefreshedFrom.IsZero() {
		out = append(out, ui.Paint(ui.S.Muted, fmt.Sprintf("Refreshed: %s folder(s) unchanged since the scan of %s were not read again; "+
			"changes deep inside old folders, and their file types, may be missing (--fresh reads everything).",
			ui.Count(res.ReusedDirs), res.RefreshedFrom.Local().Format("Jan 2 15:04"))))
	}
	if res.Gentle != "" {
		out = append(out, ui.Paint(ui.S.Muted, "Read gently ("+res.Gentle+")."))
	}
	return out
}

func newScanCmd(app *App) *cobra.Command {
	var (
		f     scanFlags
		depth int
		top   int
		diff  bool
	)
	cmd := &cobra.Command{
		Use:   "scan [path]",
		Short: "Show what's taking space, as a folder tree",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			res, cached, err := app.runScan(cmd.Context(), argOr(args, "."), &f, 0, 0)
			if err != nil {
				return err
			}
			var d *scan.Diff
			if diff {
				if d, _, err = app.growth(res, &f, 0, 0, 5); err != nil {
					return err
				}
			}
			if app.JSON {
				if diff {
					return app.printJSON(struct {
						*scan.Result
						Diff *scan.Diff `json:"diff"`
					}{pruneTree(res, depth, top), d})
				}
				return app.printJSON(pruneTree(res, depth, top))
			}
			app.say(ui.Flavor(app.Persona, "scan-done"))
			renderTree(app, res.Tree, res.Root, depth, top)
			app.scanFooter(res, cached)
			if diff {
				fmt.Fprintln(app.Out)
				if d == nil {
					fmt.Fprintln(app.Out, ui.Paint(ui.S.Muted, noBaselineMsg(res.Root)))
				} else {
					renderDiff(app, d, 5, "")
				}
			}
			if f.explain {
				return app.explain(cmd.Context(), "directory scan of "+res.Root, scanSummary(res, depth, top))
			}
			return nil
		},
	}
	f.register(cmd)
	cmd.Flags().BoolVar(&diff, "diff", false, "also show what grew or shrank since the previous scan (see dscowboy grew)")
	cmd.Flags().IntVarP(&depth, "depth", "d", 2, "tree depth to show")
	cmd.Flags().IntVarP(&top, "top", "n", 12, "children to show per folder")
	return cmd
}

func argOr(args []string, def string) string {
	if len(args) > 0 {
		return args[0]
	}
	return def
}

func renderTree(app *App, n *scan.DirNode, label string, depth, top int) {
	fmt.Fprintf(app.Out, "%s  %s\n", ui.Paint(ui.S.Size, fmt.Sprintf("%9s", ui.Bytes(n.Size))), ui.Paint(ui.S.Path, label))
	var walk func(n *scan.DirNode, prefix string, level int)
	walk = func(n *scan.DirNode, prefix string, level int) {
		if level > depth {
			return
		}
		kids := n.Children
		hidden := 0
		var hiddenSize int64
		if len(kids) > top {
			for _, k := range kids[top:] {
				hidden++
				hiddenSize += k.Size
			}
			kids = kids[:top]
		}
		files := n.Size
		for _, k := range n.Children {
			files -= k.Size
		}
		for i, k := range kids {
			last := i == len(kids)-1 && hidden == 0 && files == 0
			branch, next := "├─ ", "│  "
			if last {
				branch, next = "└─ ", "   "
			}
			ratio := 0.0
			if n.Size > 0 {
				ratio = float64(k.Size) / float64(n.Size)
			}
			fmt.Fprintf(app.Out, "%9s  %s%s %s %s\n", ui.Bytes(k.Size), ui.Paint(ui.S.Muted, prefix+branch),
				ui.Paint(ui.UsageColor(ratio*1.2), ui.Bar(ratio, 10)), k.Name, ui.Paint(ui.S.Muted, ui.Percent(k.Size, n.Size)))
			walk(k, prefix+next, level+1)
		}
		if hidden > 0 {
			branch := "├─ "
			if files == 0 {
				branch = "└─ "
			}
			fmt.Fprintf(app.Out, "%9s  %s%s\n", ui.Bytes(hiddenSize), ui.Paint(ui.S.Muted, prefix+branch),
				ui.Paint(ui.S.Muted, fmt.Sprintf("… %d more folder(s)", hidden)))
		}
		if files > 0 && level == 1 || files > 0 && len(n.Children) > 0 {
			fmt.Fprintf(app.Out, "%9s  %s%s\n", ui.Bytes(files), ui.Paint(ui.S.Muted, prefix+"└─ "),
				ui.Paint(ui.S.Muted, "(files here)"))
		}
	}
	walk(n, "", 1)
}

// pruneTree returns a copy of the result with the tree cut to depth/top for JSON output.
func pruneTree(res *scan.Result, depth, top int) *scan.Result {
	cp := *res
	cp.Tree = pruneNode(res.Tree, depth, top)
	return &cp
}

func pruneNode(n *scan.DirNode, depth, top int) *scan.DirNode {
	cp := &scan.DirNode{Name: n.Name, Size: n.Size, Files: n.Files, Dirs: n.Dirs, Recent: n.Recent}
	if depth <= 0 {
		return cp
	}
	for i, c := range n.Children {
		if i >= top {
			break
		}
		cp.Children = append(cp.Children, pruneNode(c, depth-1, top))
	}
	return cp
}

func newTopCmd(app *App) *cobra.Command {
	var (
		f     scanFlags
		n     int
		min   string
		since string
	)
	cmd := &cobra.Command{
		Use:     "top [path]",
		Aliases: []string{"largest", "big"},
		Short:   "List the largest files",
		Long: `List the largest files. --since keeps only files modified within that time,
e.g. --since 7d for what was written this week; scans track the last day,
week and month.`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			minSize, err := ui.ParseBytes(min)
			if err != nil {
				return err
			}
			age, err := ui.ParseAge(since)
			if err != nil {
				return &ExitError{Code: ExitUsage, Err: fmt.Errorf("--since: %w", err)}
			}
			res, cached, err := app.runScan(cmd.Context(), argOr(args, "."), &f, 0, 0)
			if err != nil {
				return err
			}
			if age > 0 && res.RecentFiles == nil {
				// Cached by a version that did not track recent writes.
				f.fresh = true
				if res, cached, err = app.runScan(cmd.Context(), argOr(args, "."), &f, 0, 0); err != nil {
					return err
				}
			}
			source, note := res.LargestFiles, ""
			if age > 0 {
				if i, ok := scan.RecentWindow(age); ok {
					source = res.RecentFiles[i]
				} else {
					note = fmt.Sprintf("Scans track writes for %s; older ones are picked from the %d largest files.",
						ui.Age(scan.RecentWindows[len(scan.RecentWindows)-1]), len(res.LargestFiles))
				}
			}
			cut := res.ScannedAt.Add(-age)
			var files []scan.FileEntry
			for _, e := range source {
				if e.Size >= minSize && (age <= 0 || e.ModTime.After(cut)) && len(files) < n {
					files = append(files, e)
				}
			}
			if app.JSON {
				return app.printJSON(files)
			}
			renderFiles(app, res.Root, files, false)
			if note != "" {
				fmt.Fprintln(app.Out, ui.Paint(ui.S.Muted, note))
			}
			app.scanFooter(res, cached)
			if f.explain {
				return app.explain(cmd.Context(), "largest files under "+res.Root, files)
			}
			return nil
		},
	}
	f.register(cmd)
	cmd.Flags().IntVarP(&n, "count", "n", 25, "how many files")
	cmd.Flags().StringVar(&min, "min-size", "0", "only files at least this big (e.g. 100MB)")
	cmd.Flags().StringVar(&since, "since", "", "only files modified within this long, e.g. 24h, 7d")
	return cmd
}

func renderFiles(app *App, root string, files []scan.FileEntry, showAge bool) {
	if len(files) == 0 {
		fmt.Fprintln(app.Out, "No matching files.")
		return
	}
	t := &ui.Table{Headers: []string{"SIZE", "MODIFIED", "FILE"}, RightAlign: map[int]bool{0: true}}
	for _, e := range files {
		when := e.ModTime.Format("2006-01-02")
		if showAge {
			when = ui.Age(time.Since(e.ModTime)) + " ago"
		}
		rel, err := filepath.Rel(root, e.Path)
		if err != nil {
			rel = e.Path
		}
		t.Rows = append(t.Rows, []string{ui.Paint(ui.S.Size, ui.Bytes(e.Size)), ui.Paint(ui.S.Muted, when), ui.Paint(ui.S.Path, ui.Truncate(rel, 100))})
	}
	t.Render(app.Out)
}

func newTypesCmd(app *App) *cobra.Command {
	var (
		f scanFlags
		n int
	)
	cmd := &cobra.Command{
		Use:   "types [path]",
		Short: "Break down usage by file type",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			res, cached, err := app.runScan(cmd.Context(), argOr(args, "."), &f, 0, 0)
			if err != nil {
				return err
			}
			cats := map[string]*scan.TypeStat{}
			for _, t := range res.Types {
				c := cats[t.Category]
				if c == nil {
					c = &scan.TypeStat{Category: t.Category}
					cats[t.Category] = c
				}
				c.Size += t.Size
				c.Count += t.Count
			}
			var catList []scan.TypeStat
			for _, c := range cats {
				catList = append(catList, *c)
			}
			sort.Slice(catList, func(i, j int) bool { return catList[i].Size > catList[j].Size })
			exts := res.Types
			if len(exts) > n {
				exts = exts[:n]
			}
			if app.JSON {
				return app.printJSON(map[string]any{"categories": catList, "extensions": exts})
			}
			fmt.Fprintln(app.Out, ui.Paint(ui.S.Header, "By category"))
			t := &ui.Table{Headers: []string{"CATEGORY", "SIZE", "", "FILES"}, RightAlign: map[int]bool{1: true, 3: true}}
			for _, c := range catList {
				r := float64(c.Size) / float64(max(res.TotalSize, 1))
				t.Rows = append(t.Rows, []string{c.Category, ui.Paint(ui.S.Size, ui.Bytes(c.Size)), ui.Paint(ui.S.Accent, ui.Bar(r, 16)), ui.Count(c.Count)})
			}
			t.Render(app.Out)
			fmt.Fprintln(app.Out)
			fmt.Fprintln(app.Out, ui.Paint(ui.S.Header, "Top extensions"))
			t = &ui.Table{Headers: []string{"EXT", "CATEGORY", "SIZE", "FILES"}, RightAlign: map[int]bool{2: true, 3: true}}
			for _, e := range exts {
				t.Rows = append(t.Rows, []string{e.Ext, ui.Paint(ui.S.Muted, e.Category), ui.Paint(ui.S.Size, ui.Bytes(e.Size)), ui.Count(e.Count)})
			}
			t.Render(app.Out)
			app.scanFooter(res, cached)
			if f.explain {
				return app.explain(cmd.Context(), "file types under "+res.Root, map[string]any{"categories": catList, "extensions": exts})
			}
			return nil
		},
	}
	f.register(cmd)
	cmd.Flags().IntVarP(&n, "count", "n", 15, "how many extensions")
	return cmd
}

func newStaleCmd(app *App) *cobra.Command {
	var (
		f    scanFlags
		days int
		min  string
		n    int
	)
	cmd := &cobra.Command{
		Use:   "stale [path]",
		Short: "Find big files nobody has touched in a long time",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			minSize, err := ui.ParseBytes(min)
			if err != nil {
				return err
			}
			res, cached, err := app.runScan(cmd.Context(), argOr(args, "."), &f, days, minSize)
			if err != nil {
				return err
			}
			files := res.Stale
			if len(files) > n {
				files = files[:n]
			}
			if app.JSON {
				return app.printJSON(files)
			}
			var total int64
			for _, s := range res.Stale {
				total += s.Size
			}
			fmt.Fprintf(app.Out, "Files over %s not modified in %s: %s total\n\n", ui.Bytes(minSize),
				ui.Age(res.StaleAfter), ui.Paint(ui.S.Size, ui.Bytes(total)))
			renderFiles(app, res.Root, files, true)
			app.scanFooter(res, cached)
			if len(files) > 0 {
				fmt.Fprintln(app.Out, ui.Paint(ui.S.Muted, "Move any of these to the trash with `dscowboy trash <file>...`."))
			}
			if f.explain {
				return app.explain(cmd.Context(), "stale large files under "+res.Root, files)
			}
			return nil
		},
	}
	f.register(cmd)
	cmd.Flags().IntVar(&days, "days", 0, "untouched for at least this many days (default: config stale_days, 180)")
	cmd.Flags().StringVar(&min, "min-size", "50MB", "only files at least this big")
	cmd.Flags().IntVarP(&n, "count", "n", 30, "how many files")
	return cmd
}

// scanSummary is a compact, model-friendly view of a scan.
func scanSummary(res *scan.Result, depth, top int) map[string]any {
	largest := res.LargestFiles
	if len(largest) > 15 {
		largest = largest[:15]
	}
	types := res.Types
	if len(types) > 10 {
		types = types[:10]
	}
	return map[string]any{
		"root": res.Root, "total_size": res.TotalSize, "files": res.Files, "dirs": res.Dirs,
		"tree": pruneNode(res.Tree, depth, top), "largest_files": largest, "top_types": types,
		"unreadable": res.Errors,
	}
}
