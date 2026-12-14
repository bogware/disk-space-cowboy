package cli

import (
	"context"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/bogware/disk-space-cowboy/internal/junk"
	"github.com/bogware/disk-space-cowboy/internal/plan"
	"github.com/bogware/disk-space-cowboy/internal/ui"
	"github.com/bogware/disk-space-cowboy/internal/vdisk"
)

// dockerDesktopRunning reports whether Docker Desktop is up; tests replace it.
var dockerDesktopRunning = vdisk.DockerDesktopRunning

// vdiskFinder lists the system's virtual disks; tests replace it.
var vdiskFinder = func(ctx context.Context) ([]vdisk.Disk, error) {
	c := junk.DefaultContext(ctx)
	if c.VDisks == nil {
		return nil, nil
	}
	return c.VDisks(ctx)
}

func (app *App) findVDisks(ctx context.Context) ([]vdisk.Disk, error) {
	sp := app.startSpinner(func() string { return "Looking for WSL and Docker Desktop disks…" })
	defer sp.Stop()
	return vdiskFinder(ctx)
}

func newVDisksCmd(app *App) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "vdisks",
		Short: "Find WSL and Docker Desktop virtual disks that can be shrunk (Windows)",
		Long: `WSL distributions and Docker Desktop keep their Linux files in .vhdx disk
images. These grow as the Linux side writes data but never shrink by
themselves, so after you delete files or prune Docker images the space is
still taken on Windows.

dscowboy vdisks lists the disk files and how to compact them. Compacting
needs WSL shut down and Administrator rights: run ` + "`dscowboy vdisks compact`" + `
from an Administrator terminal to let dscowboy do it after you approve.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if !vdisk.Supported {
				fmt.Fprintln(app.Out, "Virtual disk compaction is only needed on Windows. Docker Desktop on macOS gives space back by itself.")
				return nil
			}
			disks, err := app.findVDisks(cmd.Context())
			if err != nil {
				app.warnf("%v", err)
			}
			if app.JSON {
				if disks == nil {
					disks = []vdisk.Disk{}
				}
				return app.printJSON(map[string]any{"disks": disks, "elevated": vdisk.IsElevated()})
			}
			if len(disks) == 0 {
				fmt.Fprintln(app.Out, "No WSL or Docker Desktop virtual disks found.")
				return nil
			}
			renderVDisks(app, disks)
			fmt.Fprintln(app.Out)
			renderVDiskSteps(app, disks)
			return nil
		},
	}
	cmd.AddCommand(newVDisksCompactCmd(app))
	return cmd
}

func renderVDisks(app *App, disks []vdisk.Disk) {
	t := &ui.Table{Headers: []string{"FILE SIZE", "IN USE", "DISK", "STATE", "PATH"}, RightAlign: map[int]bool{0: true, 1: true}}
	for _, d := range disks {
		used := ui.Paint(ui.S.Muted, "?")
		if d.Used >= 0 {
			used = ui.Bytes(d.Used)
		}
		state := ui.Paint(ui.S.Muted, "stopped")
		if d.Running {
			state = ui.Paint(ui.S.Warn, "running")
		} else if vdisk.InUse(d.Path) {
			state = ui.Paint(ui.S.Warn, "in use")
		}
		t.Rows = append(t.Rows, []string{ui.Paint(ui.S.Size, ui.Bytes(d.Size)), used, ui.Sanitize(d.Name), state,
			ui.Paint(ui.S.Path, ui.Sanitize(d.Path))})
	}
	t.Render(app.Out)
	var known int64
	unknown := 0
	for _, d := range disks {
		if r := d.Reclaimable(); r > 0 {
			known += r
		} else if d.Used < 0 {
			unknown++
		}
	}
	switch {
	case known > 0 && unknown > 0:
		fmt.Fprintf(app.Out, "\nAbout %s reclaimable, plus whatever the %d disk(s) with unknown usage hold.\n", ui.Bytes(known), unknown)
	case known > 0:
		fmt.Fprintf(app.Out, "\nAbout %s reclaimable.\n", ui.Bytes(known))
	default:
		fmt.Fprintln(app.Out, ui.Paint(ui.S.Muted, "\nIN USE is measured only for running WSL distributions; compacting shows what the rest give back."))
	}
}

func renderVDiskSteps(app *App, disks []vdisk.Disk) {
	fmt.Fprintln(app.Out, ui.Paint(ui.S.Header, "To compact them yourself"))
	n := 0
	for _, s := range vdisk.Steps(disks) {
		if strings.HasPrefix(s, "    ") {
			fmt.Fprintln(app.Out, ui.Paint(ui.S.Accent, "  "+strings.ReplaceAll(s, "\n", "\n  ")))
			continue
		}
		n++
		fmt.Fprintf(app.Out, "%d. %s\n", n, s)
	}
	fmt.Fprintln(app.Out, ui.Paint(ui.S.Muted, "\nOr open a terminal as Administrator and run `dscowboy vdisks compact`: it does steps 2-3 after you approve."))
	for _, d := range disks {
		if d.Kind == "docker" && dockerDesktopRunning() {
			fmt.Fprintln(app.Out, ui.Paint(ui.S.Warn, "Docker Desktop is running. Closing its window only hides it: quit it from the tray icon or with `docker desktop stop` (vdisks compact offers to do this)."))
			break
		}
	}
}

func newVDisksCompactCmd(app *App) *cobra.Command {
	var dryRun bool
	cmd := &cobra.Command{
		Use:   "compact [name or path...]",
		Short: "Shut down WSL and compact its virtual disks (Administrator, asks first)",
		Long: `Builds a plan that shuts down WSL and compacts each virtual disk with
diskpart, shows it, and runs what you approve. Nothing inside the disks
changes; compacting only gives Windows back the blocks the Linux side has
already freed.

Run it from an Administrator terminal. Quit Docker Desktop first, or its
disks stay in use. Without arguments it compacts every disk dscowboy finds;
name disks (as listed by ` + "`dscowboy vdisks`" + `) or paths to pick some.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			if !vdisk.Supported {
				return &ExitError{Code: ExitUsage, Err: fmt.Errorf("virtual disk compaction is only supported on Windows")}
			}
			disks, err := app.findVDisks(cmd.Context())
			if err != nil {
				app.warnf("%v", err)
			}
			if len(args) > 0 {
				var picked []vdisk.Disk
				for _, a := range args {
					n := len(picked)
					for _, d := range disks {
						if strings.EqualFold(a, d.Name) || strings.EqualFold(a, d.Path) {
							picked = append(picked, d)
						}
					}
					if len(picked) == n {
						return &ExitError{Code: ExitUsage, Err: fmt.Errorf("no virtual disk named %q (see `dscowboy vdisks`)", a)}
					}
				}
				disks = picked
			}
			if len(disks) == 0 {
				fmt.Fprintln(app.Out, "No WSL or Docker Desktop virtual disks found.")
				return nil
			}
			if !vdisk.IsElevated() {
				renderVDisks(app, disks)
				fmt.Fprintln(app.Out)
				renderVDiskSteps(app, disks)
				return &ExitError{Code: ExitFailure, Err: fmt.Errorf("compacting needs Administrator rights: open a terminal as Administrator and run this again, or follow the steps above")}
			}
			return app.reviewAndApply(compactPlan(disks, dockerDesktopRunning()), dryRun)
		},
	}
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "show and save the plan without running it")
	return cmd
}

// compactPlan stops what holds the disks open, then compacts each one.
func compactPlan(disks []vdisk.Disk, dockerRunning bool) *plan.Plan {
	p := plan.New("Compact WSL and Docker Desktop virtual disks", "vdisks")
	docker := false
	for _, d := range disks {
		docker = docker || d.Kind == "docker"
	}
	if docker && dockerRunning {
		p.AddCommand(junk.CmdDockerDesktopStop, 0,
			"Docker Desktop is running (closing its window only hides it) and holds its disks open; this quits it", "containers")
		p.Notes = append(p.Notes, "Docker Desktop is stopped for this; start it again when compacting is done.")
	}
	p.AddCommand(junk.CmdWSLShutdown, 0, "WSL must be stopped first; this closes every running distribution", "containers")
	for _, d := range disks {
		reason := fmt.Sprintf("%s: file is %s, Linux side usage unknown", d.Name, ui.Bytes(d.Size))
		size := int64(0)
		if r := d.Reclaimable(); r > 0 {
			size = r
			reason = fmt.Sprintf("%s: file is %s, Linux side uses %s", d.Name, ui.Bytes(d.Size), ui.Bytes(d.Used))
		}
		p.AddCompact(d.Path, size, reason)
	}
	p.Notes = append(p.Notes,
		"Compacting can take several minutes per disk. Nothing inside the disks changes; WSL starts again next time you use it.",
		"If `wsl --shutdown` does not finish, WSL itself is stuck (this can happen after Docker Desktop quits uncleanly): restart Windows and run this again.")
	return p
}
