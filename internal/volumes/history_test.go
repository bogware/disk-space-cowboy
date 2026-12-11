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
