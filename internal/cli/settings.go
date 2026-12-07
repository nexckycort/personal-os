package cli

import (
	"fmt"
	"io"

	"github.com/spf13/cobra"

	"github.com/nexckycort/personal-os/internal/capabilities/settings"
)

func init() { addCommand(newSettingsCmd) }

func newSettingsCmd(app *App) *cobra.Command {
	cmd := &cobra.Command{Use: "settings", Short: "Open System Settings panels (KDE Plasma)"}
	open := &cobra.Command{
		Use:   "open [panel]",
		Short: "Open System Settings, optionally on a panel (id or search term)",
		Example: `  pc settings open
  pc settings open bluetooth
  pc settings open kcm_powerdevilprofilesconfig
  pc settings open energía`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			in := settings.OpenInput{}
			if len(args) == 1 {
				in.Panel = args[0]
			}
			return RunAction(app, cmd, "settings.open", in, func(w io.Writer, o settings.Opened) {
				if app.Quiet {
					return
				}
				if o.Panel == "" {
					fmt.Fprintln(w, "opened System Settings")
					return
				}
				fmt.Fprintf(w, "opened System Settings on %s\n", o.Panel)
			})
		},
	}
	panels := &cobra.Command{
		Use:     "panels [query]",
		Short:   "List settings panels",
		Example: "  pc settings panels\n  pc settings panels power --json",
		Args:    cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			in := settings.PanelsInput{}
			if len(args) == 1 {
				in.Query = args[0]
			}
			return RunAction(app, cmd, "settings.panels", in, func(w io.Writer, out settings.PanelsOutput) {
				t := Table(w)
				fmt.Fprintln(t, "PANEL\tDESCRIPTION")
				for _, p := range out.Panels {
					fmt.Fprintf(t, "%s\t%s\n", p.ID, p.Description)
				}
				t.Flush()
			})
		},
	}
	cmd.AddCommand(open, panels)
	return cmd
}
