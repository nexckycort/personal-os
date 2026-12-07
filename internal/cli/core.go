package cli

import (
	"errors"
	"fmt"
	"io"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"personal-os/internal/buildinfo"
	"personal-os/internal/capabilities/system"
	"personal-os/internal/client"
	"personal-os/internal/protocol"
)

func init() {
	addCommand(newVersionCmd)
	addCommand(newStatusCmd)
	addCommand(newInfoCmd)
	addCommand(newHealthCmd)
	addCommand(newUptimeCmd)
	addCommand(newCapabilitiesCmd)
}

// VersionInfo is the --json output of `pc version`.
type VersionInfo struct {
	Version  string           `json:"version"`
	Commit   string           `json:"commit,omitempty"`
	Date     string           `json:"date,omitempty"`
	Go       string           `json:"go"`
	Protocol int              `json:"protocol"`
	Daemon   *protocol.Health `json:"daemon,omitempty"`
}

func newVersionCmd(app *App) *cobra.Command {
	return &cobra.Command{
		Use:     "version",
		Short:   "Print version information",
		Example: "  pc version\n  pc version --json",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			v := VersionInfo{Version: buildinfo.Version, Commit: buildinfo.Commit, Date: buildinfo.Date, Go: runtime.Version(), Protocol: protocol.Version}
			ctx, cancel := app.Ctx(cmd)
			defer cancel()
			if h, err := app.Client().Health(ctx); err == nil {
				v.Daemon = &h
			}
			return app.Output(v, func(w io.Writer) {
				fmt.Fprintf(w, "pc %s", v.Version)
				if v.Commit != "" {
					fmt.Fprintf(w, " (%s)", v.Commit)
				}
				fmt.Fprintf(w, " %s protocol v%d\n", v.Go, v.Protocol)
				if v.Daemon != nil {
					fmt.Fprintf(w, "daemon %s (pid %d)\n", v.Daemon.Version, v.Daemon.PID)
				} else {
					fmt.Fprintln(w, "daemon not running")
				}
			})
		},
	}
}

// StatusOutput is the stable --json output of `pc status`.
type StatusOutput struct {
	Daemon protocol.Health `json:"daemon"`
	System system.Status   `json:"system"`
}

func newStatusCmd(app *App) *cobra.Command {
	return &cobra.Command{
		Use:     "status",
		Short:   "Daemon and system status",
		Example: "  pc status\n  pc status --json",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx, cancel := app.Ctx(cmd)
			defer cancel()
			h, err := app.Client().Health(ctx)
			if err != nil {
				return err
			}
			var st system.Status
			if err := app.Call(cmd, "system.status", nil, &st); err != nil {
				return err
			}
			out := StatusOutput{Daemon: h, System: st}
			return app.Output(out, func(w io.Writer) {
				KV(w,
					"Daemon", fmt.Sprintf("%s (v%s, pid %d, up %s)", app.statusColor(h.Status), h.Version, h.PID, system.HumanDuration(time.Duration(h.UptimeSec)*time.Second)),
					"Host", st.Hostname,
					"OS", st.Distribution,
					"Kernel", st.Kernel,
					"Session", strings.TrimSpace(st.SessionType+" "+st.Desktop),
					"Uptime", st.Uptime.Human,
					"Load", fmt.Sprintf("%.2f %.2f %.2f (%d cores)", st.Load.Load1, st.Load.Load5, st.Load.Load15, st.CPUCores),
					"Memory", fmt.Sprintf("%s / %s (%.1f%%)", Bytes(st.Memory.Used), Bytes(st.Memory.Total), st.Memory.UsedPercent),
					"Swap", fmt.Sprintf("%s / %s", Bytes(st.Memory.SwapUsed), Bytes(st.Memory.SwapTotal)),
				)
			})
		},
	}
}

func newInfoCmd(app *App) *cobra.Command {
	return &cobra.Command{
		Use:     "info",
		Short:   "Daemon information and how it sees this client",
		Example: "  pc info --json",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx, cancel := app.Ctx(cmd)
			defer cancel()
			i, err := app.Client().Info(ctx)
			if err != nil {
				return err
			}
			return app.Output(i, func(w io.Writer) {
				KV(w, "Version", i.Version, "Protocol", i.Protocol, "Socket", i.Socket, "Database", i.Database,
					"Config", i.Config, "Actions", i.Actions, "Started", i.StartedAt.Local().Format(time.RFC3339),
					"Client", fmt.Sprintf("%s (kind %s, interactive %v)", i.Client.ID, i.Client.Kind, i.Client.Interactive))
			})
		},
	}
}

func newHealthCmd(app *App) *cobra.Command {
	return &cobra.Command{
		Use:     "health",
		Short:   "Check that the daemon is healthy",
		Example: "  pc health && echo ok",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx, cancel := app.Ctx(cmd)
			defer cancel()
			h, err := app.Client().Health(ctx)
			if err != nil {
				return err
			}
			return app.Output(h, func(w io.Writer) {
				fmt.Fprintf(w, "%s (pid %d, uptime %ds)\n", app.statusColor(h.Status), h.PID, h.UptimeSec)
			})
		},
	}
}

func newUptimeCmd(app *App) *cobra.Command {
	return &cobra.Command{
		Use:     "uptime",
		Short:   "Time since boot",
		Example: "  pc uptime",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return RunAction(app, cmd, "system.uptime", nil, func(w io.Writer, u system.Uptime) {
				fmt.Fprintf(w, "up %s (since %s)\n", u.Human, u.BootTime.Local().Format("2006-01-02 15:04"))
			})
		},
	}
}

func newCapabilitiesCmd(app *App) *cobra.Command {
	var showEnv bool
	cmd := &cobra.Command{
		Use:     "capabilities",
		Aliases: []string{"caps"},
		Short:   "Show which capabilities are available on this machine",
		Example: "  pc capabilities\n  pc capabilities --json",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx, cancel := app.Ctx(cmd)
			defer cancel()
			c, err := app.Client().Capabilities(ctx)
			if err != nil {
				return err
			}
			return app.Output(c, func(w io.Writer) {
				if showEnv {
					keys := make([]string, 0, len(c.Environment))
					for k := range c.Environment {
						if k != "tools" && k != "graphical_env" {
							keys = append(keys, k)
						}
					}
					sort.Strings(keys)
					t := Table(w)
					for _, k := range keys {
						fmt.Fprintf(t, "%s:\t%v\n", k, c.Environment[k])
					}
					t.Flush()
					fmt.Fprintln(w)
				}
				t := Table(w)
				fmt.Fprintln(t, "CAPABILITY\tSTATUS\tACTIONS\tREASON")
				for _, cp := range c.Capabilities {
					fmt.Fprintf(t, "%s\t%s\t%d\t%s\n", cp.ID, app.statusColor(cp.Availability.Status), len(cp.Actions), cp.Availability.Reason)
				}
				t.Flush()
			})
		},
	}
	cmd.Flags().BoolVar(&showEnv, "env", false, "also print the detected environment")
	return cmd
}

// isUnavailable reports whether err means the daemon is down.
func isUnavailable(err error) bool { return errors.Is(err, client.ErrDaemonUnavailable) }
