package plan

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/bogware/disk-space-cowboy/internal/trash"
)

func TestGuardRejectsDangerousPaths(t *testing.T) {
	g := NewGuard()
	home, _ := os.UserHomeDir()
	bad := []string{home, filepath.Dir(home), filepath.Join(home, ".ssh", "id_ed25519"), filepath.Join(home, "Documents")}
	if runtime.GOOS == "windows" {
		bad = append(bad, `C:\`, `C:\Windows\System32`, os.Getenv("ProgramFiles"))
	} else {
		bad = append(bad, "/", "/usr/lib", "/etc/passwd")
	}
	for _, p := range bad {
		if p == "" {
			continue
		}
		if err := g.Check(p); err == nil {
			t.Errorf("Check(%q) allowed a protected path", p)
		}
	}
	ok := []string{filepath.Join(home, "Downloads", "movie.mkv"), filepath.Join(home, "code", "proj", "node_modules")}
	for _, p := range ok {
		if err := g.Check(p); err != nil {
			t.Errorf("Check(%q) = %v, want allowed", p, err)
		}
	}
}

func TestGuardExtraTrees(t *testing.T) {
	dir := t.TempDir()
	g := NewGuard(dir)
	if err := g.Check(filepath.Join(dir, "x")); err == nil {
		t.Fatal("extra protected tree not enforced")
	}
}

func newTestExecutor(t *testing.T) (*Executor, *[]string) {
	t.Helper()
	var trashed []string
	j := &Journal{Path: filepath.Join(t.TempDir(), "journal.jsonl")}
	e := &Executor{
		Guard:   NewGuard(),
		Journal: j,
		Trash: func(p string) (trash.Record, error) {
			trashed = append(trashed, p)
			dest := p + ".trashed"
			if err := os.Rename(p, dest); err != nil {
				return trash.Record{}, err
			}
			return trash.Record{Original: p, TrashedPath: dest, Method: "test"}, nil
		},
		Remove:     os.RemoveAll,
		Run:        func(context.Context, []string) error { return nil },
		EmptyTrash: func() error { return nil },
	}
	return e, &trashed
}

func TestApplyAndUndo(t *testing.T) {
	dir := t.TempDir()
	f1 := filepath.Join(dir, "one.bin")
	f2 := filepath.Join(dir, "two.bin")
	sub := filepath.Join(dir, "cache")
	for _, f := range []string{f1, f2, filepath.Join(sub, "c.dat")} {
		_ = os.MkdirAll(filepath.Dir(f), 0o755)
		if err := os.WriteFile(f, make([]byte, 100), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	g := NewGuard()
	p := New("test", "test")
	if _, err := p.AddPath(g, KindTrash, f1, "dup", "duplicate", -1); err != nil {
		t.Fatal(err)
	}
	if _, err := p.AddPath(g, KindTrash, f2, "dup", "duplicate", -1); err != nil {
		t.Fatal(err)
	}
	a, err := p.AddPath(g, KindDelete, sub, "cache", "cache", -1)
	if err != nil {
		t.Fatal(err)
	}
	if a.Size != 100 {
		t.Fatalf("dir size = %d", a.Size)
	}
	if _, err := p.AddPath(g, KindTrash, filepath.Join(sub, "c.dat"), "x", "x", -1); err == nil {
		t.Fatal("overlapping path accepted")
	}

	e, trashed := newTestExecutor(t)
	// Modify f2 after planning: it must be skipped.
	time.Sleep(10 * time.Millisecond)
	if err := os.WriteFile(f2, make([]byte, 200), 0o644); err != nil {
		t.Fatal(err)
	}
	rep := e.Apply(context.Background(), p, []int{1, 2, 3}, nil)
	if rep.OK != 2 || rep.Skipped != 1 {
		t.Fatalf("report = %+v", rep)
	}
	if len(*trashed) != 1 || !samePath((*trashed)[0], Canonical(f1)) {
		t.Fatalf("trashed = %v", *trashed)
	}
	if _, err := os.Stat(sub); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("delete action did not remove dir")
	}
	if p.Status != StatusPartial {
		t.Fatalf("status = %s", p.Status)
	}

	restored, failed, err := Undo(e.Journal, "")
	if err != nil || len(failed) != 0 || len(restored) != 1 {
		t.Fatalf("undo restored=%v failed=%v err=%v", restored, failed, err)
	}
	if _, err := os.Stat(f1); err != nil {
		t.Fatal("f1 not restored")
	}
	if _, _, err := Undo(e.Journal, ""); err == nil {
		t.Fatal("second undo should have nothing to do")
	}
}

func TestApplyOnlySelected(t *testing.T) {
	dir := t.TempDir()
	f := filepath.Join(dir, "keep.txt")
	_ = os.WriteFile(f, []byte("x"), 0o644)
	p := New("t", "t")
	if _, err := p.AddPath(NewGuard(), KindDelete, f, "", "", -1); err != nil {
		t.Fatal(err)
	}
	e, _ := newTestExecutor(t)
	rep := e.Apply(context.Background(), p, nil, nil)
	if len(rep.Results) != 0 {
		t.Fatal("executed unselected action")
	}
	if _, err := os.Stat(f); err != nil {
		t.Fatal("file removed without approval")
	}
}

func TestStoreRoundTrip(t *testing.T) {
	s := &Store{Dir: t.TempDir()}
	p := New("hello", "cli")
	p.AddCommand([]string{"go", "clean", "-cache"}, 10, "build cache", "go-build")
	if err := s.Save(p); err != nil {
		t.Fatal(err)
	}
	got, err := s.Load("last")
	if err != nil || got.ID != p.ID || got.Actions[0].Command[1] != "clean" {
		t.Fatalf("load = %+v err=%v", got, err)
	}
	if _, err := s.Load("../etc"); err == nil {
		t.Fatal("path traversal id accepted")
	}
}

// TestRealTrashApplyAndUndo runs a plan through the real OS trash and undoes
// it. Opt-in outside Linux (where XDG trash is redirected to a temp dir).
func TestRealTrashApplyAndUndo(t *testing.T) {
	if runtime.GOOS == "linux" {
		t.Setenv("XDG_DATA_HOME", t.TempDir())
	} else if os.Getenv("DSCOWBOY_TEST_REAL_TRASH") != "1" {
		t.Skip("set DSCOWBOY_TEST_REAL_TRASH=1 to exercise the real OS trash")
	}
	dir := t.TempDir()
	file := filepath.Join(dir, "dscowboy-plan-test.txt")
	sub := filepath.Join(dir, "dscowboy-plan-test-dir")
	if err := os.WriteFile(file, []byte("plan test"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sub, "inner.txt"), []byte("inner"), 0o644); err != nil {
		t.Fatal(err)
	}

	g := NewGuard()
	p := New("real trash test", "test")
	for _, path := range []string{file, sub} {
		if _, err := p.AddPath(g, KindTrash, path, "test", "test", -1); err != nil {
			t.Fatal(err)
		}
	}
	j := NewJournal(t.TempDir())
	rep := NewExecutor(g, j).Apply(context.Background(), p, []int{1, 2}, nil)
	for _, r := range rep.Results {
		if !r.OK {
			t.Fatalf("action %d failed: %s", r.ActionID, r.Error)
		}
	}
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Fatalf("file still present: %v", err)
	}
	restored, failed, err := Undo(j, "")
	if err != nil || len(failed) > 0 || len(restored) != 2 {
		t.Fatalf("undo: restored=%d failed=%v err=%v", len(restored), failed, err)
	}
	if data, err := os.ReadFile(filepath.Join(sub, "inner.txt")); err != nil || string(data) != "inner" {
		t.Errorf("folder not restored: %v", err)
	}
	if data, err := os.ReadFile(file); err != nil || string(data) != "plan test" {
		t.Errorf("file not restored: %v", err)
	}
	// Undoing twice finds nothing left to restore.
	if _, _, err := Undo(j, ""); err == nil {
		t.Error("second undo should have nothing to do")
	}
}

func TestClearKeepsProtectedItems(t *testing.T) {
	dir := t.TempDir()
	old := time.Now().Add(-72 * time.Hour)
	files := map[string]bool{ // path -> should survive
		filepath.Join(dir, "a.tmp"):                  false,
		filepath.Join(dir, "claude", "s", "note.md"): true,
		filepath.Join(dir, "nest", "z.tmp"):          false,
		filepath.Join(dir, "nest", "keep", "y.dat"):  true,
	}
	for f := range files {
		if err := os.MkdirAll(filepath.Dir(f), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(f, make([]byte, 100), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	_ = filepath.WalkDir(dir, func(p string, _ fs.DirEntry, _ error) error {
		return os.Chtimes(p, old, old)
	})
	g := NewGuard()
	g.ProtectNamed(filepath.Join(dir, "claude"), "Claude Code scratchpad")
	g.ProtectNamed(filepath.Join(dir, "nest", "keep"), "Kept")

	if err := g.CheckContents(dir); err != nil {
		t.Fatalf("CheckContents refused a dir holding protected items: %v", err)
	}
	if err := g.CheckContents(os.TempDir()); err != nil {
		t.Fatalf("CheckContents refused the temp dir: %v", err)
	}
	if err := g.CheckContents(filepath.Join(dir, "claude")); err == nil {
		t.Fatal("CheckContents allowed clearing a protected tree")
	}
	if got := ClearableSizeGuarded(dir, 24*time.Hour, g); got != 200 {
		t.Fatalf("ClearableSizeGuarded = %d, want 200", got)
	}
	if got := ClearableSize(dir, 24*time.Hour); got != 400 {
		t.Fatalf("ClearableSize = %d, want 400", got)
	}
	if kept := g.KeptWithin(dir); len(kept) != 2 {
		t.Fatalf("KeptWithin = %v", kept)
	}

	p := New("t", "t")
	if _, err := p.AddClear(g, dir, "temp", "temp", 24*time.Hour, -1); err != nil {
		t.Fatal(err)
	}
	if p.Actions[0].Size != 200 {
		t.Fatalf("planned size = %d", p.Actions[0].Size)
	}
	e, _ := newTestExecutor(t)
	e.Guard = g
	rep := e.Apply(context.Background(), p, []int{1}, nil)
	if rep.OK != 1 || rep.Freed != 200 {
		t.Fatalf("report = %+v", rep)
	}
	for f, survive := range files {
		_, err := os.Stat(f)
		if exists := err == nil; exists != survive {
			t.Errorf("%s exists=%v, want %v", f, exists, survive)
		}
	}
}

func TestClearKeepsFoldersWithFreshContents(t *testing.T) {
	dir := t.TempDir()
	old := time.Now().Add(-72 * time.Hour)
	stale := filepath.Join(dir, "stale", "f.dat")
	live := filepath.Join(dir, "live", "deep", "session.log")
	for _, f := range []string{stale, live} {
		if err := os.MkdirAll(filepath.Dir(f), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(f, make([]byte, 100), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// Every folder looks old; only the file deep inside "live" is fresh.
	for _, p := range []string{stale, filepath.Join(dir, "stale"), filepath.Join(dir, "live"), filepath.Join(dir, "live", "deep")} {
		_ = os.Chtimes(p, old, old)
	}
	if got := ClearableSize(dir, 24*time.Hour); got != 100 {
		t.Fatalf("ClearableSize = %d, want 100 (live folder kept)", got)
	}
	freed, _, err := clearDir(context.Background(), dir, 24*time.Hour, 1, nil, os.RemoveAll)
	if err != nil || freed != 100 {
		t.Fatalf("clearDir = %d, %v", freed, err)
	}
	if _, err := os.Stat(live); err != nil {
		t.Fatal("a folder with fresh contents was cleared")
	}
	if _, err := os.Stat(stale); err == nil {
		t.Fatal("stale folder survived")
	}
}

func TestCommandErrorSaysWhatHappened(t *testing.T) {
	exit1 := errors.New("exit status 1")
	live := context.Background()

	// A plain failure keeps the tool's own message, UTF-16 from wsl.exe included.
	utf16 := []byte{0xff, 0xfe, 'n', 0, 'o', 0, ' ', 0, 'W', 0, 'S', 0, 'L', 0}
	if got := commandError(live, live, exit1, utf16, time.Minute).Error(); got != "exit status 1: no WSL" {
		t.Errorf("plain failure = %q", got)
	}

	// Ctrl+C: the user should see that, not "exit status 1:".
	parent, cancel := context.WithCancel(live)
	cancel()
	if got := commandError(parent, parent, exit1, nil, time.Minute).Error(); got != "interrupted before it finished" {
		t.Errorf("interrupted = %q", got)
	}

	// A hang hit the time limit.
	cctx, cancel2 := context.WithTimeout(live, time.Nanosecond)
	defer cancel2()
	<-cctx.Done()
	if got := commandError(live, cctx, exit1, nil, 3*time.Minute).Error(); !strings.Contains(got, "did not finish within 3m0s") {
		t.Errorf("timeout = %q", got)
	}

	if commandTimeout([]string{"wsl", "--shutdown"}) >= commandTimeout([]string{"go", "clean", "-cache"}) {
		t.Error("wsl --shutdown should get a shorter time limit")
	}
}

func TestExecutorRejectsUnknownCommands(t *testing.T) {
	e, _ := newTestExecutor(t)
	ran := false
	e.Run = func(context.Context, []string) error { ran = true; return nil }
	p := New("t", "t")
	p.AddCommand([]string{"go", "version"}, 0, "", "")
	rep := e.Apply(context.Background(), p, []int{1}, nil)
	if ran || rep.Skipped != 1 {
		t.Fatalf("unvetted command ran=%v rep=%+v", ran, rep)
	}
	e.AllowCommand = func(a []string) bool { return len(a) == 2 && a[1] == "version" }
	p2 := New("t", "t")
	p2.AddCommand([]string{"go", "version"}, 0, "", "")
	if rep := e.Apply(context.Background(), p2, []int{1}, nil); !ran || rep.OK != 1 {
		t.Fatalf("allowed command did not run: %+v", rep)
	}
}

func TestKeeperMustSurvive(t *testing.T) {
	dir := t.TempDir()
	a := filepath.Join(dir, "a.bin")
	b := filepath.Join(dir, "b.bin")
	for _, f := range []string{a, b} {
		if err := os.WriteFile(f, make([]byte, 50), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	p := New("t", "t")
	act, err := p.AddPath(NewGuard(), KindTrash, b, "dup", "d", -1)
	if err != nil {
		t.Fatal(err)
	}
	act.Keep = a
	if err := os.Remove(a); err != nil {
		t.Fatal(err)
	}
	e, trashed := newTestExecutor(t)
	rep := e.Apply(context.Background(), p, []int{1}, nil)
	if rep.Skipped != 1 || len(*trashed) != 0 {
		t.Fatalf("trashed the last copy: %+v", rep)
	}
}

func TestRetrashAfterUndoIsRestorable(t *testing.T) {
	j := &Journal{Path: filepath.Join(t.TempDir(), "j.jsonl")}
	rec := &trash.Record{Original: "x", TrashedPath: "y"}
	for _, e := range []Entry{
		{PlanID: "p", ActionID: 1, Kind: KindTrash, OK: true, Trash: rec},
		{PlanID: "p", ActionID: 1, Restored: true},
		{PlanID: "p", ActionID: 1, Kind: KindTrash, OK: true, Trash: rec},
	} {
		if err := j.Append(e); err != nil {
			t.Fatal(err)
		}
	}
	r, err := j.Restorable("")
	if err != nil || len(r) != 1 {
		t.Fatalf("restorable = %v %v", r, err)
	}
}

func TestValidateRejectsTamperedPlans(t *testing.T) {
	for _, p := range []*Plan{
		{Actions: []Action{{ID: 1, Kind: "format-disk"}}},
		{Actions: []Action{{ID: 1, Kind: KindDelete, Path: "relative\\path"}}},
		{Actions: []Action{{ID: 1, Kind: KindEmptyTrash}, {ID: 1, Kind: KindEmptyTrash}}},
		{Actions: []Action{{ID: 1, Kind: KindCompact, Path: "ext4.vhdx"}}},
		{Actions: []Action{{ID: 1, Kind: KindCompact, Path: filepath.Join(os.TempDir(), "important.docx")}}},
		{Actions: []Action{{ID: 1, Kind: KindClear, Path: os.TempDir(), Depth: 9}}},
		{Actions: []Action{{ID: 1, Kind: KindClear, Path: filepath.Join(os.TempDir(), "a"), Except: []string{filepath.Join(os.TempDir(), "b")}}}},
		{Actions: []Action{{ID: 1, Kind: KindDelete, Path: filepath.Join(os.TempDir(), "a"), Depth: 2}}},
	} {
		if err := p.Validate(); err == nil {
			t.Errorf("Validate accepted %+v", p.Actions)
		}
	}
}

func TestCompactAction(t *testing.T) {
	disk := filepath.Join(t.TempDir(), "ext4.vhdx")
	if err := os.WriteFile(disk, make([]byte, 5000), 0o644); err != nil {
		t.Fatal(err)
	}
	p := New("compact", "test")
	p.AddCompact(disk, 0, "test")
	p.AddCompact(filepath.Join(t.TempDir(), "missing.vhdx"), 0, "test")
	if err := p.Validate(); err != nil {
		t.Fatal(err)
	}

	e, _ := newTestExecutor(t)
	rep := e.Apply(context.Background(), p, []int{1, 2}, nil)
	if rep.Results[0].OK || !rep.Results[0].Skipped {
		t.Fatalf("without a compactor the action must be skipped: %+v", rep.Results[0])
	}

	p2 := New("compact", "test")
	p2.AddCompact(disk, 0, "test")
	p2.AddCompact(filepath.Join(t.TempDir(), "missing.vhdx"), 0, "test")
	var got []string
	e.Compact = func(_ context.Context, path string) (int64, error) {
		got = append(got, path)
		return 1200, nil
	}
	rep = e.Apply(context.Background(), p2, []int{1, 2}, nil)
	if !rep.Results[0].OK || rep.Results[0].Freed != 3800 {
		t.Fatalf("compact result: %+v", rep.Results[0])
	}
	if !rep.Results[1].Skipped || len(got) != 1 {
		t.Fatalf("a missing disk must be skipped without calling the compactor: %+v, calls %v", rep.Results[1], got)
	}
	if KindCompact.Reversible() {
		t.Fatal("compacting cannot be undone by dscowboy")
	}
}

func TestApplySavesProgressAfterEachAction(t *testing.T) {
	dir := t.TempDir()
	g := NewGuard()
	p := New("test", "test")
	for _, name := range []string{"a", "b", "c"} {
		d := filepath.Join(dir, name)
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(d, "f"), make([]byte, 10), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := p.AddPath(g, KindDelete, d, "x", "x", -1); err != nil {
			t.Fatal(err)
		}
	}
	store := NewStore(t.TempDir())
	if err := store.Save(p); err != nil {
		t.Fatal(err)
	}
	e, _ := newTestExecutor(t)
	// Interrupt the run after the first action, as Ctrl+C or a killed
	// process would; the saved plan must already know what was done.
	ctx, cancel := context.WithCancel(context.Background())
	var saves int
	e.Checkpoint = func(p *Plan) {
		saves++
		if err := store.Save(p); err != nil {
			t.Fatal(err)
		}
		cancel()
	}
	e.Apply(ctx, p, []int{1, 2, 3}, nil)
	if saves != 1 {
		t.Fatalf("checkpoints = %d, want 1 (only actions that ran)", saves)
	}
	saved, err := store.Load(p.ID)
	if err != nil {
		t.Fatal(err)
	}
	if saved.Status != StatusPartial || !saved.Actions[0].Done || saved.Actions[1].Done {
		t.Fatalf("saved status %s, done %v %v", saved.Status, saved.Actions[0].Done, saved.Actions[1].Done)
	}
	if n := len(saved.Remaining().Actions); n != 2 {
		t.Errorf("remaining after interruption = %d, want 2", n)
	}
}

// writeAged creates files of 100 bytes each, sets every file and folder
// under dir to old, then makes the fresh ones new again.
func writeAged(t *testing.T, dir string, files []string, fresh ...string) {
	t.Helper()
	for _, f := range files {
		if err := os.MkdirAll(filepath.Dir(f), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(f, make([]byte, 100), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	old := time.Now().Add(-10 * 24 * time.Hour)
	_ = filepath.WalkDir(dir, func(p string, _ fs.DirEntry, _ error) error {
		return os.Chtimes(p, old, old)
	})
	now := time.Now()
	for _, f := range fresh {
		_ = os.Chtimes(f, now, now)
	}
}

// A depth-2 clear removes or keeps each session folder whole: an idle one
// goes, one with a single fresh file anywhere inside stays complete.
func TestClearAtDepthKeepsActiveSessionsWhole(t *testing.T) {
	dir := t.TempDir()
	idle := filepath.Join(dir, "s", "111", "scratchpad", "repo", "big.bin")
	activeOld := filepath.Join(dir, "s", "222", "scratchpad", "clone", "old.bin")
	activeNew := filepath.Join(dir, "s", "222", "scratchpad", "notes.md")
	task := filepath.Join(dir, "abc", "sess-1", "tasks", "out.txt")
	loose := filepath.Join(dir, "stray.txt")
	writeAged(t, dir, []string{idle, activeOld, activeNew, task, loose}, activeNew)

	c := Clear{OlderThan: 5 * 24 * time.Hour, Depth: 2}
	if got := c.Size(dir, nil); got != 300 {
		t.Fatalf("Size = %d, want 300 (idle session, task folder, stray file)", got)
	}
	if st := c.Stats(dir, nil); st != (ClearStats{Size: 300, Total: 500, Removed: 3, Kept: 1}) {
		t.Fatalf("Stats = %+v", st)
	}
	// At depth 1 the whole "s" folder is one unit and holds a fresh file.
	if got := ClearableSize(dir, 5*24*time.Hour); got != 200 {
		t.Fatalf("depth-1 size = %d, want 200", got)
	}
	p := New("t", "t")
	if _, err := p.AddClearSpec(NewGuard(), dir, "scratch", "claude-scratchpad", c, -1); err != nil {
		t.Fatal(err)
	}
	a := p.Actions[0]
	if a.Depth != 2 || a.Size != 300 || a.Path != Canonical(dir) {
		t.Fatalf("action = %+v", a)
	}
	if want := filepath.Join(a.Path, "*", "*") + " (older than 5 days)"; a.Describe() != want {
		t.Errorf("Describe = %q, want %q", a.Describe(), want)
	}
	e, _ := newTestExecutor(t)
	rep := e.Apply(context.Background(), p, []int{1}, nil)
	if rep.OK != 1 || rep.Freed != 300 {
		t.Fatalf("report = %+v", rep)
	}
	for f, survive := range map[string]bool{idle: false, task: false, loose: false, activeOld: true, activeNew: true} {
		if _, err := os.Stat(f); (err == nil) != survive {
			t.Errorf("%s exists=%v, want %v", f, err == nil, survive)
		}
	}
	// The grouping folders stay.
	if _, err := os.Stat(filepath.Join(dir, "s")); err != nil {
		t.Error("the s folder itself was removed")
	}
}

// A session that comes back to life between planning and running is kept:
// the age rule is applied again when the plan runs.
func TestClearAtDepthRechecksAgeWhenRun(t *testing.T) {
	dir := t.TempDir()
	f := filepath.Join(dir, "s", "111", "scratchpad", "work.bin")
	writeAged(t, dir, []string{f})
	p := New("t", "t")
	if _, err := p.AddClearSpec(NewGuard(), dir, "scratch", "claude-scratchpad", Clear{OlderThan: 5 * 24 * time.Hour, Depth: 2}, -1); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	_ = os.Chtimes(f, now, now)
	e, _ := newTestExecutor(t)
	if rep := e.Apply(context.Background(), p, []int{1}, nil); rep.Freed != 0 {
		t.Fatalf("freed %d from a session that became active", rep.Freed)
	}
	if _, err := os.Stat(f); err != nil {
		t.Fatal("active session was removed")
	}
}

// A clear leaves its Except folders alone, and another action may cover them.
func TestClearExceptLeavesFolderToItsOwnAction(t *testing.T) {
	dir := t.TempDir()
	tmp := filepath.Join(dir, "old.tmp")
	scratch := filepath.Join(dir, "claude", "s", "1", "f.bin")
	writeAged(t, dir, []string{tmp, scratch})
	except := filepath.Join(dir, "claude")

	p := New("t", "t")
	if _, err := p.AddClearSpec(NewGuard(), dir, "temp", "temp", Clear{OlderThan: 24 * time.Hour, Except: []string{except}}, -1); err != nil {
		t.Fatal(err)
	}
	if p.Actions[0].Size != 100 {
		t.Fatalf("temp size = %d, want 100 (scratch left out)", p.Actions[0].Size)
	}
	if want := filepath.Join(p.Actions[0].Path, "*") + " (older than 1 day, except claude)"; p.Actions[0].Describe() != want {
		t.Errorf("Describe = %q, want %q", p.Actions[0].Describe(), want)
	}
	if _, err := p.AddClearSpec(NewGuard(), except, "scratch", "claude-scratchpad", Clear{OlderThan: 5 * 24 * time.Hour, Depth: 2}, -1); err != nil {
		t.Fatalf("a clear of an excepted folder was refused: %v", err)
	}
	// Without the exception, the two would overlap.
	q := New("t", "t")
	if _, err := q.AddClear(NewGuard(), dir, "temp", "temp", 24*time.Hour, -1); err != nil {
		t.Fatal(err)
	}
	if _, err := q.AddClearSpec(NewGuard(), except, "scratch", "x", Clear{Depth: 2}, -1); err == nil {
		t.Fatal("overlapping clears were accepted")
	}
	if _, err := p.AddClearSpec(NewGuard(), dir, "x", "x", Clear{Except: []string{t.TempDir()}}, -1); err == nil {
		t.Fatal("an exception outside the folder was accepted")
	}

	e, _ := newTestExecutor(t)
	rep := e.Apply(context.Background(), p, []int{1}, nil)
	if rep.OK != 1 || rep.Freed != 100 {
		t.Fatalf("report = %+v", rep)
	}
	if _, err := os.Stat(scratch); err != nil {
		t.Fatal("the temp clear removed an excepted folder")
	}
	if err := p.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
}
