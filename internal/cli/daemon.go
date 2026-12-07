package cli

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/nexckycort/personal-os/internal/daemon"
)

func init() { addCommand(newDaemonCmd) }

// DaemonUnit is the systemd user unit name.
const (
	DaemonUnit    = "pc-daemon.service"
	DashboardUnit = "pc-dashboard.service"
)

func newDaemonCmd(app *App) *cobra.Command {
	cmd := &cobra.Command{Use: "daemon", Short: "Manage the Personal OS daemon (systemd user service)"}
	serve := &cobra.Command{
		Use:     "serve",
		Short:   "Run the daemon in the foreground (used by systemd)",
		Example: "  pc daemon serve\n  pc daemon serve --socket /tmp/pc-test.sock",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := app.LoadConfig()
			if err != nil {
				return fmt.Errorf("config: %w", err)
			}
			level := slog.LevelInfo
			switch {
			case app.Verbose || cfg.Daemon.LogLevel == "debug":
				level = slog.LevelDebug
			case cfg.Daemon.LogLevel == "warn":
				level = slog.LevelWarn
			case cfg.Daemon.LogLevel == "error":
				level = slog.LevelError
			}
			log := slog.New(slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{Level: level}))
			ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			return daemon.Serve(ctx, daemon.Options{Paths: app.Paths(), Config: cfg, Log: log, Socket: app.Socket})
		},
	}
	cmd.AddCommand(serve,
		systemctlCmd(app, "start", "Start the daemon service", DaemonUnit),
		systemctlCmd(app, "stop", "Stop the daemon service", DaemonUnit),
		systemctlCmd(app, "restart", "Restart the daemon service", DaemonUnit),
		systemctlCmd(app, "enable", "Start the daemon automatically at login", DaemonUnit),
		systemctlCmd(app, "disable", "Do not start the daemon at login", DaemonUnit),
		unitStatusCmd(app, DaemonUnit, func(ctx context.Context) any {
			h, err := app.Client().Health(ctx)
			if err != nil {
				return nil
			}
			return h
		}),
		logsCmd(app, DaemonUnit),
	)
	return cmd
}

// systemctl runs `systemctl --user <args>` and returns combined output.
func systemctl(ctx context.Context, args ...string) ([]byte, error) {
	c := exec.CommandContext(ctx, "systemctl", append([]string{"--user"}, args...)...)
	return c.CombinedOutput()
}

func unitInstalled(ctx context.Context, unit string) bool {
	out, err := systemctl(ctx, "list-unit-files", "--no-legend", unit)
	return err == nil && len(out) > 0
}

func systemctlCmd(app *App, verb, short, unit string) *cobra.Command {
	return &cobra.Command{
		Use: verb, Short: short, Args: cobra.NoArgs,
		Example: fmt.Sprintf("  pc %s %s", map[string]string{DaemonUnit: "daemon", DashboardUnit: "dash"}[unit], verb),
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx, cancel := context.WithTimeout(cmd.Context(), 30*time.Second)
			defer cancel()
			if !unitInstalled(ctx, unit) {
				return &exitError{code: ExitUnavailable, err: fmt.Errorf("%s is not installed; run `pc install` first (or use `pc %s serve` in the foreground)", unit, map[string]string{DaemonUnit: "daemon", DashboardUnit: "dash"}[unit])}
			}
			if out, err := systemctl(ctx, verb, unit); err != nil {
				return fmt.Errorf("systemctl --user %s %s: %w: %s", verb, unit, err, out)
			}
			if verb == "start" || verb == "restart" {
				if err := waitActive(ctx, unit); err != nil {
					return err
				}
			}
			res := map[string]string{"unit": unit, "result": verb}
			return app.Output(res, func(w io.Writer) {
				if !app.Quiet {
					fmt.Fprintf(w, "%s: %s ok\n", unit, verb)
				}
			})
		},
	}
}

func waitActive(ctx context.Context, unit string) error {
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		out, _ := systemctl(ctx, "is-active", unit)
		switch string(trimNL(out)) {
		case "active":
			return nil
		case "failed":
			return fmt.Errorf("%s failed to start; see `journalctl --user -u %s`", unit, unit)
		}
		time.Sleep(200 * time.Millisecond)
	}
	return fmt.Errorf("%s did not become active within 10s", unit)
}

func trimNL(b []byte) []byte {
	for len(b) > 0 && (b[len(b)-1] == '\n' || b[len(b)-1] == '\r' || b[len(b)-1] == ' ') {
		b = b[:len(b)-1]
	}
	return b
}

// UnitStatus is the --json output of `pc daemon status` / `pc dash status`.
type UnitStatus struct {
	Unit      string `json:"unit"`
	Installed bool   `json:"installed"`
	Active    string `json:"active"`
	Enabled   string `json:"enabled"`
	Detail    any    `json:"detail,omitempty"`
}

func unitStatusCmd(app *App, unit string, detail func(context.Context) any) *cobra.Command {
	return &cobra.Command{
		Use: "status", Short: "Show service status", Args: cobra.NoArgs,
		Example: "  pc daemon status --json",
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx, cancel := context.WithTimeout(cmd.Context(), 10*time.Second)
			defer cancel()
			st := UnitStatus{Unit: unit, Installed: unitInstalled(ctx, unit)}
			a, _ := systemctl(ctx, "is-active", unit)
			e, _ := systemctl(ctx, "is-enabled", unit)
			st.Active, st.Enabled = string(trimNL(a)), string(trimNL(e))
			if st.Enabled == "" {
				st.Enabled = "unknown"
			}
			if detail != nil {
				st.Detail = detail(ctx)
			}
			return app.Output(st, func(w io.Writer) {
				KV(w, "Unit", unit, "Installed", st.Installed, "Active", app.statusColor(st.Active), "Enabled", st.Enabled)
				if st.Detail != nil {
					fmt.Fprintf(w, "Detail: %+v\n", st.Detail)
				}
			})
		},
	}
}

func logsCmd(app *App, unit string) *cobra.Command {
	var follow bool
	var lines int
	cmd := &cobra.Command{
		Use: "logs", Short: "Show service logs from journald", Args: cobra.NoArgs,
		Example: "  pc daemon logs --follow\n  pc dash logs -n 200",
		RunE: func(cmd *cobra.Command, _ []string) error {
			args := []string{"--user", "-u", unit, "-n", strconv.Itoa(lines), "--no-pager"}
			if follow {
				args = append(args, "-f")
			}
			if app.JSON {
				args = append(args, "-o", "json")
			} else {
				args = append(args, "-o", "cat")
			}
			c := exec.CommandContext(cmd.Context(), "journalctl", args...)
			c.Stdout, c.Stderr = app.Stdout, app.Stderr
			// Ctrl+C on --follow kills journalctl; that is a normal exit.
			if err := c.Run(); err != nil && cmd.Context().Err() == nil {
				return err
			}
			return nil
		},
	}
	cmd.Flags().BoolVarP(&follow, "follow", "f", false, "follow new log lines")
	cmd.Flags().IntVarP(&lines, "lines", "n", 100, "number of lines")
	return cmd
}
