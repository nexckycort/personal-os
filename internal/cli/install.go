package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/nexckycort/personal-os/internal/doctor"
	"github.com/nexckycort/personal-os/internal/install"
)

func init() {
	addCommand(newInstallCmd)
	addCommand(newUninstallCmd)
	addCommand(newUpgradeCmd)
}

func (a *App) installer(prefix string, noSystemd bool) (*install.Installer, error) {
	self, err := os.Executable()
	if err != nil {
		return nil, err
	}
	self, _ = filepath.EvalSymlinks(self)
	bin, units := install.DefaultLocations(prefix)
	in := &install.Installer{Paths: a.Paths(), BinPath: bin, UnitDir: units, Self: self, Out: a.Stderr}
	if a.JSON {
		in.Out = a.Stderr
	} else {
		in.Out = a.Stdout
	}
	if !noSystemd {
		in.Systemctl = doctor.SystemctlRunner()
	}
	return in, nil
}

func (a *App) confirm(prompt string) bool {
	if !isTerminal(a.Stdin) {
		return false
	}
	fmt.Fprintf(a.Stderr, "%s [y/N] ", prompt)
	line, _ := bufio.NewReader(a.Stdin).ReadString('\n')
	ans := strings.ToLower(strings.TrimSpace(line))
	return ans == "y" || ans == "yes"
}

func newInstallCmd(app *App) *cobra.Command {
	var enable, yes, noSystemd, noDoctor bool
	var prefix string
	cmd := &cobra.Command{
		Use:   "install",
		Short: "Install pc into ~/.local/bin and the systemd user units (no root needed)",
		Long: `Install copies this binary to ~/.local/bin/pc, prepares the XDG directories,
writes pc-daemon.service and pc-dashboard.service to ~/.config/systemd/user and
reloads the user manager. It never installs packages, never edits dotfiles and
never enables lingering. The dashboard unit stays disabled.`,
		Example: "  make build && ./dist/pc install\n  ./dist/pc install --enable\n  ./dist/pc install --prefix ~/bin --no-systemd",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			in, err := app.installer(prefix, noSystemd)
			if err != nil {
				return err
			}
			if !enable && !yes && !noSystemd && !app.JSON {
				enable = app.confirm("Enable pc-daemon.service to start with your session?")
			}
			ctx := cmd.Context()
			if err := in.Install(ctx, enable); err != nil {
				return err
			}
			var rep *doctor.Report
			if !noDoctor {
				env := doctor.DefaultEnv(app.Paths())
				env.BinPath, env.UnitDir = in.BinPath, in.UnitDir
				if noSystemd {
					env.Systemctl = nil
				}
				r := doctor.Run(ctx, env)
				rep = &r
			}
			out := map[string]any{"binary": in.BinPath, "units": in.UnitDir, "enabled": enable, "doctor": rep}
			if app.JSON {
				return app.PrintJSON(out)
			}
			if rep != nil {
				fmt.Fprintf(app.Stdout, "• doctor: %d ok, %d warnings, %d failures (details: pc doctor)\n", rep.OK, rep.Warn, rep.Fail)
			}
			fmt.Fprint(app.Stdout, `
Next steps:
  pc daemon start            # start the daemon now
  pc status                  # check it works
  pc dash start && pc dash open   # optional web dashboard
  pc mcp install codex       # optional: register the MCP server with Codex
  pc skill install           # optional: install agent skills
  pc completion zsh > "${fpath[1]}/_pc"   # optional: shell completion
`)
			return nil
		},
	}
	f := cmd.Flags()
	f.BoolVar(&enable, "enable", false, "enable pc-daemon.service at login")
	f.BoolVarP(&yes, "yes", "y", false, "non-interactive: do not prompt (daemon stays disabled unless --enable)")
	f.BoolVar(&noSystemd, "no-systemd", false, "do not call systemctl (units are still written)")
	f.BoolVar(&noDoctor, "no-doctor", false, "skip the post-install diagnostics")
	f.StringVar(&prefix, "prefix", "", "binary directory (default ~/.local/bin)")
	return cmd
}

func newUninstallCmd(app *App) *cobra.Command {
	var purge, noSystemd bool
	var prefix string
	cmd := &cobra.Command{
		Use:     "uninstall",
		Short:   "Stop services and remove the units and binary (keeps data unless --purge)",
		Example: "  pc uninstall\n  pc uninstall --purge",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			in, err := app.installer(prefix, noSystemd)
			if err != nil {
				return err
			}
			if purge {
				p := app.Paths()
				fmt.Fprintf(app.Stderr, "This permanently deletes %s, %s, %s and %s.\n", p.ConfigDir, p.DataDir, p.StateDir, p.CacheDir)
				if !app.confirm("Delete all Personal OS data and configuration?") {
					return &exitError{code: ExitError, err: errors.New("purge not confirmed (requires an interactive terminal)")}
				}
			}
			if err := in.Uninstall(cmd.Context(), purge); err != nil {
				return err
			}
			return app.Output(map[string]any{"uninstalled": true, "purged": purge}, func(w io.Writer) { fmt.Fprintln(w, "uninstalled") })
		},
	}
	cmd.Flags().BoolVar(&purge, "purge", false, "also delete data, state, cache and configuration (asks for confirmation)")
	cmd.Flags().BoolVar(&noSystemd, "no-systemd", false, "do not call systemctl")
	cmd.Flags().StringVar(&prefix, "prefix", "", "binary directory (default ~/.local/bin)")
	return cmd
}

func newUpgradeCmd(app *App) *cobra.Command {
	var noSystemd bool
	var prefix string
	cmd := &cobra.Command{
		Use:   "upgrade",
		Short: "Replace the installed binary with this build and restart running services",
		Long: `Upgrade installs the binary you are running (a local build) over the installed
one and restarts pc services that are active. It never downloads anything.`,
		Example: "  make build && ./dist/pc upgrade",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			in, err := app.installer(prefix, noSystemd)
			if err != nil {
				return err
			}
			ctx, cancel := context.WithCancel(cmd.Context())
			defer cancel()
			if err := in.Upgrade(ctx); err != nil {
				return err
			}
			if app.JSON {
				return app.PrintJSON(map[string]any{"upgraded": in.BinPath})
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&noSystemd, "no-systemd", false, "do not call systemctl")
	cmd.Flags().StringVar(&prefix, "prefix", "", "binary directory (default ~/.local/bin)")
	return cmd
}
