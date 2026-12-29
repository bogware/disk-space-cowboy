package cli

import (
	"fmt"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/bogware/disk-space-cowboy/internal/approve"
	"github.com/bogware/disk-space-cowboy/internal/junk"
	"github.com/bogware/disk-space-cowboy/internal/plan"
	"github.com/bogware/disk-space-cowboy/internal/ui"
)

func newTrashCmd(app *App) *cobra.Command {
	var (
		permanent bool
		dryRun    bool
	)
	cmd := &cobra.Command{
		Use:   "trash <path...>",
		Short: "Move files or folders to the OS trash (after you approve)",
		Args:  cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			kind := plan.KindTrash
			title := "Move to trash"
			if permanent {
				kind, title = plan.KindDelete, "Delete permanently"
			}
			p := plan.New(title, "cli")
			for _, a := range args {
				path, err := expandPath(a)
				if err != nil {
					return err
				}
				if _, err := p.AddPath(app.Guard(), kind, path, "requested", "manual", -1); err != nil {
					return &ExitError{Code: ExitUsage, Err: err}
				}
			}
			return app.reviewAndApply(p, dryRun)
		},
	}
	cmd.Flags().BoolVar(&permanent, "permanent", false, "delete permanently instead of using the trash (cannot be undone)")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "show and save the plan without running it")
	return cmd
}

func newPlanCmd(app *App) *cobra.Command {
	cmd := &cobra.Command{
		Use:     "plan",
		Aliases: []string{"plans"},
		Short:   "List, show, apply or remove saved plans",
	}
	cmd.AddCommand(&cobra.Command{
		Use:   "list",
		Short: "List saved plans",
		Args:  cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			plans, err := app.Plans().List()
			if err != nil {
				return err
			}
			if app.JSON {
				return app.printJSON(plans)
			}
			if len(plans) == 0 {
				fmt.Fprintln(app.Out, "No plans yet.")
				return nil
			}
			t := &ui.Table{Headers: []string{"ID", "CREATED", "STATUS", "ACTIONS", "SIZE", "SOURCE", "TITLE"}, RightAlign: map[int]bool{3: true, 4: true}}
			for _, p := range plans {
				t.Rows = append(t.Rows, []string{ui.Paint(ui.S.Accent, p.ID), p.CreatedAt.Format("2006-01-02 15:04"), statusColor(p.Status),
					fmt.Sprint(len(p.Actions)), ui.Bytes(p.TotalSize()), p.Source, ui.Truncate(p.Title, 50)})
			}
			t.Render(app.Out)
			return nil
		},
	})
	cmd.AddCommand(&cobra.Command{
		Use:   "show <id|last>",
		Short: "Show a plan",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			p, err := app.Plans().Load(args[0])
			if err != nil {
				return err
			}
			if app.JSON {
				return app.printJSON(p)
			}
			approve.Render(app.Out, p)
			fmt.Fprintf(app.Out, "Status: %s\n", statusColor(p.Status))
			return nil
		},
	})
	cmd.AddCommand(&cobra.Command{
		Use:   "apply <id|last>",
		Short: "Review and run a saved plan",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			p, err := app.Plans().Load(args[0])
			if err != nil {
				return err
			}
			if p.Status == plan.StatusApplied || len(p.Remaining().Actions) == 0 {
				return fmt.Errorf("plan %s was already applied on %s", p.ID, p.AppliedAt.Format(time.DateTime))
			}
			if age := time.Since(p.CreatedAt); age > maxPlanAge {
				return fmt.Errorf("plan %s is %s old and the disk has likely changed; run the command again for a fresh plan",
					p.ID, ui.Age(age))
			}
			for _, a := range p.Actions {
				if a.Kind == plan.KindCommand && !junk.KnownCommand(a.Command) {
					return fmt.Errorf("plan %s contains a command dscowboy never writes (action %d: %s); the file was edited, so it won't be run",
						p.ID, a.ID, ui.Sanitize(strings.Join(a.Command, " ")))
				}
			}
			if !app.Interactive() || app.JSON {
				return &ExitError{Code: ExitDeclined, Err: ErrNotInteractive}
			}
			return app.approveAndRun(p)
		},
	})
	cmd.AddCommand(&cobra.Command{
		Use:     "rm <id>",
		Aliases: []string{"delete"},
		Short:   "Delete a saved plan (does not touch any files)",
		Args:    cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			if err := app.Plans().Delete(args[0]); err != nil {
				return err
			}
			fmt.Fprintln(app.Out, "Plan removed.")
			return nil
		},
	})
	return cmd
}

// maxPlanAge is how old a saved plan may be when applied.
const maxPlanAge = 7 * 24 * time.Hour

func statusColor(s string) string {
	switch s {
	case plan.StatusApplied:
		return ui.Paint(ui.S.Good, s)
	case plan.StatusPartial, plan.StatusPending:
		return ui.Paint(ui.S.Warn, s)
	case plan.StatusFailed:
		return ui.Paint(ui.S.Bad, s)
	default:
		return ui.Paint(ui.S.Muted, s)
	}
}

func newUndoCmd(app *App) *cobra.Command {
	return &cobra.Command{
		Use:   "undo [plan-id]",
		Short: "Restore items a plan moved to the trash (latest plan by default)",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			id := ""
			if len(args) == 1 {
				p, err := app.Plans().Load(args[0])
				if err != nil {
					return err
				}
				id = p.ID
			}
			restored, failed, err := plan.Undo(app.Journal(), id)
			if err != nil {
				return err
			}
			_ = app.ScanCache().Changed(entryPaths(restored))
			_ = app.ScanCache().Clear()
			if app.JSON {
				errs := map[string]string{}
				for k, v := range failed {
					errs[k] = v.Error()
				}
				return app.printJSON(map[string]any{"restored": restored, "failed": errs})
			}
			for _, r := range restored {
				fmt.Fprintf(app.Out, "  %s %s\n", ui.Paint(ui.S.Good, "↺"), r.Path)
			}
			for p, e := range failed {
				fmt.Fprintf(app.Out, "  %s %s %s\n", ui.Paint(ui.S.Bad, "✗"), p, ui.Paint(ui.S.Bad, e.Error()))
			}
			fmt.Fprintf(app.Out, "Restored %d item(s).\n", len(restored))
			if len(failed) > 0 {
				return silentExit(ExitPartial)
			}
			return nil
		},
	}
}

func newHistoryCmd(app *App) *cobra.Command {
	var n int
	cmd := &cobra.Command{
		Use:   "history",
		Short: "Show what dscowboy has changed (the journal)",
		Args:  cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			entries, err := app.Journal().Entries()
			if err != nil {
				return err
			}
			if len(entries) > n {
				entries = entries[len(entries)-n:]
			}
			if app.JSON {
				return app.printJSON(entries)
			}
			if len(entries) == 0 {
				fmt.Fprintln(app.Out, "Nothing has been changed yet.")
				return nil
			}
			t := &ui.Table{Headers: []string{"WHEN", "PLAN", "ACTION", "SIZE", "RESULT", "ITEM"}, RightAlign: map[int]bool{3: true}}
			for _, e := range entries {
				res := ui.Paint(ui.S.Good, "ok")
				if !e.OK {
					res = ui.Paint(ui.S.Bad, "failed")
				}
				kind := string(e.Kind)
				if e.Restored {
					kind = "restore"
				}
				item := e.Path
				if item == "" {
					item = strings.Join(e.Command, " ")
				}
				t.Rows = append(t.Rows, []string{e.Time.Format("2006-01-02 15:04"), ui.Paint(ui.S.Muted, e.PlanID), kind,
					ui.Bytes(e.Size), res, ui.Truncate(item, 70)})
			}
			t.Render(app.Out)
			return nil
		},
	}
	cmd.Flags().IntVarP(&n, "count", "n", 50, "most recent entries to show")
	return cmd
}

// entryPaths lists the paths of journal entries.
func entryPaths(es []plan.Entry) []string {
	var out []string
	for _, e := range es {
		out = append(out, e.Path)
	}
	return out
}
