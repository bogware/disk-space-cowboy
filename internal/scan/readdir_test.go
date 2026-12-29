package scan

import (
	"context"
	"os"
	"path/filepath"
	"sort"
	"testing"
	"time"
)

func TestHardLinksCountedOnce(t *testing.T) {
	root := t.TempDir()
	orig := filepath.Join(root, "a", "disk.img")
	write(t, orig, 200<<10, time.Time{})
	if err := os.MkdirAll(filepath.Join(root, "b"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(orig, filepath.Join(root, "b", "disk.img")); err != nil {
		t.Skip("hard links unavailable:", err)
	}
	res, err := Run(context.Background(), Options{Root: root})
	if err != nil {
		t.Fatal(err)
	}
	if res.TotalSize != 200<<10 {
		t.Fatalf("total = %d, want %d: a hard-linked file was counted twice", res.TotalSize, 200<<10)
	}
}

func TestReadDirMatchesOSReadDir(t *testing.T) {
	dir := t.TempDir()
	mod := time.Date(2024, 3, 4, 5, 6, 7, 0, time.UTC)
	write(t, filepath.Join(dir, "small.txt"), 10, mod)
	write(t, filepath.Join(dir, "big.bin"), 300<<10, mod)
	write(t, filepath.Join(dir, "sub", "x"), 1, time.Time{})

	got, _, err := readDir(dir, false)
	if err != nil {
		t.Fatal(err)
	}
	want, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != len(want) {
		t.Fatalf("readDir gave %d entries, os.ReadDir %d", len(got), len(want))
	}
	sort.Slice(got, func(i, j int) bool { return got[i].name < got[j].name })
	for i, w := range want { // os.ReadDir is sorted by name
		g := got[i]
		if g.name != w.Name() || g.dir != w.IsDir() || g.skip {
			t.Errorf("entry %d = %+v, want %s (dir %v)", i, g, w.Name(), w.IsDir())
			continue
		}
		if w.IsDir() {
			continue
		}
		info, _ := w.Info()
		if g.size != info.Size() || !g.mod.Equal(info.ModTime()) {
			t.Errorf("%s: size %d mod %v, want %d %v", g.name, g.size, g.mod, info.Size(), info.ModTime())
		}
	}
}

func TestSparseFilesCountWhatTheyOccupy(t *testing.T) {
	root := t.TempDir()
	p := filepath.Join(root, "unfinished.download")
	f, err := os.Create(p)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Write(make([]byte, 64<<10)); err != nil {
		t.Fatal(err)
	}
	if err := makeSparse(f); err != nil {
		f.Close()
		t.Skip("sparse files unavailable:", err)
	}
	if err := f.Truncate(256 << 20); err != nil { // a 256 MB hole after the data
		t.Fatal(err)
	}
	f.Close()
	res, err := Run(context.Background(), Options{Root: root})
	if err != nil {
		t.Fatal(err)
	}
	if res.TotalSize >= 8<<20 {
		t.Fatalf("total %d: a sparse file was counted at its full length", res.TotalSize)
	}
	if res.TotalSize < 64<<10 {
		t.Fatalf("total %d: the written part was not counted", res.TotalSize)
	}
}
