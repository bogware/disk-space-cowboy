package cli

import (
	"fmt"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/bogware/disk-space-cowboy/internal/config"
	"github.com/bogware/disk-space-cowboy/internal/ui"
)

func newProtectCmd(app *App) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "protect",
		Short: "Show or switch what dscowboy never touches",
		Long: `Protected sets are folders dscowboy leaves alone: cleanups skip them, plans
refuse them, and Doc can't propose changes to them. Both Claude Code sets are
on by default.

  dscowboy protect                         list sets and their state
  dscowboy protect off claude-scratchpad   let cleanups clear it from now on
  dscowboy protect on claude-scratchpad    protect it again
  dscowboy clean --include claude-scratchpad   one run only, config unchanged

Your own folders go in protected_paths in the config file.`,
		Args: cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error { return listProtect(app) },
	}
	for _, on := range []bool{true, false} {
		verb, short := "on", "Protect a set (saved to config)"
		if !on {
			verb, short = "off", "Stop protecting a set (saved to config)"
		}
		cmd.AddCommand(&cobra.Command{
			Use:       verb + " <set>",
			Short:     short,
			Args:      cobra.ExactArgs(1),
			ValidArgs: config.ProtectSetIDs(),
			RunE: func(_ *cobra.Command, args []string) error {
				return setProtect(app, args[0], on)
			},
		})
	}
	return cmd
}

func setProtect(app *App, id string, on bool) error {
	if config.LookupProtectSet(id) == nil {
		return &ExitError{Code: ExitUsage, Err: fmt.Errorf("unknown protect set %q (known: %s)", id, strings.Join(config.ProtectSetIDs(), ", "))}
	}
	if err := app.Cfg.Set("protect."+id, fmt.Sprint(on)); err != nil {
		return err
	}
	if err := app.Cfg.Save(app.CfgPath); err != nil {
		return err
	}
	if app.JSON {
		return app.printJSON(map[string]any{"set": id, "protected": on})
	}
	if on {
		fmt.Fprintf(app.Out, "%s is protected. dscowboy will leave it alone.\n", id)
	} else {
		fmt.Fprintf(app.Out, "%s is no longer protected. Cleanups can include it; they still ask first.\n", id)
	}
	return nil
}

func listProtect(app *App) error {
	type setOut struct {
		ID          string   `json:"id"`
		Name        string   `json:"name"`
		Protected   bool     `json:"protected"`
		Description string   `json:"description"`
		Paths       []string `json:"paths"`
	}
	var sets []setOut
	for _, s := range config.ProtectSets {
		sets = append(sets, setOut{s.ID, s.Name, app.SetProtected(s.ID), s.Description, s.Paths()})
	}
	if app.JSON {
		return app.printJSON(map[string]any{"sets": sets, "protected_paths": app.Cfg.ProtectedPaths})
	}
	for _, s := range sets {
		state := ui.Paint(ui.S.Good, "protected")
		if !s.Protected {
			state = ui.Paint(ui.S.Warn, "not protected")
			if app.Cfg.Protected(s.ID) {
				state += ui.Paint(ui.S.Muted, " (this run, --include)")
			}
		}
		fmt.Fprintf(app.Out, "%s  %s — %s\n", ui.Paint(ui.S.Accent, s.ID), s.Name, state)
		fmt.Fprintf(app.Out, "  %s\n", ui.Paint(ui.S.Muted, s.Description))
		for _, p := range s.Paths {
			mark := ui.Paint(ui.S.Muted, " (not present)")
			if _, err := os.Lstat(p); err == nil {
				mark = ""
			}
			fmt.Fprintf(app.Out, "    %s%s\n", p, mark)
		}
		fmt.Fprintln(app.Out)
	}
	if len(app.Cfg.ProtectedPaths) > 0 {
		fmt.Fprintln(app.Out, ui.Paint(ui.S.Header, "protected_paths (from config)"))
		for _, p := range app.Cfg.ProtectedPaths {
			fmt.Fprintf(app.Out, "    %s\n", p)
		}
		fmt.Fprintln(app.Out)
	}
	fmt.Fprintln(app.Out, ui.Paint(ui.S.Muted, "Always protected: your home and top-level user folders as a whole, .ssh/.gnupg, system folders, dscowboy's own files."))
	return nil
}
