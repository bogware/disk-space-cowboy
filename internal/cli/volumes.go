package cli

import (
	"context"
	"fmt"
	"time"

	"github.com/spf13/cobra"

	"github.com/bogware/disk-space-cowboy/internal/ui"
	"github.com/bogware/disk-space-cowboy/internal/volumes"
)

func loadVolumes(ctx context.Context, app *App) ([]volumes.Volume, error) {
	vols, err := volumes.List(ctx)
	if err != nil {
		return nil, err
	}
	h := volumes.NewHistory(app.StateDir)
	now := time.Now()
	samples, _ := h.Load()
	volumes.Annotate(vols, samples, now)
	_ = h.Record(vols, now)
	return vols, nil
}

func newVolumesCmd(app *App) *cobra.Command {
	return &cobra.Command{
		Use:     "volumes",
		Aliases: []string{"df", "drives"},
		Short:   "Show volumes, usage and fill-up forecast",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			vols, err := loadVolumes(cmd.Context(), app)
			if err != nil {
				return err
			}
			if app.JSON {
				return app.printJSON(vols)
			}
			renderVolumes(app, vols)
			return nil
		},
	}
}

func renderVolumes(app *App, vols []volumes.Volume) {
	t := &ui.Table{
		Headers:    []string{"VOLUME", "USED", "", "FREE", "SIZE", "TYPE", "OUTLOOK"},
		RightAlign: map[int]bool{1: true, 3: true, 4: true},
	}
	for _, v := range vols {
		st := ui.UsageColor(v.UsedRatio)
		t.Rows = append(t.Rows, []string{
			ui.Paint(ui.S.Path, v.Mountpoint),
			ui.Paint(st, ui.Percent(v.Used, v.Total)),
			ui.Paint(st, ui.Bar(v.UsedRatio, 20)),
			ui.Bytes(v.Free),
			ui.Bytes(v.Total),
			v.FSType,
			outlook(v),
		})
	}
	t.Render(app.Out)
	if app.Persona == ui.PersonaFull {
		for _, v := range vols {
			if v.UsedRatio >= 0.85 {
				app.say(fmt.Sprintf("%s: %s", v.Mountpoint, ui.Verdict(app.Persona, v.UsedRatio)))
			}
		}
	}
}

// stableBytesPerDay is the trend below which a volume counts as stable; a
// smaller slope is measurement noise and would print as "shrinking 0 B/day".
const stableBytesPerDay = 1 << 20

func outlook(v volumes.Volume) string {
	f := v.Forecast
	if v.Total > 0 && float64(v.Free)/float64(v.Total) < 0.01 {
		return ui.Paint(ui.S.Bad, "full")
	}
	if f == nil {
		return ui.Paint(ui.S.Muted, "gathering data")
	}
	full := ""
	if f.DaysLeft != nil {
		full = ui.FullIn(*f.DaysLeft)
		if f.OldRate && *f.DaysLeft < 90 {
			full += " at pre-cleanup rate"
		}
	}
	switch {
	case f.DaysLeft != nil && *f.DaysLeft < 14:
		return ui.Paint(ui.S.Bad, full)
	case f.DaysLeft != nil && *f.DaysLeft < 90:
		return ui.Paint(ui.S.Warn, full)
	case f.DaysLeft != nil:
		return full
	case f.BytesPerDay <= -stableBytesPerDay:
		return ui.Paint(ui.S.Good, fmt.Sprintf("shrinking %s/day", ui.Bytes(int64(-f.BytesPerDay))))
	default:
		return ui.Paint(ui.S.Good, "stable")
	}
}

func runOverview(ctx context.Context, app *App) error {
	vols, err := loadVolumes(ctx, app)
	if err != nil {
		return err
	}
	if app.JSON {
		return app.printJSON(map[string]any{"volumes": vols})
	}
	if g := ui.Greeting(app.Persona); g != "" {
		app.say(g)
		fmt.Fprintln(app.Out)
	}
	fmt.Fprintln(app.Out, ui.Paint(ui.S.Title, "Disk Space Cowboy")+ui.Paint(ui.S.Muted, " — save time by saving space"))
	fmt.Fprintln(app.Out)
	renderVolumes(app, vols)
	fmt.Fprintln(app.Out)
	fmt.Fprintln(app.Out, ui.Paint(ui.S.Header, "Where to start"))
	tips := [][2]string{
		{"dscowboy junk", "find caches, temp files and other reclaimable junk"},
		{"dscowboy junk --root ~/code", "also hunt node_modules, target/, build caches"},
		{"dscowboy dupes ~", "find duplicate files"},
		{"dscowboy scan ~", "see what's taking the space"},
		{"dscowboy health", "check disk health"},
		{"dscowboy chat", "talk it through with Doc Bytewell"},
	}
	for _, t := range tips {
		fmt.Fprintf(app.Out, "  %-30s %s\n", ui.Paint(ui.S.Accent, t[0]), ui.Paint(ui.S.Muted, t[1]))
	}
	if s := ui.Signoff(app.Persona); s != "" {
		fmt.Fprintln(app.Out)
		app.say(s)
	}
	return nil
}
