package junk

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bogware/disk-space-cowboy/internal/plan"
	"github.com/bogware/disk-space-cowboy/internal/scan"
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
	cases := map[string]int64{"1.2GB (40%)": 1_200_000_000, "512MB": 512_000_000, "0B": 0, "35.5kB (100%)": 35_500,
		"20.77GB": 20_770_000_000}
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
	// A stopped engine is reported (it may hold a lot), but only as advice.
	if err != nil || len(fs) != 1 || fs[0].Actionable() || !strings.Contains(fs[0].Name, "not running") {
		t.Fatalf("findings %+v err %v", fs, err)
	}
	if time.Since(start) > dockerProbeTimeout+2*time.Second || len(calls) != 1 {
		t.Fatalf("waited %v, calls %v", time.Since(start), calls)
	}
}

func TestDockerPruneMatchesReportedSize(t *testing.T) {
	c := DefaultContext(context.Background())
	c.LookPath = func(string) (string, error) { return "docker", nil }
	c.Output = func(_ context.Context, _ string, args ...string) (string, error) {
		if args[0] == "version" {
			return "29.0.0", nil
		}
		return `{"Type":"Images","Reclaimable":"31.6GB (84%)"}
{"Type":"Containers","Reclaimable":"292.2kB (100%)"}
{"Type":"Local Volumes","Reclaimable":"37.04GB (90%)"}
{"Type":"Build Cache","Reclaimable":"20.77GB"}`, nil
	}
	fs, err := findDocker(c)
	if err != nil || len(fs) != 2 {
		t.Fatalf("findings %+v err %v", fs, err)
	}
	prune, vols := fs[0], fs[1]
	// The size counts every unused image and all build cache, which only
	// prune --all removes; without it most of the reported space stayed.
	if !slices.Equal(prune.Command, []string{"docker", "system", "prune", "--all", "--force"}) ||
		prune.Size != 31_600_000_000+292_200+20_770_000_000 {
		t.Fatalf("prune = %+v", prune)
	}
	if vols.Actionable() || vols.Size != 37_040_000_000 || !strings.Contains(vols.Advice, "docker volume") {
		t.Fatalf("volumes must be reported as advice only: %+v", vols)
	}
	if !KnownCommand(prune.Command) || !KnownCommand([]string{"docker", "system", "prune", "--force"}) {
		t.Fatal("the new and the 0.5 prune commands must both be allowed")
	}
	if KnownCommand([]string{"docker", "volume", "prune", "--all", "--force"}) {
		t.Fatal("dscowboy must never run a volume prune")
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

func TestUnderKeepsOnlyFindingsInside(t *testing.T) {
	dir := t.TempDir()
	in := filepath.Join(dir, "code", "web", "node_modules")
	sibling := filepath.Join(dir, "codex", "node_modules") // shares a prefix, not a folder
	fs := []Finding{
		{Name: "in", Path: in},
		{Name: "sibling", Path: sibling},
		{Name: "command", Command: []string{"docker", "system", "prune"}},
		{Name: "exact", Path: filepath.Join(dir, "code")},
	}
	got := Under(fs, []string{filepath.Join(dir, "code")})
	var names []string
	for _, f := range got {
		names = append(names, f.Name)
	}
	if !slices.Equal(names, []string{"in", "exact"}) {
		t.Fatalf("Under kept %v", names)
	}
	if !Within(in, dir+string(filepath.Separator)) {
		t.Error("a folder given with a trailing separator should still contain its children")
	}
}

func TestDevArtifactsFromSavedScan(t *testing.T) {
	root := t.TempDir()
	mk(t, filepath.Join(root, "web", "package.json"), 10)
	mk(t, filepath.Join(root, "web", "node_modules", "a.js"), 600<<10)
	mk(t, filepath.Join(root, "gone", "package.json"), 10)
	mk(t, filepath.Join(root, "gone", "node_modules", "a.js"), 600<<10)
	saved, err := scan.Run(context.Background(), scan.Options{Root: root})
	if err != nil {
		t.Fatal(err)
	}
	// After the scan: one artifact disappears and a new one appears. The
	// saved tree must not report the first; it cannot know about the second.
	if err := os.RemoveAll(filepath.Join(root, "gone", "node_modules")); err != nil {
		t.Fatal(err)
	}
	mk(t, filepath.Join(root, "new", "package.json"), 10)
	mk(t, filepath.Join(root, "new", "node_modules", "a.js"), 600<<10)

	var asked []string
	opts := Options{Only: []string{"dev-artifacts"}, Roots: []string{root}, Progress: &Progress{},
		SavedScan: func(r string) *scan.Result { asked = append(asked, r); return saved }}
	rep, err := Run(context.Background(), opts, DefaultContext(context.Background()))
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Findings) != 1 || rep.Findings[0].Path != filepath.Join(root, "web", "node_modules") {
		t.Fatalf("findings = %+v", rep.Findings)
	}
	if rep.Findings[0].Size != 600<<10 {
		t.Errorf("size = %d, want it measured on disk", rep.Findings[0].Size)
	}
	if len(asked) != 1 || len(rep.Notes) != 1 || !strings.Contains(rep.Notes[0], "--fresh") {
		t.Errorf("asked %v, notes %q", asked, rep.Notes)
	}
	if opts.Progress.Dirs.Load() == 0 {
		t.Error("progress not counted")
	}

	// Without a saved scan the disk is walked and the new artifact is found.
	opts.SavedScan = func(string) *scan.Result { return nil }
	rep, err = Run(context.Background(), opts, DefaultContext(context.Background()))
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Findings) != 2 || len(rep.Notes) != 0 {
		t.Fatalf("walk findings = %+v notes = %q", rep.Findings, rep.Notes)
	}
}

func TestVenvNotesProjectAge(t *testing.T) {
	root := t.TempDir()
	venv := func(project string) {
		mk(t, filepath.Join(root, project, ".venv", "pyvenv.cfg"), 10)
		mk(t, filepath.Join(root, project, ".venv", "lib", "big.so"), 600<<10)
	}
	venv("idle")
	mk(t, filepath.Join(root, "idle", "pyproject.toml"), 10)
	old := time.Now().Add(-90 * 24 * time.Hour)
	if err := os.Chtimes(filepath.Join(root, "idle", "pyproject.toml"), old, old); err != nil {
		t.Fatal(err)
	}
	venv("active")
	mk(t, filepath.Join(root, "active", "app.py"), 10)
	venv("unknown") // no project files to date it by

	rep, err := Run(context.Background(), Options{Only: []string{"dev-artifacts"}, Roots: []string{root}}, DefaultContext(context.Background()))
	if err != nil {
		t.Fatal(err)
	}
	notes := map[string]Finding{}
	for _, f := range rep.Findings {
		notes[filepath.Base(filepath.Dir(f.Path))] = f
	}
	if f := notes["idle"]; !strings.Contains(f.Note, "untouched for 90 days") || f.Safety != Review {
		t.Errorf("idle venv = %q (%s)", f.Note, f.Safety)
	}
	if f := notes["active"]; !strings.Contains(f.Note, "in active use") {
		t.Errorf("active venv = %q", f.Note)
	}
	if f := notes["unknown"]; strings.Contains(f.Note, "untouched") || strings.Contains(f.Note, "active") {
		t.Errorf("undated venv = %q", f.Note)
	}
}

// scratchTemp builds a temp folder with an idle and an active Claude Code
// session, task output, and an old temp file. Sizes: idle session 3000,
// active session 2000 (one old, one fresh file), task output 500, temp 100.
func scratchTemp(t *testing.T) (tmp string, c *Context) {
	t.Helper()
	tmp = t.TempDir()
	old := time.Now().Add(-10 * day)
	files := map[string]int{
		filepath.Join(tmp, "claude", "s", "111", "scratchpad", "clone", "big.bin"): 3000,
		filepath.Join(tmp, "claude", "s", "222", "scratchpad", "clone", "old.bin"): 1000,
		filepath.Join(tmp, "claude", "s", "222", "scratchpad", "notes.md"):         1000,
		filepath.Join(tmp, "claude", "abc123", "sess-1", "tasks", "out.txt"):       500,
		filepath.Join(tmp, "stale.tmp"):                                            100,
	}
	for f, n := range files {
		mk(t, f, n)
	}
	_ = filepath.WalkDir(tmp, func(p string, _ os.DirEntry, _ error) error { return os.Chtimes(p, old, old) })
	now := time.Now()
	_ = os.Chtimes(filepath.Join(tmp, "claude", "s", "222", "scratchpad", "notes.md"), now, now)
	c = DefaultContext(context.Background())
	c.TempDir = tmp
	c.Home = t.TempDir()
	c.Getenv = func(string) string { return "" }
	return tmp, c
}

func TestClaudeScratchOffersIdleSessionsWhole(t *testing.T) {
	tmp, c := scratchTemp(t)
	rep, err := Run(context.Background(), Options{Only: []string{"claude-scratchpad", "temp"}, Guard: plan.NewGuard()}, c)
	if err != nil {
		t.Fatal(err)
	}
	var scratch, temp *Finding
	for i := range rep.Findings {
		switch rep.Findings[i].Detector {
		case "claude-scratchpad":
			scratch = &rep.Findings[i]
		case "temp":
			temp = &rep.Findings[i]
		}
	}
	if scratch == nil || temp == nil {
		t.Fatalf("findings = %+v", rep.Findings)
	}
	if scratch.Size != 3500 || scratch.Held != 5500 || scratch.Depth != 2 || scratch.Safety != Review {
		t.Errorf("scratchpad = %+v", *scratch)
	}
	if !strings.Contains(scratch.Note, "2 session folder(s) untouched for 5 days") || !strings.Contains(scratch.Note, "1 newer kept whole") {
		t.Errorf("note = %q", scratch.Note)
	}
	// The temp clear leaves Claude's folder to its own detector.
	if temp.Size != 100 || len(temp.Except) != 1 || temp.Except[0] != filepath.Join(tmp, "claude") {
		t.Errorf("temp = %+v", *temp)
	}
	// Both fit in one plan without overlapping.
	p := plan.New("t", "t")
	if errs := AddToPlan(p, plan.NewGuard(), []Finding{*temp, *scratch}, false); len(errs) > 0 {
		t.Fatalf("AddToPlan: %v", errs)
	}
	if p.Actions[1].Depth != 2 || p.TotalSize() != 3600 {
		t.Errorf("actions = %+v", p.Actions)
	}
}

func TestClaudeScratchIdleDaysOverride(t *testing.T) {
	_, c := scratchTemp(t)
	// Only things untouched for 20 days count: nothing here is that old.
	rep, err := Run(context.Background(), Options{Only: []string{"claude-scratchpad"}, Guard: plan.NewGuard(),
		Idle: map[string]time.Duration{"claude-scratchpad": 20 * day}}, c)
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Findings) != 0 {
		t.Errorf("findings with a 20-day idle rule = %+v", rep.Findings)
	}
}

// While protected, the scratchpad is reported with its full size and what
// could be cleared, but offered for nothing.
func TestClaudeScratchProtectedReportsSize(t *testing.T) {
	tmp, c := scratchTemp(t)
	g := plan.NewGuard()
	g.ProtectNamed(filepath.Join(tmp, "claude"), "Claude Code scratchpad")
	rep, err := Run(context.Background(), Options{Only: []string{"claude-scratchpad", "temp"}, Guard: g}, c)
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Protected) != 1 {
		t.Fatalf("protected = %+v", rep.Protected)
	}
	pr := rep.Protected[0]
	if pr.Held != 5500 || pr.Size != 3500 || !strings.Contains(pr.Note, "protected: Claude Code scratchpad") ||
		!strings.Contains(pr.Note, "untouched for 5 days") {
		t.Errorf("protected finding = %+v", pr)
	}
	if rep.Total != 100 {
		t.Errorf("total = %d, want only the temp file", rep.Total)
	}
	for _, f := range rep.Findings {
		if f.Detector == "temp" && !strings.Contains(f.Note, "keeps Claude Code scratchpad") {
			t.Errorf("temp note = %q", f.Note)
		}
	}
}

// recordOf scans root and returns the record a complete scan leaves.
func recordOf(t *testing.T, root string) *scan.State {
	t.Helper()
	var rec *scan.State
	_, err := scan.Run(context.Background(), scan.Options{Root: root, Workers: 2, Save: func(s *scan.State) error {
		if s.Complete() {
			rec = s
		}
		return nil
	}})
	if err != nil || rec == nil {
		t.Fatalf("scan: %v, record %v", err, rec != nil)
	}
	return rec
}

func TestStrayCachesFoundInSavedScans(t *testing.T) {
	old := minStray
	minStray = 1 << 20
	t.Cleanup(func() { minStray = old })
	root := t.TempDir()
	hub := filepath.Join(root, "AI", "hf_cache", "hub")
	mk(t, filepath.Join(hub, "models--org--big", "blobs", "abc"), 3<<20)
	mk(t, filepath.Join(hub, "models--org--big", "snapshots", "rev", "x"), 10)
	mk(t, filepath.Join(hub, ".locks", "models--org--big", "abc.lock"), 10) // no blobs: not a cache root
	uv := filepath.Join(root, "proj", "cache", "uv")
	mk(t, filepath.Join(uv, "CACHEDIR.TAG"), 10)
	mk(t, filepath.Join(uv, "archive-v0", "a"), 1<<20)
	mk(t, filepath.Join(uv, "wheels-v5", "b"), 1<<20)
	npm := filepath.Join(root, "tools", "npm-cache")
	mk(t, filepath.Join(npm, "_cacache", "index-v5", "i"), 10)
	mk(t, filepath.Join(npm, "_cacache", "content-v2", "c"), 2<<20)
	mk(t, filepath.Join(npm, "_logs", "debug.log"), 10)
	// Looks like a uv cache by name but has no tag: left alone.
	mk(t, filepath.Join(root, "fake", "archive-v0", "a"), 2<<20)
	mk(t, filepath.Join(root, "fake", "wheels-v5", "b"), 2<<20)

	rec := recordOf(t, root)
	c := DefaultContext(context.Background())
	rep, err := Run(context.Background(), Options{Only: []string{"stray-caches"}, Records: func() []*scan.State { return []*scan.State{rec} }}, c)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, f := range rep.Findings {
		got[f.Path] = f.Name + " " + f.Safety
	}
	want := map[string]string{
		hub:                            "Hugging Face cache review",
		uv:                             "uv cache safe",
		filepath.Join(npm, "_cacache"): "npm cache safe",
	}
	if len(got) != len(want) {
		t.Errorf("findings = %v", got)
	}
	for p, w := range want {
		if got[p] != w {
			t.Errorf("%s = %q, want %q (all: %v)", p, got[p], w, got)
		}
	}

	// A cache another detector reports is left to it.
	both := dropStrayOverlaps([]Finding{
		{Detector: "stray-caches", Path: hub},
		{Detector: "ml-caches", Path: hub},
		{Detector: "stray-caches", Path: uv},
	})
	if len(both) != 2 || both[0].Detector != "ml-caches" || both[1].Path != uv {
		t.Errorf("overlaps kept: %+v", both)
	}

	// Gone since the scan: not reported.
	if err := os.RemoveAll(hub); err != nil {
		t.Fatal(err)
	}
	rep, _ = Run(context.Background(), Options{Only: []string{"stray-caches"}, Records: func() []*scan.State { return []*scan.State{rec} }}, c)
	for _, f := range rep.Findings {
		if f.Path == hub {
			t.Error("reported a cache that is gone")
		}
	}
}
