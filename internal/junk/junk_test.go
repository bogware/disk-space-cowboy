package junk

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bogware/disk-space-cowboy/internal/plan"
	"github.com/bogware/disk-space-cowboy/internal/vdisk"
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

func TestGuardFiltersFindings(t *testing.T) {
	home := t.TempDir()
	old := time.Now().Add(-60 * 24 * time.Hour)
	tr := filepath.Join(home, ".claude", "projects", "proj", "s1.jsonl")
	mk(t, tr, 5000)
	for _, p := range []string{tr, filepath.Dir(tr)} {
		_ = os.Chtimes(p, old, old)
	}
	c := DefaultContext(context.Background())
	c.Home = home
	c.Getenv = func(string) string { return "" }

	// Unprotected: offered as a review finding.
	rep, err := Run(context.Background(), Options{Only: []string{"claude-sessions"}, Guard: plan.NewGuard()}, c)
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Findings) != 1 || rep.Findings[0].Size != 5000 || rep.Findings[0].Safety != Review {
		t.Fatalf("unprotected findings = %+v", rep.Findings)
	}

	// Protected: moved to Protected, not counted.
	g := plan.NewGuard()
	g.ProtectNamed(filepath.Join(home, ".claude", "projects"), "Claude Code sessions")
	rep, err = Run(context.Background(), Options{Only: []string{"claude-sessions"}, Guard: g}, c)
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Findings) != 0 || rep.Total != 0 || len(rep.Protected) != 1 {
		t.Fatalf("protected run: findings=%+v protected=%+v", rep.Findings, rep.Protected)
	}
	if !strings.Contains(rep.Protected[0].Note, "Claude Code sessions") {
		t.Fatalf("note = %q", rep.Protected[0].Note)
	}
}

func TestGuardTrimsClearFinding(t *testing.T) {
	dir := t.TempDir()
	old := time.Now().Add(-72 * time.Hour)
	mk(t, filepath.Join(dir, "junk.tmp"), 300)
	mk(t, filepath.Join(dir, "claude", "pad.md"), 700)
	for _, p := range []string{filepath.Join(dir, "junk.tmp"), filepath.Join(dir, "claude"), filepath.Join(dir, "claude", "pad.md")} {
		_ = os.Chtimes(p, old, old)
	}
	g := plan.NewGuard()
	g.ProtectNamed(filepath.Join(dir, "claude"), "Claude Code scratchpad")
	f := dirFinding(dir, "Temporary files", Safe, "files in use are skipped", day)[0]
	if f.Size != 1000 {
		t.Fatalf("raw size = %d", f.Size)
	}
	if guarded(g, &f) {
		t.Fatal("clear of a folder holding protected items was dropped")
	}
	if f.Size != 300 || !strings.Contains(f.Note, "keeps Claude Code scratchpad") {
		t.Fatalf("trimmed = %d %q", f.Size, f.Note)
	}
}

func TestDockerSkipsUnresponsiveEngine(t *testing.T) {
	c := DefaultContext(context.Background())
	c.LookPath = func(string) (string, error) { return "docker", nil }
	var calls []string
	c.Output = func(ctx context.Context, name string, args ...string) (string, error) {
		calls = append(calls, strings.Join(args, " "))
		if args[0] == "version" {
			<-ctx.Done() // engine never answers
			return "", ctx.Err()
		}
		return `{"Type":"Images","Reclaimable":"1GB (50%)"}`, nil
	}
	start := time.Now()
	fs, err := findDocker(c)
	if err != nil || len(fs) != 0 {
		t.Fatalf("findings %v err %v", fs, err)
	}
	if time.Since(start) > dockerProbeTimeout+2*time.Second || len(calls) != 1 {
		t.Fatalf("waited %v, calls %v", time.Since(start), calls)
	}
}

func TestVDiskFindingsAreAdviceOnly(t *testing.T) {
	c := &Context{Ctx: context.Background(), VDisks: func(context.Context) ([]vdisk.Disk, error) {
		return []vdisk.Disk{
			{Name: "Ubuntu", Kind: "wsl", Path: `C:\wsl\ext4.vhdx`, Size: 40 << 30, Used: 10 << 30},
			{Name: "Docker Desktop data", Kind: "docker", Path: `C:\d\docker_data.vhdx`, Size: 20 << 30, Used: -1},
			{Name: "docker-desktop", Kind: "docker", Path: `C:\d\main.vhdx`, Size: 200 << 20, Used: -1},
		}, nil
	}}
	fs, err := findVDisks(c)
	if err != nil || len(fs) != 2 {
		t.Fatalf("findings %+v err %v (small disks should be hidden)", fs, err)
	}
	for _, f := range fs {
		if f.Advice == "" || f.Actionable() {
			t.Fatalf("virtual disks must only be advice, never a plan action: %+v", f)
		}
	}
	if !strings.Contains(fs[0].Name, "30.0 GB reclaimable") {
		t.Fatalf("known usage should show the estimate: %q", fs[0].Name)
	}
	if !KnownCommand([]string{"wsl", "--shutdown"}) || KnownCommand([]string{"wsl", "--unregister", "Ubuntu"}) {
		t.Fatal("only wsl --shutdown may run")
	}
}
