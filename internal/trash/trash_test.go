package trash

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// TestRealTrashRoundTrip moves a temp file to the real OS trash and restores
// it. It touches the user's actual trash, so it only runs when
// DSCOWBOY_TEST_REAL_TRASH=1 (always on Linux CI where XDG trash is isolated).
func TestRealTrashRoundTrip(t *testing.T) {
	if runtime.GOOS == "linux" {
		t.Setenv("XDG_DATA_HOME", t.TempDir())
	} else if os.Getenv("DSCOWBOY_TEST_REAL_TRASH") != "1" {
		t.Skip("set DSCOWBOY_TEST_REAL_TRASH=1 to exercise the real OS trash")
	}
	dir := t.TempDir()
	f := filepath.Join(dir, "dscowboy-trash-test.txt")
	if err := os.WriteFile(f, []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	rec, err := Trash(f)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(f); !os.IsNotExist(err) {
		t.Fatal("file still present after Trash")
	}
	if rec.TrashedPath == "" {
		t.Fatalf("no trashed path recorded: %+v", rec)
	}
	if err := Restore(rec); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(f)
	if err != nil || string(data) != "hello" {
		t.Fatalf("restored content = %q, %v", data, err)
	}
	if rec.MetaPath != "" {
		if _, err := os.Stat(rec.MetaPath); !os.IsNotExist(err) {
			t.Fatal("trash metadata left behind")
		}
	}
}

func TestRestoreRefusesOverwrite(t *testing.T) {
	dir := t.TempDir()
	orig := filepath.Join(dir, "a")
	trashed := filepath.Join(dir, "b")
	_ = os.WriteFile(orig, []byte("new"), 0o644)
	_ = os.WriteFile(trashed, []byte("old"), 0o644)
	if err := Restore(Record{Original: orig, TrashedPath: trashed}); err == nil {
		t.Fatal("restore overwrote an existing file")
	}
}
