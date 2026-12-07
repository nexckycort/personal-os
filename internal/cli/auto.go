package cli

import (
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/nexckycort/personal-os/internal/automation"
)

func init() { addCommand(newAutoCmd) }

func printRun(app *App, w io.Writer, r automation.RunRecord) {
	dur := ""
	if r.FinishedAt != nil {
		dur = r.FinishedAt.Sub(r.StartedAt).Round(time.Millisecond).String()
	}
	dry := ""
	if r.DryRun {
		dry = " (dry-run)"
	}
	fmt.Fprintf(w, "%s %s%s %s %s\n", r.Automation, app.statusColor(r.Status), dry, r.ID, dur)
	t := Table(w)
	for i, s := range r.Steps {
		label := s.Action
		if s.ID != "" {
			label = s.ID + " (" + s.Action + ")"
		}
		errMsg := ""
		if s.Error != nil {
			errMsg = s.Error.Error()
		}
		fmt.Fprintf(t, "  %d.\t%s\t%s\t%s\n", i+1, label, app.statusColor(s.Status), errMsg)
	}
	t.Flush()
}

func newAutoCmd(app *App) *cobra.Command {
	cmd := &cobra.Command{Use: "auto", Aliases: []string{"automation"}, Short: "Manage declarative automations"}
	byName := func(use, short, id, example string, human func(w io.Writer, r automation.Record)) *cobra.Command {
		return &cobra.Command{Use: use + " <name>", Short: short, Example: example, Args: cobra.ExactArgs(1),
			RunE: func(cmd *cobra.Command, args []string) error {
				return RunAction(app, cmd, id, map[string]string{"name": args[0]}, func(w io.Writer, r automation.Record) { human(w, r) })
			}}
	}

	list := &cobra.Command{
		Use: "list", Short: "List automations", Args: cobra.NoArgs, Example: "  pc auto list",
		RunE: func(cmd *cobra.Command, _ []string) error {
			return RunAction(app, cmd, "automation.list", nil, func(w io.Writer, out automation.ListOutput) {
				if len(out.Automations) == 0 {
					fmt.Fprintln(w, "no automations (create one with pc auto create <file>)")
					return
				}
				t := Table(w)
				fmt.Fprintln(t, "NAME\tENABLED\tSTEPS\tTRIGGERS\tNEXT RUN\tLAST")
				for _, a := range out.Automations {
					next := "-"
					if a.NextRun != nil {
						next = a.NextRun.Local().Format("01-02 15:04")
					}
					fmt.Fprintf(t, "%s\t%v\t%d\t%s\t%s\t%s\n", a.Name, a.Enabled, a.Steps, strings.Join(a.Triggers, ", "), next, app.statusColor(a.LastStatus))
				}
				t.Flush()
			})
		},
	}

	var enable bool
	create := &cobra.Command{
		Use: "create <file>", Short: "Create an automation from a JSON or TOML file",
		Example: "  pc auto create work-mode.toml\n  pc auto create work-mode.json --enable",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			var d automation.Definition
			if err := loadDefinitionFile(app, args[0], &d); err != nil {
				return err
			}
			return RunAction(app, cmd, "automation.create", map[string]any{"definition": d, "enabled": enable}, func(w io.Writer, r automation.Record) {
				fmt.Fprintf(w, "automation %s created (enabled: %v)\n", r.Definition.Name, r.Enabled)
				if !r.Enabled && len(r.Definition.Triggers) > 0 {
					fmt.Fprintf(w, "triggers are inactive until: pc auto enable %s\n", r.Definition.Name)
				}
				fmt.Fprintln(w, app.dim("steps run as client kind 'automation'; grant what they need, e.g. pc permissions grant automation audio.write"))
			})
		},
	}
	create.Flags().BoolVar(&enable, "enable", false, "enable schedule/event triggers immediately")

	update := &cobra.Command{
		Use: "update <file>", Short: "Replace an automation definition", Example: "  pc auto update work-mode.toml", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			var d automation.Definition
			if err := loadDefinitionFile(app, args[0], &d); err != nil {
				return err
			}
			return RunAction(app, cmd, "automation.update", map[string]any{"definition": d}, func(w io.Writer, r automation.Record) {
				fmt.Fprintf(w, "automation %s updated\n", r.Definition.Name)
			})
		},
	}

	inspect := byName("inspect", "Show an automation", "automation.inspect", "  pc auto inspect work-mode", func(w io.Writer, r automation.Record) {
		d := r.Definition
		KV(w, "Name", d.Name, "Description", d.Description, "Enabled", r.Enabled, "On approval", map[bool]string{true: d.OnApproval, false: "fail"}[d.OnApproval != ""])
		for i, s := range d.Steps {
			if len(s.Parallel) > 0 {
				var acts []string
				for _, p := range s.Parallel {
					acts = append(acts, p.Action)
				}
				fmt.Fprintf(w, "  %d. parallel: %s\n", i+1, strings.Join(acts, ", "))
				continue
			}
			fmt.Fprintf(w, "  %d. %s %v\n", i+1, s.Action, s.Input)
		}
		for _, j := range r.Jobs {
			next := "-"
			if j.NextRun != nil {
				next = j.NextRun.Local().Format(time.RFC3339)
			}
			fmt.Fprintf(w, "  schedule %s %q enabled=%v next=%s\n", j.Spec.Kind, j.Spec.Value, j.Enabled, next)
		}
		for _, t := range d.Triggers {
			if t.Type == "event" {
				fmt.Fprintf(w, "  on event %s\n", t.Event)
			}
		}
	})
	enableCmd := byName("enable", "Enable an automation's triggers", "automation.enable", "  pc auto enable work-mode", func(w io.Writer, r automation.Record) {
		fmt.Fprintf(w, "%s enabled\n", r.Definition.Name)
	})
	disableCmd := byName("disable", "Disable an automation's triggers", "automation.disable", "  pc auto disable work-mode", func(w io.Writer, r automation.Record) {
		fmt.Fprintf(w, "%s disabled\n", r.Definition.Name)
	})
	del := &cobra.Command{Use: "delete <name>", Short: "Delete an automation (history is kept)", Example: "  pc auto delete work-mode", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return RunAction(app, cmd, "automation.delete", map[string]string{"name": args[0]}, func(w io.Writer, r automation.DeleteOutput) {
				fmt.Fprintf(w, "deleted %s\n", r.Name)
			})
		}}

	var vars []string
	var noWait, dry bool
	run := &cobra.Command{
		Use: "run <name>", Short: "Run an automation now",
		Example: "  pc auto run work-mode\n  pc auto run work-mode --var volume=20\n  pc auto run work-mode --check   # validate without executing",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			in := map[string]any{"name": args[0]}
			if len(vars) > 0 {
				m := map[string]string{}
				for _, v := range vars {
					k, val, ok := strings.Cut(v, "=")
					if !ok {
						return usageError("--var must be name=value")
					}
					m[k] = val
				}
				in["variables"] = m
			}
			if dry || app.DryRun {
				in["dry_run"] = true
			}
			return runTaskAction(app, cmd, "automation.run", in, noWait, func(w io.Writer, r automation.RunRecord) { printRun(app, w, r) })
		},
	}
	run.Flags().StringArrayVar(&vars, "var", nil, "override a declared variable (name=value)")
	run.Flags().BoolVar(&noWait, "no-wait", false, "return the task ID immediately")
	run.Flags().BoolVar(&dry, "check", false, "dry-run: validate steps, permissions and inputs without executing")

	var limit int
	history := &cobra.Command{
		Use: "history [name]", Short: "Show past runs", Example: "  pc auto history\n  pc auto history work-mode --limit 5", Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			in := map[string]any{"limit": limit}
			if len(args) == 1 {
				in["name"] = args[0]
			}
			return RunAction(app, cmd, "automation.history", in, func(w io.Writer, out automation.HistoryOutput) {
				if len(out.Runs) == 0 {
					fmt.Fprintln(w, "no runs")
					return
				}
				t := Table(w)
				fmt.Fprintln(t, "RUN\tAUTOMATION\tSTATUS\tTRIGGER\tSTARTED\tERROR")
				for _, r := range out.Runs {
					e := ""
					if r.Error != nil {
						e = r.Error.Message
					}
					fmt.Fprintf(t, "%s\t%s\t%s\t%s\t%s\t%s\n", r.ID, r.Automation, app.statusColor(r.Status), r.Trigger, r.StartedAt.Local().Format("01-02 15:04:05"), e)
				}
				t.Flush()
			})
		},
	}
	history.Flags().IntVar(&limit, "limit", 20, "maximum runs")

	cmd.AddCommand(list, create, update, inspect, run, enableCmd, disableCmd, del, history)
	return cmd
}
