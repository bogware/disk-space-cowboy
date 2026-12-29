package health

import (
	"fmt"
	"math"
)

// Reason is one thing that lowered a disk's score (Points > 0) or limits
// what the score can know (Points == 0).
type Reason struct {
	Points int    `json:"points"`
	Text   string `json:"text"`
}

// Space is how full one volume is and how fast it is filling.
type Space struct {
	Mountpoint string
	Used       int64
	Total      int64
	// DaysLeft is the forecast until full, when the volume is filling.
	DaysLeft *float64
}

// maxSpacePoints caps what a full disk can cost: running out of space is
// urgent, but not a sign the hardware is failing.
const maxSpacePoints = 45

// Rate scores d from 0 to 100 and grades it A to F from its hardware
// signals and from space, the volumes on it given in space. Each point
// taken off comes with a reason.
func Rate(d *Disk, space []Space) {
	score := 100
	var reasons []Reason
	take := func(p int, format string, args ...any) {
		score -= p
		reasons = append(reasons, Reason{Points: p, Text: fmt.Sprintf(format, args...)})
	}
	capAt := func(limit int, text string) {
		if score > limit {
			reasons = append(reasons, Reason{Points: score - limit, Text: text})
			score = limit
		}
	}

	if d.PendingSectors != nil && *d.PendingSectors > 0 {
		take(30, "%d sector(s) waiting to be reallocated: the surface is failing to read", *d.PendingSectors)
	}
	if d.ReallocatedSectors != nil && *d.ReallocatedSectors > 0 {
		p := 15
		if *d.ReallocatedSectors >= 100 {
			p = 30
		}
		take(p, "%d sector(s) already reallocated", *d.ReallocatedSectors)
	}
	if d.MediaErrors != nil && *d.MediaErrors > 0 {
		take(15, "%d uncorrected read/media error(s)", *d.MediaErrors)
	}
	if w := d.WearPercentUsed; w != nil {
		switch {
		case *w >= 90:
			take(40, "%d%% of its rated write endurance used", *w)
		case *w >= 75:
			take(20, "%d%% of its rated write endurance used", *w)
		case *w >= 50:
			take(5, "%d%% of its rated write endurance used", *w)
		}
	}
	if t := d.TemperatureC; t != nil {
		hot, veryHot := 70, 80 // SSDs and NVMe
		if d.Type == "hdd" {
			hot, veryHot = 50, 55
		}
		switch {
		case *t >= veryHot:
			take(20, "running very hot (%d°C)", *t)
		case *t >= hot:
			take(10, "running hot (%d°C)", *t)
		}
	}
	if h := d.PowerOnHours; h != nil && d.Type == "hdd" {
		years := float64(*h) / (24 * 365)
		switch {
		case years >= 6:
			take(10, "%.1f years powered on; spinning disks fail more often past 5", years)
		case years >= 4:
			take(5, "%.1f years powered on", years)
		}
	}

	spent := 0
	for _, s := range space {
		for _, r := range SpaceReasons(s) {
			p := min(r.Points, maxSpacePoints-spent)
			if p <= 0 {
				continue
			}
			spent += p
			take(p, "%s", r.Text)
		}
	}

	switch d.Status {
	case StatusFailing:
		capAt(10, "the drive reports it is failing")
	case StatusWarning:
		capAt(60, "the drive reports a warning")
	}
	if d.TemperatureC == nil && d.PowerOnHours == nil && d.ReallocatedSectors == nil && d.WearPercentUsed == nil {
		reasons = append(reasons, Reason{Text: "no SMART counters available, so wear and errors are not part of the score"})
	}
	d.Score = max(0, score)
	d.Grade = Grade(d.Score)
	d.Reasons = reasons
}

// SpaceReasons lists what a volume's fullness and fill rate cost.
func SpaceReasons(s Space) []Reason {
	if s.Total <= 0 {
		return nil
	}
	var out []Reason
	pct := float64(s.Used) / float64(s.Total) * 100
	switch {
	case pct >= 98:
		out = append(out, Reason{30, fmt.Sprintf("%s is %.0f%% full", s.Mountpoint, math.Floor(pct))})
	case pct >= 95:
		out = append(out, Reason{20, fmt.Sprintf("%s is %.0f%% full", s.Mountpoint, math.Floor(pct))})
	case pct >= 90:
		out = append(out, Reason{10, fmt.Sprintf("%s is %.0f%% full", s.Mountpoint, math.Floor(pct))})
	}
	if s.DaysLeft != nil {
		d := *s.DaysLeft
		switch {
		case d < 3:
			out = append(out, Reason{25, fmt.Sprintf("%s fills up in %s at its current rate", s.Mountpoint, days(d))})
		case d < 7:
			out = append(out, Reason{15, fmt.Sprintf("%s fills up in %s at its current rate", s.Mountpoint, days(d))})
		case d < 30:
			out = append(out, Reason{5, fmt.Sprintf("%s fills up in %s at its current rate", s.Mountpoint, days(d))})
		}
	}
	return out
}

func days(d float64) string {
	if d < 1 {
		return fmt.Sprintf("~%.0f hours", math.Max(1, d*24))
	}
	return fmt.Sprintf("~%.0f days", d)
}

// Grade turns a score into a letter.
func Grade(score int) string {
	switch {
	case score >= 90:
		return "A"
	case score >= 80:
		return "B"
	case score >= 65:
		return "C"
	case score >= 50:
		return "D"
	}
	return "F"
}
