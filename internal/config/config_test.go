package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLoadMissingGivesDefaults(t *testing.T) {
	cfg, err := Load(filepath.Join(t.TempDir(), "nope.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Persona != "light" || cfg.DefaultProvider != ProviderAnthropic || cfg.StaleDays != 180 {
		t.Errorf("defaults = %+v", cfg)
	}
	if cfg.ScanCacheTTL() != 15*time.Minute || !cfg.OneFileSystem() {
		t.Errorf("scan defaults: ttl=%v ofs=%v", cfg.ScanCacheTTL(), cfg.OneFileSystem())
	}
}

func TestProviderDefaults(t *testing.T) {
	cfg := Default()
	if p := cfg.Provider(ProviderOllama); p.Privacy != PrivacyFull || p.Model != DefaultModels[ProviderOllama] {
		t.Errorf("ollama = %+v", p)
	}
	for _, n := range []string{ProviderAnthropic, ProviderOpenAI, ProviderBedrock} {
		p := cfg.Provider(n)
		if p.Privacy != PrivacyStandard || p.Model != DefaultModels[n] || p.MaxTokens <= 0 {
			t.Errorf("%s = %+v", n, p)
		}
	}
}

func TestSetSaveLoadRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub", "config.yaml")
	cfg := Default()
	for k, v := range map[string]string{
		"persona":                        "full",
		"default_provider":               "ollama",
		"providers.ollama.model":         "llama3.1:8b",
		"providers.openai.privacy":       "strict",
		"providers.bedrock.region":       "us-west-2",
		"providers.anthropic.max_tokens": "4096",
		"scan.cache_ttl":                 "1h",
		"scan.one_file_system":           "false",
		"stale_days":                     "90",
	} {
		if err := cfg.Set(k, v); err != nil {
			t.Fatalf("Set(%s): %v", k, err)
		}
	}
	if err := cfg.Save(path); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(path)
	if !strings.Contains(string(data), "API keys never go here") {
		t.Error("missing header")
	}
	got, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if got.Persona != "full" || got.DefaultProvider != "ollama" || got.StaleDays != 90 {
		t.Errorf("loaded %+v", got)
	}
	if got.Provider("ollama").Model != "llama3.1:8b" || got.Provider("openai").Privacy != "strict" ||
		got.Provider("bedrock").Region != "us-west-2" || got.Provider("anthropic").MaxTokens != 4096 {
		t.Errorf("providers = %+v", got.Providers)
	}
	if got.ScanCacheTTL() != time.Hour || got.OneFileSystem() {
		t.Errorf("scan = %+v", got.Scan)
	}
}

func TestSetRejectsBadValues(t *testing.T) {
	cfg := Default()
	for k, v := range map[string]string{
		"persona":                     "loud",
		"default_provider":            "gemini",
		"providers.openai.privacy":    "none",
		"providers.nope.model":        "x",
		"scan.cache_ttl":              "soon",
		"stale_days":                  "-3",
		"unknown.key":                 "1",
		"idle_days.claude-scratchpad": "0",
		"idle_days.nope":              "3",
	} {
		if err := cfg.Set(k, v); err == nil {
			t.Errorf("Set(%s, %s) accepted", k, v)
		}
	}
}

func TestLoadRejectsInvalidFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "c.yaml")
	if err := os.WriteFile(path, []byte("persona: shouty\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path); err == nil {
		t.Error("invalid persona accepted")
	}
}

func TestProtectSets(t *testing.T) {
	cfg := Default()
	for _, id := range ProtectSetIDs() {
		if !cfg.Protected(id) {
			t.Errorf("%s not protected by default", id)
		}
		if len(LookupProtectSet(id).Paths()) == 0 {
			t.Errorf("%s resolves no paths", id)
		}
	}
	if err := cfg.Set("protect.claude-scratchpad", "off"); err != nil {
		t.Fatal(err)
	}
	if cfg.Protected("claude-scratchpad") || !cfg.Protected("claude-sessions") {
		t.Errorf("protect = %v", cfg.Protect)
	}
	if err := cfg.Set("protect.nope", "true"); err == nil {
		t.Error("unknown set accepted")
	}
	if err := cfg.Set("protect.claude-sessions", "maybe"); err == nil {
		t.Error("non-boolean accepted")
	}
	path := filepath.Join(t.TempDir(), "c.yaml")
	if err := os.WriteFile(path, []byte("protect:\n  claude-sesions: false\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path); err == nil {
		t.Error("misspelled set in config file accepted")
	}
}

func TestClaudeConfigDirEnv(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", dir)
	paths := LookupProtectSet("claude-sessions").Paths()
	if len(paths) == 0 || filepath.Dir(paths[0]) != filepath.Clean(dir) {
		t.Errorf("paths = %v", paths)
	}
}

func TestIdleDays(t *testing.T) {
	cfg := Default()
	if got := cfg.Idle("claude-scratchpad"); got != 5 {
		t.Errorf("scratchpad default = %d, want 5", got)
	}
	if got := cfg.Idle("claude-sessions"); got != 30 {
		t.Errorf("sessions default = %d, want 30", got)
	}
	if err := cfg.Set("idle_days.claude-scratchpad", "2"); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "c.yaml")
	if err := cfg.Save(path); err != nil {
		t.Fatal(err)
	}
	back, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := back.Idle("claude-scratchpad"); got != 2 {
		t.Errorf("after round trip = %d, want 2", got)
	}
	if err := os.WriteFile(path, []byte("idle_days:\n  claude-scratchpad: -1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path); err == nil {
		t.Error("negative idle_days accepted")
	}
}

func TestScanGentle(t *testing.T) {
	c := Default()
	if c.Scan.Gentle {
		t.Fatal("gentle by default")
	}
	if err := c.Set("scan.gentle", "true"); err != nil || !c.Scan.Gentle {
		t.Fatalf("set: %v, gentle %v", err, c.Scan.Gentle)
	}
	if err := c.Set("scan.gentle", "maybe"); err == nil {
		t.Fatal("bad value accepted")
	}
}
