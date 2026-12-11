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
