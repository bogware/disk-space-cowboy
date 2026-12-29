package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"time"

	"github.com/spf13/cobra"

	"github.com/bogware/disk-space-cowboy/internal/config"
	"github.com/bogware/disk-space-cowboy/internal/junk"
	"github.com/bogware/disk-space-cowboy/internal/ui"
)

func newScratchCmd(app *App) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "scratch",
		Short: "Declare folders of rolling work whose old entries can go",
		Long: `A scratch folder holds rolling work: test runs, renders, experiments, build
outputs. Each entry directly inside it is offered once nothing in it has
changed for the rule's idle days (14 unless set), whole or not at all, and the
age is checked again when the plan runs. Nothing goes without your approval.

  dscowboy scratch                                 list folders, what they hold and what's idle
  dscowboy scratch add E:\runs --idle-days 21      declare one (or change its idle days)
  dscowboy scratch rm E:\runs                      forget one
  dscowboy clean scratch-folders                   review a plan for the idle entries
  --idle-days N on junk or clean                   a different age, for one run`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error { return listScratch(cmd.Context(), app) },
	}
	var idleDays int
	add := &cobra.Command{
		Use:   "add <folder>",
		Short: "Declare a scratch folder (saved to config)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return addScratch(cmd.Context(), app, args[0], idleDays)
		},
	}
	add.Flags().IntVar(&idleDays, "idle-days", 0, "days an entry must sit untouched before it is offered (default 14)")
	cmd.AddCommand(add, &cobra.Command{
		Use:   "rm <folder>",
		Short: "Forget a scratch folder (saved to config)",
		Args:  cobra.ExactArgs(1),
		RunE:  func(_ *cobra.Command, args []string) error { return rmScratch(app, args[0]) },
	})
	return cmd
}

// scratchRules returns the declared scratch folders for the detector.
func (app *App) scratchRules() []junk.ScratchRule {
	var out []junk.ScratchRule
	for _, r := range app.Cfg.Scratch {
		out = append(out, junk.ScratchRule{Path: r.Path, Idle: time.Duration(r.Idle()) * 24 * time.Hour})
	}
	return out
}

func findScratchRule(rules []config.ScratchRule, p string) int {
	return slices.IndexFunc(rules, func(r config.ScratchRule) bool { return samePathCLI(r.Path, p) })
}

func addScratch(ctx context.Context, app *App, arg string, idleDays int) error {
	if idleDays < 0 {
		return &ExitError{Code: ExitUsage, Err: errors.New("--idle-days must be positive")}
	}
	p, err := expandPath(arg)
	if err != nil {
		return err
	}
	if err := checkScratchFolder(app, p); err != nil {
		return &ExitError{Code: ExitUsage, Err: err}
	}
	rule := config.ScratchRule{Path: p, IdleDays: idleDays}
	if i := findScratchRule(app.Cfg.Scratch, p); i >= 0 {
		app.Cfg.Scratch[i] = rule
	} else {
		app.Cfg.Scratch = append(app.Cfg.Scratch, rule)
	}
	if err := app.Cfg.Save(app.CfgPath); err != nil {
		return err
	}
	if app.JSON {
		return app.printJSON(rule)
	}
	fmt.Fprintf(app.Out, "%s is a scratch folder: entries untouched for %d days are offered, each whole.\n", p, rule.Idle())
	return listScratch(ctx, app)
}

// checkScratchFolder refuses folders that must not be cleared entry by
// entry: a drive, your home folder or what holds it, anything protected.
func checkScratchFolder(app *App, p string) error {
	info, err := os.Lstat(p)
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("%s is not a folder", p)
	}
	if filepath.Dir(p) == p {
		return fmt.Errorf("%s is a whole drive; declare the folder inside it that holds the runs", p)
	}
	if home, err := os.UserHomeDir(); err == nil && junk.Within(home, p) {
		return fmt.Errorf("%s holds your home folder; declare the folder that holds the runs", p)
	}
	if err := app.Guard().CheckContents(p); err != nil {
		return err
	}
	return nil
}

func rmScratch(app *App, arg string) error {
	p, err := expandPath(arg)
	if err != nil {
		return err
	}
	i := findScratchRule(app.Cfg.Scratch, p)
	if i < 0 {
		return &ExitError{Code: ExitUsage, Err: fmt.Errorf("%s is not a scratch folder (see dscowboy scratch)", p)}
	}
	app.Cfg.Scratch = slices.Delete(app.Cfg.Scratch, i, i+1)
	if err := app.Cfg.Save(app.CfgPath); err != nil {
		return err
	}
	if app.JSON {
		return app.printJSON(map[string]any{"removed": p})
	}
	fmt.Fprintf(app.Out, "%s is no longer a scratch folder.\n", p)
	return nil
}

func listScratch(ctx context.Context, app *App) error {
	if len(app.Cfg.Scratch) == 0 {
		if app.JSON {
			return app.printJSON([]any{})
		}
		fmt.Fprintln(app.Out, "No scratch folders yet. Declare one with: dscowboy scratch add <folder> --idle-days 14")
		return nil
	}
	opts, err := app.junkOptions(junkRun{only: []string{"scratch-folders"}})
	if err != nil {
		return err
	}
	rep, err := junk.Run(ctx, opts, nil)
	if err != nil {
		return err
	}
	type row struct {
		config.ScratchRule
		Holds int64  `json:"holds"`
		Idle  int64  `json:"idle"`
		Note  string `json:"note,omitempty"`
	}
	var rows []row
	all := append(append(append([]junk.Finding{}, rep.Findings...), rep.Waiting...), rep.Protected...)
	for _, r := range app.Cfg.Scratch {
		x := row{ScratchRule: r}
		for _, f := range all {
			if samePathCLI(f.Path, r.Path) {
				x.Holds, x.Idle, x.Note = max(f.Held, f.Size), f.Size, f.Note
			}
		}
		rows = append(rows, x)
	}
	if app.JSON {
		return app.printJSON(rows)
	}
	t := &ui.Table{Headers: []string{"FOLDER", "IDLE AFTER", "HOLDS", "IDLE NOW", "NOTE"}, RightAlign: map[int]bool{1: true, 2: true, 3: true}}
	for _, x := range rows {
		t.Rows = append(t.Rows, []string{x.Path, strconv.Itoa(x.ScratchRule.Idle()) + " days", ui.Bytes(x.Holds), ui.Bytes(x.Idle), ui.Paint(ui.S.Muted, x.Note)})
	}
	t.Render(app.Out)
	for _, n := range rep.Notes {
		fmt.Fprintln(app.Out, ui.Paint(ui.S.Muted, n))
	}
	return nil
}
