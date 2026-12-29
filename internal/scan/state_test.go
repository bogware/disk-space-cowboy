package scan

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// manyFolders builds root with n folders of two files each.
func manyFolders(t *testing.T, root string, n int) {
	t.Helper()
	for i := range n {
		write(t, filepath.Join(root, fmt.Sprintf("d%02d", i), "a.bin"), 1000+i, time.Time{})
		write(t, filepath.Join(root, fmt.Sprintf("d%02d", i), "sub", "b.bin"), 500, time.Time{})
	}
}

// sameTotals fails unless got matches a complete scan of the same tree.
func sameTotals(t *testing.T, got, want *Result) {
	t.Helper()
	if got.TotalSize != want.TotalSize || got.Files != want.Files || got.Dirs != want.Dirs {
		t.Fatalf("totals = %d bytes, %d files, %d dirs; want %d, %d, %d",
			got.TotalSize, got.Files, got.Dirs, want.TotalSize, want.Files, want.Dirs)
	}
	if len(got.LargestFiles) != len(want.LargestFiles) || got.LargestFiles[0] != want.LargestFiles[0] {
		t.Fatalf("largest = %v, want %v", got.LargestFiles, want.LargestFiles)
	}
	var gotN, wantN int64
	for _, ts := range got.Types {
		gotN += ts.Count
	}
	for _, ts := range want.Types {
		wantN += ts.Count
	}
	if gotN != wantN {
		t.Fatalf("type counts = %d, want %d", gotN, wantN)
	}
}

func TestLimitedScanResumesToTheSameResult(t *testing.T) {
	root := t.TempDir()
	manyFolders(t, root, 20)
	want, err := Run(context.Background(), Options{Root: root, Workers: 1})
	if err != nil {
		t.Fatal(err)
	}

	var saved *State
	save := func(st *State) error { saved = st; return nil }
	part, err := Run(context.Background(), Options{Root: root, Workers: 1, MaxFiles: 7, Save: save})
	if err != nil {
		t.Fatal(err)
	}
	if !part.Partial || part.Pending == 0 || part.Files >= want.Files {
		t.Fatalf("partial = %v, pending %d, files %d of %d", part.Partial, part.Pending, part.Files, want.Files)
	}
	if saved == nil || saved.Complete() || saved.Pending != part.Pending {
		t.Fatalf("saved = %+v", saved)
	}

	// Through the file format, as the cache stores it.
	var buf bytes.Buffer
	if err := saved.Write(&buf); err != nil {
		t.Fatal(err)
	}
	st, err := ReadState(&buf)
	if err != nil {
		t.Fatal(err)
	}
	saved = nil
	got, err := Run(context.Background(), Options{Root: root, Workers: 3, Resume: st, Save: save})
	if err != nil {
		t.Fatal(err)
	}
	if got.Partial || got.Sessions != 2 || !got.ScannedAt.Equal(part.ScannedAt) {
		t.Fatalf("resumed: partial %v, sessions %d, scanned at %v (first %v)", got.Partial, got.Sessions, got.ScannedAt, part.ScannedAt)
	}
	sameTotals(t, got, want)
	if saved == nil || !saved.Complete() {
		t.Fatalf("final save = %+v, want a complete record", saved)
	}
}

func TestCancelledScanSavesProgress(t *testing.T) {
	root := t.TempDir()
	manyFolders(t, root, 3)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var saved *State
	_, err := Run(ctx, Options{Root: root, Save: func(st *State) error { saved = st; return nil }})
	var stopped *StoppedError
	if !errors.As(err, &stopped) || !stopped.Saved || saved == nil || saved.Pending != 1 {
		t.Fatalf("err = %v, saved = %+v", err, saved)
	}
	got, err := Run(context.Background(), Options{Root: root, Resume: saved})
	if err != nil {
		t.Fatal(err)
	}
	want, _ := Run(context.Background(), Options{Root: root})
	sameTotals(t, got, want)
}

func TestReadStateRejectsGarbage(t *testing.T) {
	if _, err := ReadState(bytes.NewReader([]byte("nope"))); err == nil {
		t.Fatal("garbage accepted")
	}
	st := &State{Root: "x", tree: []byte{0xff, 0xff}}
	var buf bytes.Buffer
	if err := st.Write(&buf); err != nil {
		t.Fatal(err)
	}
	back, err := ReadState(&buf)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := back.Tree(); err == nil {
		t.Fatal("corrupt tree accepted")
	}
}

// age sets a folder's and its files' times to when.
func age(t *testing.T, dir string, when time.Time) {
	t.Helper()
	err := filepath.WalkDir(dir, func(p string, _ os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		return os.Chtimes(p, when, when)
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestRefreshReusesColdUnchangedFolders(t *testing.T) {
	root := t.TempDir()
	old := time.Now().Add(-200 * 24 * time.Hour) // stale, and cold
	write(t, filepath.Join(root, "cold", "deep", "a.bin"), 4000, old)
	write(t, filepath.Join(root, "cold2", "b.bin"), 3000, old)
	write(t, filepath.Join(root, "dirty", "c.bin"), 2000, old)
	write(t, filepath.Join(root, "warm", "d.bin"), 1000, time.Time{})
	for _, d := range []string{"cold", "cold2", "dirty"} {
		age(t, filepath.Join(root, d), old)
	}
	var record *State
	if _, err := Run(context.Background(), Options{Root: root, StaleMinSize: 1, Save: func(st *State) error { record = st; return nil }}); err != nil {
		t.Fatal(err)
	}
	if !record.Complete() {
		t.Fatal("no complete record")
	}

	// A file added deep in a cold folder leaves the folder's own time alone:
	// a refresh misses it (the price of not reading). One added directly in
	// cold2 changes cold2's time, so cold2 is read again; so is warm, which
	// had recent writes, and dirty, which dscowboy changed.
	write(t, filepath.Join(root, "cold", "deep", "missed.bin"), 700, old)
	age(t, filepath.Join(root, "cold", "deep"), old)
	write(t, filepath.Join(root, "cold2", "seen.bin"), 600, old)
	write(t, filepath.Join(root, "warm", "e.bin"), 500, time.Time{})
	if err := os.Remove(filepath.Join(root, "dirty", "c.bin")); err != nil {
		t.Fatal(err)
	}
	age(t, filepath.Join(root, "dirty"), old) // hide the change from its time

	got, err := Run(context.Background(), Options{Root: root, StaleMinSize: 1, Previous: record,
		Dirty: []string{filepath.Join(root, "dirty", "c.bin")}})
	if err != nil {
		t.Fatal(err)
	}
	if got.ReusedDirs != 2 || !got.Approx || got.RefreshedFrom.IsZero() {
		t.Fatalf("reused %d, approx %v, from %v; want cold and cold/deep reused", got.ReusedDirs, got.Approx, got.RefreshedFrom)
	}
	size := func(name string) int64 { return got.Find(filepath.Join(root, name)).Size }
	full, _ := Run(context.Background(), Options{Root: root})
	if size("cold") != full.Find(filepath.Join(root, "cold")).Size-sizeOf(t, filepath.Join(root, "cold", "deep", "missed.bin")) {
		t.Errorf("cold = %d: should be the record's size", size("cold"))
	}
	for _, d := range []string{"cold2", "warm", "dirty"} {
		if size(d) != full.Find(filepath.Join(root, d)).Size {
			t.Errorf("%s = %d, want %d (read again)", d, size(d), full.Find(filepath.Join(root, d)).Size)
		}
	}
	// The record's stale file inside the reused folder is carried over.
	found := false
	for _, f := range got.Stale {
		found = found || f.Path == filepath.Join(root, "cold", "deep", "a.bin")
	}
	if !found {
		t.Errorf("stale = %v, want cold/deep/a.bin from the record", got.Stale)
	}
}

func sizeOf(t *testing.T, path string) int64 {
	t.Helper()
	res, err := Run(context.Background(), Options{Root: filepath.Dir(path)})
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range res.LargestFiles {
		if f.Path == path {
			return f.Size
		}
	}
	t.Fatalf("%s not found", path)
	return 0
}

func TestGentleScanPacesAndSaysSo(t *testing.T) {
	root := t.TempDir()
	manyFolders(t, root, 3)
	res, err := Run(context.Background(), Options{Root: root, Workers: 1, DiskUse: 0.5})
	if err != nil {
		t.Fatal(err)
	}
	if res.Gentle != "1 reader, 50% of disk time" {
		t.Errorf("gentle = %q", res.Gentle)
	}
}

func TestRunWithResumesAndKeepsRecords(t *testing.T) {
	root := t.TempDir()
	manyFolders(t, root, 10)
	c := &Cache{Dir: t.TempDir(), TTL: time.Hour}
	opts := Options{Root: root, Workers: 1}

	// An older complete result is cached; a fresh scan that stops early
	// replaces it, so the next run continues instead of returning it.
	if _, _, err := RunWith(context.Background(), c, opts, How{}); err != nil {
		t.Fatal(err)
	}
	limited := opts
	limited.MaxFiles = 5
	part, _, err := RunWith(context.Background(), c, limited, How{Fresh: true})
	if err != nil || !part.Partial {
		t.Fatalf("first run: %v, partial %v", err, part != nil && part.Partial)
	}
	if c.Progress(opts) == nil {
		t.Fatal("no saved progress")
	}
	if _, ok := c.Get(opts); ok {
		t.Fatal("partial result was cached")
	}
	got, cached, err := RunWith(context.Background(), c, opts, How{})
	if err != nil || cached || got.Sessions != 2 || got.Partial {
		t.Fatalf("resume: err %v, cached %v, sessions %d", err, cached, got.Sessions)
	}
	if c.Progress(opts) != nil {
		t.Fatal("progress kept after the scan completed")
	}
	if rec, _ := c.Record(opts); rec == nil {
		t.Fatal("no record of the complete scan")
	}

	// A plan changes the disk: results go, the record stays, and the change
	// is noted for refreshes. A change without a path retires the record.
	if err := c.Clear(); err != nil {
		t.Fatal(err)
	}
	if _, ok := c.Get(opts); ok {
		t.Fatal("result survived Clear")
	}
	if err := c.Changed([]string{filepath.Join(root, "d01")}); err != nil {
		t.Fatal(err)
	}
	rec, dirty := c.Record(opts)
	if rec == nil || len(dirty) != 1 || dirty[0] != filepath.Join(root, "d01") {
		t.Fatalf("record %v, dirty %v", rec != nil, dirty)
	}
	refreshed, _, err := RunWith(context.Background(), c, opts, How{Refresh: true})
	if err != nil || refreshed.RefreshedFrom.IsZero() {
		t.Fatalf("refresh: %v, from %v", err, refreshed.RefreshedFrom)
	}
	if err := c.Changed([]string{""}); err != nil {
		t.Fatal(err)
	}
	if rec, _ := c.Record(opts); rec != nil {
		t.Fatal("record still used after an unpinned change")
	}
}

func TestCachedResultFreshFromItsEnd(t *testing.T) {
	r := &Result{Root: "x", ScannedAt: time.Now().Add(-2 * time.Hour), FinishedAt: time.Now().Add(-time.Minute)}
	if time.Since(r.Finished()) > 15*time.Minute {
		t.Fatal("a scan that just finished counts as old")
	}
}
