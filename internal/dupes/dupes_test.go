package dupes

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/bogware/disk-space-cowboy/internal/plan"
)

func put(t *testing.T, path string, data []byte, mod time.Time) {
	t.Helper()
	_ = os.MkdirAll(filepath.Dir(path), 0o755)
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	if !mod.IsZero() {
		_ = os.Chtimes(path, mod, mod)
	}
}

func TestFindDuplicates(t *testing.T) {
	root := t.TempDir()
	big := bytes.Repeat([]byte("cowboy"), 20000) // > 2 partial chunks
	// Same head and tail, different middle: must not be grouped.
	trick := append([]byte(nil), big...)
	trick[len(trick)/2] = 'X'
	old := time.Now().Add(-48 * time.Hour)
	put(t, filepath.Join(root, "a", "movie.bin"), big, old)
	put(t, filepath.Join(root, "b", "movie copy.bin"), big, time.Time{})
	put(t, filepath.Join(root, "c", "movie.bin"), big, time.Time{})
	put(t, filepath.Join(root, "c", "trick.bin"), trick, time.Time{})
	put(t, filepath.Join(root, "small1"), []byte("same"), time.Time{})
	put(t, filepath.Join(root, "small2"), []byte("same"), time.Time{})

	res, err := Find(context.Background(), Options{Roots: []string{root}, MinSize: 100})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Groups) != 1 {
		t.Fatalf("groups = %+v", res.Groups)
	}
	g := res.Groups[0]
	if len(g.Files) != 3 || g.Wasted != int64(2*len(big)) {
		t.Fatalf("group = %+v", g)
	}
	keep := KeepOldest.Keeper(g)
	if filepath.Base(filepath.Dir(g.Files[keep].Path)) != "a" {
		t.Fatalf("oldest keeper = %s", g.Files[keep].Path)
	}
	pref, _ := ParseKeep("path:" + filepath.Join(root, "c"))
	if filepath.Base(filepath.Dir(g.Files[pref.Keeper(g)].Path)) != "c" {
		t.Fatal("path keep rule ignored")
	}

	p := plan.New("dupes", "test")
	if errs := AddToPlan(p, plan.NewGuard(), res.Groups, KeepOldest); len(errs) > 0 {
		t.Fatal(errs)
	}
	if len(p.Actions) != 2 || p.Actions[0].Kind != plan.KindTrash {
		t.Fatalf("plan = %+v", p.Actions)
	}
}

func TestSmallFilesExactWithoutFullHash(t *testing.T) {
	root := t.TempDir()
	put(t, filepath.Join(root, "x"), []byte("0123456789"), time.Time{})
	put(t, filepath.Join(root, "y"), []byte("0123456789"), time.Time{})
	put(t, filepath.Join(root, "z"), []byte("012345678X"), time.Time{})
	res, err := Find(context.Background(), Options{Roots: []string{root}, MinSize: 1})
	if err != nil || len(res.Groups) != 1 || len(res.Groups[0].Files) != 2 {
		t.Fatalf("res = %+v err=%v", res, err)
	}
}

func TestAddLinksToPlanLeavesRecentGroupsOut(t *testing.T) {
	root := t.TempDir()
	img := bytes.Repeat([]byte("machine"), 30000)
	log := bytes.Repeat([]byte("running"), 30000)
	old := time.Now().Add(-90 * 24 * time.Hour)
	for _, run := range []string{"run1", "run2", "run3"} {
		put(t, filepath.Join(root, run, "disk.img"), img, old)
	}
	put(t, filepath.Join(root, "run1", "live.log"), log, old)
	put(t, filepath.Join(root, "run2", "live.log"), log, time.Now()) // still being written

	res, err := Find(context.Background(), Options{Roots: []string{root}, MinSize: 100})
	if err != nil || len(res.Groups) != 2 {
		t.Fatalf("groups = %+v, %v", res.Groups, err)
	}
	rule, _ := ParseKeep("oldest")
	p := plan.New("t", "test")
	skips, errs := AddLinksToPlan(p, plan.NewGuard(), res.Groups, rule, 30*24*time.Hour)
	if len(errs) > 0 {
		t.Fatal(errs)
	}
	if skips.Recent != 1 || skips.Elsewhere != 0 {
		t.Errorf("skips = %+v", skips)
	}
	if len(p.Actions) != 2 {
		t.Fatalf("actions = %+v", p.Actions)
	}
	for _, a := range p.Actions {
		if a.Kind != plan.KindLink || filepath.Base(a.Path) != "disk.img" || a.Keep == "" || a.Keep == a.Path {
			t.Errorf("action = %+v", a)
		}
	}
}
