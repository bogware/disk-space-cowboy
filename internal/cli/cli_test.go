package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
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
