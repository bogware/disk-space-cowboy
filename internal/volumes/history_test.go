package volumes

import (
	"testing"
	"time"
)

func TestForecastNeedsHistory(t *testing.T) {
	now := time.Now()
	vols := []Volume{{Mountpoint: "/", Used: 50, Total: 100, Free: 50}}
	Annotate(vols, nil, now)
	if vols[0].Forecast != nil {
		t.Error("forecast without history")
	}
	// Plenty of samples, but all within a few hours: still too little.
	var recent []Sample
	for i := 1; i <= 5; i++ {
		recent = append(recent, Sample{Time: now.Add(-time.Duration(i) * time.Hour), Mountpoint: "/", Used: 50, Total: 100})
	}
	Annotate(vols, recent, now)
	if vols[0].Forecast != nil {
		t.Error("forecast from under a day of data")
	}
}

func TestForecastGrowing(t *testing.T) {
	now := time.Now()
	const gb = int64(1) << 30
	// 1 GB/day growth over 10 days; 20 GB free now.
	var samples []Sample
	for d := 10; d >= 1; d-- {
		samples = append(samples, Sample{Time: now.Add(-time.Duration(d) * 24 * time.Hour), Mountpoint: "C:", Used: (80 - int64(d)) * gb, Total: 100 * gb})
	}
	samples = append(samples, Sample{Time: now, Mountpoint: "D:", Used: 1, Total: 2}) // other volume ignored
	vols := []Volume{{Mountpoint: "C:", Used: 80 * gb, Total: 100 * gb, Free: 20 * gb}}
	Annotate(vols, samples, now)
	f := vols[0].Forecast
	if f == nil || f.DaysLeft == nil {
		t.Fatalf("forecast = %+v", f)
	}
	if rate := f.BytesPerDay / float64(gb); rate < 0.99 || rate > 1.01 {
		t.Errorf("rate = %.3f GB/day", rate)
	}
	if *f.DaysLeft < 19.5 || *f.DaysLeft > 20.5 {
		t.Errorf("days left = %.2f", *f.DaysLeft)
	}
}

func TestForecastShrinking(t *testing.T) {
	now := time.Now()
	var samples []Sample
	for d := 5; d >= 1; d-- {
		samples = append(samples, Sample{Time: now.Add(-time.Duration(d) * 24 * time.Hour), Mountpoint: "/", Used: 100 + int64(d)*10, Total: 1000})
	}
	vols := []Volume{{Mountpoint: "/", Used: 100, Total: 1000, Free: 900}}
	Annotate(vols, samples, now)
	if f := vols[0].Forecast; f == nil || f.BytesPerDay >= 0 || f.DaysLeft != nil {
		t.Errorf("forecast = %+v", f)
	}
}

func TestHistoryRecordAndLoad(t *testing.T) {
	h := NewHistory(t.TempDir())
	now := time.Now()
	vols := []Volume{{Mountpoint: "/", Used: 10, Total: 100}}
	if err := h.Record(vols, now); err != nil {
		t.Fatal(err)
	}
	// A second sample inside the minimum interval is skipped.
	if err := h.Record(vols, now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := h.Record(vols, now.Add(2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	got, err := h.Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Errorf("samples = %d, want 2", len(got))
	}
}

// A sample recorded minutes ago is replaced by the current reading, so a
// second run within the hour gives the same forecast as the first.
func TestForecastStableAcrossRepeatedRuns(t *testing.T) {
	const gb = int64(1) << 30
	now := time.Now()
	var samples []Sample
	for d := 6; d >= 1; d-- {
		samples = append(samples, Sample{Time: now.Add(-time.Duration(d) * 24 * time.Hour), Mountpoint: "C:", Used: (70 - int64(d)) * gb, Total: 100 * gb})
	}
	vol := func(used int64) []Volume {
		return []Volume{{Mountpoint: "C:", Used: used, Total: 100 * gb, Free: 100*gb - used}}
	}
	first := vol(70 * gb)
	Annotate(first, samples, now)
	// The first run recorded its reading; the second comes a minute later.
	samples = append(samples, Sample{Time: now, Mountpoint: "C:", Used: 70 * gb, Total: 100 * gb})
	second := vol(70 * gb)
	Annotate(second, samples, now.Add(time.Minute))
	a, b := first[0].Forecast, second[0].Forecast
	if a == nil || b == nil || a.DaysLeft == nil || b.DaysLeft == nil {
		t.Fatalf("forecasts = %+v, %+v", a, b)
	}
	if diff := *a.DaysLeft - *b.DaysLeft; diff > 0.01 || diff < -0.01 {
		t.Errorf("days left moved from %.2f to %.2f between runs a minute apart", *a.DaysLeft, *b.DaysLeft)
	}
	if a.Samples != b.Samples {
		t.Errorf("samples %d then %d", a.Samples, b.Samples)
	}
}

// After a cleanup frees a lot of space, the trend restarts from it: the
// rate is how fast the volume refills, not an average across the cleanup.
func TestForecastRestartsAfterCleanup(t *testing.T) {
	const gb = int64(1) << 30
	now := time.Now()
	day := 24 * time.Hour
	samples := []Sample{
		{Time: now.Add(-11 * day), Mountpoint: "C:", Used: 579 * gb, Total: 580 * gb},
		{Time: now.Add(-10 * day), Mountpoint: "C:", Used: 560 * gb, Total: 580 * gb},
		{Time: now.Add(-9 * day), Mountpoint: "C:", Used: 580 * gb, Total: 580 * gb},
		{Time: now.Add(-8 * day), Mountpoint: "C:", Used: 404 * gb, Total: 580 * gb}, // cleanup
	}
	vols := []Volume{{Mountpoint: "C:", Used: 568 * gb, Total: 580 * gb, Free: 12 * gb}}
	Annotate(vols, samples, now)
	f := vols[0].Forecast
	if f == nil || f.DaysLeft == nil {
		t.Fatalf("forecast = %+v", f)
	}
	// 164 GB in 8 days = 20.5 GB/day; 12 GB free lasts under a day.
	if rate := f.BytesPerDay / float64(gb); rate < 20 || rate > 21 {
		t.Errorf("rate = %.1f GB/day, want ~20.5", rate)
	}
	if *f.DaysLeft >= 1 {
		t.Errorf("days left = %.2f, want under 1", *f.DaysLeft)
	}
	if f.Samples != 2 || !f.Since.Equal(samples[3].Time) {
		t.Errorf("trend from %v over %d samples, want the cleanup sample and now", f.Since, f.Samples)
	}
}

// Ordinary ups and downs smaller than the cleanup threshold keep the history.
func TestForecastKeepsSmallDips(t *testing.T) {
	const gb = int64(1) << 30
	now := time.Now()
	var samples []Sample
	for d := 10; d >= 1; d-- {
		used := (80 - int64(d)) * gb
		if d%2 == 0 {
			used -= gb / 2 // a temp folder emptied now and then
		}
		samples = append(samples, Sample{Time: now.Add(-time.Duration(d) * 24 * time.Hour), Mountpoint: "/", Used: used, Total: 100 * gb})
	}
	vols := []Volume{{Mountpoint: "/", Used: 80 * gb, Total: 100 * gb, Free: 20 * gb}}
	Annotate(vols, samples, now)
	if f := vols[0].Forecast; f == nil || f.Samples != 11 {
		t.Errorf("forecast = %+v, want all 11 samples", f)
	}
}

// Right after a cleanup there is too little new data; the forecast uses how
// fast the volume filled before it, and says so.
func TestForecastUsesOldRateRightAfterCleanup(t *testing.T) {
	const gb = int64(1) << 30
	now := time.Now()
	day := 24 * time.Hour
	samples := []Sample{
		{Time: now.Add(-8 * day), Mountpoint: "C:", Used: 404 * gb, Total: 580 * gb},
		{Time: now.Add(-3 * time.Hour), Mountpoint: "C:", Used: 568 * gb, Total: 580 * gb},
		{Time: now.Add(-2 * time.Hour), Mountpoint: "C:", Used: 490 * gb, Total: 580 * gb}, // cleanup
	}
	vols := []Volume{{Mountpoint: "C:", Used: 491 * gb, Total: 580 * gb, Free: 89 * gb}}
	Annotate(vols, samples, now)
	f := vols[0].Forecast
	if f == nil || f.DaysLeft == nil || !f.OldRate {
		t.Fatalf("forecast = %+v", f)
	}
	// ~20.5 GB/day before the cleanup; 89 GB free now: about 4 days.
	if *f.DaysLeft < 4 || *f.DaysLeft > 5 {
		t.Errorf("days left = %.2f", *f.DaysLeft)
	}
}

// A volume being emptied in big steps still reads as shrinking.
func TestForecastShrinkingInSteps(t *testing.T) {
	const gb = int64(1) << 30
	now := time.Now()
	day := 24 * time.Hour
	samples := []Sample{
		{Time: now.Add(-6 * day), Mountpoint: "D:", Used: 470 * gb, Total: 930 * gb},
		{Time: now.Add(-3 * day), Mountpoint: "D:", Used: 360 * gb, Total: 930 * gb},
		{Time: now.Add(-2 * time.Hour), Mountpoint: "D:", Used: 257 * gb, Total: 930 * gb},
	}
	vols := []Volume{{Mountpoint: "D:", Used: 257 * gb, Total: 930 * gb, Free: 673 * gb}}
	Annotate(vols, samples, now)
	if f := vols[0].Forecast; f == nil || f.BytesPerDay >= 0 || f.DaysLeft != nil || f.OldRate {
		t.Errorf("forecast = %+v", f)
	}
}
