package cli

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/goccy/go-yaml"
	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/bogware/disk-space-cowboy/internal/agent"
	"github.com/bogware/disk-space-cowboy/internal/config"
	"github.com/bogware/disk-space-cowboy/internal/llm"
	"github.com/bogware/disk-space-cowboy/internal/secrets"
	"github.com/bogware/disk-space-cowboy/internal/ui"
)

func newConfigCmd(app *App) *cobra.Command {
	cmd := &cobra.Command{Use: "config", Short: "Show or change settings"}
	cmd.AddCommand(&cobra.Command{
		Use:   "show",
		Short: "Print the effective configuration",
		Args:  cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			if app.JSON {
				return app.printJSON(app.Cfg)
			}
			data, err := yaml.Marshal(app.Cfg)
			if err != nil {
				return err
			}
			fmt.Fprintf(app.Out, "# %s\n%s", app.CfgPath, data)
			return nil
		},
	})
	cmd.AddCommand(&cobra.Command{
		Use:   "path",
		Short: "Print config, state and cache locations",
		Args:  cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			paths := map[string]string{"config": app.CfgPath, "state": app.StateDir, "cache": app.CacheDir}
			if app.JSON {
				return app.printJSON(paths)
			}
			fmt.Fprintf(app.Out, "config  %s\nstate   %s\ncache   %s\n", paths["config"], paths["state"], paths["cache"])
			return nil
		},
	})
	cmd.AddCommand(&cobra.Command{
		Use:   "set <key> <value>",
		Short: "Set a value, e.g. `config set providers.openai.model gpt-6.2-sol`",
		Long:  "Keys:\n  " + strings.Join(config.Keys(), "\n  "),
		Args:  cobra.ExactArgs(2),
		RunE: func(_ *cobra.Command, args []string) error {
			if err := app.Cfg.Set(args[0], args[1]); err != nil {
				return &ExitError{Code: ExitUsage, Err: err}
			}
			if err := app.Cfg.Save(app.CfgPath); err != nil {
				return err
			}
			fmt.Fprintf(app.Out, "Set %s = %s\n", args[0], args[1])
			return nil
		},
	})
	cmd.AddCommand(&cobra.Command{
		Use:   "init",
		Short: "Write a config file with defaults (if none exists)",
		Args:  cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			if _, err := os.Stat(app.CfgPath); err == nil {
				fmt.Fprintf(app.Out, "Config already exists at %s\n", app.CfgPath)
				return nil
			}
			cfg := config.Default()
			for _, p := range config.ProviderNames {
				cfg.Providers[p] = config.ProviderConfig{Model: config.DefaultModels[p]}
			}
			if err := cfg.Save(app.CfgPath); err != nil {
				return err
			}
			fmt.Fprintf(app.Out, "Wrote %s\n", app.CfgPath)
			return nil
		},
	})
	return cmd
}

func newAuthCmd(app *App) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "auth",
		Short: "Store API keys in your OS keychain",
		Long: `API keys are read from environment variables first (ANTHROPIC_API_KEY,
OPENAI_API_KEY), then from the OS keychain. They are never written to the config file.
Anthropic can also use an ` + "`ant auth login`" + ` profile. Bedrock uses your AWS
credentials (profile, env, SSO or AWS_BEARER_TOKEN_BEDROCK). Ollama needs none.`,
	}
	cmd.AddCommand(&cobra.Command{
		Use:       "set <anthropic|openai>",
		Short:     "Store a key (prompted, not echoed)",
		Args:      cobra.ExactArgs(1),
		ValidArgs: []string{"anthropic", "openai"},
		RunE: func(_ *cobra.Command, args []string) error {
			name := args[0]
			if _, ok := secrets.EnvVars[name]; !ok {
				return &ExitError{Code: ExitUsage, Err: fmt.Errorf("%s does not use an API key here", name)}
			}
			fmt.Fprintf(app.Err, "Paste your %s API key: ", name)
			var key string
			if f, ok := app.In.(*os.File); ok && term.IsTerminal(int(f.Fd())) {
				b, err := term.ReadPassword(int(f.Fd()))
				fmt.Fprintln(app.Err)
				if err != nil {
					return err
				}
				key = string(b)
			} else {
				line, err := bufio.NewReader(app.In).ReadString('\n')
				if err != nil && line == "" {
					return err
				}
				key = line
			}
			key = strings.TrimSpace(key)
			if key == "" {
				return fmt.Errorf("no key entered")
			}
			if err := secrets.Set(name, key); err != nil {
				return fmt.Errorf("store key in keychain: %w", err)
			}
			fmt.Fprintf(app.Out, "Stored %s key (%s) in the OS keychain.\n", name, secrets.Mask(key))
			return nil
		},
	})
	cmd.AddCommand(&cobra.Command{
		Use:   "remove <anthropic|openai>",
		Short: "Remove a stored key",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			if err := secrets.Delete(args[0]); err != nil {
				return err
			}
			fmt.Fprintf(app.Out, "Removed stored %s key (environment variables are unaffected).\n", args[0])
			return nil
		},
	})
	cmd.AddCommand(&cobra.Command{
		Use:   "status",
		Short: "Show which providers have credentials",
		Args:  cobra.NoArgs,
		RunE:  func(*cobra.Command, []string) error { return providersList(app) },
	})
	return cmd
}

func newProvidersCmd(app *App) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "providers",
		Short: "List AI providers, models, privacy and credentials",
		Args:  cobra.NoArgs,
		RunE:  func(*cobra.Command, []string) error { return providersList(app) },
	}
	cmd.AddCommand(&cobra.Command{
		Use:   "test [provider]",
		Short: "Send a tiny test prompt to a provider",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			name := argOr(args, "")
			return providerTest(cmd.Context(), app, name)
		},
	})
	return cmd
}

func providersList(app *App) error {
	var infos []agent.ProviderInfo
	for _, n := range config.ProviderNames {
		infos = append(infos, agent.Describe(app.Cfg, n))
	}
	if app.JSON {
		return app.printJSON(infos)
	}
	t := &ui.Table{Headers: []string{"PROVIDER", "MODEL", "PRIVACY", "CREDENTIALS"}}
	for _, i := range infos {
		name := i.Name
		if i.Default {
			name += ui.Paint(ui.S.Good, " (default)")
		}
		t.Rows = append(t.Rows, []string{name, i.Model, i.Privacy, i.Credentials})
	}
	t.Render(app.Out)
	fmt.Fprintln(app.Out, ui.Paint(ui.S.Muted, "Change with `dscowboy config set default_provider <name>` or `config set providers.<name>.model <model>`."))
	return nil
}

func providerTest(ctx context.Context, app *App, name string) error {
	prov, _, err := agent.NewProvider(ctx, app.Cfg, name, "")
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	start := time.Now()
	resp, err := prov.Chat(ctx, llm.Request{MaxTokens: 2000, Messages: []llm.Message{llm.UserText("Reply with exactly: howdy")}}, nil)
	if err != nil {
		return fmt.Errorf("%s (%s): %w", prov.Name(), prov.Model(), err)
	}
	if app.JSON {
		return app.printJSON(map[string]any{"provider": prov.Name(), "model": prov.Model(), "reply": resp.Message.Text(),
			"latency_ms": time.Since(start).Milliseconds(), "usage": resp.Usage})
	}
	fmt.Fprintf(app.Out, "%s %s (%s) replied %q in %s\n", ui.Paint(ui.S.Good, "✓"), prov.Name(), prov.Model(),
		strings.TrimSpace(resp.Message.Text()), time.Since(start).Round(time.Millisecond))
	return nil
}
