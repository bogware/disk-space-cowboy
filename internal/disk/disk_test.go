package disk

import (
	"os"
	"path/filepath"
	"testing"
)

func TestVolumeKeySameForPathsOnOneVolume(t *testing.T) {
	dir := t.TempDir()
	sub := filepath.Join(dir, "a", "b")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	k := VolumeKey(dir)
	if k == "" {
		t.Skip("volume key unavailable here")
	}
	if got := VolumeKey(sub); got != k {
		t.Errorf("VolumeKey(%s) = %q, VolumeKey(%s) = %q", dir, k, sub, got)
	}
}

func TestSeekPenaltyDoesNotFail(t *testing.T) {
	// The answer depends on the machine; it must simply not error or hang,
	// and a missing path is never "known".
	spinning, known := SeekPenalty(t.TempDir())
	t.Logf("temp dir: spinning=%v known=%v", spinning, known)
	if _, known := SeekPenalty(filepath.Join(t.TempDir(), "missing")); known && filepath.VolumeName(t.TempDir()) == "" {
		t.Error("a missing path on Unix should be unknown")
	}
}
