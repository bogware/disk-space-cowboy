package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"

	"github.com/spf13/cobra"

	"github.com/bogware/disk-space-cowboy/internal/config"
	"github.com/bogware/disk-space-cowboy/internal/ui"
)

// Version information, set by main via ldflags.
var (
	Version = "dev"
	Commit  = "none"
	Date    = "unknown"
)

var appCtx = context.Background()

func contextBackground() context.Context { return appCtx }

// Execute runs the CLI and returns the process exit code.
func Execute() int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	appCtx = ctx

	app := &App{Out: os.Stdout, Err: os.Stderr, In: os.Stdin, Version: Version}
	root := newRoot(app)
	err := root.ExecuteContext(ctx)
	if err == nil {
		return ExitOK
	}
	var ee *ExitError
	if errors.As(err, &ee) {
		if ee.Err != nil {
			fmt.Fprintf(os.Stderr, "%s %v\n", ui.Paint(ui.S.Bad, "error:"), ee.Err)
		}
		return ee.Code
	}
	if errors.Is(err, context.Canceled) {
		fmt.Fprintln(os.Stderr, "Interrupted.")
		return 130
	}
	fmt.Fprintf(os.Stderr, "%s %v\n", ui.Paint(ui.S.Bad, "error:"), err)
	return ExitFailure
}

func newRoot(app *App) *cobra.Command {
	var (
		jsonOut  bool
		noColor  bool
		persona  string
		cfgPath  string
		showVers bool
	)
	root := &cobra.Command{
		Use:   "dscowboy",
		Short: "Disk Space Cowboy — save time by saving space",
		Long: `Disk Space Cowboy finds wasted space — duplicates, junk, temp files, caches,
forgotten build artifacts and stale giants — and helps you fix it safely.

Every change is a plan you approve first. Deletes go to your OS trash by
default and can be undone with ` + "`dscowboy undo`" + `.

Run ` + "`dscowboy chat`" + ` to talk it over with Doc Bytewell, the frontier
sawbones of storage.`,
		SilenceUsage:  true,
		SilenceErrors: true,
		PersistentPreRunE: func(cmd *cobra.Command, _ []string) error {
			if cfgPath != "" {
				app.CfgPath = cfgPath
			} else {
				app.CfgPath = config.ConfigPath()
			}
			cfg, err := config.Load(app.CfgPath)
			if err != nil {
				return &ExitError{Code: ExitUsage, Err: err}
			}
			app.Cfg = cfg
			app.JSON = jsonOut
			p := cfg.Persona
			if persona != "" {
				p = persona
			}
			if app.Persona, err = ui.ParsePersona(p); err != nil {
				return &ExitError{Code: ExitUsage, Err: err}
			}
			ui.SetColor(!noColor && !jsonOut && ui.ColorAllowed(os.Stdout))
			app.StateDir = config.StateDir()
			app.CacheDir = config.CacheDir()
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			if showVers {
				return printVersion(app)
			}
			return runOverview(cmd.Context(), app)
		},
	}
	f := root.PersistentFlags()
	f.BoolVar(&jsonOut, "json", false, "machine-readable JSON output (no prompts, no persona)")
	f.BoolVar(&noColor, "no-color", false, "disable color (also honors NO_COLOR)")
	f.StringVar(&persona, "persona", "", "persona level: off, light, full")
	f.StringVar(&cfgPath, "config", "", "config file path (default: "+config.ConfigPath()+")")
	root.Flags().BoolVarP(&showVers, "version", "v", false, "print version")

	root.AddGroup(
		&cobra.Group{ID: "analyze", Title: "Find wasted space:"},
		&cobra.Group{ID: "fix", Title: "Fix it (always asks first):"},
		&cobra.Group{ID: "ai", Title: "Ask Doc Bytewell (AI, opt-in):"},
		&cobra.Group{ID: "setup", Title: "Setup:"},
	)
	add := func(group string, cmds ...*cobra.Command) {
		for _, c := range cmds {
			c.GroupID = group
			root.AddCommand(c)
		}
	}
	add("analyze", newVolumesCmd(app), newScanCmd(app), newTopCmd(app), newTypesCmd(app), newStaleCmd(app),
		newJunkCmd(app), newDupesCmd(app), newHealthCmd(app))
	add("fix", newCleanCmd(app), newTrashCmd(app), newPlanCmd(app), newUndoCmd(app), newHistoryCmd(app))
	add("ai", newChatCmd(app), newAskCmd(app))
	add("setup", newConfigCmd(app), newAuthCmd(app), newProvidersCmd(app), newVersionCmd(app))
	return root
}

func newVersionCmd(app *App) *cobra.Command {
	return &cobra.Command{
		Use:   "version",
		Short: "Print version information",
		Args:  cobra.NoArgs,
		RunE:  func(*cobra.Command, []string) error { return printVersion(app) },
	}
}

func printVersion(app *App) error {
	if app.JSON {
		return app.printJSON(map[string]string{"version": Version, "commit": Commit, "date": Date})
	}
	fmt.Fprintf(app.Out, "dscowboy %s (commit %s, built %s)\n", Version, Commit, Date)
	return nil
}
