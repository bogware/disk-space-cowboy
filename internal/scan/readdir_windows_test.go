//go:build windows

package scan

import (
	"context"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestJunctionsNotFollowed(t *testing.T) {
	root := t.TempDir()
	target := t.TempDir()
	write(t, filepath.Join(target, "huge"), 100000, time.Time{})
	link := filepath.Join(root, "junction")
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", link, target).CombinedOutput(); err != nil {
		t.Skipf("mklink /J: %v %s", err, out)
	}
	res, err := Run(context.Background(), Options{Root: root})
	if err != nil {
		t.Fatal(err)
	}
	if res.TotalSize != 0 {
		t.Fatalf("followed a junction: total %d", res.TotalSize)
	}
}

func TestLongPathsAreScanned(t *testing.T) {
	root := t.TempDir()
	dir := root
	for len(dir) < 300 {
		dir = filepath.Join(dir, strings.Repeat("d", 40))
	}
	write(t, filepath.Join(dir, "deep.bin"), 4096, time.Time{})
	res, err := Run(context.Background(), Options{Root: root})
	if err != nil {
		t.Fatal(err)
	}
	if res.TotalSize != 4096 || res.Errors != 0 {
		t.Fatalf("total %d, errors %d %v", res.TotalSize, res.Errors, res.ErrorSamples)
	}
}

func TestSmallHardLinksCountedPerName(t *testing.T) {
	// Documented trade-off: below linkTrackMin, Windows counts each name.
	if linkTrackMin <= 1 {
		t.Skip("every file is tracked")
	}
	root := t.TempDir()
	orig := filepath.Join(root, "a.txt")
	write(t, orig, 100, time.Time{})
	if out, err := exec.Command("cmd", "/c", "mklink", "/H", filepath.Join(root, "b.txt"), orig).CombinedOutput(); err != nil {
		t.Skipf("mklink /H: %v %s", err, out)
	}
	res, err := Run(context.Background(), Options{Root: root})
	if err != nil {
		t.Fatal(err)
	}
	if res.TotalSize != 200 {
		t.Errorf("total %d, want 200", res.TotalSize)
	}
}
