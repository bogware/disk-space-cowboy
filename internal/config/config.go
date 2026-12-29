package config

import (
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/goccy/go-yaml"
)

// Privacy levels control what metadata is sent to a model provider.
const (
	PrivacyStrict   = "strict"
	PrivacyStandard = "standard"
	PrivacyFull     = "full"
)

// Provider names.
const (
	ProviderAnthropic = "anthropic"
	ProviderBedrock   = "bedrock"
	ProviderOpenAI    = "openai"
	ProviderOllama    = "ollama"
)

// ProviderNames lists supported providers in display order.
var ProviderNames = []string{ProviderAnthropic, ProviderOpenAI, ProviderBedrock, ProviderOllama}

// ProviderConfig configures one LLM provider.
type ProviderConfig struct {
	Model     string `yaml:"model,omitempty" json:"model,omitempty"`
	Privacy   string `yaml:"privacy,omitempty" json:"privacy,omitempty"`
	MaxTokens int    `yaml:"max_tokens,omitempty" json:"max_tokens,omitempty"`
	// BaseURL overrides the API endpoint (OpenAI-compatible gateways, proxies, Ollama host).
	BaseURL string `yaml:"base_url,omitempty" json:"base_url,omitempty"`
	// Region and Profile apply to Bedrock.
	Region  string `yaml:"region,omitempty" json:"region,omitempty"`
	Profile string `yaml:"profile,omitempty" json:"profile,omitempty"`
}

// ScanConfig configures filesystem scanning.
type ScanConfig struct {
	Exclude       []string `yaml:"exclude,omitempty" json:"exclude,omitempty"`
	OneFileSystem *bool    `yaml:"one_file_system,omitempty" json:"one_file_system,omitempty"`
	CacheTTL      string   `yaml:"cache_ttl,omitempty" json:"cache_ttl,omitempty"`
	Workers       int      `yaml:"workers,omitempty" json:"workers,omitempty"`
	// Gentle makes every scan go easy on the disk (as --gentle does).
	Gentle bool `yaml:"gentle,omitempty" json:"gentle,omitempty"`
}

// Config is the on-disk configuration.
type Config struct {
	Persona         string                    `yaml:"persona,omitempty" json:"persona,omitempty"`
	DefaultProvider string                    `yaml:"default_provider,omitempty" json:"default_provider,omitempty"`
	Providers       map[string]ProviderConfig `yaml:"providers,omitempty" json:"providers,omitempty"`
	Scan            ScanConfig                `yaml:"scan,omitempty" json:"scan,omitempty"`
	ProtectedPaths  []string                  `yaml:"protected_paths,omitempty" json:"protected_paths,omitempty"`
	// Protect switches built-in protection sets (see ProtectSets) on or off.
	Protect map[string]bool `yaml:"protect,omitempty" json:"protect,omitempty"`
	// IdleDays sets, per protection set, how many days its items must sit
	// untouched before a cleanup that includes the set offers them.
	IdleDays  map[string]int `yaml:"idle_days,omitempty" json:"idle_days,omitempty"`
	StaleDays int            `yaml:"stale_days,omitempty" json:"stale_days,omitempty"`
	// Scratch lists folders of rolling work (runs, renders, experiments)
	// whose entries are offered once untouched for their idle days.
	Scratch []ScratchRule `yaml:"scratch,omitempty" json:"scratch,omitempty"`
}

// ScratchRule declares a scratch folder: each entry directly inside it is
// offered, whole, once nothing in it has changed for IdleDays.
type ScratchRule struct {
	Path     string `yaml:"path" json:"path"`
	IdleDays int    `yaml:"idle_days,omitempty" json:"idle_days,omitempty"`
}

// DefaultScratchIdleDays is a scratch rule's idle period when it sets none.
const DefaultScratchIdleDays = 14

// Idle returns the rule's idle period in days.
func (r ScratchRule) Idle() int {
	if r.IdleDays > 0 {
		return r.IdleDays
	}
	return DefaultScratchIdleDays
}

// DefaultModels are the balanced-tier models used when none is configured.
var DefaultModels = map[string]string{
	ProviderAnthropic: "claude-sonnet-5-5",
	ProviderBedrock:   "anthropic.claude-sonnet-5-5",
	ProviderOpenAI:    "gpt-6.2-sol",
	ProviderOllama:    "qwen3:8b",
}

// Default returns a config populated with defaults.
func Default() *Config {
	return &Config{
		Persona:         "light",
		DefaultProvider: ProviderAnthropic,
		Providers:       map[string]ProviderConfig{},
		StaleDays:       180,
	}
}

// Load reads the config file at path. A missing file yields defaults.
func Load(path string) (*Config, error) {
	cfg := Default()
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return cfg, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read config: %w", err)
	}
	if err := yaml.Unmarshal(data, cfg); err != nil {
		return nil, fmt.Errorf("parse config %s: %w", path, err)
	}
	if cfg.Providers == nil {
		cfg.Providers = map[string]ProviderConfig{}
	}
	if err := cfg.Validate(); err != nil {
		return nil, fmt.Errorf("config %s: %w", path, err)
	}
	return cfg, nil
}

// Save writes the config to path with owner-only permissions.
func (c *Config) Save(path string) error {
	if err := c.Validate(); err != nil {
		return err
	}
	if err := EnsureDir(filepath.Dir(path)); err != nil {
		return err
	}
	data, err := yaml.Marshal(c)
	if err != nil {
		return err
	}
	header := "# Disk Space Cowboy configuration. API keys never go here:\n" +
		"# use environment variables or `dscowboy auth set <provider>`.\n"
	return writeFileAtomic(path, append([]byte(header), data...), 0o600)
}

// Validate checks enumerated fields.
func (c *Config) Validate() error {
	switch c.Persona {
	case "", "off", "light", "full":
	default:
		return fmt.Errorf("persona must be off, light or full (got %q)", c.Persona)
	}
	if c.DefaultProvider != "" && !knownProvider(c.DefaultProvider) {
		return fmt.Errorf("unknown default_provider %q", c.DefaultProvider)
	}
	for name, p := range c.Providers {
		if !knownProvider(name) {
			return fmt.Errorf("unknown provider %q (supported: %s)", name, strings.Join(ProviderNames, ", "))
		}
		switch p.Privacy {
		case "", PrivacyStrict, PrivacyStandard, PrivacyFull:
		default:
			return fmt.Errorf("providers.%s.privacy must be strict, standard or full", name)
		}
	}
	for _, p := range c.ProtectedPaths {
		p = strings.TrimSpace(p)
		if p != "" && p != "~" && !strings.HasPrefix(p, "~/") && !strings.HasPrefix(p, `~\`) && !filepath.IsAbs(p) {
			return fmt.Errorf("protected_paths: %q must be absolute or start with ~", p)
		}
	}
	for id := range c.Protect {
		if LookupProtectSet(id) == nil {
			return fmt.Errorf("unknown protect set %q (known: %s)", id, strings.Join(ProtectSetIDs(), ", "))
		}
	}
	for id, n := range c.IdleDays {
		if LookupProtectSet(id) == nil {
			return fmt.Errorf("idle_days: unknown protect set %q (known: %s)", id, strings.Join(ProtectSetIDs(), ", "))
		}
		if n <= 0 {
			return fmt.Errorf("idle_days.%s must be a positive number of days", id)
		}
	}
	if c.Scan.CacheTTL != "" {
		if _, err := time.ParseDuration(c.Scan.CacheTTL); err != nil {
			return fmt.Errorf("scan.cache_ttl: %w", err)
		}
	}
	return nil
}

// Provider returns the effective config for a provider with defaults applied.
func (c *Config) Provider(name string) ProviderConfig {
	p := c.Providers[name]
	if p.Model == "" {
		p.Model = DefaultModels[name]
	}
	if p.Privacy == "" {
		if name == ProviderOllama && OllamaIsLocal(p.BaseURL, p.Model) {
			p.Privacy = PrivacyFull
		} else {
			p.Privacy = PrivacyStandard
		}
	}
	if p.MaxTokens == 0 {
		p.MaxTokens = 32000
	}
	return p
}

// OllamaIsLocal reports whether Ollama requests stay on this machine: the
// host (base_url, else $OLLAMA_HOST, else localhost) is a loopback address
// and the model is not one of Ollama's cloud-hosted models.
func OllamaIsLocal(baseURL, model string) bool {
	if strings.Contains(model, "cloud") {
		return false
	}
	host := baseURL
	if host == "" {
		host = os.Getenv("OLLAMA_HOST")
	}
	if host == "" {
		return true
	}
	if i := strings.Index(host, "://"); i >= 0 {
		host = host[i+3:]
	}
	host = strings.SplitN(host, "/", 2)[0]
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	host = strings.Trim(host, "[]")
	if host == "localhost" || host == "" || host == "0.0.0.0" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && (ip.IsLoopback() || ip.IsUnspecified())
}

// ScanCacheTTL returns the scan cache TTL (default 15 minutes).
func (c *Config) ScanCacheTTL() time.Duration {
	if d, err := time.ParseDuration(c.Scan.CacheTTL); err == nil && c.Scan.CacheTTL != "" {
		return d
	}
	return 15 * time.Minute
}

// OneFileSystem reports whether scans stay on one filesystem (default true).
func (c *Config) OneFileSystem() bool {
	if c.Scan.OneFileSystem == nil {
		return true
	}
	return *c.Scan.OneFileSystem
}

// Set assigns a dotted key such as "persona" or "providers.openai.model".
func (c *Config) Set(key, value string) error {
	parts := strings.Split(key, ".")
	switch {
	case len(parts) == 1 && parts[0] == "persona":
		c.Persona = value
	case len(parts) == 1 && parts[0] == "default_provider":
		c.DefaultProvider = value
	case len(parts) == 1 && parts[0] == "stale_days":
		var n int
		if _, err := fmt.Sscanf(value, "%d", &n); err != nil || n <= 0 {
			return fmt.Errorf("stale_days must be a positive integer")
		}
		c.StaleDays = n
	case len(parts) == 2 && parts[0] == "scan" && parts[1] == "cache_ttl":
		c.Scan.CacheTTL = value
	case len(parts) == 2 && parts[0] == "scan" && parts[1] == "gentle":
		b, err := parseBool(value)
		if err != nil {
			return err
		}
		c.Scan.Gentle = b
	case len(parts) == 2 && parts[0] == "scan" && parts[1] == "one_file_system":
		b := value == "true" || value == "1" || value == "yes"
		c.Scan.OneFileSystem = &b
	case len(parts) == 2 && parts[0] == "protect":
		if LookupProtectSet(parts[1]) == nil {
			return fmt.Errorf("unknown protect set %q (known: %s)", parts[1], strings.Join(ProtectSetIDs(), ", "))
		}
		b, err := parseBool(value)
		if err != nil {
			return fmt.Errorf("protect.%s: %w", parts[1], err)
		}
		if c.Protect == nil {
			c.Protect = map[string]bool{}
		}
		c.Protect[parts[1]] = b
	case len(parts) == 2 && parts[0] == "idle_days":
		if LookupProtectSet(parts[1]) == nil {
			return fmt.Errorf("unknown protect set %q (known: %s)", parts[1], strings.Join(ProtectSetIDs(), ", "))
		}
		var n int
		if _, err := fmt.Sscanf(value, "%d", &n); err != nil || n <= 0 {
			return fmt.Errorf("idle_days.%s must be a positive number of days", parts[1])
		}
		if c.IdleDays == nil {
			c.IdleDays = map[string]int{}
		}
		c.IdleDays[parts[1]] = n
	case len(parts) == 3 && parts[0] == "providers":
		if !knownProvider(parts[1]) {
			return fmt.Errorf("unknown provider %q", parts[1])
		}
		p := c.Providers[parts[1]]
		switch parts[2] {
		case "model":
			p.Model = value
		case "privacy":
			p.Privacy = value
		case "base_url":
			p.BaseURL = value
		case "region":
			p.Region = value
		case "profile":
			p.Profile = value
		case "max_tokens":
			var n int
			if _, err := fmt.Sscanf(value, "%d", &n); err != nil || n <= 0 {
				return fmt.Errorf("max_tokens must be a positive integer")
			}
			p.MaxTokens = n
		default:
			return fmt.Errorf("unknown provider setting %q", parts[2])
		}
		if c.Providers == nil {
			c.Providers = map[string]ProviderConfig{}
		}
		c.Providers[parts[1]] = p
	default:
		return fmt.Errorf("unknown or unsupported key %q; edit the file directly for lists", key)
	}
	return c.Validate()
}

// Keys lists keys accepted by Set, for help text.
func Keys() []string {
	k := []string{"persona", "default_provider", "stale_days", "scan.cache_ttl", "scan.one_file_system", "scan.gentle"}
	for _, id := range ProtectSetIDs() {
		k = append(k, "protect."+id)
	}
	for _, id := range ProtectSetIDs() {
		k = append(k, "idle_days."+id)
	}
	var pk []string
	for _, p := range ProviderNames {
		for _, f := range []string{"model", "privacy", "base_url", "max_tokens"} {
			pk = append(pk, "providers."+p+"."+f)
		}
	}
	pk = append(pk, "providers.bedrock.region", "providers.bedrock.profile")
	sort.Strings(pk)
	return append(k, pk...)
}

func parseBool(v string) (bool, error) {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "true", "1", "yes", "on":
		return true, nil
	case "false", "0", "no", "off":
		return false, nil
	}
	return false, fmt.Errorf("want true or false, got %q", v)
}

func knownProvider(n string) bool {
	for _, p := range ProviderNames {
		if p == n {
			return true
		}
	}
	return false
}

func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		os.Remove(name)
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(name)
		return err
	}
	if err := os.Chmod(name, perm); err != nil {
		os.Remove(name)
		return err
	}
	return os.Rename(name, path)
}

// WriteFileAtomic is exported for other packages' state files.
func WriteFileAtomic(path string, data []byte, perm os.FileMode) error {
	if err := EnsureDir(filepath.Dir(path)); err != nil {
		return err
	}
	return writeFileAtomic(path, data, perm)
}
