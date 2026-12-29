package cli

import (
	"context"
	"fmt"
	"path/filepath"
	"time"

	"github.com/spf13/cobra"

	"github.com/bogware/disk-space-cowboy/internal/scan"
	"github.com/bogware/disk-space-cowboy/internal/ui"
	"github.com/bogware/disk-space-cowboy/internal/volumes"
)

func newGrewCmd(app *App) *cobra.Command {
	var (
		f      scanFlags
		since  string
		minStr string
		n      int
	)
	cmd := &cobra.Command{
		Use:   "grew [path]",
		Short: "Show what grew (or shrank) since an earlier scan",
		Long: `Compare a folder with an earlier scan of it and show where space went.

Every scan dscowboy runs (scan, top, types, stale, grew, and the AI's scans)
saves a small record of folder sizes. grew compares the current state with
the previous record, or with the one from --since ago.

Records are kept for 90 days: all of them from the last two days, then one
per day. A scan of a parent folder counts too, so after scanning your home
folder you can ask what grew in any big folder inside it.

With no earlier scan yet, grew shows what it can now: how the whole volume's
usage changed in its history, and where the files written in the last week
(or --since, up to 30 days) are.`,
		Example: `  dscowboy grew ~             # since the previous scan of your home folder
  dscowboy grew ~ --since 7d  # since a week ago
  dscowboy scan ~ --diff      # the folder tree plus a short summary of changes`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			age, err := ui.ParseAge(since)
			if err != nil {
				return &ExitError{Code: ExitUsage, Err: fmt.Errorf("--since: %w", err)}
			}
			var min int64
			if minStr != "" {
				if min, err = ui.ParseBytes(minStr); err != nil {
					return &ExitError{Code: ExitUsage, Err: fmt.Errorf("--min: %w", err)}
				}
			}
			res, cached, err := app.runScan(cmd.Context(), argOr(args, "."), &f, 0, 0)
			if err != nil {
				return err
			}
			if res.Partial {
				// Folders not read yet would show up as everything shrinking.
				fmt.Fprintln(app.Out, "The scan stopped before it finished, so there is nothing to compare yet.")
				for _, n := range scanNotes(res) {
					fmt.Fprintln(app.Out, n)
				}
				return nil
			}
			d, wanted, err := app.growth(res, &f, age, min, n)
			if err != nil {
				return err
			}
			if d == nil {
				return app.growthWithoutBaseline(cmd.Context(), res, cached, &f, argOr(args, "."), age, min, n)
			}
			if app.JSON {
				return app.printJSON(d)
			}
			if cached {
				fmt.Fprintln(app.Out, ui.Paint(ui.S.Muted, fmt.Sprintf("(current sizes from a scan %s; --fresh to rescan)",
					agoText(time.Since(res.ScannedAt)))))
			}
			renderDiff(app, d, n, wanted)
			if f.explain {
				return app.explain(cmd.Context(), "what changed in "+d.Root+" since "+d.Since.Format(time.RFC1123), d)
			}
			return nil
		},
	}
	f.register(cmd)
	cmd.Flags().StringVar(&since, "since", "", "compare with the newest scan at least this old, e.g. 24h, 7d, 2w (default: the previous scan)")
	cmd.Flags().StringVar(&minStr, "min", "", "hide changes smaller than this, e.g. 100MB (default: 1% of the total change, at least 1 MB)")
	cmd.Flags().IntVarP(&n, "top", "n", 15, "changes to show each way")
	return cmd
}

// growth compares res with an earlier snapshot. age > 0 asks for one at
// least that old. It returns nil when there is nothing to compare with, and
// a note when the snapshot used is newer than asked for.
func (app *App) growth(res *scan.Result, f *scanFlags, age time.Duration, min int64, n int) (*scan.Diff, string, error) {
	opts := app.scanOptions(res.Root, f)
	cutoff := res.ScannedAt
	if age > 0 {
		cutoff = time.Now().Add(-age)
	}
	base, err := app.Snapshots().Baseline(opts, res.Root, res.ScannedAt, cutoff)
	if err != nil || base == nil {
		return nil, "", err
	}
	note := ""
	if age > 0 && base.Time.After(cutoff) {
		note = fmt.Sprintf("No scan that old; the oldest on record is from %s.", agoText(time.Since(base.Time)))
	}
	return scan.Compare(base, scan.FromResult(res), min, n), note, nil
}

// volumeTrend is how a whole volume's usage changed, from its history.
type volumeTrend struct {
	Volume string    `json:"volume"`
	Since  time.Time `json:"since"`
	Before int64     `json:"before_used"`
	Now    int64     `json:"now_used"`
}

// growthWithoutBaseline answers grew when there is no earlier scan: the
// volume's usage history, and where recently written files are.
func (app *App) growthWithoutBaseline(ctx context.Context, res *scan.Result, cached bool, f *scanFlags, path string,
	age time.Duration, min int64, n int) error {
	if res.RecentFiles == nil {
		// Cached by a version that did not track recent writes.
		f.fresh = true
		var err error
		if res, cached, err = app.runScan(ctx, path, f, 0, 0); err != nil {
			return err
		}
	}
	if age <= 0 {
		age = 7 * 24 * time.Hour
	}
	window, tracked := scan.RecentWindow(age)
	rec := scan.Recent(res, window, min, n)
	vt := app.volumeTrend(ctx, res.Root, age)
	if app.JSON {
		return app.printJSON(map[string]any{"root": res.Root, "diff": nil, "message": noBaselineMsg(res.Root),
			"recent": rec, "volume": vt})
	}
	if cached {
		fmt.Fprintln(app.Out, ui.Paint(ui.S.Muted, fmt.Sprintf("(current sizes from a scan %s; --fresh to rescan)",
			agoText(time.Since(res.ScannedAt)))))
	}
	fmt.Fprintln(app.Out, noBaselineMsg(res.Root))
	if vt != nil {
		fmt.Fprintf(app.Out, "\n%s %s used %s → %s now: %s %s\n", ui.Paint(ui.S.Header, vt.Volume),
			ui.Bytes(vt.Before), ui.Paint(ui.S.Muted, "on "+vt.Since.Local().Format("Jan 2")), ui.Bytes(vt.Now),
			signed(vt.Now-vt.Before, true), ui.Paint(ui.S.Muted, "on the whole volume"))
	}
	if rec != nil {
		renderRecent(app, rec, window, tracked, n)
	}
	return nil
}

// volumeTrend compares a volume's usage now with its history: the newest
// sample at least age old, or failing that the oldest one.
func (app *App) volumeTrend(ctx context.Context, root string, age time.Duration) *volumeTrend {
	vols, err := volumes.List(ctx)
	if err != nil {
		return nil
	}
	v := volumes.ForPath(vols, root)
	if v == nil {
		return nil
	}
	samples, _ := volumes.NewHistory(app.StateDir).Load()
	cut := time.Now().Add(-age)
	var best *volumes.Sample
	for i := range samples {
		s := &samples[i]
		if s.Mountpoint != v.Mountpoint || time.Since(s.Time) < time.Hour {
			continue
		}
		sOld, bestOld := !s.Time.After(cut), best != nil && !best.Time.After(cut)
		switch {
		case best == nil,
			sOld && (!bestOld || s.Time.After(best.Time)),
			!sOld && !bestOld && s.Time.Before(best.Time):
			best = s
		}
	}
	if best == nil {
		return nil
	}
	return &volumeTrend{Volume: v.Mountpoint, Since: best.Time, Before: best.Used, Now: v.Used}
}

// renderRecent prints where files written in the window are.
func renderRecent(app *App, d *scan.Diff, window int, tracked bool, n int) {
	span := ui.Age(scan.RecentWindows[window])
	fmt.Fprintf(app.Out, "\n%s %s\n", ui.Paint(ui.S.Header, "Written in the last "+span),
		ui.Paint(ui.S.Muted, fmt.Sprintf("%s of the %s in %s", ui.Bytes(d.Delta), ui.Bytes(d.After), ui.Sanitize(d.Root))))
	if !tracked {
		fmt.Fprintln(app.Out, ui.Paint(ui.S.Muted, "(scans track writes for up to "+span+")"))
	}
	if len(d.Grew) == 0 {
		fmt.Fprintf(app.Out, "  No folder holds %s or more of it.\n", ui.Bytes(d.Min))
		return
	}
	shown := d.Grew
	if n > 0 && len(shown) > n {
		shown = shown[:n]
	}
	for _, c := range shown {
		detail := fmt.Sprintf("  (folder now %s)", ui.Bytes(c.After))
		if c.Rest {
			detail = "  (files and small folders directly inside)"
		}
		fmt.Fprintf(app.Out, "  %10s  %s%s\n", ui.Paint(ui.S.Size, ui.Bytes(c.Delta)),
			ui.Paint(ui.S.Path, ui.Sanitize(relTo(d.Root, c.Path))), ui.Paint(ui.S.Muted, detail))
	}
	if len(d.Grew) > len(shown) {
		fmt.Fprintln(app.Out, ui.Paint(ui.S.Muted, fmt.Sprintf("  … %d more", len(d.Grew)-len(shown))))
	}
	fmt.Fprintln(app.Out, ui.Paint(ui.S.Muted, "A file rewritten in place counts in full, so this is recent activity rather than exact growth."))
}

func noBaselineMsg(root string) string {
	return fmt.Sprintf("No earlier scan of %s to compare with yet. This one is saved now; run `dscowboy grew` again later to see what changed.",
		ui.Sanitize(root))
}

// renderDiff prints a growth report; n caps the rows each way.
func renderDiff(app *App, d *scan.Diff, n int, note string) {
	ago := agoText(d.Now.Sub(d.Since))
	fmt.Fprintf(app.Out, "%s %s %s\n", ui.Paint(ui.S.Header, "Changes in"), ui.Paint(ui.S.Path, ui.Sanitize(d.Root)),
		ui.Paint(ui.S.Muted, fmt.Sprintf("since %s (%s)", ago, d.Since.Local().Format("Jan 2 15:04"))))
	if note != "" {
		fmt.Fprintln(app.Out, ui.Paint(ui.S.Muted, note))
	}
	fmt.Fprintf(app.Out, "  %s → %s   %s net   %s\n", ui.Bytes(d.Before), ui.Bytes(d.After), signed(d.Delta, true),
		ui.Paint(ui.S.Muted, fmt.Sprintf("(%s grew, %s shrank)", ui.Bytes(d.Grown), ui.Bytes(d.Shrunk))))
	if len(d.Grew) == 0 && len(d.Shrank) == 0 {
		fmt.Fprintf(app.Out, "  No folder changed by %s or more.\n", ui.Bytes(d.Min))
		return
	}
	section := func(title string, list []scan.Change) {
		if len(list) == 0 {
			return
		}
		fmt.Fprintf(app.Out, "\n%s\n", ui.Paint(ui.S.Header, title))
		shown := list
		if n > 0 && len(shown) > n {
			shown = shown[:n]
		}
		for _, c := range shown {
			tag, detail := "    ", ""
			switch {
			case c.New:
				tag = "new "
			case c.Gone:
				tag = "gone"
			case c.Rest:
				detail = fmt.Sprintf("  (files and small folders directly inside; folder %s → %s)", ui.Bytes(c.Before), ui.Bytes(c.After))
			case c.WasSmall:
				detail = fmt.Sprintf("  now %s (new, or under %s before)", ui.Bytes(c.After), ui.Bytes(scan.SnapshotMinSize))
			case c.NowSmall:
				detail = fmt.Sprintf("  %s → under %s", ui.Bytes(c.Before), ui.Bytes(scan.SnapshotMinSize))
			default:
				detail = fmt.Sprintf("  %s → %s", ui.Bytes(c.Before), ui.Bytes(c.After))
			}
			fmt.Fprintf(app.Out, "  %s  %s  %s%s\n", signed(c.Delta, false), ui.Paint(ui.S.Muted, tag),
				ui.Paint(ui.S.Path, ui.Sanitize(relTo(d.Root, c.Path))), ui.Paint(ui.S.Muted, detail))
		}
		if len(list) > len(shown) {
			fmt.Fprintln(app.Out, ui.Paint(ui.S.Muted, fmt.Sprintf("  … %d more", len(list)-len(shown))))
		}
	}
	section("Grew", d.Grew)
	section("Shrank", d.Shrank)
	fmt.Fprintln(app.Out, ui.Paint(ui.S.Muted, fmt.Sprintf("\nChanges under %s are not listed.", ui.Bytes(d.Min))))
	if d.Unreadable {
		fmt.Fprintln(app.Out, ui.Paint(ui.S.Muted, "Some items could not be read in one of the scans, so part of a change may only be a difference in access."))
	}
}

// signed formats a byte change with its sign, padded for columns unless bare.
func signed(n int64, bare bool) string {
	s := "+" + ui.Bytes(n)
	st := ui.S.Bad
	if n < 0 {
		s, st = "-"+ui.Bytes(-n), ui.S.Good
	}
	if !bare {
		s = fmt.Sprintf("%10s", s)
	}
	return ui.Paint(st, s)
}

// relTo shows path relative to root, or "." for root itself.
func relTo(root, path string) string {
	rel, err := filepath.Rel(root, path)
	if err != nil {
		return path
	}
	return rel
}

// agoText describes how long ago something happened.
func agoText(d time.Duration) string {
	switch {
	case d < time.Minute:
		return "moments ago"
	case d < 2*time.Minute:
		return "a minute ago"
	case d < 2*time.Hour:
		return fmt.Sprintf("%d minutes ago", int(d.Minutes()))
	}
	return ui.Age(d) + " ago"
}
