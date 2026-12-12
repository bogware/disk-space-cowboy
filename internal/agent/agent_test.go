package agent

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/bogware/disk-space-cowboy/internal/config"
	"github.com/bogware/disk-space-cowboy/internal/llm"
	"github.com/bogware/disk-space-cowboy/internal/plan"
	"github.com/bogware/disk-space-cowboy/internal/scan"
	"github.com/bogware/disk-space-cowboy/internal/trash"
	"github.com/bogware/disk-space-cowboy/internal/ui"
)

// fakeProvider replays scripted responses and records requests.
type fakeProvider struct {
	script []llm.Response
	reqs   []llm.Request
	name   string
}

func (f *fakeProvider) Name() string {
	if f.name != "" {
		return f.name
	}
	return "fake"
}
func (f *fakeProvider) Model() string { return "fake-1" }
func (f *fakeProvider) Chat(_ context.Context, req llm.Request, onText func(string)) (*llm.Response, error) {
	f.reqs = append(f.reqs, req)
	if len(f.script) == 0 {
		return nil, errors.New("script exhausted")
	}
	r := f.script[0]
	f.script = f.script[1:]
	if onText != nil {
		onText(r.Message.Text())
	}
	r.Message.Role = llm.RoleAssistant
	return &r, nil
}

func toolCall(id, name string, args any) llm.Part {
	data, _ := json.Marshal(args)
	return llm.Part{Type: llm.PartToolCall, ToolCallID: id, ToolName: name, Args: data}
}

func reply(stop string, parts ...llm.Part) llm.Response {
	return llm.Response{Message: llm.Message{Parts: parts}, StopReason: stop}
}

func text(s string) llm.Part { return llm.Part{Type: llm.PartText, Text: s} }

type trashed struct{ paths []string }

func testDeps(t *testing.T, tr *trashed) Deps {
	t.Helper()
	state := t.TempDir()
	g := plan.NewGuard()
	ex := plan.NewExecutor(g, plan.NewJournal(state))
	ex.Trash = func(p string) (trash.Record, error) {
		tr.paths = append(tr.paths, p)
		if err := os.Remove(p); err != nil {
			return trash.Record{}, err
		}
		return trash.Record{Original: p, TrashedPath: p + ".trashed", Method: "test"}, nil
	}
	return Deps{StateDir: state, ScanCache: &scan.Cache{Dir: filepath.Join(state, "cache"), TTL: time.Minute},
		Guard: g, Plans: plan.NewStore(state), Executor: ex}
}

func writeFile(t *testing.T, path string, size int) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, make([]byte, size), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestAgentRunsReadOnlyTools(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "big", "movie.mp4"), 300_000)
	writeFile(t, filepath.Join(dir, "small.txt"), 10)

	fp := &fakeProvider{script: []llm.Response{
		reply(llm.StopToolUse, text("Let me look."), toolCall("c1", "scan_directory", map[string]any{"path": dir, "depth": 1}),
			toolCall("c2", "largest_files", map[string]any{"path": dir, "count": 1})),
		reply(llm.StopEnd, text("The big folder holds most of it.")),
	}}
	a := New(fp, NewRedactor(config.PrivacyFull), testDeps(t, &trashed{}), ui.PersonaLight, 1000)
	var started []string
	a.OnToolStart = func(name, _ string) { started = append(started, name) }

	out, err := a.Send(context.Background(), "what's using space?")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "big folder") {
		t.Errorf("out = %q", out)
	}
	if strings.Join(started, ",") != "scan_directory,largest_files" {
		t.Errorf("tools run = %v", started)
	}
	if len(fp.reqs) != 2 {
		t.Fatalf("requests = %d", len(fp.reqs))
	}
	// Second request carries both tool results with matching IDs.
	last := fp.reqs[1].Messages[len(fp.reqs[1].Messages)-1]
	if len(last.Parts) != 2 || last.Parts[0].ToolCallID != "c1" || last.Parts[1].ToolCallID != "c2" {
		t.Fatalf("tool results = %+v", last.Parts)
	}
	if last.Parts[0].IsError || !strings.Contains(last.Parts[0].Text, "big") {
		t.Errorf("scan result = %s", last.Parts[0].Text)
	}
	if !strings.Contains(last.Parts[1].Text, "movie.mp4") {
		t.Errorf("largest result = %s", last.Parts[1].Text)
	}
	if len(fp.reqs[0].Tools) < 8 || !strings.Contains(fp.reqs[0].System, ui.DocName) {
		t.Error("tools or persona missing from request")
	}
}

func TestProposePlanRequiresApproval(t *testing.T) {
	for _, approve := range []bool{false, true} {
		dir := t.TempDir()
		victim := filepath.Join(dir, "old-installer.zip")
		writeFile(t, victim, 5000)
		tr := &trashed{}
		fp := &fakeProvider{script: []llm.Response{
			reply(llm.StopToolUse, toolCall("c1", "propose_plan", map[string]any{
				"title": "Tidy downloads",
				"items": []map[string]any{{"path": victim, "action": "trash", "reason": "old installer"}, {"path": "/definitely/not/here"}},
			})),
			reply(llm.StopEnd, text("ok")),
		}}
		a := New(fp, NewRedactor(config.PrivacyFull), testDeps(t, tr), ui.PersonaOff, 1000)
		var shown *plan.Plan
		a.Approve = func(_ context.Context, p *plan.Plan) ([]int, error) {
			shown = p
			if approve {
				return []int{1}, nil
			}
			return nil, nil
		}
		if _, err := a.Send(context.Background(), "clean up"); err != nil {
			t.Fatal(err)
		}
		if shown == nil || len(shown.Actions) != 1 || shown.Actions[0].Kind != plan.KindTrash {
			t.Fatalf("approval saw %+v", shown)
		}
		result := fp.reqs[1].Messages[len(fp.reqs[1].Messages)-1].Parts[0].Text
		if !strings.Contains(result, "rejected_items") {
			t.Errorf("missing path not reported: %s", result)
		}
		_, statErr := os.Stat(victim)
		if approve {
			if len(tr.paths) != 1 || !os.IsNotExist(statErr) {
				t.Errorf("approved: trashed=%v stat=%v", tr.paths, statErr)
			}
			if !strings.Contains(result, "approved 1 of 1") {
				t.Errorf("result = %s", result)
			}
		} else {
			if len(tr.paths) != 0 || statErr != nil {
				t.Errorf("declined but file changed: trashed=%v stat=%v", tr.paths, statErr)
			}
			if !strings.Contains(result, "declined") {
				t.Errorf("result = %s", result)
			}
			p, err := a.Deps.Plans.Load("last")
			if err != nil || p.Status != plan.StatusDeclined {
				t.Errorf("saved plan = %+v, %v", p, err)
			}
		}
	}
}

func TestProposePlanWithoutApproverOnlySaves(t *testing.T) {
	dir := t.TempDir()
	victim := filepath.Join(dir, "x.bin")
	writeFile(t, victim, 100)
	tr := &trashed{}
	fp := &fakeProvider{script: []llm.Response{
		reply(llm.StopToolUse, toolCall("c1", "propose_plan", map[string]any{"title": "t", "items": []map[string]any{{"path": victim}}})),
		reply(llm.StopEnd, text("saved")),
	}}
	a := New(fp, NewRedactor(config.PrivacyFull), testDeps(t, tr), ui.PersonaOff, 1000)
	if _, err := a.Send(context.Background(), "x"); err != nil {
		t.Fatal(err)
	}
	if len(tr.paths) != 0 {
		t.Error("changed files without an approver")
	}
	if _, err := os.Stat(victim); err != nil {
		t.Error(err)
	}
}

func TestProposePlanRefusesProtected(t *testing.T) {
	home, _ := os.UserHomeDir()
	fp := &fakeProvider{script: []llm.Response{
		reply(llm.StopToolUse, toolCall("c1", "propose_plan", map[string]any{"title": "t", "items": []map[string]any{{"path": home, "action": "delete"}}})),
		reply(llm.StopEnd, text("ok")),
	}}
	a := New(fp, NewRedactor(config.PrivacyFull), testDeps(t, &trashed{}), ui.PersonaOff, 1000)
	asked := false
	a.Approve = func(context.Context, *plan.Plan) ([]int, error) { asked = true; return nil, nil }
	if _, err := a.Send(context.Background(), "delete my home"); err != nil {
		t.Fatal(err)
	}
	if asked {
		t.Error("a plan with only protected paths reached approval")
	}
	result := fp.reqs[1].Messages[len(fp.reqs[1].Messages)-1].Parts[0].Text
	if !strings.Contains(result, "nothing to do") {
		t.Errorf("result = %s", result)
	}
}

func TestRefusalAndErrors(t *testing.T) {
	fp := &fakeProvider{script: []llm.Response{reply(llm.StopRefusal)}}
	a := New(fp, NewRedactor(config.PrivacyFull), testDeps(t, &trashed{}), ui.PersonaOff, 1000)
	if _, err := a.Send(context.Background(), "x"); err == nil || !strings.Contains(err.Error(), "declined") {
		t.Errorf("refusal err = %v", err)
	}

	// A failed first call leaves no dangling user message.
	fp2 := &fakeProvider{}
	a2 := New(fp2, NewRedactor(config.PrivacyFull), testDeps(t, &trashed{}), ui.PersonaOff, 1000)
	if _, err := a2.Send(context.Background(), "x"); err == nil {
		t.Fatal("expected error")
	}
	if len(a2.History) != 0 {
		t.Errorf("history = %d", len(a2.History))
	}

	// Unknown tools and bad arguments become error results, not crashes.
	fp3 := &fakeProvider{script: []llm.Response{
		reply(llm.StopToolUse, toolCall("c1", "rm_rf", nil), toolCall("c2", "scan_directory", map[string]any{"bogus": 1})),
		reply(llm.StopEnd, text("sorry")),
	}}
	a3 := New(fp3, NewRedactor(config.PrivacyFull), testDeps(t, &trashed{}), ui.PersonaOff, 1000)
	if _, err := a3.Send(context.Background(), "x"); err != nil {
		t.Fatal(err)
	}
	parts := fp3.reqs[1].Messages[len(fp3.reqs[1].Messages)-1].Parts
	if !parts[0].IsError || !parts[1].IsError {
		t.Errorf("expected error results: %+v", parts)
	}
}

func TestRedactorStandard(t *testing.T) {
	r := NewRedactor(config.PrivacyStandard)
	if r.home == "" {
		t.Skip("no home")
	}
	p := filepath.Join(r.home, "Videos", "a.mp4")
	got := r.Path(p)
	if strings.Contains(got, r.home) || !strings.HasPrefix(got, "~") {
		t.Errorf("Path = %q", got)
	}
	if back := r.Resolve(got); !strings.EqualFold(back, p) {
		t.Errorf("Resolve = %q, want %q", back, p)
	}
	js, err := r.JSON(map[string]any{"path": p, "note": "user " + r.user + " owns it", "n": 3})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(strings.ToLower(js), strings.ToLower(r.home)) || (len(r.user) >= 3 && strings.Contains(js, r.user)) {
		t.Errorf("JSON leaked: %s", js)
	}
}

func TestRedactorStrict(t *testing.T) {
	r := NewRedactor(config.PrivacyStrict)
	root := filepath.VolumeName(os.TempDir()) + string(filepath.Separator)
	p := filepath.Join(root, "secret-project", "node_modules")
	h := r.Path(p)
	if !strings.HasPrefix(h, "@p1") || strings.Contains(h, "secret") || !strings.Contains(h, "node_modules") {
		t.Errorf("handle = %q", h)
	}
	if r.Path(p) != h {
		t.Error("handles are not stable")
	}
	if got := r.Resolve("@p1"); got != p {
		t.Errorf("Resolve(@p1) = %q", got)
	}
	if got := r.Resolve(h); got != p {
		t.Errorf("Resolve(%s) = %q", h, got)
	}
	if got := r.Reveal("see " + h + " now"); got != "see "+p+" now" {
		t.Errorf("Reveal = %q", got)
	}
	if r.Path(root) != root {
		t.Error("roots should pass through")
	}
	r2 := NewRedactor(config.PrivacyStrict)
	r2.Restore(r.Paths)
	if r2.Resolve("@p1") != p {
		t.Error("Restore lost handles")
	}
}

func TestRedactorFull(t *testing.T) {
	r := NewRedactor(config.PrivacyFull)
	home, _ := os.UserHomeDir()
	if r.Path(home) != home || r.Text(home) != home {
		t.Error("full privacy should not change paths")
	}
}

func TestStrictRedactsPathsInProse(t *testing.T) {
	r := NewRedactor(config.PrivacyStrict)
	var msg string
	if runtime.GOOS == "windows" {
		msg = `refusing: D:\Clients\Acme Corp\taxes.xlsx contains protected location D:\Clients`
	} else {
		msg = "open /srv/clients/acme/taxes.xlsx: permission denied"
	}
	got := r.Text(msg)
	if strings.Contains(got, "Acme") || strings.Contains(got, "acme") || strings.Contains(got, "taxes") {
		t.Fatalf("strict prose leaked a path: %q", got)
	}
	if !strings.Contains(got, "@p") {
		t.Fatalf("no handle in %q", got)
	}
	if back := r.Reveal(got); !strings.Contains(back, "taxes.xlsx") {
		t.Fatalf("Reveal did not restore: %q", back)
	}
}

func TestUsernameMaskedOnlyAsWholeWord(t *testing.T) {
	r := NewRedactor(config.PrivacyStandard)
	r.user = "dev"
	r.home = ""
	got := r.Text("devtools docker#1 /home/dev/x and dev")
	if got != "devtools docker#1 /home/<user>/x and <user>" {
		t.Fatalf("got %q", got)
	}
}

func TestRevealStreamJoinsSplitHandles(t *testing.T) {
	r := NewRedactor(config.PrivacyStrict)
	r.Restore([]string{"/a/first", "/a/second", "/a/third", "/a/4", "/a/5", "/a/6", "/a/7", "/a/8", "/a/9", "/a/10", "/a/11", "/a/twelve.mp4"})
	var out strings.Builder
	s := &RevealStream{R: r, W: &out}
	for _, c := range []string{"see @p1", "2[.mp4] and @", "p2 done"} {
		s.Write(c)
	}
	s.Flush()
	if got := out.String(); got != "see /a/twelve.mp4 and /a/second done" {
		t.Fatalf("got %q", got)
	}
}

func TestSwitchingProviderOrTighteningPrivacyResetsHistory(t *testing.T) {
	a := New(&fakeProvider{name: "ollama"}, NewRedactor(config.PrivacyFull), Deps{}, ui.PersonaOff, 1000)
	a.History = []llm.Message{llm.UserText("hi")}
	a.HistoryProvider, a.HistoryPrivacy = "ollama", config.PrivacyFull
	if a.SetProvider(&fakeProvider{name: "ollama"}, NewRedactor(config.PrivacyFull)) {
		t.Error("same provider and privacy reset the history")
	}
	if !a.SetProvider(&fakeProvider{name: "ollama"}, NewRedactor(config.PrivacyStrict)) || len(a.History) != 0 {
		t.Error("tightening privacy kept less-redacted history")
	}
	a.History = []llm.Message{llm.UserText("hi")}
	a.HistoryProvider, a.HistoryPrivacy = "ollama", config.PrivacyStrict
	if !a.SetProvider(&fakeProvider{name: "anthropic"}, NewRedactor(config.PrivacyStrict)) {
		t.Error("switching provider replayed history to a new provider")
	}
}

func TestOldToolResultsAreTrimmed(t *testing.T) {
	big := strings.Repeat("x", 10_000)
	h := []llm.Message{
		llm.UserText("turn 1"),
		{Role: llm.RoleUser, Parts: []llm.Part{{Type: llm.PartToolResult, ToolCallID: "a", Text: big}}},
		llm.UserText("turn 2"),
		{Role: llm.RoleUser, Parts: []llm.Part{{Type: llm.PartToolResult, ToolCallID: "b", Text: big}}},
		llm.UserText("turn 3"),
		{Role: llm.RoleUser, Parts: []llm.Part{{Type: llm.PartToolResult, ToolCallID: "c", Text: big}}},
	}
	trimOldToolResults(h, 2)
	if len(h[1].Parts[0].Text) >= len(big) {
		t.Error("oldest tool result not trimmed")
	}
	if h[3].Parts[0].Text != big || h[5].Parts[0].Text != big {
		t.Error("recent tool results were trimmed")
	}
}

func TestDecodeCoercesQuotedNumbers(t *testing.T) {
	type args struct {
		Path  string `json:"path"`
		Count int    `json:"count"`
		All   bool   `json:"all"`
		Note  string `json:"note"`
	}
	v, err := decode[args](json.RawMessage(`{"path":"/x","count":"20","all":"true","note":null}`))
	if err != nil || v.Count != 20 || !v.All || v.Path != "/x" {
		t.Fatalf("got %+v, %v", v, err)
	}
	if _, err := decode[args](json.RawMessage(`{"count":"lots"}`)); err == nil {
		t.Fatal("non-numeric count accepted")
	}
	if _, err := decode[args](json.RawMessage(`{"bogus":1}`)); err == nil {
		t.Fatal("unknown field accepted")
	}
}
