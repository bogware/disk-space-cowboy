package scan

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

const mb = 1 << 20

func node(name string, size int64, kids ...*SnapNode) *SnapNode {
	return &SnapNode{Name: name, Size: size, Kids: kids}
}

func snapAt(t time.Time, tree *SnapNode) *Snapshot {
	return &Snapshot{Root: tree.Name, Time: t, Total: tree.Size, Tree: tree}
}

func findChange(list []Change, path string) *Change {
	for i := range list {
		if list[i].Path == path {
			return &list[i]
		}
	}
	return nil
}

func TestCompareFindsWhereSpaceWent(t *testing.T) {
	root := filepath.FromSlash("/r")
	t0 := time.Now().Add(-48 * time.Hour)
	base := snapAt(t0, node(root, 1000*mb,
		node("projects", 600*mb,
			node("app", 400*mb, node("node_modules", 300*mb)),
			node("old", 200*mb)),
		node("Downloads", 300*mb),
		node("cache", 100*mb)))
	cur := snapAt(time.Now(), node(root, 1800*mb,
		node("projects", 900*mb,
			node("app", 900*mb, node("node_modules", 800*mb))), // old removed, node_modules +500
		node("Downloads", 600*mb), // +300 in files directly inside
		node("models", 300*mb),    // new
		node("cache", 0)))         // -100

	d := Compare(base, cur, 10*mb, 0)
	if d.Delta != 800*mb {
		t.Fatalf("net delta %d MB, want 800", d.Delta/mb)
	}
	if d.Grown != 1100*mb || d.Shrunk != 300*mb {
		t.Fatalf("grown %d MB shrunk %d MB, want 1100 and 300", d.Grown/mb, d.Shrunk/mb)
	}
	nm := findChange(d.Grew, filepath.Join(root, "projects", "app", "node_modules"))
	if nm == nil || nm.Delta != 500*mb || nm.Before != 300*mb || nm.After != 800*mb {
		t.Fatalf("node_modules change wrong: %+v (all: %+v)", nm, d.Grew)
	}
	if m := findChange(d.Grew, filepath.Join(root, "models")); m == nil || !m.New || m.Delta != 300*mb {
		t.Fatalf("new models folder not reported: %+v", d.Grew)
	}
	if dl := findChange(d.Grew, filepath.Join(root, "Downloads")); dl == nil || dl.Delta != 300*mb {
		t.Fatalf("Downloads growth not reported: %+v", d.Grew)
	}
	if findChange(d.Grew, filepath.Join(root, "projects")) != nil {
		t.Fatalf("parent reported although its child explains the growth: %+v", d.Grew)
	}
	if g := findChange(d.Shrank, filepath.Join(root, "projects", "old")); g == nil || !g.Gone || g.Delta != -200*mb {
		t.Fatalf("removed folder not reported as gone: %+v", d.Shrank)
	}
	if c := findChange(d.Shrank, filepath.Join(root, "cache")); c == nil || c.Delta != -100*mb {
		t.Fatalf("shrunk cache not reported: %+v", d.Shrank)
	}
	if d.Grew[0].Delta < d.Grew[len(d.Grew)-1].Delta {
		t.Fatalf("grew not sorted by size: %+v", d.Grew)
	}
}

func TestCompareSmallFolderThatGrewIsNotNew(t *testing.T) {
	root := filepath.FromSlash("/r")
	base := snapAt(time.Now().Add(-time.Hour), &SnapNode{Name: root, Size: 5 * mb, Trunc: true})
	cur := snapAt(time.Now(), node(root, 505*mb, node("logs", 500*mb)))
	d := Compare(base, cur, 0, 0)
	c := findChange(d.Grew, filepath.Join(root, "logs"))
	if c == nil || c.New || !c.WasSmall || c.Delta != 500*mb {
		t.Fatalf("folder below the snapshot threshold should show as grown, not new: %+v", d.Grew)
	}
}

func TestCompareSpreadGrowthReportsFolder(t *testing.T) {
	root := filepath.FromSlash("/r")
	var baseKids, curKids []*SnapNode
	for _, n := range []string{"a", "b", "c", "d", "e"} {
		baseKids = append(baseKids, node(n, 10*mb))
		curKids = append(curKids, node(n, 15*mb)) // each +5, under min
	}
	base := snapAt(time.Now().Add(-time.Hour), node(root, 50*mb, node("lib", 50*mb, baseKids...)))
	cur := snapAt(time.Now(), node(root, 75*mb, node("lib", 75*mb, curKids...)))
	d := Compare(base, cur, 10*mb, 0)
	if len(d.Grew) != 1 || d.Grew[0].Path != filepath.Join(root, "lib") || d.Grew[0].Delta != 25*mb {
		t.Fatalf("growth spread over small children should be reported at their parent: %+v", d.Grew)
	}
}

func writeFile(t *testing.T, path string, size int) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, make([]byte, size), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestSnapshotsRecordScansAndFindBaseline(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "a", "big.bin"), 2*mb)
	writeFile(t, filepath.Join(root, "b", "x.bin"), 3*mb)

	snaps := &Snapshots{Dir: filepath.Join(t.TempDir(), "snapshots")}
	cache := &Cache{Dir: t.TempDir(), TTL: time.Hour, Snapshots: snaps}
	opts := Options{Root: root, OneFileSystem: true}

	first, _, err := RunCached(context.Background(), cache, opts, true)
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := snaps.Baseline(opts, first.Root, first.ScannedAt, first.ScannedAt); b != nil {
		t.Fatalf("no baseline expected before the first scan, got one from %v", b.Time)
	}

	time.Sleep(10 * time.Millisecond)
	writeFile(t, filepath.Join(root, "a", "more.bin"), 4*mb)
	second, _, err := RunCached(context.Background(), cache, opts, true)
	if err != nil {
		t.Fatal(err)
	}
	base, err := snaps.Baseline(opts, second.Root, second.ScannedAt, second.ScannedAt)
	if err != nil || base == nil {
		t.Fatalf("baseline missing: %v", err)
	}
	if !base.Time.Equal(first.ScannedAt) {
		t.Fatalf("baseline from %v, want the first scan %v", base.Time, first.ScannedAt)
	}
	d := Compare(base, FromResult(second), 0, 0)
	if c := findChange(d.Grew, filepath.Join(root, "a")); c == nil || c.Delta != 4*mb {
		t.Fatalf("growth in a not found: %+v", d.Grew)
	}

	// A scan of a subfolder can use the parent's snapshot.
	sub := filepath.Join(root, "a")
	subOpts := Options{Root: sub, OneFileSystem: true}
	sb, err := snaps.Baseline(subOpts, sub, time.Now(), time.Now())
	if err != nil || sb == nil || sb.Tree.Size != 6*mb {
		t.Fatalf("subfolder baseline from parent snapshot: %+v err %v", sb, err)
	}

	// Different scan options are not compared.
	other := Options{Root: root, OneFileSystem: true, Exclude: []string{"*.bin"}}
	if b, _ := snaps.Baseline(other, root, time.Now(), time.Now()); b != nil {
		t.Fatal("snapshot taken with different excludes should not be used")
	}

	// A cached result saves nothing new.
	if _, fromCache, _ := RunCached(context.Background(), cache, opts, false); !fromCache {
		t.Fatal("expected a cached result")
	}
	if n := len(snapTimes(snaps.keyDir(second.Root, signature(opts)))); n != 2 {
		t.Fatalf("%d snapshots recorded, want 2", n)
	}
}

func TestBaselineSinceAndThinning(t *testing.T) {
	snaps := &Snapshots{Dir: t.TempDir()}
	root := filepath.FromSlash("/r")
	opts := Options{Root: root}
	// Midday, so the two scans 3 days ago always fall on the same local day.
	y, m, d := time.Now().Date()
	now := time.Date(y, m, d, 12, 0, 0, 0, time.Local)
	ages := []time.Duration{100 * 24 * time.Hour, 10 * 24 * time.Hour, 3 * 24 * time.Hour,
		3*24*time.Hour + time.Hour, 3 * time.Hour, 2 * time.Hour}
	for _, a := range ages {
		r := &Result{Root: root, ScannedAt: now.Add(-a), Tree: &DirNode{Name: root, Size: int64(a / time.Hour)}}
		if err := snaps.Save(opts, r); err != nil {
			t.Fatal(err)
		}
	}
	times := snapTimes(snaps.keyDir(root, signature(opts)))
	// 100 days: dropped. Two on the same day 3 days ago: one kept.
	if len(times) != 4 {
		t.Fatalf("kept %d snapshots, want 4: %v", len(times), times)
	}
	b, _ := snaps.Baseline(opts, root, now, now.Add(-7*24*time.Hour))
	if b == nil || b.Tree.Size != 240 {
		t.Fatalf("--since 7d should pick the 10-day-old scan, got %+v", b)
	}
	b, _ = snaps.Baseline(opts, root, now, now.Add(-30*24*time.Hour))
	if b == nil || b.Tree.Size != 240 {
		t.Fatalf("with nothing that old, the oldest scan should be used, got %+v", b)
	}
	b, _ = snaps.Baseline(opts, root, now, now)
	if b == nil || b.Tree.Size != 2 {
		t.Fatalf("default should be the newest earlier scan, got %+v", b)
	}
}

func TestPruneKeepsBigFolders(t *testing.T) {
	tree := &DirNode{Name: "r", Size: 10 * mb, Children: []*DirNode{
		{Name: "big", Size: 9 * mb}, {Name: "tiny", Size: 1000},
	}}
	p := Prune(tree)
	if len(p.Kids) != 1 || p.Kids[0].Name != "big" || !p.Trunc {
		t.Fatalf("prune kept %+v trunc=%v", p.Kids, p.Trunc)
	}
}

// moss\scratch on Dec 29: hundreds of small run folders were deleted while
// bigger new ones arrived, so the folder lost space spread over many small
// children yet grew overall. The shrink is a Rest change, not a change of
// the folder as a whole.
func TestCompareSpreadShrinkInGrowingFolderIsRest(t *testing.T) {
	var oldKids []*SnapNode
	for i := range 10 {
		oldKids = append(oldKids, node(fmt.Sprintf("run%d", i), 50))
	}
	base := node("/r", 1000, node("x", 1000, oldKids...))
	cur := node("/r", 1400, node("x", 1400, node("new", 900)))
	d := Compare(snapAt(time.Now().Add(-time.Hour), base), snapAt(time.Now(), cur), 100, 10)
	c := findChange(d.Shrank, filepath.Join("/r", "x"))
	if c == nil || !c.Rest || c.Delta != -500 {
		t.Fatalf("shrank = %+v", d.Shrank)
	}
}
