package cli

import (
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/nexckycort/personal-os/internal/client"
	"github.com/nexckycort/personal-os/internal/protocol"
)

func init() {
	addCommand(newApprovalsCmd)
	addCommand(newAuditCmd)
	addCommand(newPermissionsCmd)
	addCommand(newTaskCmd)
}

func newApprovalsCmd(app *App) *cobra.Command {
	cmd := &cobra.Command{Use: "approvals", Short: "Review and resolve pending approvals"}
	var all bool
	list := &cobra.Command{
		Use: "list", Short: "List approvals (pending by default)", Args: cobra.NoArgs,
		Example: "  pc approvals list\n  pc approvals list --all --json",
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx, cancel := app.Ctx(cmd)
			defer cancel()
			l, err := app.Client().Approvals(ctx, !all)
			if err != nil {
				return err
			}
			return app.Output(l, func(w io.Writer) {
				if len(l.Approvals) == 0 {
					fmt.Fprintln(w, "no approvals")
					return
				}
				t := Table(w)
				fmt.Fprintln(t, "ID\tSTATUS\tACTION\tREQUESTED BY\tEXPIRES\tSUMMARY")
				for _, a := range l.Approvals {
					fmt.Fprintf(t, "%s\t%s\t%s\t%s\t%s\t%s\n", a.ID, app.statusColor(a.Status), a.ActionID, a.RequestedBy, a.ExpiresAt.Local().Format(time.Kitchen), a.Summary)
				}
				t.Flush()
			})
		},
	}
	list.Flags().BoolVar(&all, "all", false, "include resolved and expired approvals")
	resolve := func(approve bool) *cobra.Command {
		verb := "reject"
		if approve {
			verb = "approve"
		}
		return &cobra.Command{
			Use: verb + " <approval-id>", Short: strings.ToUpper(verb[:1]) + verb[1:] + " a pending approval (interactive terminal only)",
			Example: "  pc approvals " + verb + " apr_0123abcd",
			Args:    cobra.ExactArgs(1),
			RunE: func(cmd *cobra.Command, args []string) error {
				ctx, cancel := app.Ctx(cmd)
				defer cancel()
				a, err := app.Client().ResolveApproval(ctx, args[0], approve)
				if err != nil {
					return err
				}
				return app.Output(a, func(w io.Writer) { fmt.Fprintf(w, "%s %s (%s)\n", a.ID, app.statusColor(a.Status), a.ActionID) })
			},
		}
	}
	cmd.AddCommand(list, resolve(true), resolve(false))
	return cmd
}

func newAuditCmd(app *App) *cobra.Command {
	cmd := &cobra.Command{Use: "audit", Short: "Inspect the audit log"}
	var q client.AuditQuery
	list := &cobra.Command{
		Use: "list", Short: "List audit entries (newest first)", Args: cobra.NoArgs,
		Example: "  pc audit list\n  pc audit list --action audio.volume.set --limit 10 --json",
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx, cancel := app.Ctx(cmd)
			defer cancel()
			l, err := app.Client().Audit(ctx, q)
			if err != nil {
				return err
			}
			return app.Output(l, func(w io.Writer) {
				t := Table(w)
				fmt.Fprintln(t, "ID\tTIME\tACTION\tCLIENT\tSTATUS\tERROR\tDURATION")
				for _, e := range l.Entries {
					fmt.Fprintf(t, "%d\t%s\t%s\t%s\t%s\t%s\t%dms\n", e.ID, e.Time.Local().Format("01-02 15:04:05"), e.ActionID, e.ClientID, app.statusColor(e.Status), e.ErrorCode, e.DurationMS)
				}
				t.Flush()
				if l.NextCursor != "" {
					fmt.Fprintf(w, "%s\n", app.dim("more: --cursor "+l.NextCursor))
				}
			})
		},
	}
	f := list.Flags()
	f.StringVar(&q.Action, "action", "", "filter by action ID")
	f.StringVar(&q.Client, "client", "", "filter by client ID")
	f.StringVar(&q.Status, "status", "", "filter by status")
	f.StringVar(&q.Cursor, "cursor", "", "pagination cursor")
	f.IntVar(&q.Limit, "limit", 50, "maximum entries")
	inspect := &cobra.Command{
		Use: "inspect <execution-id>", Short: "Show audit entries of one execution", Args: cobra.ExactArgs(1),
		Example: "  pc audit inspect exec_0123abcd",
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, cancel := app.Ctx(cmd)
			defer cancel()
			l, err := app.Client().Audit(ctx, client.AuditQuery{Limit: 500})
			if err != nil {
				return err
			}
			var match []protocol.AuditEntry
			for _, e := range l.Entries {
				if e.ExecutionID == args[0] {
					match = append(match, e)
				}
			}
			if len(match) == 0 {
				return protocol.Errorf(protocol.CodeNotFound, "no audit entries for %s in the latest 500", args[0])
			}
			return app.Output(match, func(w io.Writer) {
				for _, e := range match {
					KV(w, "Time", e.Time.Local().Format(time.RFC3339), "Action", e.ActionID, "Client", e.ClientID+" ("+e.ClientKind+")",
						"Risk", e.Risk, "Status", app.statusColor(e.Status), "Error", e.ErrorCode, "Duration", fmt.Sprintf("%dms", e.DurationMS),
						"Dry-run", e.DryRun, "Input hash", e.InputHash, "Request", e.RequestID)
					fmt.Fprintln(w)
				}
			})
		},
	}
	cmd.AddCommand(list, inspect)
	return cmd
}

func newPermissionsCmd(app *App) *cobra.Command {
	cmd := &cobra.Command{Use: "permissions", Aliases: []string{"perms"}, Short: "Inspect and manage per-client permissions"}
	list := &cobra.Command{
		Use: "list", Short: "List default and granted permissions per client kind", Args: cobra.NoArgs,
		Example: "  pc permissions list\n  pc permissions list --json",
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx, cancel := app.Ctx(cmd)
			defer cancel()
			l, err := app.Client().Permissions(ctx)
			if err != nil {
				return err
			}
			return app.Output(l, func(w io.Writer) {
				by := map[string][]string{}
				var order []string
				for _, g := range l.Grants {
					if _, ok := by[g.Subject]; !ok {
						order = append(order, g.Subject)
					}
					p := g.Permission
					if g.Source == "granted" {
						p += "*"
					}
					by[g.Subject] = append(by[g.Subject], p)
				}
				for _, s := range order {
					fmt.Fprintf(w, "%s (%d):\n  %s\n", s, len(by[s]), strings.Join(by[s], " "))
				}
				fmt.Fprintln(w, app.dim("* explicitly granted"))
			})
		},
	}
	inspect := &cobra.Command{
		Use: "inspect <client-kind>", Short: "Show the effective permissions of a client kind", Args: cobra.ExactArgs(1),
		Example: "  pc permissions inspect mcp",
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, cancel := app.Ctx(cmd)
			defer cancel()
			l, err := app.Client().Permissions(ctx)
			if err != nil {
				return err
			}
			var gs []protocol.Grant
			for _, g := range l.Grants {
				if g.Subject == args[0] {
					gs = append(gs, g)
				}
			}
			return app.Output(gs, func(w io.Writer) {
				t := Table(w)
				fmt.Fprintln(t, "PERMISSION\tSOURCE")
				for _, g := range gs {
					fmt.Fprintf(t, "%s\t%s\n", g.Permission, g.Source)
				}
				t.Flush()
			})
		},
	}
	change := func(grant bool) *cobra.Command {
		verb := "revoke"
		if grant {
			verb = "grant"
		}
		return &cobra.Command{
			Use: verb + " <client-kind> <permission>", Short: strings.ToUpper(verb[:1]) + verb[1:] + " a permission (interactive terminal only)",
			Example: "  pc permissions " + verb + " mcp audio.write",
			Args:    cobra.ExactArgs(2),
			RunE: func(cmd *cobra.Command, args []string) error {
				ctx, cancel := app.Ctx(cmd)
				defer cancel()
				if err := app.Client().SetGrant(ctx, args[0], args[1], grant); err != nil {
					return err
				}
				out := map[string]string{"subject": args[0], "permission": args[1], "result": verb + "ed"}
				return app.Output(out, func(w io.Writer) { fmt.Fprintf(w, "%sed %s to %s\n", verb, args[1], args[0]) })
			},
		}
	}
	cmd.AddCommand(list, inspect, change(true), change(false))
	return cmd
}

func newTaskCmd(app *App) *cobra.Command {
	cmd := &cobra.Command{Use: "task", Aliases: []string{"tasks"}, Short: "Inspect and cancel background tasks"}
	var status string
	var limit int
	list := &cobra.Command{
		Use: "list", Short: "List tasks", Args: cobra.NoArgs, Example: "  pc task list --status running",
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx, cancel := app.Ctx(cmd)
			defer cancel()
			l, err := app.Client().Tasks(ctx, status, "", limit)
			if err != nil {
				return err
			}
			return app.Output(l, func(w io.Writer) {
				if len(l.Tasks) == 0 {
					fmt.Fprintln(w, "no tasks")
					return
				}
				t := Table(w)
				fmt.Fprintln(t, "ID\tACTION\tSTATUS\tPROGRESS\tCREATED")
				for _, k := range l.Tasks {
					p := "-"
					if k.Progress != nil {
						p = fmt.Sprintf("%.0f%%", *k.Progress*100)
					}
					fmt.Fprintf(t, "%s\t%s\t%s\t%s\t%s\n", k.ID, k.ActionID, app.statusColor(k.Status), p, k.CreatedAt.Local().Format("01-02 15:04:05"))
				}
				t.Flush()
			})
		},
	}
	list.Flags().StringVar(&status, "status", "", "filter by status")
	list.Flags().IntVar(&limit, "limit", 50, "maximum tasks")
	show := func(use, short string) *cobra.Command {
		return &cobra.Command{
			Use: use + " <task-id>", Short: short, Args: cobra.ExactArgs(1), Example: "  pc task " + use + " task_0123abcd",
			RunE: func(cmd *cobra.Command, args []string) error {
				ctx, cancel := app.Ctx(cmd)
				defer cancel()
				t, err := app.Client().Task(ctx, args[0])
				if err != nil {
					return err
				}
				return app.Output(t, func(w io.Writer) {
					KV(w, "ID", t.ID, "Action", t.ActionID, "Status", app.statusColor(t.Status), "Client", t.ClientID, "Message", t.Message, "Created", t.CreatedAt.Local().Format(time.RFC3339))
					if t.Error != nil {
						fmt.Fprintf(w, "Error: %s\n", t.Error)
					}
					if len(t.Result) > 0 {
						fmt.Fprintf(w, "Result:\n%s\n", indent(t.Result))
					}
				})
			},
		}
	}
	cancelCmd := &cobra.Command{
		Use: "cancel <task-id>", Short: "Cancel a running task", Args: cobra.ExactArgs(1), Example: "  pc task cancel task_0123abcd",
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, cancel := app.Ctx(cmd)
			defer cancel()
			t, err := app.Client().CancelTask(ctx, args[0])
			if err != nil {
				return err
			}
			return app.Output(t, func(w io.Writer) { fmt.Fprintf(w, "cancellation requested for %s\n", t.ID) })
		},
	}
	cmd.AddCommand(list, show("status", "Show a task"), show("logs", "Show a task's message, result and error"), cancelCmd)
	return cmd
}
