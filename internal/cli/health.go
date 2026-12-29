package cli

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/bogware/disk-space-cowboy/internal/health"
	"github.com/bogware/disk-space-cowboy/internal/ui"
)

func newHealthCmd(app *App) *cobra.Command {
	var explain bool
	cmd := &cobra.Command{
		Use:   "health",
		Short: "Rate each disk's health (SMART, wear, temperature, space)",
		Long: `Rate each physical disk from 0 to 100 (A to F) with the reasons: SMART status,
reallocated and pending sectors, read errors, wear, temperature and age, and how
full its volumes are and how fast they are filling. Space alone costs at most
45 points: a full disk needs attention, but is not failing.

dscowboy doctor turns the findings into fixes.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			sp := app.startSpinner(func() string { return "Taking your disks' pulse…" })
			c, err := app.examine(cmd.Context())
			sp.Stop()
			if err != nil {
				return err
			}
			rep := c.Health
			if app.JSON {
				return app.printJSON(c)
			}
			t := &ui.Table{Headers: []string{"DISK", "VOLUMES", "TYPE", "SIZE", "SCORE", "STATUS", "TEMP", "WEAR", "POWER-ON"},
				RightAlign: map[int]bool{3: true, 4: true, 6: true, 7: true, 8: true}}
			for _, d := range rep.Disks {
				name := d.Model
				if name == "" {
					name = d.Device
				}
				var st string
				switch d.Status {
				case health.StatusOK:
					st = ui.Paint(ui.S.Good, "ok")
				case health.StatusWarning:
					st = ui.Paint(ui.S.Warn, "warning")
				case health.StatusFailing:
					st = ui.Paint(ui.S.Bad, "FAILING")
				default:
					st = ui.Paint(ui.S.Muted, "unknown")
				}
				t.Rows = append(t.Rows, []string{name, strings.Join(d.Volumes, " "), d.Type, ui.Bytes(d.Size),
					fmt.Sprintf("%d %s", d.Score, gradeStyle(d.Grade)), st,
					optInt(d.TemperatureC, "°C"), optInt(d.WearPercentUsed, "%"), optHours(d.PowerOnHours)})
			}
			t.Render(app.Out)
			fmt.Fprintln(app.Out)
			renderReasons(app, c)
			if len(rep.Disks) > 0 {
				fmt.Fprintln(app.Out, ui.Paint(ui.S.Muted, "source: "+rep.Disks[0].Source))
			}
			for _, a := range rep.Advice {
				fmt.Fprintf(app.Out, "%s %s\n", ui.Paint(ui.S.Warn, "tip:"), a)
			}
			if explain {
				return app.explain(cmd.Context(), "disk health report with scores", redactSerials(rep))
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&explain, "explain", false, "ask the AI to explain the results (serial numbers are never sent)")
	return cmd
}

func redactSerials(rep *health.Report) *health.Report {
	cp := *rep
	cp.Disks = append([]health.Disk(nil), rep.Disks...)
	for i := range cp.Disks {
		cp.Disks[i].Serial = ""
	}
	return &cp
}

func optInt(v *int, unit string) string {
	if v == nil {
		return ui.Paint(ui.S.Muted, "—")
	}
	return strconv.Itoa(*v) + unit
}

func optHours(v *int64) string {
	if v == nil {
		return ui.Paint(ui.S.Muted, "—")
	}
	if *v >= 24*365 {
		return fmt.Sprintf("%.1fy", float64(*v)/(24*365))
	}
	return fmt.Sprintf("%dh", *v)
}

// renderReasons lists why each disk lost points, and notes on what the
// score can't see.
func renderReasons(app *App, c *checkup) {
	// A note every disk shares is printed once, at the end.
	count := map[string]int{}
	for _, d := range c.Health.Disks {
		for _, n := range d.Notes {
			count[n]++
		}
	}
	var shared []string
	for _, d := range c.Health.Disks {
		var lines []string
		for _, r := range d.Reasons {
			if r.Points > 0 {
				lines = append(lines, fmt.Sprintf("%4d  %s", -r.Points, r.Text))
			}
		}
		for _, n := range d.Notes {
			if len(c.Health.Disks) > 1 && count[n] == len(c.Health.Disks) {
				if !slices.Contains(shared, n) {
					shared = append(shared, n)
				}
				continue
			}
			lines = append(lines, "      "+n)
		}
		if len(lines) == 0 {
			continue
		}
		fmt.Fprintf(app.Out, "%s %s\n", gradeStyle(d.Grade), diskName(d))
		for _, l := range lines {
			fmt.Fprintln(app.Out, ui.Paint(ui.S.Muted, "  "+l))
		}
	}
	for _, v := range c.Other {
		for _, r := range v.Reasons {
			fmt.Fprintf(app.Out, "%s %s\n", ui.Paint(ui.S.Warn, "!"), r.Text)
		}
	}
	for _, n := range shared {
		fmt.Fprintln(app.Out, ui.Paint(ui.S.Muted, "All disks: "+n+"."))
	}
}
