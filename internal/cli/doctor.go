package cli

import (
	"context"
	"fmt"
	"runtime"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/bogware/disk-space-cowboy/internal/health"
	"github.com/bogware/disk-space-cowboy/internal/junk"
	"github.com/bogware/disk-space-cowboy/internal/plan"
	"github.com/bogware/disk-space-cowboy/internal/scan"
	"github.com/bogware/disk-space-cowboy/internal/ui"
	"github.com/bogware/disk-space-cowboy/internal/volumes"
)

// checkup is health with every disk rated, plus volumes that no rated disk
// holds (network shares, or disks the OS doesn't map), rated on space alone.
type checkup struct {
	Health  *health.Report   `json:"health"`
	Volumes []volumes.Volume `json:"volumes"`
	Other   []volumeRating   `json:"other_volumes,omitempty"`
}

type volumeRating struct {
	Mountpoint string          `json:"mountpoint"`
	Reasons    []health.Reason `json:"reasons"`
}

// examine checks disk health and rates each disk, counting how full and
// how fast filling its volumes are.
func (app *App) examine(ctx context.Context) (*checkup, error) {
	rep, err := health.Check(ctx)
	if err != nil && rep == nil {
		return nil, err
	}
	vols, verr := loadVolumes(ctx, app)
	if verr != nil {
		vols = nil
	}
	c := &checkup{Health: rep, Volumes: vols}
	mapped := map[string]bool{}
	for i := range rep.Disks {
		d := &rep.Disks[i]
		var space []health.Space
		for _, name := range d.Volumes {
			if v := findVolume(vols, name); v != nil {
				space = append(space, spaceOf(*v))
				mapped[volumeKey(v.Mountpoint)] = true
			}
		}
		health.Rate(d, space)
	}
	for _, v := range vols {
		if mapped[volumeKey(v.Mountpoint)] {
			continue
		}
		if rs := health.SpaceReasons(spaceOf(v)); len(rs) > 0 {
			c.Other = append(c.Other, volumeRating{Mountpoint: v.Mountpoint, Reasons: rs})
		}
	}
	return c, nil
}

func spaceOf(v volumes.Volume) health.Space {
	s := health.Space{Mountpoint: v.Mountpoint, Used: v.Used, Total: v.Total}
	if v.Forecast != nil {
		s.DaysLeft = v.Forecast.DaysLeft
	}
	return s
}

func volumeKey(mp string) string {
	mp = strings.TrimRight(mp, `\/`)
	if mp == "" {
		mp = "/"
	}
	if runtime.GOOS == "windows" {
		return strings.ToUpper(mp)
	}
	return mp
}

func findVolume(vols []volumes.Volume, name string) *volumes.Volume {
	for i := range vols {
		if volumeKey(vols[i].Mountpoint) == volumeKey(name) {
			return &vols[i]
		}
	}
	return nil
}

// volumeRoot is the folder a scan of the volume starts at.
func volumeRoot(mp string) string {
	if runtime.GOOS == "windows" && len(mp) == 2 && mp[1] == ':' {
		return mp + `\`
	}
	return mp
}

// underPressure reports whether a volume needs space freed soon: nearly
// full (a big volume at 92% with hundreds of GB free and steady is fine),
// or filling up within a month.
func underPressure(v volumes.Volume) bool {
	if v.Total <= 0 {
		return false
	}
	pct := float64(v.Used) / float64(v.Total)
	if pct >= 0.95 || (pct >= 0.9 && v.Free < 100<<30) {
		return true
	}
	return v.Forecast != nil && v.Forecast.DaysLeft != nil && *v.Forecast.DaysLeft < 30
}

// worthIt reports whether freeing n bytes matters on v: 1 GB, or 2% of
// what is free, whichever is more.
func worthIt(n int64, v volumes.Volume) bool {
	return n >= max(1<<30, v.Free/50)
}

// prescription is one thing doctor recommends.
type prescription struct {
	// Severity is "urgent", "soon" or "tip".
	Severity string `json:"severity"`
	Title    string `json:"title"`
	Why      string `json:"why,omitempty"`
	// Command is what to run; Admin when it needs an Administrator (root)
	// terminal. InPlan marks what `doctor --plan` puts in its plan.
	Command string `json:"command,omitempty"`
	Admin   bool   `json:"admin,omitempty"`
	InPlan  bool   `json:"in_plan,omitempty"`
	Frees   int64  `json:"frees,omitempty"`
}

type diagnosis struct {
	*checkup
	Prescriptions []prescription `json:"prescriptions"`
	planned       []junk.Finding
}

func severityRank(s string) int {
	switch s {
	case "urgent":
		return 0
	case "soon":
		return 1
	}
	return 2
}

// diagnose turns a checkup and a junk report into prescriptions. Only
// cleanups rated safe, on volumes that need space, go in the plan;
// everything else is a command to review or run yourself.
func (app *App) diagnose(c *checkup, rep *junk.Report) *diagnosis {
	dx := &diagnosis{checkup: c}
	add := func(p prescription) { dx.Prescriptions = append(dx.Prescriptions, p) }

	smartctl := c.Health.SmartctlAvailable
	for _, d := range c.Health.Disks {
		name := diskName(d)
		where := ""
		if len(d.Volumes) > 0 {
			where = " (" + strings.Join(d.Volumes, ", ") + ")"
		}
		var hw []string
		for _, r := range d.Reasons {
			if r.Points > 0 && !isSpaceReason(r, d.Volumes) {
				hw = append(hw, r.Text)
			}
		}
		switch {
		case d.Status == health.StatusFailing || (d.PendingSectors != nil && *d.PendingSectors > 0):
			add(prescription{Severity: "urgent", Title: "Back up " + name + where + " now",
				Why: strings.Join(hw, "; ") + ". Copy anything you can't lose to another disk before it gets worse."})
		case d.Status == health.StatusWarning || len(hw) > 0:
			p := prescription{Severity: "soon", Title: "Keep an eye on " + name + where, Why: strings.Join(hw, "; ")}
			if (d.MediaErrors != nil && *d.MediaErrors > 0) || (d.ReallocatedSectors != nil && *d.ReallocatedSectors > 0) {
				p.Title = "Back up " + name + where + " and check its file system"
				if runtime.GOOS == "windows" && len(d.Volumes) > 0 {
					p.Command, p.Admin = "chkdsk "+d.Volumes[0]+" /scan", true // online, read-only
				}
			}
			add(p)
		}
	}
	if !smartctl && runtime.GOOS == "windows" {
		limited := false
		for _, d := range c.Health.Disks {
			limited = limited || (d.TemperatureC == nil && d.PowerOnHours == nil)
		}
		if limited {
			add(prescription{Severity: "tip", Title: "See wear, temperature and error counts for every disk",
				Why:     "Without them the health score covers space only.",
				Command: "winget install smartmontools.smartmontools (then run dscowboy health as Administrator)"})
		}
	}

	var pressured []volumes.Volume
	for _, v := range c.Volumes {
		if underPressure(v) {
			pressured = append(pressured, v)
		}
	}
	sort.Slice(pressured, func(i, j int) bool { return pressured[i].Free < pressured[j].Free })
	for _, v := range pressured {
		root := volumeRoot(v.Mountpoint)
		state := fmt.Sprintf("%s has %s free", v.Mountpoint, ui.Bytes(v.Free))
		if v.Forecast != nil && v.Forecast.DaysLeft != nil {
			state += ", " + ui.FullIn(*v.Forecast.DaysLeft)
		}
		sev := "soon"
		if float64(v.Used)/float64(v.Total) >= 0.95 || (v.Forecast != nil && v.Forecast.DaysLeft != nil && *v.Forecast.DaysLeft < 7) {
			sev = "urgent"
		}
		on := junk.Under(rep.Findings, []string{root})
		var safe, review int64
		for _, f := range on {
			switch {
			case f.Advice != "":
				if worthIt(f.Size, v) {
					// The advice says itself when it needs an Administrator.
					add(prescription{Severity: sev, Title: fmt.Sprintf("Reclaim %s from %s", ui.Bytes(f.Size), f.Name),
						Why: state + ".", Command: f.Advice, Frees: f.Size})
				}
			case f.Safety == junk.Safe && f.Actionable():
				safe += f.Size
				dx.planned = append(dx.planned, f)
			case f.Actionable():
				review += f.Size
			}
		}
		if safe > 0 {
			add(prescription{Severity: sev, Title: fmt.Sprintf("Free %s on %s with safe cleanups", ui.Bytes(safe), v.Mountpoint),
				Why: state + ". Caches, temp files and build output that are rebuilt on demand.", InPlan: true, Frees: safe})
		}
		if review > 0 {
			add(prescription{Severity: "soon", Title: fmt.Sprintf("Review %s more on %s", ui.Bytes(review), v.Mountpoint),
				Why:     "Package caches, models and build output of projects in use: safe to delete, costly to get back.",
				Command: "dscowboy clean --all --under " + root, Frees: review})
		}
		if g := app.biggestGrowth(root); g != nil && g.delta >= max(10<<30, v.Free/10) {
			add(prescription{Severity: "soon", Title: fmt.Sprintf("Look at %s: %s since %s", g.path, signedBytes(g.delta), g.since.Local().Format("Jan 2")),
				Why: "The biggest growth on " + v.Mountpoint + "; whether it can go is your call.", Command: "dscowboy grew " + root})
		} else if safe == 0 && review == 0 {
			add(prescription{Severity: sev, Title: "Find what is filling " + v.Mountpoint, Why: state + ".",
				Command: "dscowboy scan " + root + " (then dscowboy grew " + root + " in a few days)"})
		}
	}
	for _, f := range rep.Protected {
		if f.Size >= 1<<30 && f.Detector != "" {
			add(prescription{Severity: "tip", Title: fmt.Sprintf("%s has %s idle", f.Name, ui.Bytes(f.Size)),
				Why:     "Protected, so cleanups leave it alone; clear the idle part once if you don't need it.",
				Command: "dscowboy clean " + f.Detector, Frees: f.Size})
		}
	}
	sort.SliceStable(dx.Prescriptions, func(i, j int) bool {
		return severityRank(dx.Prescriptions[i].Severity) < severityRank(dx.Prescriptions[j].Severity)
	})
	return dx
}

// isSpaceReason reports whether r is about a volume of the disk filling up.
func isSpaceReason(r health.Reason, vols []string) bool {
	for _, v := range vols {
		if strings.HasPrefix(r.Text, v+" ") {
			return true
		}
	}
	return false
}

type growth struct {
	path  string
	delta int64
	since time.Time
}

// biggestGrowth finds the folder that grew most in the last ~week of saved
// scans of root, without scanning.
func (app *App) biggestGrowth(root string) *growth {
	snaps := app.ScanCache().Snapshots
	opts := app.scanOptions(root, &scanFlags{})
	now := time.Now()
	cur, err := snaps.Baseline(opts, root, now, now)
	if err != nil || cur == nil {
		return nil
	}
	base, err := snaps.Baseline(opts, root, cur.Time, cur.Time.Add(-7*24*time.Hour))
	if err != nil || base == nil || !base.Time.Before(cur.Time) {
		return nil
	}
	d := scan.Compare(base, cur, 1<<30, 1)
	if len(d.Grew) == 0 {
		return nil
	}
	return &growth{path: d.Grew[0].Path, delta: d.Grew[0].Delta, since: base.Time}
}

func signedBytes(n int64) string {
	if n < 0 {
		return "-" + ui.Bytes(-n)
	}
	return "+" + ui.Bytes(n)
}

func diskName(d health.Disk) string {
	if d.Model != "" {
		return d.Model
	}
	return d.Device
}

// doctorReport examines and diagnoses without any output, for Doc. Serial
// numbers are left out.
func (app *App) doctorReport(ctx context.Context) (*diagnosis, error) {
	c, err := app.examine(ctx)
	if err != nil {
		return nil, err
	}
	for i := range c.Health.Disks {
		c.Health.Disks[i].Serial = ""
	}
	opts, err := app.junkOptions(junkRun{})
	if err != nil {
		return nil, err
	}
	rep, err := junk.Run(ctx, opts, nil)
	if err != nil {
		return nil, err
	}
	return app.diagnose(c, rep), nil
}

func newDoctorCmd(app *App) *cobra.Command {
	var (
		roots  []string
		makeRx bool
		dryRun bool
	)
	cmd := &cobra.Command{
		Use:   "doctor",
		Short: "Examine your disks and prescribe fixes (safe ones as a plan you approve)",
		Long: `Examine every disk: its health score, how full each volume is and how fast it
is filling, and the junk on it. Then prescribe fixes, most urgent first.

Nothing runs on its own. --plan puts the safe cleanups on volumes that need
space into one plan, shown for your approval like dscowboy clean. Everything
else is a command to review or run yourself; steps that need an Administrator
terminal (checking a file system, compacting a virtual disk) say so.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			sp := app.startSpinner(func() string { return "Examining your disks…" })
			c, err := app.examine(cmd.Context())
			sp.Stop()
			if err != nil {
				return err
			}
			rep, err := app.runJunk(cmd.Context(), junkRun{roots: roots})
			if err != nil {
				return err
			}
			dx := app.diagnose(c, rep)
			if makeRx {
				return app.doctorPlan(dx, dryRun)
			}
			if app.JSON {
				return app.printJSON(dx)
			}
			renderCheckup(app, c)
			renderPrescriptions(app, dx)
			return nil
		},
	}
	cmd.Flags().StringSliceVar(&roots, "root", nil, "also look for build output in these project folders")
	cmd.Flags().BoolVar(&makeRx, "plan", false, "put the safe cleanups into one plan for your approval")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "with --plan: show and save the plan without running it")
	return cmd
}

func (app *App) doctorPlan(dx *diagnosis, dryRun bool) error {
	if len(dx.planned) == 0 {
		if !app.JSON {
			fmt.Fprintln(app.Out, "No volume needs space freed by safe cleanups right now; run dscowboy doctor for the full picture.")
		}
		return nil
	}
	p := plan.New("Doctor's prescription: safe cleanups on full volumes", "doctor")
	for _, e := range junk.AddToPlan(p, app.Guard(), dx.planned, false) {
		app.warnf("%v", e)
	}
	return app.reviewAndApply(p, dryRun)
}

func gradeStyle(g string) string {
	switch g {
	case "A", "B":
		return ui.Paint(ui.S.Good, g)
	case "C":
		return ui.Paint(ui.S.Warn, g)
	}
	return ui.Paint(ui.S.Bad, g)
}

// renderCheckup prints each disk's score with the reasons behind it.
func renderCheckup(app *App, c *checkup) {
	fmt.Fprintln(app.Out, ui.Paint(ui.S.Header, "Checkup"))
	// A note every disk shares is printed once, at the end.
	count := map[string]int{}
	for _, d := range c.Health.Disks {
		for _, r := range d.Reasons {
			if r.Points == 0 {
				count[r.Text]++
			}
		}
	}
	var shared []string
	for _, d := range c.Health.Disks {
		where := ""
		if len(d.Volumes) > 0 {
			where = " " + ui.Paint(ui.S.Muted, strings.Join(d.Volumes, ", "))
		}
		fmt.Fprintf(app.Out, "  %s %3d  %s%s\n", gradeStyle(d.Grade), d.Score, diskName(d), where)
		for _, r := range d.Reasons {
			if r.Points == 0 && len(c.Health.Disks) > 1 && count[r.Text] == len(c.Health.Disks) {
				if !slices.Contains(shared, r.Text) {
					shared = append(shared, r.Text)
				}
				continue
			}
			pts := "    "
			if r.Points > 0 {
				pts = fmt.Sprintf("%4d", -r.Points)
			}
			fmt.Fprintf(app.Out, "        %s  %s\n", ui.Paint(ui.S.Muted, pts), ui.Paint(ui.S.Muted, r.Text))
		}
	}
	for _, v := range c.Other {
		var texts []string
		for _, r := range v.Reasons {
			texts = append(texts, r.Text)
		}
		fmt.Fprintf(app.Out, "  %s  %s\n", ui.Paint(ui.S.Warn, "!"), strings.Join(texts, "; "))
	}
	for _, n := range shared {
		fmt.Fprintln(app.Out, ui.Paint(ui.S.Muted, "  All disks: "+n+"."))
	}
}

func renderPrescriptions(app *App, dx *diagnosis) {
	fmt.Fprintln(app.Out)
	if len(dx.Prescriptions) == 0 {
		fmt.Fprintln(app.Out, ui.Paint(ui.S.Good, "Clean bill of health: nothing needs doing."))
		return
	}
	fmt.Fprintln(app.Out, ui.Paint(ui.S.Header, "Prescriptions"))
	planned := false
	for i, p := range dx.Prescriptions {
		tag := ui.Paint(ui.S.Muted, "tip   ")
		switch p.Severity {
		case "urgent":
			tag = ui.Paint(ui.S.Bad, "urgent")
		case "soon":
			tag = ui.Paint(ui.S.Warn, "soon  ")
		}
		mark := " "
		if p.InPlan {
			mark, planned = ui.Paint(ui.S.Good, "+"), true
		}
		fmt.Fprintf(app.Out, "%3d. %s %s %s\n", i+1, tag, mark, p.Title)
		if p.Why != "" {
			fmt.Fprintf(app.Out, "              %s\n", ui.Paint(ui.S.Muted, p.Why))
		}
		if p.Command != "" {
			admin := ""
			if p.Admin {
				admin = ui.Paint(ui.S.Muted, " (as Administrator)")
			}
			fmt.Fprintf(app.Out, "              %s%s\n", ui.Paint(ui.S.Accent, p.Command), admin)
		}
	}
	if planned {
		fmt.Fprintf(app.Out, "\n%s builds one plan with the items marked +; you review it before anything runs.\n",
			ui.Paint(ui.S.Accent, "dscowboy doctor --plan"))
	}
}
