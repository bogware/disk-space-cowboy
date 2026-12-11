package volumes

import (
	"bufio"
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"time"
)

// Sample is one recorded usage measurement.
type Sample struct {
	Time       time.Time `json:"t"`
	Mountpoint string    `json:"mp"`
	Used       int64     `json:"used"`
	Total      int64     `json:"total"`
}

// Forecast estimates when a volume fills up from the usage trend.
type Forecast struct {
	BytesPerDay float64    `json:"bytes_per_day"`
	FullAt      *time.Time `json:"full_at,omitempty"`
	DaysLeft    *float64   `json:"days_left,omitempty"`
	Samples     int        `json:"samples"`
	SpanDays    float64    `json:"span_days"`
}

// History persists usage samples in a JSON-lines file.
type History struct {
	Path string
	// MinInterval avoids recording more than one sample per volume per interval.
	MinInterval time.Duration
	// Retention drops samples older than this when compacting.
	Retention time.Duration
}

// NewHistory returns a History stored under stateDir.
func NewHistory(stateDir string) *History {
	return &History{
		Path:        filepath.Join(stateDir, "volume-history.jsonl"),
		MinInterval: time.Hour,
		Retention:   180 * 24 * time.Hour,
	}
}

// Load reads all samples, skipping malformed lines.
func (h *History) Load() ([]Sample, error) {
	f, err := os.Open(h.Path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var out []Sample
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		var s Sample
		if json.Unmarshal(sc.Bytes(), &s) == nil {
			out = append(out, s)
		}
	}
	return out, sc.Err()
}

// Record appends samples for vols (rate limited) and compacts old data.
func (h *History) Record(vols []Volume, now time.Time) error {
	samples, err := h.Load()
	if err != nil {
		return err
	}
	last := map[string]time.Time{}
	for _, s := range samples {
		if s.Time.After(last[s.Mountpoint]) {
			last[s.Mountpoint] = s.Time
		}
	}
	changed := false
	for _, v := range vols {
		if now.Sub(last[v.Mountpoint]) < h.MinInterval {
			continue
		}
		samples = append(samples, Sample{Time: now, Mountpoint: v.Mountpoint, Used: v.Used, Total: v.Total})
		changed = true
	}
	if !changed {
		return nil
	}
	cut := now.Add(-h.Retention)
	kept := samples[:0]
	for _, s := range samples {
		if s.Time.After(cut) {
			kept = append(kept, s)
		}
	}
	if err := os.MkdirAll(filepath.Dir(h.Path), 0o700); err != nil {
		return err
	}
	tmp := h.Path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	w := bufio.NewWriter(f)
	enc := json.NewEncoder(w)
	for _, s := range kept {
		if err := enc.Encode(s); err != nil {
			f.Close()
			return err
		}
	}
	if err := w.Flush(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, h.Path)
}

// Annotate fills Forecast on each volume using samples from the last 30 days.
func Annotate(vols []Volume, samples []Sample, now time.Time) {
	for i := range vols {
		var pts []Sample
		for _, s := range samples {
			if s.Mountpoint == vols[i].Mountpoint && now.Sub(s.Time) <= 30*24*time.Hour {
				pts = append(pts, s)
			}
		}
		pts = append(pts, Sample{Time: now, Mountpoint: vols[i].Mountpoint, Used: vols[i].Used, Total: vols[i].Total})
		vols[i].Forecast = forecast(pts, vols[i].Free, now)
	}
}

// forecast fits a least-squares line to used-bytes over time. It needs at
// least 3 samples spanning a day to say anything.
func forecast(pts []Sample, free int64, now time.Time) *Forecast {
	if len(pts) < 3 {
		return nil
	}
	t0 := pts[0].Time
	span := now.Sub(t0).Hours() / 24
	if span < 1 {
		return nil
	}
	var sx, sy, sxx, sxy float64
	n := float64(len(pts))
	for _, p := range pts {
		x := p.Time.Sub(t0).Hours() / 24
		y := float64(p.Used)
		sx += x
		sy += y
		sxx += x * x
		sxy += x * y
	}
	den := n*sxx - sx*sx
	if den == 0 {
		return nil
	}
	slope := (n*sxy - sx*sy) / den // bytes per day
	f := &Forecast{BytesPerDay: slope, Samples: len(pts), SpanDays: span}
	if slope > 0 && free > 0 {
		days := float64(free) / slope
		if days < 10*365 && !math.IsInf(days, 0) {
			at := now.Add(time.Duration(days * 24 * float64(time.Hour)))
			f.FullAt = &at
			f.DaysLeft = &days
		}
	}
	return f
}
