package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/bogware/disk-space-cowboy/internal/junk"
	"github.com/bogware/disk-space-cowboy/internal/plan"
	"github.com/bogware/disk-space-cowboy/internal/vdisk"
	"github.com/bogware/disk-space-cowboy/internal/volumes"
)

// cliEnv points config, state and cache at a temp dir.
func cliEnv(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("DSCOWBOY_CONFIG", filepath.Join(dir, "config.yaml"))
	t.Setenv("DSCOWBOY_STATE_DIR", filepath.Join(dir, "state"))
	t.Setenv("DSCOWBOY_CACHE_DIR", filepath.Join(dir, "cache"))
	t.Setenv("NO_COLOR", "1")
	return dir
}

func runCLI(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	var out, errw bytes.Buffer
	code := run(context.Background(), args, strings.NewReader(""), &out, &errw)
	return code, out.String(), errw.String()
}

func TestVersionAndUsageErrors(t *testing.T) {
	cliEnv(t)
	if code, out, _ := runCLI(t, "version"); code != ExitOK || !strings.Contains(out, "dscowboy") {
		t.Errorf("version: %d %q", code, out)
	}
	if code, _, _ := runCLI(t, "frobnicate"); code != ExitUsage {
		t.Errorf("unknown command exit = %d", code)
	}
	if code, _, _ := runCLI(t, "scan", "--nope"); code != ExitUsage {
		t.Errorf("unknown flag exit = %d", code)
	}
	if code, _, errs := runCLI(t, "--persona", "loud", "version"); code != ExitUsage || !strings.Contains(errs, "persona") {
		t.Errorf("bad persona: %d %q", code, errs)
	}
}

// pflag treats `quoted` text in a flag's usage as the name of its value, so
// "(see `dscowboy grew`)" printed as "--diff dscowboy grew".
func TestFlagUsageHasNoBackticks(t *testing.T) {
	var walk func(c *cobra.Command)
	walk = func(c *cobra.Command) {
		check := func(f *pflag.Flag) {
			if strings.Contains(f.Usage, "`") {
				t.Errorf("%s --%s: backtick in usage %q", c.CommandPath(), f.Name, f.Usage)
			}
		}
		c.LocalFlags().VisitAll(check)
		c.PersistentFlags().VisitAll(check)
		for _, sub := range c.Commands() {
			walk(sub)
		}
	}
	walk(newRoot(&App{}))
}

func TestOutlookTreatsNoiseAsStable(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	vol := func(perDay float64) volumes.Volume {
		return volumes.Volume{Total: 100 << 30, Free: 50 << 30, Forecast: &volumes.Forecast{BytesPerDay: perDay}}
	}
	if got := outlook(vol(-300)); !strings.Contains(got, "stable") {
		t.Errorf("a few bytes a day = %q, want stable", got)
	}
	if got := outlook(vol(-5 << 30)); !strings.Contains(got, "shrinking 5.00 GB/day") {
		t.Errorf("real shrinkage = %q", got)
	}
}

func TestCompactPlanStopsDockerDesktopFirst(t *testing.T) {
	disks := []vdisk.Disk{
		{Name: "Docker Desktop data", Kind: "docker", Path: `D:\Docker2\DockerDesktopWSL\disk\docker_data.vhdx`, Size: 100 << 30, Used: -1},
		{Name: "Ubuntu", Kind: "wsl", Path: `C:\wsl\ext4.vhdx`, Size: 50 << 30, Used: 20 << 30},
	}
	cmds := func(p *plan.Plan) []string {
		var out []string
		for _, a := range p.Actions {
			if a.Kind == plan.KindCommand {
				out = append(out, strings.Join(a.Command, " "))
			}
		}
		return out
	}
	p := compactPlan(disks, true)
	got := cmds(p)
	if len(got) != 2 || !strings.HasPrefix(got[0], "docker desktop stop") || got[1] != "wsl --shutdown" {
		t.Fatalf("commands = %v; Docker Desktop must be stopped before WSL", got)
	}
	for _, a := range p.Actions {
		if a.Kind == plan.KindCommand && !junk.KnownCommand(a.Command) {
			t.Fatalf("%v is not an allowed command, so it would be refused at run time", a.Command)
		}
	}
	if len(p.Actions) != 4 {
		t.Fatalf("actions = %+v", p.Actions)
	}
	// Not running, or no Docker disk in the plan: nothing to stop.
	if got := cmds(compactPlan(disks, false)); len(got) != 1 || got[0] != "wsl --shutdown" {
		t.Fatalf("Docker not running: %v", got)
	}
	if got := cmds(compactPlan(disks[1:], true)); len(got) != 1 {
		t.Fatalf("WSL-only plan stops Docker: %v", got)
	}
}

func TestScanJSON(t *testing.T) {
	cliEnv(t)
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "a"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "a", "big.bin"), make([]byte, 4096), 0o644); err != nil {
		t.Fatal(err)
	}
	code, out, errs := runCLI(t, "--json", "scan", root)
	if code != ExitOK {
		t.Fatalf("exit %d: %s", code, errs)
	}
	var res struct {
		TotalSize int64 `json:"total_size"`
		Files     int64 `json:"files"`
	}
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		t.Fatalf("bad JSON: %v\n%s", err, out)
	}
	if res.TotalSize != 4096 || res.Files != 1 {
		t.Errorf("scan = %+v", res)
	}
	code, out, _ = runCLI(t, "top", root, "-n", "1")
	if code != ExitOK || !strings.Contains(out, "big.bin") {
		t.Errorf("top: %d %s", code, out)
	}
}

func TestTrashNeedsApproval(t *testing.T) {
	cliEnv(t)
	victim := filepath.Join(t.TempDir(), "victim.txt")
	if err := os.WriteFile(victim, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	code, out, errs := runCLI(t, "trash", victim)
	if code != ExitDeclined {
		t.Errorf("exit = %d, want %d (%s)", code, ExitDeclined, errs)
	}
	if _, err := os.Stat(victim); err != nil {
		t.Fatal("file changed without approval")
	}
	if !strings.Contains(out+errs, "plan apply") {
		t.Errorf("no hint to apply later: %s %s", out, errs)
	}
	// plan apply also refuses without a terminal.
	if code, _, _ := runCLI(t, "plan", "apply", "last"); code == ExitOK {
		t.Error("plan apply succeeded without a terminal")
	}
	if _, err := os.Stat(victim); err != nil {
		t.Fatal("file changed without approval")
	}
	code, out, _ = runCLI(t, "--json", "plan", "list")
	if code != ExitOK || !strings.Contains(out, "victim.txt") {
		t.Errorf("plan list: %d %s", code, out)
	}
}

func TestTrashRefusesProtected(t *testing.T) {
	cliEnv(t)
	home, err := os.UserHomeDir()
	if err != nil {
		t.Skip("no home")
	}
	code, _, errs := runCLI(t, "trash", home)
	if code == ExitOK || code == ExitDeclined {
		t.Errorf("trashing home: exit %d (%s)", code, errs)
	}
}

func TestConfigSetAndProviders(t *testing.T) {
	dir := cliEnv(t)
	if code, _, errs := runCLI(t, "config", "set", "providers.ollama.model", "llama3.1:8b"); code != ExitOK {
		t.Fatalf("config set: %d %s", code, errs)
	}
	if code, _, _ := runCLI(t, "config", "set", "persona", "loud"); code != ExitUsage {
		t.Errorf("bad value exit = %d", code)
	}
	data, err := os.ReadFile(filepath.Join(dir, "config.yaml"))
	if err != nil || !strings.Contains(string(data), "llama3.1:8b") {
		t.Fatalf("config file: %v %s", err, data)
	}
	code, out, _ := runCLI(t, "--json", "providers")
	if code != ExitOK || !strings.Contains(out, "llama3.1:8b") {
		t.Errorf("providers: %d %s", code, out)
	}
	if strings.Contains(out, "sk-") && !strings.Contains(out, "…") {
		t.Error("providers output may leak a key")
	}
}

func TestUndoNothing(t *testing.T) {
	cliEnv(t)
	if code, _, errs := runCLI(t, "undo"); code != ExitFailure || !strings.Contains(errs, "nothing to undo") {
		t.Errorf("undo: %d %s", code, errs)
	}
	if code, out, _ := runCLI(t, "history"); code != ExitOK || !strings.Contains(out, "Nothing") {
		t.Errorf("history: %d %s", code, out)
	}
}

func TestProtectCommandAndInclude(t *testing.T) {
	dir := cliEnv(t)
	code, out, errs := runCLI(t, "protect")
	if code != ExitOK || !strings.Contains(out, "claude-sessions") || !strings.Contains(out, "claude-scratchpad") {
		t.Fatalf("protect: %d %s %s", code, out, errs)
	}
	if code, _, errs := runCLI(t, "protect", "off", "claude-scratchpad"); code != ExitOK {
		t.Fatalf("protect off: %d %s", code, errs)
	}
	data, _ := os.ReadFile(filepath.Join(dir, "config.yaml"))
	if !strings.Contains(string(data), "claude-scratchpad: false") {
		t.Fatalf("config: %s", data)
	}
	if code, _, _ := runCLI(t, "protect", "off", "nope"); code != ExitUsage {
		t.Errorf("unknown set exit = %d", code)
	}
	if code, _, _ := runCLI(t, "--include", "nope", "version"); code != ExitUsage {
		t.Errorf("--include unknown exit = %d", code)
	}
	code, out, _ = runCLI(t, "--json", "--include", "claude-sessions", "protect")
	if code != ExitOK {
		t.Fatalf("json protect: %d", code)
	}
	var res struct {
		Sets []struct {
			ID        string `json:"id"`
			Protected bool   `json:"protected"`
		} `json:"sets"`
	}
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		t.Fatal(err)
	}
	for _, s := range res.Sets {
		if s.Protected {
			t.Errorf("%s still protected (scratchpad off in config, sessions --include)", s.ID)
		}
	}
}

func TestTrashRefusesClaudeSessions(t *testing.T) {
	cliEnv(t)
	cfgDir := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", cfgDir)
	tr := filepath.Join(cfgDir, "projects", "p", "s.jsonl")
	if err := os.MkdirAll(filepath.Dir(tr), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(tr, []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	code, out, errs := runCLI(t, "trash", tr)
	if code == ExitOK || code == ExitDeclined || !strings.Contains(out+errs, "protected") {
		t.Errorf("trash transcript: exit %d %s %s", code, out, errs)
	}
	if _, err := os.Stat(tr); err != nil {
		t.Fatal("transcript touched")
	}
	// With --include the guard lets it through to the (non-interactive) approval step.
	if code, _, errs := runCLI(t, "--include", "claude-sessions", "trash", tr); code != ExitDeclined {
		t.Errorf("trash --include: exit %d %s", code, errs)
	}
	if _, err := os.Stat(tr); err != nil {
		t.Fatal("transcript touched without approval")
	}
}

func TestGrewReportsGrowthSincePreviousScan(t *testing.T) {
	cliEnv(t)
	root := t.TempDir()
	write := func(rel string, size int) {
		p := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, make([]byte, size), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("keep/a.bin", 2<<20)
	code, out, _ := runCLI(t, "grew", root)
	if code != ExitOK || !strings.Contains(out, "No earlier scan") {
		t.Fatalf("first grew: %d %s", code, out)
	}
	write("models/m.bin", 3<<20)
	code, out, errs := runCLI(t, "--json", "grew", root, "--fresh")
	if code != ExitOK {
		t.Fatalf("grew exit %d: %s", code, errs)
	}
	var d struct {
		Delta int64 `json:"delta"`
		Grew  []struct {
			Path string `json:"path"`
			New  bool   `json:"new"`
		} `json:"grew"`
	}
	if err := json.Unmarshal([]byte(out), &d); err != nil {
		t.Fatalf("bad JSON: %v\n%s", err, out)
	}
	if d.Delta != 3<<20 || len(d.Grew) != 1 || !strings.HasSuffix(d.Grew[0].Path, "models") {
		t.Fatalf("grew = %+v", d)
	}
	code, out, _ = runCLI(t, "scan", root, "--diff")
	if code != ExitOK || !strings.Contains(out, "Changes in") || !strings.Contains(out, "models") {
		t.Fatalf("scan --diff: %d %s", code, out)
	}
	if code, _, _ := runCLI(t, "grew", root, "--since", "soon"); code != ExitUsage {
		t.Fatalf("bad --since exit = %d", code)
	}
}

func TestVDisksListsAndNeedsAdmin(t *testing.T) {
	cliEnv(t)
	disk := filepath.Join(t.TempDir(), "ext4.vhdx")
	old := vdiskFinder
	t.Cleanup(func() { vdiskFinder = old })
	vdiskFinder = func(context.Context) ([]vdisk.Disk, error) {
		return []vdisk.Disk{{Name: "Ubuntu", Kind: "wsl", Path: disk, Size: 50 << 30, Used: 20 << 30}}, nil
	}
	code, out, _ := runCLI(t, "vdisks")
	if !vdisk.Supported {
		if code != ExitOK || !strings.Contains(out, "only needed on Windows") {
			t.Fatalf("vdisks off Windows: %d %s", code, out)
		}
		return
	}
	if code != ExitOK || !strings.Contains(out, "Ubuntu") || !strings.Contains(out, "30.0 GB reclaimable") ||
		!strings.Contains(out, "compact vdisk") || !strings.Contains(out, disk) {
		t.Fatalf("vdisks: %d %s", code, out)
	}
	if vdisk.IsElevated() {
		t.Skip("running as Administrator; the not-elevated path cannot be checked")
	}
	code, out, errs := runCLI(t, "vdisks", "compact")
	if code != ExitFailure || !strings.Contains(errs, "Administrator") || !strings.Contains(out, "wsl --shutdown") {
		t.Fatalf("compact without admin: %d\n%s\n%s", code, out, errs)
	}
	if code, _, _ := runCLI(t, "vdisks", "compact", "NoSuchDistro"); code != ExitUsage {
		t.Fatalf("unknown disk name exit = %d", code)
	}
}

func TestCleanSafeOnlyAndUnder(t *testing.T) {
	cliEnv(t)
	root := t.TempDir()
	write := func(p string, size int) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, make([]byte, size), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// An idle project's build output is "safe"; an active one's is "review".
	write(filepath.Join(root, "idle", "package.json"), 10)
	write(filepath.Join(root, "idle", "node_modules", "a.js"), 2<<20)
	old := time.Now().Add(-60 * 24 * time.Hour)
	if err := os.Chtimes(filepath.Join(root, "idle", "package.json"), old, old); err != nil {
		t.Fatal(err)
	}
	write(filepath.Join(root, "active", "package.json"), 10)
	write(filepath.Join(root, "active", "node_modules", "a.js"), 2<<20)

	paths := func(args ...string) []string {
		t.Helper()
		code, out, errs := runCLI(t, append([]string{"--json", "clean", "dev-artifacts", "--root", root}, args...)...)
		if code != ExitOK {
			t.Fatalf("clean %v: exit %d: %s", args, code, errs)
		}
		if strings.Contains(out, "Nothing to clean up.") {
			return nil
		}
		var p plan.Plan
		if err := json.Unmarshal([]byte(out), &p); err != nil {
			t.Fatalf("clean %v: %v\n%s", args, err, out)
		}
		var got []string
		for _, a := range p.Actions {
			got = append(got, filepath.Base(filepath.Dir(a.Path)))
		}
		return got
	}
	if got := paths(); len(got) != 2 {
		t.Errorf("naming the detector should include review findings, got %v", got)
	}
	if got := paths("--safe-only"); len(got) != 1 || got[0] != "idle" {
		t.Errorf("--safe-only = %v, want [idle]", got)
	}
	if got := paths("--under", filepath.Join(root, "active")); len(got) != 1 || got[0] != "active" {
		t.Errorf("--under active = %v", got)
	}
	if got := paths("--under", t.TempDir()); len(got) != 0 {
		t.Errorf("--under elsewhere = %v", got)
	}
	if code, _, _ := runCLI(t, "clean", "--all", "--safe-only"); code != ExitUsage {
		t.Errorf("--all with --safe-only exit = %d", code)
	}
}

func TestProgressLinesWhenNotATerminal(t *testing.T) {
	defer func(d time.Duration) { progressEvery = d }(progressEvery)
	progressEvery = 5 * time.Millisecond
	var errw bytes.Buffer
	app := &App{Err: &errw}
	sp := app.startSpinner(func() string { return "hashing 3 files" })
	time.Sleep(60 * time.Millisecond)
	sp.Stop()
	if !strings.Contains(errw.String(), "hashing 3 files\n") {
		t.Errorf("no progress line written: %q", errw.String())
	}
	errw.Reset()
	app.JSON = true
	sp = app.startSpinner(func() string { return "x" })
	time.Sleep(20 * time.Millisecond)
	sp.Stop()
	if errw.Len() != 0 {
		t.Errorf("JSON mode wrote progress: %q", errw.String())
	}
}

// fakeTemp points the temp folder at a new dir holding Claude Code
// scratchpads: session 111 idle for 10 days (3 MiB), session 222 in use.
func fakeTemp(t *testing.T) string {
	t.Helper()
	tmp := t.TempDir()
	for _, k := range []string{"TMPDIR", "TMP", "TEMP"} {
		t.Setenv(k, tmp)
	}
	idle := filepath.Join(tmp, "claude", "s", "111", "scratchpad", "big.bin")
	busy := filepath.Join(tmp, "claude", "s", "222", "scratchpad", "notes.md")
	for p, n := range map[string]int{idle: 3 << 20, busy: 1 << 20} {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, make([]byte, n), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	old := time.Now().Add(-10 * 24 * time.Hour)
	for _, p := range []string{idle, filepath.Dir(idle), filepath.Dir(filepath.Dir(idle))} {
		_ = os.Chtimes(p, old, old)
	}
	return tmp
}

func TestProtectedScratchpadClearedOnlyWhenNamed(t *testing.T) {
	cliEnv(t)
	tmp := fakeTemp(t)
	scratch := filepath.Join(tmp, "claude")

	// junk lists the protected scratchpad with its full size, offers nothing.
	code, out, errs := runCLI(t, "--json", "junk", "temp")
	if code != ExitOK {
		t.Fatalf("junk: %d %s", code, errs)
	}
	var rep junk.Report
	if err := json.Unmarshal([]byte(out), &rep); err != nil {
		t.Fatal(err)
	}
	// On Unix /tmp is searched too; look only at this test's folder.
	var mine []junk.Finding
	for _, f := range rep.Protected {
		if junk.Within(f.Path, tmp) && f.Detector == "claude-scratchpad" {
			mine = append(mine, f)
		}
	}
	if len(mine) != 1 || mine[0].Held != 4<<20 || mine[0].Size != 3<<20 {
		t.Fatalf("protected = %+v", rep.Protected)
	}
	for _, f := range rep.Findings {
		if f.Detector == "claude-scratchpad" {
			t.Fatalf("protected scratchpad offered: %+v", f)
		}
	}
	code, out, _ = runCLI(t, "junk", "temp")
	if code != ExitOK || !strings.Contains(out, "clear it once with dscowboy clean claude-scratchpad") {
		t.Fatalf("junk text: %s", out)
	}

	// Naming the detector includes it for this run; the plan waits for approval.
	code, out, errs = runCLI(t, "--json", "clean", "claude-scratchpad")
	if code != ExitOK {
		t.Fatalf("clean claude-scratchpad: %d %s", code, errs)
	}
	var p plan.Plan
	if err := json.Unmarshal([]byte(out), &p); err != nil {
		t.Fatalf("bad JSON: %v\n%s", err, out)
	}
	var planned []plan.Action
	for _, a := range p.Actions {
		if junk.Within(a.Path, plan.Canonical(tmp)) {
			planned = append(planned, a)
		}
	}
	if len(planned) != 1 || planned[0].Path != plan.Canonical(scratch) || planned[0].Depth != 2 || planned[0].Size != 3<<20 {
		t.Fatalf("plan = %+v", p.Actions)
	}
	if _, err := os.Stat(filepath.Join(scratch, "s", "111")); err != nil {
		t.Fatal("scratchpad touched without approval")
	}

	// A category never reaches into a protected set.
	code, out, _ = runCLI(t, "--json", "clean", "temp", "--all")
	if code != ExitOK {
		t.Fatalf("clean temp: %d", code)
	}
	if strings.Contains(out, "claude-scratchpad") {
		t.Fatalf("clean temp planned the scratchpad: %s", out)
	}

	// --idle-days raises the bar for one run: nothing is 30 days old.
	code, out, _ = runCLI(t, "clean", "claude-scratchpad", "--idle-days", "30")
	if code != ExitOK || !strings.Contains(out, "Nothing to clean up") || !strings.Contains(out, "used within 30 days") {
		t.Fatalf("clean --idle-days 30: %d %s", code, out)
	}
	if code, _, _ := runCLI(t, "clean", "claude-scratchpad", "--idle-days", "-1"); code != ExitUsage {
		t.Errorf("negative --idle-days exit = %d", code)
	}

	// idle_days in the config does the same from then on.
	if code, _, errs := runCLI(t, "config", "set", "idle_days.claude-scratchpad", "30"); code != ExitOK {
		t.Fatalf("config set: %s", errs)
	}
	code, out, _ = runCLI(t, "clean", "claude-scratchpad")
	if code != ExitOK || !strings.Contains(out, "Nothing to clean up") {
		t.Fatalf("clean with idle_days 30 planned: %s", out)
	}
}

func TestGrewWithoutBaselineShowsRecentWrites(t *testing.T) {
	cliEnv(t)
	root := t.TempDir()
	fresh := filepath.Join(root, "downloads", "new.bin")
	old := filepath.Join(root, "archive", "old.bin")
	for p, n := range map[string]int{fresh: 3 << 20, old: 2 << 20} {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, make([]byte, n), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	past := time.Now().Add(-60 * 24 * time.Hour)
	_ = os.Chtimes(old, past, past)

	code, out, _ := runCLI(t, "grew", root)
	if code != ExitOK || !strings.Contains(out, "No earlier scan") || !strings.Contains(out, "Written in the last 7 days") ||
		!strings.Contains(out, "downloads") || strings.Contains(out, "archive") {
		t.Fatalf("grew without baseline: %d %s", code, out)
	}

	code, out, _ = runCLI(t, "--json", "top", root, "--since", "1d")
	if code != ExitOK {
		t.Fatalf("top --since: %d", code)
	}
	var files []struct {
		Path string `json:"path"`
	}
	if err := json.Unmarshal([]byte(out), &files); err != nil {
		t.Fatal(err)
	}
	if len(files) != 1 || files[0].Path != fresh {
		t.Fatalf("top --since 1d = %+v", files)
	}
	if code, _, _ := runCLI(t, "top", root, "--since", "later"); code != ExitUsage {
		t.Errorf("bad --since exit = %d", code)
	}
}

func TestScratchFolders(t *testing.T) {
	dir := cliEnv(t)
	runs := filepath.Join(t.TempDir(), "runs") // outside dscowboy's own (protected) folders
	old := time.Now().Add(-30 * 24 * time.Hour)
	for _, run := range []string{"run-old", "run-new"} {
		mk := filepath.Join(runs, run, "out", "image.bin")
		if err := os.MkdirAll(filepath.Dir(mk), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(mk, make([]byte, 2<<20), 0o644); err != nil {
			t.Fatal(err)
		}
		if run == "run-old" {
			for _, p := range []string{mk, filepath.Dir(mk), filepath.Join(runs, run)} {
				_ = os.Chtimes(p, old, old)
			}
		}
	}

	if code, out, _ := runCLI(t, "scratch"); code != ExitOK || !strings.Contains(out, "No scratch folders yet") {
		t.Fatalf("empty list: %d %s", code, out)
	}
	if code, _, _ := runCLI(t, "scratch", "add", filepath.VolumeName(dir)+string(filepath.Separator)); code != ExitUsage {
		t.Errorf("a whole drive was accepted: %d", code)
	}
	if code, _, _ := runCLI(t, "scratch", "add", filepath.Join(dir, "missing")); code == ExitOK {
		t.Error("a missing folder was accepted")
	}
	code, out, errs := runCLI(t, "scratch", "add", runs, "--idle-days", "21")
	if code != ExitOK || !strings.Contains(out, "21 days") || !strings.Contains(out, "1 entry untouched for 21 days") {
		t.Fatalf("add: %d %s %s", code, out, errs)
	}

	// clean offers the old run whole and keeps the new one.
	code, out, errs = runCLI(t, "--json", "clean", "scratch-folders")
	if code != ExitOK {
		t.Fatalf("clean: %d %s", code, errs)
	}
	var p plan.Plan
	if err := json.Unmarshal([]byte(out), &p); err != nil {
		t.Fatalf("bad JSON: %v\n%s", err, out)
	}
	if len(p.Actions) != 1 || p.Actions[0].Path != plan.Canonical(runs) || p.Actions[0].Size != 2<<20 ||
		p.Actions[0].Depth > 1 || p.Actions[0].OlderThan != 21*24*time.Hour {
		t.Fatalf("plan = %+v", p.Actions)
	}
	if _, err := os.Stat(filepath.Join(runs, "run-old")); err != nil {
		t.Fatal("deleted without approval")
	}
	// --idle-days for one run: nothing is 60 days old.
	if code, out, _ = runCLI(t, "clean", "scratch-folders", "--idle-days", "60"); code != ExitOK || !strings.Contains(out, "Nothing to clean up") {
		t.Fatalf("clean --idle-days 60: %s", out)
	}

	if code, _, errs = runCLI(t, "scratch", "rm", runs); code != ExitOK {
		t.Fatalf("rm: %s", errs)
	}
	if code, _, _ = runCLI(t, "scratch", "rm", runs); code != ExitUsage {
		t.Errorf("second rm = %d", code)
	}
}
