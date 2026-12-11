package cli

import (
	"fmt"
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
		Short: "Check physical disk health (SMART)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			sp := app.startSpinner(func() string { return "Taking your disks' pulse…" })
			rep, err := health.Check(cmd.Context())
			sp.Stop()
			if err != nil && rep == nil {
				return err
			}
			if app.JSON {
				return app.printJSON(rep)
			}
			t := &ui.Table{Headers: []string{"DISK", "TYPE", "SIZE", "STATUS", "TEMP", "WEAR", "POWER-ON", "NOTES"},
				RightAlign: map[int]bool{2: true, 4: true, 5: true, 6: true}}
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
				t.Rows = append(t.Rows, []string{name, d.Type, ui.Bytes(d.Size), st,
					optInt(d.TemperatureC, "°C"), optInt(d.WearPercentUsed, "%"), optHours(d.PowerOnHours),
					ui.Paint(ui.S.Muted, strings.Join(d.Notes, "; "))})
			}
			t.Render(app.Out)
			if len(rep.Disks) > 0 {
				fmt.Fprintln(app.Out, ui.Paint(ui.S.Muted, "source: "+rep.Disks[0].Source))
			}
			for _, a := range rep.Advice {
				fmt.Fprintf(app.Out, "%s %s\n", ui.Paint(ui.S.Warn, "tip:"), a)
			}
			if explain {
				return app.explain(cmd.Context(), "disk health report", redactSerials(rep))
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
