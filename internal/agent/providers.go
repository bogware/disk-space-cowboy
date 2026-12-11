package agent

import (
	"context"
	"fmt"
	"os"

	"github.com/bogware/disk-space-cowboy/internal/config"
	"github.com/bogware/disk-space-cowboy/internal/llm"
	"github.com/bogware/disk-space-cowboy/internal/secrets"
)

// ProviderInfo describes how a provider is configured.
type ProviderInfo struct {
	Name        string `json:"name"`
	Model       string `json:"model"`
	Privacy     string `json:"privacy"`
	Credentials string `json:"credentials"`
	Default     bool   `json:"default"`
}

// Describe reports configuration and credential status for a provider.
func Describe(cfg *config.Config, name string) ProviderInfo {
	pc := cfg.Provider(name)
	info := ProviderInfo{Name: name, Model: pc.Model, Privacy: pc.Privacy, Default: cfg.DefaultProvider == name}
	switch name {
	case config.ProviderAnthropic, config.ProviderOpenAI:
		k, src := secrets.Get(name)
		switch src {
		case secrets.SourceEnv:
			info.Credentials = "env (" + secrets.Mask(k) + ")"
		case secrets.SourceKeychain:
			info.Credentials = "keychain (" + secrets.Mask(k) + ")"
		default:
			if name == config.ProviderAnthropic {
				info.Credentials = "none (SDK will try `ant auth login` profile)"
			} else {
				info.Credentials = "missing"
			}
		}
	case config.ProviderBedrock:
		switch {
		case os.Getenv("AWS_BEARER_TOKEN_BEDROCK") != "":
			info.Credentials = "AWS bearer token (env)"
		case pc.Profile != "":
			info.Credentials = "AWS profile " + pc.Profile
		case os.Getenv("AWS_PROFILE") != "" || os.Getenv("AWS_ACCESS_KEY_ID") != "":
			info.Credentials = "AWS credential chain (env)"
		default:
			info.Credentials = "AWS default credential chain"
		}
	case config.ProviderOllama:
		info.Credentials = "local, none needed"
	}
	return info
}

// NewProvider builds the named provider (or the default when name is empty).
// model overrides the configured model when non-empty.
func NewProvider(ctx context.Context, cfg *config.Config, name, model string) (llm.Provider, *Redactor, error) {
	if name == "" {
		name = cfg.DefaultProvider
	}
	if name == "" {
		name = config.ProviderAnthropic
	}
	pc := cfg.Provider(name)
	if model != "" {
		pc.Model = model
	}
	r := NewRedactor(pc.Privacy)
	switch name {
	case config.ProviderAnthropic:
		key, _ := secrets.Get(name)
		return llm.NewAnthropic(key, pc.Model, pc.BaseURL), r, nil
	case config.ProviderOpenAI:
		key, _ := secrets.Get(name)
		if key == "" {
			return nil, nil, fmt.Errorf("openai: %w: set OPENAI_API_KEY or run `dscowboy auth set openai`", llm.ErrNoCredentials)
		}
		return llm.NewOpenAI(key, pc.Model, pc.BaseURL), r, nil
	case config.ProviderBedrock:
		region := pc.Region
		if region == "" {
			region = os.Getenv("AWS_REGION")
		}
		if region == "" {
			region = os.Getenv("AWS_DEFAULT_REGION")
		}
		if region == "" {
			return nil, nil, fmt.Errorf("bedrock: no region: set providers.bedrock.region (`dscowboy config set providers.bedrock.region us-east-1`) or AWS_REGION")
		}
		p, err := llm.NewBedrock(ctx, region, pc.Profile, pc.Model, pc.BaseURL)
		if err != nil {
			return nil, nil, err
		}
		return p, r, nil
	case config.ProviderOllama:
		host := pc.BaseURL
		if host == "" {
			host = os.Getenv("OLLAMA_HOST")
		}
		return llm.NewOllama(host, pc.Model), r, nil
	default:
		return nil, nil, fmt.Errorf("unknown provider %q", name)
	}
}
