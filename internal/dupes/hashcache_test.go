package dupes

import (
	"bytes"
	"context"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestHashCacheReusesUnchangedFiles(t *testing.T) {
	root := t.TempDir()
	data := bytes.Repeat([]byte("moss"), 3*partialChunk) // bigger than the partial window
	old := time.Now().Add(-time.Hour)
	put(t, filepath.Join(root, "a", "disk.img"), data, old)
	put(t, filepath.Join(root, "b", "disk.img"), data, old)
	cachePath := filepath.Join(t.TempDir(), "hashes.json.gz")

	find := func() *Result {
		t.Helper()
		c := OpenHashCache(cachePath)
		res, err := Find(context.Background(), Options{Roots: []string{root}, Cache: c,
			SeekPenalty: func(string) (bool, bool) { return false, true }})
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	first := find()
	if len(first.Groups) != 1 || first.Reused != 0 {
		t.Fatalf("first run: %d groups, %d reused", len(first.Groups), first.Reused)
	}
	if n := OpenHashCache(cachePath).Len(); n != 4 { // 2 partial + 2 full hashes
		t.Fatalf("saved %d hashes, want 4", n)
	}
	second := find()
	if len(second.Groups) != 1 || second.Reused != 4 || second.Groups[0].Hash != first.Groups[0].Hash {
		t.Fatalf("second run: %d groups, %d reused", len(second.Groups), second.Reused)
	}

	// A file changed in the middle, with a new modification time, is read
	// again and no longer matches.
	changed := append([]byte(nil), data...)
	changed[len(changed)/2] ^= 0xff
	put(t, filepath.Join(root, "b", "disk.img"), changed, time.Now())
	third := find()
	if len(third.Groups) != 0 {
		t.Fatalf("changed file still reported as a duplicate: %+v", third.Groups)
	}
	if third.Reused != 2 { // only a's hashes are still valid
		t.Errorf("third run reused %d, want 2", third.Reused)
	}
}

func TestHashCacheDropsIdleEntries(t *testing.T) {
	path := filepath.Join(t.TempDir(), "hashes.json.gz")
	c := OpenHashCache(path)
	c.entries["f|x"] = cacheEntry{Size: 1, Hash: "h", Used: time.Now().Unix()}
	c.dirty = true
	if err := c.Save(); err != nil {
		t.Fatal(err)
	}
	if OpenHashCache(path).Len() != 1 {
		t.Fatal("entry not saved")
	}
	c.entries["f|old"] = cacheEntry{Size: 1, Hash: "h", Used: time.Now().Add(-365 * 24 * time.Hour).Unix()}
	c.dirty = true
	if err := c.Save(); err != nil {
		t.Fatal(err)
	}
	if OpenHashCache(path).Len() != 1 {
		t.Error("an entry idle for a year was kept")
	}
}

func TestSpinningVolumeReadsOneFileAtATime(t *testing.T) {
	var cands []candidate
	for i := 0; i < 40; i++ {
		cands = append(cands, candidate{path: string(rune('a' + i%26)), size: 1, vol: 0})
	}
	var cur, peak atomic.Int64
	var mu sync.Mutex
	key := func(c candidate) (string, error) {
		n := cur.Add(1)
		mu.Lock()
		if n > peak.Load() {
			peak.Store(n)
		}
		mu.Unlock()
		time.Sleep(time.Millisecond)
		cur.Add(-1)
		return "same", nil
	}
	var errs int64
	out := regroup(context.Background(), [][]candidate{cands}, 8, limits(1, spinningFullReaders), &Progress{}, &errs, key)
	if peak.Load() != 1 {
		t.Errorf("peak concurrent reads on a spinning volume = %d, want 1", peak.Load())
	}
	if len(out) != 1 || len(out[0].files) != 40 {
		t.Fatalf("regroup lost files: %+v", out)
	}

	// Files on other volumes are not limited.
	for i := range cands {
		cands[i].vol = -1
	}
	peak.Store(0)
	regroup(context.Background(), [][]candidate{cands}, 8, limits(1, spinningFullReaders), &Progress{}, &errs, key)
	if peak.Load() < 2 {
		t.Logf("unlimited peak = %d (timing dependent)", peak.Load())
	}
}

func TestFindReportsSpinningRoots(t *testing.T) {
	root := t.TempDir()
	res, err := Find(context.Background(), Options{Roots: []string{root},
		SeekPenalty: func(string) (bool, bool) { return true, true },
		VolumeKey:   func(string) string { return "E:" }})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Spinning) != 1 {
		t.Errorf("Spinning = %v", res.Spinning)
	}
}
