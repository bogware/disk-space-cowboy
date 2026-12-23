package scan

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func write(t *testing.T, path string, size int, mod time.Time) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, make([]byte, size), 0o644); err != nil {
		t.Fatal(err)
	}
	if !mod.IsZero() {
		if err := os.Chtimes(path, mod, mod); err != nil {
			t.Fatal(err)
		}
	}
}

func TestRunSummarizesTree(t *testing.T) {
	root := t.TempDir()
	old := time.Now().Add(-400 * 24 * time.Hour)
	write(t, filepath.Join(root, "a", "big.mp4"), 3000, time.Time{})
	write(t, filepath.Join(root, "a", "b", "small.txt"), 10, time.Time{})
	write(t, filepath.Join(root, "c", "old.iso"), 2000, old)
	write(t, filepath.Join(root, "top.log"), 5, time.Time{})
	write(t, filepath.Join(root, "skipme", "x.bin"), 9999, time.Time{})

	res, err := Run(context.Background(), Options{
		Root: root, Exclude: []string{"skipme"}, StaleMinSize: 1000, Workers: 2,
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.TotalSize != 5015 {
		t.Fatalf("TotalSize = %d, want 5015", res.TotalSize)
	}
	if res.Files != 4 {
		t.Fatalf("Files = %d, want 4", res.Files)
	}
	if got := res.Tree.Children[0].Name; got != "a" {
		t.Fatalf("largest child = %q, want a", got)
	}
	if n := res.Find(filepath.Join(root, "a", "b")); n == nil || n.Size != 10 {
		t.Fatalf("Find(a/b) = %+v", n)
	}
	if res.LargestFiles[0].Size != 3000 {
		t.Fatalf("largest file = %+v", res.LargestFiles[0])
	}
	if len(res.Stale) != 1 || filepath.Base(res.Stale[0].Path) != "old.iso" {
		t.Fatalf("stale = %+v", res.Stale)
	}
	var video bool
	for _, ty := range res.Types {
		if ty.Ext == ".mp4" && ty.Category == "video" && ty.Size == 3000 {
			video = true
		}
	}
	if !video {
		t.Fatalf("types missing .mp4: %+v", res.Types)
	}
}

func TestTopFilesBounded(t *testing.T) {
	root := t.TempDir()
	for i := 1; i <= 30; i++ {
		write(t, filepath.Join(root, "d", string(rune('a'+i%26))+string(rune('a'+i/26)), "f"), i*10, time.Time{})
	}
	res, err := Run(context.Background(), Options{Root: root, TopFiles: 5})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.LargestFiles) != 5 || res.LargestFiles[0].Size != 300 || res.LargestFiles[4].Size != 260 {
		t.Fatalf("largest = %+v", res.LargestFiles)
	}
}

func TestSymlinksNotFollowed(t *testing.T) {
	root := t.TempDir()
	target := t.TempDir()
	write(t, filepath.Join(target, "huge"), 100000, time.Time{})
	if err := os.Symlink(target, filepath.Join(root, "link")); err != nil {
		t.Skip("symlinks unavailable:", err)
	}
	res, err := Run(context.Background(), Options{Root: root})
	if err != nil {
		t.Fatal(err)
	}
	if res.TotalSize != 0 {
		t.Fatalf("followed symlink: total %d", res.TotalSize)
	}
}

func TestCacheRoundTrip(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, "f"), 42, time.Time{})
	c := &Cache{Dir: t.TempDir(), TTL: time.Minute}
	opts := Options{Root: root}
	r1, cached, err := RunCached(context.Background(), c, opts, false)
	if err != nil || cached {
		t.Fatalf("first run cached=%v err=%v", cached, err)
	}
	r2, cached, err := RunCached(context.Background(), c, opts, false)
	if err != nil || !cached || r2.TotalSize != r1.TotalSize {
		t.Fatalf("second run cached=%v err=%v size=%d", cached, err, r2.TotalSize)
	}
	if err := c.Clear(); err != nil {
		t.Fatal(err)
	}
	if _, ok := c.Get(opts); ok {
		t.Fatal("cache not cleared")
	}
}

func TestCategoryKnowsHardDiskImages(t *testing.T) {
	// Emulator and VM hard disk images were reported as "other".
	for _, ext := range []string{".hdd", ".hda", ".chd", ".iso", ".vhdx"} {
		if got := Category(ext); got != "disk image" {
			t.Errorf("Category(%q) = %q, want disk image", ext, got)
		}
	}
	if Category(".nope") != "other" {
		t.Error("unknown extensions should be other")
	}
}

func TestCacheCoveringFindsSmallestFreshScan(t *testing.T) {
	root := t.TempDir()
	sub := filepath.Join(root, "code")
	write(t, filepath.Join(sub, "web", "a.bin"), 10, time.Now())
	write(t, filepath.Join(root, "other", "b.bin"), 10, time.Now())
	c := &Cache{Dir: t.TempDir(), TTL: time.Minute}
	for _, r := range []string{root, sub} {
		res, err := Run(context.Background(), Options{Root: r})
		if err != nil {
			t.Fatal(err)
		}
		if err := c.Put(Options{Root: r}, res); err != nil {
			t.Fatal(err)
		}
	}
	got, ok := c.Covering(filepath.Join(sub, "web"), time.Hour)
	if !ok || got.Root != sub || got.Find(filepath.Join(sub, "web")) == nil {
		t.Fatalf("Covering(web) = %v, %v", got, ok)
	}
	if got, ok := c.Covering(filepath.Join(root, "other"), time.Hour); !ok || got.Root != root {
		t.Fatalf("Covering(other) = %v, %v", got, ok)
	}
	if _, ok := c.Covering(t.TempDir(), time.Hour); ok {
		t.Error("a folder outside every scan was covered")
	}
	if _, ok := c.Covering(sub, -time.Second); ok {
		t.Error("a scan older than maxAge was used")
	}
}

func TestRunTracksRecentWrites(t *testing.T) {
	root := t.TempDir()
	now := time.Now()
	const mb = 1 << 20
	write(t, filepath.Join(root, "new", "today.bin"), 3*mb, now.Add(-time.Hour))
	write(t, filepath.Join(root, "new", "deep", "lastweek.bin"), 2*mb, now.Add(-3*24*time.Hour))
	write(t, filepath.Join(root, "month", "a.bin"), mb, now.Add(-20*24*time.Hour))
	write(t, filepath.Join(root, "old", "b.bin"), 4*mb, now.Add(-90*24*time.Hour))

	res, err := Run(context.Background(), Options{Root: root, Workers: 2})
	if err != nil {
		t.Fatal(err)
	}
	want := []int64{3 * mb, 5 * mb, 6 * mb}
	for i, w := range want {
		if got := res.Tree.RecentBytes(i); got != w {
			t.Errorf("root recent[%d] = %d, want %d", i, got, w)
		}
	}
	if n := res.Find(filepath.Join(root, "old")); n.Recent != nil {
		t.Errorf("old folder recent = %v, want none", n.Recent)
	}
	if len(res.RecentFiles) != 3 || len(res.RecentFiles[0]) != 1 || len(res.RecentFiles[1]) != 2 || len(res.RecentFiles[2]) != 3 {
		t.Fatalf("recent files = %+v", res.RecentFiles)
	}
	if filepath.Base(res.RecentFiles[1][0].Path) != "today.bin" {
		t.Errorf("largest this week = %+v", res.RecentFiles[1][0])
	}

	d := Recent(res, 1, 0, 10)
	if d == nil || d.Delta != 5*mb || len(d.Grew) == 0 || len(d.Shrank) != 0 {
		t.Fatalf("Recent = %+v", d)
	}
	// Both folders under new/ hold enough to be listed on their own.
	got := map[string]int64{}
	for _, c := range d.Grew {
		got[c.Path] = c.Delta
	}
	if got[filepath.Join(root, "new")] != 3*mb || got[filepath.Join(root, "new", "deep")] != 2*mb || len(got) != 2 {
		t.Errorf("hotspots = %+v", d.Grew)
	}
	if i, ok := RecentWindow(3 * 24 * time.Hour); i != 1 || !ok {
		t.Errorf("RecentWindow(3d) = %d, %v", i, ok)
	}
	if _, ok := RecentWindow(90 * 24 * time.Hour); ok {
		t.Error("RecentWindow(90d) claims to be tracked")
	}
	if Recent(&Result{Tree: res.Tree}, 1, 0, 10) != nil {
		t.Error("Recent used a scan that did not track recent writes")
	}
}
