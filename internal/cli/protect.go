package cli

import (
	"context"
	"fmt"
	"os"
	"slices"
	"sort"
	"strings"

	"github.com/spf13/cobra"

	"github.com/bogware/disk-space-cowboy/internal/config"
	"github.com/bogware/disk-space-cowboy/internal/junk"
	"github.com/bogware/disk-space-cowboy/internal/plan"
	"github.com/bogware/disk-space-cowboy/internal/ui"
)

func newProtectCmd(app *App) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "protect",
		Short: "Show or switch what dscowboy never touches",
		Long: `Protected sets are folders dscowboy leaves alone: cleanups skip them, plans
refuse them, and Doc can't propose changes to them. Both Claude Code sets are
on by default. A set is cleared only down to what has sat untouched for its
idle period: a whole Claude Code session folder, or a whole project's
transcripts, never part of one.

  dscowboy protect                            list sets, their size and state
  dscowboy clean claude-scratchpad            clear the idle part once (you approve it)
  dscowboy clean --include claude-scratchpad  let any one cleanup include it
  dscowboy protect off claude-scratchpad      let every cleanup include it
  dscowboy protect on claude-scratchpad       protect it again
  dscowboy config set idle_days.claude-scratchpad 3
                                              how long untouched before offered
  --idle-days N on junk or clean              the same, for one run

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

// maxListedPaths caps the paths protect lists per set.
const maxListedPaths = 4

func listProtect(app *App) error {
	type pathOut struct {
		Path   string `json:"path"`
		Exists bool   `json:"exists"`
		Size   int64  `json:"size"`
	}
	type setOut struct {
		ID          string    `json:"id"`
		Name        string    `json:"name"`
		Protected   bool      `json:"protected"`
		Description string    `json:"description"`
		Paths       []pathOut `json:"paths"`
		Size        int64     `json:"size"`
		IdleDays    int       `json:"idle_days"`
		// Idle is what a cleanup of the set would clear now.
		Idle int64  `json:"idle"`
		Note string `json:"note,omitempty"`
	}
	sp := app.startSpinner(func() string { return "Measuring protected sets…" })
	idle := map[string]junk.Finding{}
	if rep, err := junk.Run(context.Background(), junk.Options{Only: config.ProtectSetIDs(), Idle: app.idleWindows(0)}, nil); err == nil {
		for _, f := range append(rep.Findings, rep.Waiting...) {
			if cur, ok := idle[f.Detector]; ok {
				f.Size += cur.Size
			}
			idle[f.Detector] = f
		}
	}
	var sets []setOut
	for _, s := range config.ProtectSets {
		o := setOut{ID: s.ID, Name: s.Name, Protected: app.SetProtected(s.ID), Description: s.Description,
			IdleDays: app.Cfg.Idle(s.ID), Idle: idle[s.ID].Size, Note: idle[s.ID].Note}
		for _, p := range s.Paths() {
			po := pathOut{Path: p}
			if info, err := os.Lstat(p); err == nil {
				po.Exists = true
				po.Size = info.Size()
				if info.IsDir() {
					po.Size = plan.DirSize(p)
				}
			}
			o.Size += po.Size
			o.Paths = append(o.Paths, po)
		}
		sets = append(sets, o)
	}
	sp.Stop()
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
		fmt.Fprintf(app.Out, "%s  %s — %s · %s\n", ui.Paint(ui.S.Accent, s.ID), s.Name, state, ui.Paint(ui.S.Size, ui.Bytes(s.Size)))
		fmt.Fprintf(app.Out, "  %s\n", ui.Paint(ui.S.Muted, s.Description))
		// Sets such as the scratchpad match many small folders: show the
		// first few by size and sum the rest.
		paths := slices.Clone(s.Paths)
		if len(paths) > maxListedPaths {
			sort.SliceStable(paths, func(i, j int) bool { return paths[i].Size > paths[j].Size })
		}
		for i, p := range paths {
			if i == maxListedPaths-1 && len(paths) > maxListedPaths {
				var rest int64
				for _, q := range paths[i:] {
					rest += q.Size
				}
				fmt.Fprintf(app.Out, "    %9s  %s\n", ui.Bytes(rest), ui.Paint(ui.S.Muted, fmt.Sprintf("… %d more", len(paths)-i)))
				break
			}
			if !p.Exists {
				fmt.Fprintf(app.Out, "    %9s  %s%s\n", "", p.Path, ui.Paint(ui.S.Muted, " (not present)"))
				continue
			}
			fmt.Fprintf(app.Out, "    %9s  %s\n", ui.Bytes(p.Size), p.Path)
		}
		days := fmt.Sprintf("Offered once untouched for %d days (idle_days.%s).", s.IdleDays, s.ID)
		if s.Idle > 0 {
			fmt.Fprintf(app.Out, "  %s %s idle now: %s\n", ui.Paint(ui.S.Muted, days), ui.Bytes(s.Idle),
				ui.Paint(ui.S.Accent, "dscowboy clean "+s.ID))
		} else {
			fmt.Fprintf(app.Out, "  %s\n", ui.Paint(ui.S.Muted, days+" Nothing is idle that long now."))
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
