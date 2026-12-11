package junk

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/bogware/disk-space-cowboy/internal/plan"
)

func mk(t *testing.T, path string, size int) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, make([]byte, size), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestDevArtifacts(t *testing.T) {
	root := t.TempDir()
	mk(t, filepath.Join(root, "web", "package.json"), 10)
	mk(t, filepath.Join(root, "web", "node_modules", "left-pad", "index.js"), 600<<10)
	// node_modules without package.json is not claimed.
	mk(t, filepath.Join(root, "orphan", "node_modules", "x.js"), 600<<10)
	mk(t, filepath.Join(root, "rs", "Cargo.toml"), 10)
	mk(t, filepath.Join(root, "rs", "target", "debug", "app"), 700<<10)
	// tiny artifacts are ignored.
	mk(t, filepath.Join(root, "py", "__pycache__", "a.pyc"), 10)

	c := DefaultContext(context.Background())
	rep, err := Run(context.Background(), Options{Only: []string{"dev-artifacts"}, Roots: []string{root}}, c)
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Findings) != 2 {
		t.Fatalf("findings = %+v", rep.Findings)
	}
	if rep.Findings[0].Name != "Rust target/" || rep.Findings[0].Kind != plan.KindDelete {
		t.Fatalf("first = %+v", rep.Findings[0])
	}
	if rep.Find("dev-artifacts#2") == nil {
		t.Fatal("ids not assigned")
	}

	p := plan.New("t", "t")
	if errs := AddToPlan(p, plan.NewGuard(), rep.Findings, false); len(errs) > 0 {
		t.Fatal(errs)
	}
	if len(p.Actions) != 2 || p.TotalSize() != rep.Total {
		t.Fatalf("plan = %+v total=%d", p.Actions, rep.Total)
	}
}

func TestUnknownDetector(t *testing.T) {
	if _, err := Run(context.Background(), Options{Only: []string{"nope"}}, nil); err == nil {
		t.Fatal("expected error")
	}
}

func TestParseDockerSize(t *testing.T) {
	cases := map[string]int64{"1.2GB (40%)": 1_200_000_000, "512MB": 512_000_000, "0B": 0, "35.5kB (100%)": 35_500}
	for in, want := range cases {
		if got := parseDockerSize(in); got != want {
			t.Errorf("parseDockerSize(%q) = %d, want %d", in, got, want)
		}
	}
}

func TestRegistryIDsUnique(t *testing.T) {
	seen := map[string]bool{}
	for _, d := range registry {
		if seen[d.ID] {
			t.Fatalf("duplicate detector id %s", d.ID)
		}
		seen[d.ID] = true
	}
}
