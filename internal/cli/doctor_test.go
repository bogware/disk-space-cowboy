package cli

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bogware/disk-space-cowboy/internal/config"
	"github.com/bogware/disk-space-cowboy/internal/health"
	"github.com/bogware/disk-space-cowboy/internal/junk"
	"github.com/bogware/disk-space-cowboy/internal/plan"
	"github.com/bogware/disk-space-cowboy/internal/volumes"
)

func ptrTo[T any](v T) *T { return &v }

func TestDoctorPrescribes(t *testing.T) {
	dir := t.TempDir()
	app := &App{Cfg: &config.Config{}, StateDir: filepath.Join(dir, "state"), CacheDir: filepath.Join(dir, "cache"), Out: &bytes.Buffer{}}
	full := filepath.Join(dir, "full")   // 97% full, filling in 6 days
	roomy := filepath.Join(dir, "roomy") // half empty, steady
	const gb = int64(1) << 30
	c := &checkup{
		Health: &health.Report{Disks: []health.Disk{
			{Model: "Old Disk", Type: "hdd", Status: health.StatusFailing, PendingSectors: ptrTo(int64(4)), Volumes: []string{roomy}},
			{Model: "Big Disk", Type: "hdd", Status: health.StatusOK, Volumes: []string{full}},
		}},
		Volumes: []volumes.Volume{
			{Mountpoint: full, Used: 970 * gb, Total: 1000 * gb, Free: 30 * gb, Forecast: &volumes.Forecast{DaysLeft: ptrTo(6.0)}},
			{Mountpoint: roomy, Used: 500 * gb, Total: 1000 * gb, Free: 500 * gb},
		},
	}
	for i := range c.Health.Disks {
		health.Rate(&c.Health.Disks[i], nil)
	}
	rep := &junk.Report{Findings: []junk.Finding{
		{Name: "Rust target/", Path: filepath.Join(full, "p", "target"), Kind: plan.KindDelete, Size: 50 * gb, Safety: junk.Safe},
		{Name: "Model cache", Path: filepath.Join(full, "hf"), Kind: plan.KindClear, Size: 20 * gb, Safety: junk.Review},
		{Name: "WSL disk", Path: filepath.Join(full, "ext4.vhdx"), Size: 40 * gb, Advice: "dscowboy vdisks compact"},
		{Name: "Tiny thing", Path: filepath.Join(full, "tiny"), Size: 1 << 20, Advice: "do something"},
		{Name: "npm cache", Path: filepath.Join(roomy, "npm"), Kind: plan.KindClear, Size: 5 * gb, Safety: junk.Safe},
	}}

	dx := app.diagnose(c, rep)
	var titles []string
	for _, p := range dx.Prescriptions {
		titles = append(titles, p.Severity+": "+p.Title)
	}
	all := strings.Join(titles, "\n")
	if !strings.HasPrefix(titles[0], "urgent: Back up Old Disk") {
		t.Errorf("a failing disk must come first:\n%s", all)
	}
	for _, want := range []string{"urgent: Free 50.0 GB on " + full, "Review 20.0 GB more on " + full, "Reclaim 40.0 GB from WSL disk"} {
		if !strings.Contains(all, want) {
			t.Errorf("missing %q in:\n%s", want, all)
		}
	}
	if strings.Contains(all, "Tiny thing") || strings.Contains(all, "npm cache") || strings.Contains(all, roomy+" with safe") {
		t.Errorf("prescribed what doesn't matter:\n%s", all)
	}
	if len(dx.planned) != 1 || dx.planned[0].Name != "Rust target/" {
		t.Errorf("planned = %+v, want only the safe cleanup on the full volume", dx.planned)
	}
}

func TestUnderPressure(t *testing.T) {
	const gb = int64(1) << 30
	for _, c := range []struct {
		v    volumes.Volume
		want bool
	}{
		{volumes.Volume{Used: 92 * gb, Total: 100 * gb, Free: 8 * gb}, true},
		{volumes.Volume{Used: 3350 * gb, Total: 3640 * gb, Free: 290 * gb}, false}, // big, 92%, steady
		{volumes.Volume{Used: 3500 * gb, Total: 3640 * gb, Free: 140 * gb}, true},  // 96%
		{volumes.Volume{Used: 50 * gb, Total: 100 * gb, Free: 50 * gb, Forecast: &volumes.Forecast{DaysLeft: ptrTo(20.0)}}, true},
	} {
		if got := underPressure(c.v); got != c.want {
			t.Errorf("underPressure(%d of %d GB) = %v", c.v.Used/gb, c.v.Total/gb, got)
		}
	}
}
