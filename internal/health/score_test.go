package health

import (
	"strings"
	"testing"
)

func ptr[T any](v T) *T { return &v }

func TestRateHealthyDisk(t *testing.T) {
	d := Disk{Type: "ssd", Status: StatusOK, TemperatureC: ptr(40), WearPercentUsed: ptr(10), PowerOnHours: ptr(int64(5000))}
	Rate(&d, []Space{{Mountpoint: "C:", Used: 50, Total: 100}})
	if d.Score != 100 || d.Grade != "A" || len(d.Reasons) != 0 {
		t.Fatalf("score %d grade %s reasons %v", d.Score, d.Grade, d.Reasons)
	}
}

// E: on Dec 29: 98% full, filling in ~2.5 days, no SMART counters.
func TestRateFullDiskWithoutCounters(t *testing.T) {
	d := Disk{Type: "hdd", Status: StatusOK}
	Rate(&d, []Space{{Mountpoint: "E:", Used: 98, Total: 100, DaysLeft: ptr(2.5)}})
	// Space alone costs at most 45 points: urgent (D), not failing hardware (F).
	if d.Score != 100-maxSpacePoints || d.Grade != "D" {
		t.Fatalf("score %d grade %s", d.Score, d.Grade)
	}
	text := ""
	for _, r := range d.Reasons {
		text += r.Text + "\n"
	}
	for _, want := range []string{"E: is 98% full", "E: fills up in ~2 days", "no SMART counters"} {
		if !strings.Contains(text, want) {
			t.Errorf("reasons missing %q:\n%s", want, text)
		}
	}
}

func TestRateFailingDriveIsCapped(t *testing.T) {
	d := Disk{Type: "hdd", Status: StatusFailing, PendingSectors: ptr(int64(8)), PowerOnHours: ptr(int64(60000))}
	Rate(&d, nil)
	if d.Score != 10 || d.Grade != "F" {
		t.Fatalf("score %d grade %s", d.Score, d.Grade)
	}
	var sum int
	for _, r := range d.Reasons {
		sum += r.Points
	}
	if 100-sum != d.Score {
		t.Errorf("reasons add up to %d off, score is %d", sum, d.Score)
	}
}

func TestPartOf(t *testing.T) {
	for _, c := range []struct {
		dev, disk string
		want      bool
	}{{"sda1", "sda", true}, {"sda", "sda", true}, {"sdab1", "sda", false}, {"nvme0n1p2", "nvme0n1", true}, {"nvme0n10", "nvme0n1", false}, {"nvme0n1", "nvme0n1", true}} {
		if got := partOf(c.dev, c.disk); got != c.want {
			t.Errorf("partOf(%s, %s) = %v", c.dev, c.disk, got)
		}
	}
}
