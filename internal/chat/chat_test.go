package chat

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bogware/disk-space-cowboy/internal/agent"
	"github.com/bogware/disk-space-cowboy/internal/config"
	"github.com/bogware/disk-space-cowboy/internal/llm"
	"github.com/bogware/disk-space-cowboy/internal/plan"
	"github.com/bogware/disk-space-cowboy/internal/scan"
	"github.com/bogware/disk-space-cowboy/internal/trash"
	"github.com/bogware/disk-space-cowboy/internal/ui"
)

type scripted struct {
	mu     sync.Mutex
	script []llm.Response
	seen   []llm.Request
}

func (s *scripted) Name() string  { return "ollama" }
func (s *scripted) Model() string { return "test" }
func (s *scripted) Chat(_ context.Context, req llm.Request, onText func(string)) (*llm.Response, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.seen = append(s.seen, req)
	if len(s.script) == 0 {
		return nil, errors.New("script exhausted")
	}
	r := s.script[0]
	s.script = s.script[1:]
	r.Message.Role = llm.RoleAssistant
	if onText != nil && r.Message.Text() != "" {
		onText(r.Message.Text())
	}
	return &r, nil
}

func call(name string, args any) llm.Part {
	data, _ := json.Marshal(args)
	return llm.Part{Type: llm.PartToolCall, ToolCallID: "c-" + name, ToolName: name, Args: data}
}

func setup(t *testing.T, script []llm.Response, input string) (Options, *scripted, *bytes.Buffer, *[]string) {
	t.Helper()
	ui.SetColor(false)
	state := t.TempDir()
	var trashed []string
	g := plan.NewGuard()
	ex := plan.NewExecutor(g, plan.NewJournal(state))
	ex.Trash = func(p string) (trash.Record, error) {
		trashed = append(trashed, p)
		return trash.Record{Original: p, TrashedPath: p + ".t", Method: "test"}, os.Remove(p)
	}
	prov := &scripted{script: script}
	out := &bytes.Buffer{}
	opts := Options{
		Cfg: config.Default(), Persona: ui.PersonaLight, StateDir: state, Out: out,
		Deps: agent.Deps{StateDir: state, ScanCache: &scan.Cache{Dir: filepath.Join(state, "c"), TTL: time.Minute},
			Guard: g, Plans: plan.NewStore(state), Executor: ex},
		provider: prov, stdin: strings.NewReader(input),
	}
	return opts, prov, out, &trashed
}

func TestChatTurnAndCommands(t *testing.T) {
	opts, prov, out, _ := setup(t, []llm.Response{
		{Message: llm.Message{Parts: []llm.Part{{Type: llm.PartText, Text: "Howdy partner, all looks fine."}}}, StopReason: llm.StopEnd},
	}, "how are my disks?\n/help\n/usage\n/persona full\n/bogus\n/exit\n")
	if err := Run(opts); err != nil {
		t.Fatal(err)
	}
	got := out.String()
	for _, want := range []string{"Howdy partner", "Commands:", "Session tokens", "Persona set to full", "Unknown command /bogus"} {
		if !strings.Contains(got, want) {
			t.Errorf("output missing %q:\n%s", want, got)
		}
	}
	if len(prov.seen) != 1 {
		t.Fatalf("model calls = %d", len(prov.seen))
	}
	// The session was saved and can be listed and resumed.
	list, err := NewStore(opts.StateDir).List()
	if err != nil || len(list) != 1 || list[0].Title != "how are my disks?" {
		t.Fatalf("sessions = %+v, %v", list, err)
	}
	s, err := NewStore(opts.StateDir).Load("last")
	if err != nil || len(s.Messages) != 2 {
		t.Fatalf("resume = %+v, %v", s, err)
	}
}

func TestChatPlanApproval(t *testing.T) {
	for _, answer := range []string{"n", "a"} {
		dir := t.TempDir()
		victim := filepath.Join(dir, "old.iso")
		if err := os.WriteFile(victim, make([]byte, 2048), 0o644); err != nil {
			t.Fatal(err)
		}
		opts, prov, out, trashed := setup(t, []llm.Response{
			{Message: llm.Message{Parts: []llm.Part{call("propose_plan", map[string]any{
				"title": "Clear old ISO", "items": []map[string]any{{"path": victim, "action": "trash"}}})}}, StopReason: llm.StopToolUse},
			{Message: llm.Message{Parts: []llm.Part{{Type: llm.PartText, Text: "Done."}}}, StopReason: llm.StopEnd},
		}, "tidy up\n"+answer+"\n/exit\n")
		if err := Run(opts); err != nil {
			t.Fatal(err)
		}
		got := out.String()
		if os.Getenv("CHAT_TEST_SHOW") != "" {
			t.Log("\n" + got)
		}
		if !strings.Contains(got, "Clear old ISO") || !strings.Contains(got, "old.iso") {
			t.Errorf("plan not shown:\n%s", got)
		}
		result := prov.seen[1].Messages[len(prov.seen[1].Messages)-1].Parts[0].Text
		_, statErr := os.Stat(victim)
		if answer == "a" {
			if len(*trashed) != 1 || statErr == nil || !strings.Contains(result, "approved") {
				t.Errorf("approve: trashed=%v stat=%v result=%s", *trashed, statErr, result)
			}
		} else {
			if len(*trashed) != 0 || statErr != nil || !strings.Contains(result, "declined") {
				t.Errorf("decline: trashed=%v stat=%v result=%s", *trashed, statErr, result)
			}
		}
	}
}
