// Package secrets resolves provider API keys from environment variables and
// the OS keychain (Windows Credential Manager, macOS Keychain, Secret Service).
// Keys are never written to the config file.
package secrets

import (
	"errors"
	"os"

	"github.com/zalando/go-keyring"
)

const service = "dscowboy"

// EnvVars maps providers to the environment variables checked, in order.
var EnvVars = map[string][]string{
	"anthropic": {"ANTHROPIC_API_KEY"},
	"openai":    {"OPENAI_API_KEY"},
}

// Source describes where a key came from.
type Source string

// Sources.
const (
	SourceNone     Source = ""
	SourceEnv      Source = "env"
	SourceKeychain Source = "keychain"
)

// Get returns the key for provider and where it was found.
func Get(provider string) (string, Source) {
	for _, v := range EnvVars[provider] {
		if k := os.Getenv(v); k != "" {
			return k, SourceEnv
		}
	}
	if k, err := keyring.Get(service, provider); err == nil && k != "" {
		return k, SourceKeychain
	}
	return "", SourceNone
}

// Set stores a key in the OS keychain.
func Set(provider, key string) error {
	if key == "" {
		return errors.New("empty key")
	}
	return keyring.Set(service, provider, key)
}

// Delete removes a stored key.
func Delete(provider string) error {
	err := keyring.Delete(service, provider)
	if errors.Is(err, keyring.ErrNotFound) {
		return nil
	}
	return err
}

// Mask shows only the last four characters of a key.
func Mask(k string) string {
	if len(k) <= 8 {
		return "****"
	}
	return k[:3] + "…" + k[len(k)-4:]
}
