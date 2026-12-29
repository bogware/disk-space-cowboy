package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/bogware/disk-space-cowboy/internal/agent"
	"github.com/bogware/disk-space-cowboy/internal/approve"
	"github.com/bogware/disk-space-cowboy/internal/chat"
	"github.com/bogware/disk-space-cowboy/internal/config"
	"github.com/bogware/disk-space-cowboy/internal/llm"
	"github.com/bogware/disk-space-cowboy/internal/plan"
	"github.com/bogware/disk-space-cowboy/internal/ui"
)

func (app *App) agentDeps() agent.Deps {
	return agent.Deps{
		StateDir:  app.StateDir,
		ScanCache: app.ScanCache(),
		Guard:     app.Guard(),
		Plans:     app.Plans(),
		Executor:  app.Executor(),
		Exclude:   app.Cfg.Scan.Exclude,
		Idle:      app.idleWindows(0),
		Scratch:   app.scratchRules(),
		Checkup: func(ctx context.Context) (any, error) {
			c, err := app.examine(ctx)
			if err != nil {
				return nil, err
			}
			for i := range c.Health.Disks {
				c.Health.Disks[i].Serial = ""
			}
			return c, nil
		},
		Doctor: func(ctx context.Context) (any, error) { return app.doctorReport(ctx) },
	}
}

func newChatCmd(app *App) *cobra.Command {
	var (
		provider, model, resume string
		list                    bool
	)
	cmd := &cobra.Command{
		Use:   "chat",
		Short: "Chat with Doc Bytewell about your disks (AI)",
		Long: `Opens an inline chat with Doc Bytewell, who can inspect your disks with
read-only tools and propose cleanup plans. Nothing changes unless you approve it.

Providers: anthropic (default), openai, bedrock, ollama. What is sent to the
model is controlled by each provider's privacy level (see docs/DESIGN.md);
type /prompt in chat to see exactly what was sent.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if list {
				return listSessions(app)
			}
			if app.JSON {
				return &ExitError{Code: ExitUsage, Err: fmt.Errorf("chat is interactive; use `dscowboy ask --json` for scripting")}
			}
			if !app.Interactive() {
				return &ExitError{Code: ExitUsage, Err: fmt.Errorf("chat needs an interactive terminal; try `dscowboy ask \"...\"`")}
			}
			return chat.Run(chat.Options{
				Cfg: app.Cfg, Persona: app.Persona, Deps: app.agentDeps(), StateDir: app.StateDir,
				Provider: provider, Model: model, Resume: resume, Out: app.Out,
			})
		},
	}
	cmd.Flags().StringVarP(&provider, "provider", "p", "", "anthropic, openai, bedrock or ollama (default from config)")
	cmd.Flags().StringVarP(&model, "model", "m", "", "model override")
	cmd.Flags().StringVarP(&resume, "resume", "r", "", "resume a saved session (id, or \"last\")")
	cmd.Flags().Lookup("resume").NoOptDefVal = "last"
	cmd.Flags().BoolVar(&list, "sessions", false, "list saved sessions")
	return cmd
}

func listSessions(app *App) error {
	list, err := chat.NewStore(app.StateDir).List()
	if err != nil {
		return err
	}
	if app.JSON {
		return app.printJSON(list)
	}
	if len(list) == 0 {
		fmt.Fprintln(app.Out, "No saved sessions.")
		return nil
	}
	t := &ui.Table{Headers: []string{"ID", "UPDATED", "PROVIDER", "MODEL", "TITLE"}}
	for _, s := range list {
		t.Rows = append(t.Rows, []string{ui.Paint(ui.S.Accent, s.ID), s.Updated.Format("2006-01-02 15:04"), s.Provider, s.Model, s.Title})
	}
	t.Render(app.Out)
	return nil
}

func newAskCmd(app *App) *cobra.Command {
	var (
		provider, model string
		showPrompt      bool
	)
	cmd := &cobra.Command{
		Use:   "ask <question>",
		Short: "Ask Doc Bytewell a one-off question (AI, uses tools)",
		Example: `  dscowboy ask "why is my C: drive almost full?"
  dscowboy ask -p ollama "what can I safely clear in ~/Library?"`,
		Args: cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			prov, red, err := agent.NewProvider(ctx, app.Cfg, provider, model)
			if err != nil {
				return err
			}
			a := agent.New(prov, red, app.agentDeps(), app.Persona, app.Cfg.Provider(prov.Name()).MaxTokens)
			interactive := app.Interactive() && !app.JSON
			if interactive {
				a.Approve = func(_ context.Context, p *plan.Plan) ([]int, error) {
					return approve.Ask(app.Out, approve.NewStdinReader(app.In, app.Out), p)
				}
				a.OnPlanApplied = func(p *plan.Plan, rep plan.Report) { approve.RenderReport(app.Out, p, rep) }
			}
			var sp *spinner
			started := false
			rs := &agent.RevealStream{R: red, W: app.Out}
			if !app.JSON {
				sp = app.startSpinner(func() string { return "Doc is thinking…" })
				a.OnText = func(s string) {
					if sp != nil {
						sp.Stop()
						sp = nil
					}
					if !started {
						started = true
					}
					rs.Write(s)
				}
				a.OnToolStart = func(name, summary string) {
					if sp != nil {
						sp.Stop()
					}
					label := name
					if summary != "" {
						label += " " + ui.Truncate(summary, 60)
					}
					if started {
						rs.Flush()
						fmt.Fprintln(app.Out)
						started = false
					}
					sp = app.startSpinner(func() string { return "⚙ " + label })
				}
				a.OnToolEnd = func(string, error) {
					if sp != nil {
						sp.Stop()
						sp = nil
					}
				}
			}
			text, err := a.Send(ctx, strings.Join(args, " "))
			rs.Flush()
			if sp != nil {
				sp.Stop()
			}
			if showPrompt && a.LastRequest != nil {
				data, _ := json.MarshalIndent(a.LastRequest, "", "  ")
				fmt.Fprintf(app.Err, "\n--- sent to %s (%s) ---\n%s\n", prov.Name(), prov.Model(), data)
			}
			if app.JSON {
				out := map[string]any{"answer": red.Reveal(text), "provider": prov.Name(), "model": prov.Model(), "usage": a.Usage}
				if err != nil {
					out["error"] = err.Error()
				}
				return app.printJSON(out)
			}
			fmt.Fprintln(app.Out)
			return err
		},
	}
	cmd.Flags().StringVarP(&provider, "provider", "p", "", "anthropic, openai, bedrock or ollama")
	cmd.Flags().StringVarP(&model, "model", "m", "", "model override")
	cmd.Flags().BoolVar(&showPrompt, "show-prompt", false, "print exactly what was sent to the model (stderr)")
	return cmd
}

// explain sends a deterministic result to the default provider for commentary.
func (app *App) explain(ctx context.Context, title string, data any) error {
	if app.JSON {
		return nil
	}
	prov, red, err := agent.NewProvider(ctx, app.Cfg, "", "")
	if err != nil {
		return err
	}
	payload, err := red.JSON(data)
	if err != nil {
		return err
	}
	if len(payload) > 80_000 {
		payload = payload[:80_000] + "…(truncated)"
	}
	system := agent.SystemPrompt(app.Persona, red.Level) + `
You are explaining a report the user just ran. You have no tools in this mode. In under 200 words:
what stands out, the biggest safe wins, anything that needs care, and the exact dscowboy command(s) to act
(e.g. dscowboy clean, dscowboy dupes <path> --plan, dscowboy trash <path>).`
	req := llm.Request{System: system, MaxTokens: app.Cfg.Provider(prov.Name()).MaxTokens,
		Messages: []llm.Message{llm.UserText("Report: " + red.Text(title) + "\n\n" + payload)}}
	fmt.Fprintf(app.Out, "\n%s %s\n", ui.Paint(ui.S.Header, ui.DocName+"'s take"), ui.Paint(ui.S.Muted, "("+prov.Name()+", privacy "+red.Level+")"))
	sp := app.startSpinner(func() string { return "Doc is reading the chart…" })
	first := true
	rs := &agent.RevealStream{R: red, W: app.Out}
	_, err = prov.Chat(ctx, req, func(s string) {
		if first {
			sp.Stop()
			first = false
		}
		rs.Write(s)
	})
	rs.Flush()
	sp.Stop()
	fmt.Fprintln(app.Out)
	return err
}

var _ = config.ProviderAnthropic
