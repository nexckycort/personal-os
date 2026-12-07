package cli

import (
	"fmt"
	"io"

	"github.com/spf13/cobra"

	"github.com/nexckycort/personal-os/internal/capabilities/desktop"
)

func init() { addCommand(newDesktopCmd) }

func printDesktops(w io.Writer, ds []desktop.VirtualDesktop) {
	for _, d := range ds {
		mark := " "
		if d.Current {
			mark = "*"
		}
		fmt.Fprintf(w, "%s %d  %s\n", mark, d.Number, d.Name)
	}
}

func newDesktopCmd(app *App) *cobra.Command {
	cmd := &cobra.Command{Use: "desktop", Short: "Graphical session, virtual desktops and screenshots"}
	info := &cobra.Command{
		Use: "info", Short: "Session, compositor and virtual desktops", Args: cobra.NoArgs, Example: "  pc desktop info",
		RunE: func(cmd *cobra.Command, _ []string) error {
			return RunAction(app, cmd, "desktop.info", nil, func(w io.Writer, i desktop.Info) {
				KV(w, "Session", i.SessionType, "Desktop", i.Desktop, "Compositor", i.Compositor)
				if len(i.VirtualDesktops) > 0 {
					fmt.Fprintln(w, "Virtual desktops:")
					printDesktops(w, i.VirtualDesktops)
				}
				for _, warn := range i.Warnings {
					fmt.Fprintln(w, app.yellow("warning: ")+warn)
				}
			})
		},
	}
	var mode, dest string
	shot := &cobra.Command{
		Use: "screenshot", Short: "Capture the screen to a PNG file and print its path", Args: cobra.NoArgs,
		Example: "  pc desktop screenshot\n  pc desktop screenshot --mode monitor --to pictures",
		RunE: func(cmd *cobra.Command, _ []string) error {
			return RunAction(app, cmd, "desktop.screenshot", desktop.ScreenshotInput{Mode: mode, Destination: dest}, func(w io.Writer, s desktop.Screenshot) {
				fmt.Fprintln(w, s.Path)
			})
		},
	}
	shot.Flags().StringVar(&mode, "mode", "", "fullscreen (default), monitor or active_window")
	shot.Flags().StringVar(&dest, "to", "", "cache (default) or pictures")
	workspaces := &cobra.Command{
		Use: "workspaces", Short: "List compositor virtual desktops", Args: cobra.NoArgs, Example: "  pc desktop workspaces",
		RunE: func(cmd *cobra.Command, _ []string) error {
			return RunAction(app, cmd, "desktop.workspaces", nil, func(w io.Writer, l desktop.WorkspaceList) { printDesktops(w, l.Workspaces) })
		},
	}
	ws := &cobra.Command{Use: "workspace", Short: "Switch compositor virtual desktop"}
	ws.AddCommand(&cobra.Command{
		Use: "switch <number|name>", Short: "Switch to a virtual desktop", Args: cobra.ExactArgs(1), Example: "  pc desktop workspace switch 2",
		RunE: func(cmd *cobra.Command, args []string) error {
			return RunAction(app, cmd, "desktop.workspace.switch", desktop.SwitchInput{Workspace: args[0]}, func(w io.Writer, d desktop.VirtualDesktop) {
				fmt.Fprintf(w, "switched to %d (%s)\n", d.Number, d.Name)
			})
		},
	})
	cmd.AddCommand(info, shot, workspaces, ws)
	return cmd
}
