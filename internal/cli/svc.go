package cli

import (
	"fmt"
	"io"
	"os/exec"
	"strings"

	"github.com/spf13/cobra"

	"github.com/nexckycort/personal-os/internal/capabilities/services"
)

func init() { addCommand(newSvcCmd) }

func scScope(system bool) string {
	if system {
		return "system"
	}
	return "user"
}

func newSvcCmd(app *App) *cobra.Command {
	cmd := &cobra.Command{Use: "svc", Aliases: []string{"services"}, Short: "systemd services (user scope by default, --system for system services)"}
	var sys bool
	cmd.PersistentFlags().BoolVar(&sys, "system", false, "operate on system services instead of user services")

	var state string
	list := &cobra.Command{
		Use: "list", Short: "List services", Args: cobra.NoArgs,
		Example: "  pc svc list\n  pc svc list --system --state failed --json",
		RunE: func(c *cobra.Command, _ []string) error {
			return RunAction(app, c, "services.list", services.ListInput{Scope: scScope(sys), State: state}, func(w io.Writer, l services.ListOutput) {
				tw := Table(w)
				fmt.Fprintln(tw, "UNIT\tACTIVE\tSUB\tDESCRIPTION")
				for _, u := range l.Units {
					fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", scTrunc(u.Unit, 60), app.statusColor(u.Active), u.Sub, scTrunc(u.Description, 60))
				}
				tw.Flush()
			})
		},
	}
	list.Flags().StringVar(&state, "state", "", "filter: active, inactive, failed, running")

	status := &cobra.Command{
		Use: "status <name>", Short: "Show a service's status", Args: cobra.ExactArgs(1),
		Example: "  pc svc status pipewire\n  pc svc status nginx --system",
		RunE: func(c *cobra.Command, args []string) error {
			return RunAction(app, c, "services.status", services.NameInput{Name: args[0], Scope: scScope(sys)}, func(w io.Writer, s services.Status) {
				mem := "-"
				if s.MemoryBytes != nil {
					mem = Bytes(*s.MemoryBytes)
				}
				KV(w, "Unit", s.Unit, "Description", s.Description, "Scope", s.Scope, "Active", app.statusColor(s.Active)+" ("+s.Sub+")",
					"Since", s.Since, "Enabled", s.Enabled, "Main PID", s.MainPID, "Memory", mem, "Restarts", s.Restarts, "Unit file", s.Path)
			})
		},
	}
	change := func(verb string) *cobra.Command {
		return &cobra.Command{
			Use: verb + " <name>", Short: strings.ToUpper(verb[:1]) + verb[1:] + " a service (system scope asks polkit)", Args: cobra.ExactArgs(1),
			Example: fmt.Sprintf("  pc svc %s syncthing\n  pc svc %s nginx --system", verb, verb),
			RunE: func(c *cobra.Command, args []string) error {
				return RunAction(app, c, "services."+verb, services.NameInput{Name: args[0], Scope: scScope(sys)}, func(w io.Writer, r services.ChangeResult) {
					fmt.Fprintf(w, "%s %s: now %s\n", r.Verb, r.Unit, app.statusColor(r.Active))
				})
			},
		}
	}
	var in services.LogsInput
	var follow bool
	logs := &cobra.Command{
		Use: "logs <name>", Short: "Show a service's journal", Args: cobra.ExactArgs(1),
		Example: "  pc svc logs pipewire -n 50\n  pc svc logs nginx --system --follow",
		RunE: func(c *cobra.Command, args []string) error {
			in.Name, in.Scope = args[0], scScope(sys)
			if follow {
				// Streaming is presentation only (read-only): validate, then
				// hand the terminal to journalctl.
				if err := in.Validate(); err != nil {
					return usageError("%v", err)
				}
				a := services.LogArgs(in, true)
				for i := range a {
					if a[i] == "json" && i > 0 && a[i-1] == "-o" {
						a[i] = "short-iso"
						if app.JSON {
							a[i] = "json"
						}
					}
				}
				x := exec.CommandContext(c.Context(), "journalctl", a...)
				x.Stdout, x.Stderr = app.Stdout, app.Stderr
				if err := x.Run(); err != nil && c.Context().Err() == nil {
					return err
				}
				return nil
			}
			return RunAction(app, c, "services.logs", in, func(w io.Writer, l services.LogsOutput) {
				for _, e := range l.Entries {
					fmt.Fprintf(w, "%s %s\n", app.dim(e.Time.Local().Format("01-02 15:04:05")), e.Message)
				}
			})
		},
	}
	logs.Flags().BoolVarP(&follow, "follow", "f", false, "stream new entries")
	logs.Flags().IntVarP(&in.Lines, "lines", "n", 100, "number of entries")
	logs.Flags().StringVarP(&in.Priority, "priority", "p", "", "maximum priority (err, warning, info...)")
	logs.Flags().StringVar(&in.Since, "since", "", "e.g. '1 hour ago'")
	cmd.AddCommand(list, status, change("start"), change("stop"), change("restart"), logs)
	return cmd
}
