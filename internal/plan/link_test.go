package plan

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writeFile(t *testing.T, p string, data []byte, mod time.Time) {
	t.Helper()
	if err := os.WriteFile(p, data, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(p, mod, mod); err != nil {
		t.Fatal(err)
	}
}

func TestLinkReplacesIdenticalCopy(t *testing.T) {
	dir := t.TempDir()
	keep, dup := filepath.Join(dir, "keep.img"), filepath.Join(dir, "dup.img")
	data := []byte(strings.Repeat("disk image ", 100000))
	old := time.Now().Add(-60 * 24 * time.Hour)
	writeFile(t, keep, data, old)
	writeFile(t, dup, data, old)

	p := New("t", "test")
	if _, err := p.AddLink(NewGuard(), dup, keep, "same bytes", "g1"); err != nil {
		t.Fatal(err)
	}
	if err := p.Validate(); err != nil {
		t.Fatal(err)
	}
	if _, err := p.AddLink(NewGuard(), dup, keep, "again", "g1"); err == nil {
		t.Error("the same copy was planned twice")
	}
	e, _ := newTestExecutor(t)
	rep := e.Apply(context.Background(), p, []int{1}, nil)
	if rep.OK != 1 || rep.Freed != int64(len(data)) {
		t.Fatalf("report = %+v", rep)
	}
	a, _ := os.Stat(keep)
	b, _ := os.Stat(dup)
	if !os.SameFile(a, b) {
		t.Fatal("not linked")
	}
	if got, _ := os.ReadFile(dup); string(got) != string(data) {
		t.Fatal("content changed")
	}
	if left, _ := filepath.Glob(filepath.Join(dir, "*.dscowboy-link")); len(left) > 0 {
		t.Fatalf("temporary link left: %v", left)
	}
	if _, err := New("t", "test").AddLink(NewGuard(), dup, keep, "", ""); err == nil {
		t.Error("linked files planned again")
	}
}

func TestLinkRefusesChangedCopies(t *testing.T) {
	dir := t.TempDir()
	keep, dup := filepath.Join(dir, "keep.bin"), filepath.Join(dir, "dup.bin")
	old := time.Now().Add(-60 * 24 * time.Hour)
	writeFile(t, keep, []byte("aaaaaaaa"), old)
	writeFile(t, dup, []byte("aaaaaaaa"), old)

	p := New("t", "test")
	if _, err := p.AddLink(NewGuard(), dup, keep, "", ""); err != nil {
		t.Fatal(err)
	}
	// Same size and time, different bytes: only the byte check sees it.
	writeFile(t, dup, []byte("aaaabbbb"), old)
	e, _ := newTestExecutor(t)
	rep := e.Apply(context.Background(), p, []int{1}, nil)
	if rep.OK != 0 || rep.Skipped != 1 || !strings.Contains(rep.Results[0].Error, "byte for byte") {
		t.Fatalf("report = %+v", rep)
	}
	if got, _ := os.ReadFile(dup); string(got) != "aaaabbbb" {
		t.Fatal("changed copy was replaced")
	}

	// The kept copy changed after planning.
	writeFile(t, dup, []byte("aaaaaaaa"), old)
	p = New("t", "test")
	if _, err := p.AddLink(NewGuard(), dup, keep, "", ""); err != nil {
		t.Fatal(err)
	}
	writeFile(t, keep, []byte("aaaaaaaa"), time.Now())
	rep = e.Apply(context.Background(), p, []int{1}, nil)
	if rep.OK != 0 || rep.Skipped != 1 {
		t.Fatalf("report after keep changed = %+v", rep)
	}
	a, _ := os.Stat(keep)
	b, _ := os.Stat(dup)
	if os.SameFile(a, b) {
		t.Fatal("linked to a changed copy")
	}
}

func TestSameContent(t *testing.T) {
	dir := t.TempDir()
	for _, c := range []struct {
		a, b string
		want bool
	}{
		{"", "", true},
		{"abc", "abc", true},
		{"abc", "abd", false},
		{"abc", "abcd", false},
		{strings.Repeat("x", 5<<20), strings.Repeat("x", 5<<20), true},
		{strings.Repeat("x", 5<<20) + "y", strings.Repeat("x", 5<<20) + "z", false},
	} {
		pa, pb := filepath.Join(dir, "a"), filepath.Join(dir, "b")
		writeFile(t, pa, []byte(c.a), time.Now())
		writeFile(t, pb, []byte(c.b), time.Now())
		if got, err := sameContent(context.Background(), pa, pb); err != nil || got != c.want {
			t.Errorf("sameContent(%d, %d bytes) = %v, %v", len(c.a), len(c.b), got, err)
		}
	}
}
