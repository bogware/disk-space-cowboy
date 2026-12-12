package cli

import (
	"fmt"
	"path/filepath"
	"time"

	"github.com/spf13/cobra"

	"github.com/bogware/disk-space-cowboy/internal/scan"
	"github.com/bogware/disk-space-cowboy/internal/ui"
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
folder you can ask what grew in any big folder inside it.`,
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
			d, wanted, err := app.growth(res, &f, age, min, n)
			if err != nil {
				return err
			}
			if app.JSON {
				if d == nil {
					return app.printJSON(map[string]any{"root": res.Root, "diff": nil, "message": noBaselineMsg(res.Root)})
				}
				return app.printJSON(d)
			}
			if cached {
				fmt.Fprintln(app.Out, ui.Paint(ui.S.Muted, fmt.Sprintf("(current sizes from a scan %s; --fresh to rescan)",
					agoText(time.Since(res.ScannedAt)))))
			}
			if d == nil {
				fmt.Fprintln(app.Out, noBaselineMsg(res.Root))
				return nil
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
				detail = "  (files and small folders directly inside)"
			case c.WasSmall:
				detail = fmt.Sprintf("  under %s → %s", ui.Bytes(scan.SnapshotMinSize), ui.Bytes(c.After))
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
