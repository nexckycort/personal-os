package cli

import (
	"fmt"
	"io"
	"strconv"

	"github.com/spf13/cobra"

	"github.com/nexckycort/personal-os/internal/capabilities/desktop"
	"github.com/nexckycort/personal-os/internal/capabilities/windows"
)

func init() { addCommand(newWindowsCmd) }

func newWindowsCmd(app *App) *cobra.Command {
	cmd := &cobra.Command{Use: "windows", Aliases: []string{"win"}, Short: "Application windows (KWin)"}
	list := &cobra.Command{
		Use: "list", Short: "List windows", Args: cobra.NoArgs, Example: "  pc windows list\n  pc windows list --json",
		RunE: func(cmd *cobra.Command, _ []string) error {
			return RunAction(app, cmd, "windows.list", nil, func(w io.Writer, l windows.List) {
				t := Table(w)
				fmt.Fprintln(t, "\tID\tAPP\tPID\tDESKTOP\tTITLE")
				for _, win := range l.Windows {
					mark := ""
					if win.Active {
						mark = "*"
					} else if win.Minimized {
						mark = "_"
					}
					ds := "all"
					if len(win.Desktops) > 0 {
						ds = fmt.Sprint(win.Desktops)
					}
					title := win.Title
					if len(title) > 70 {
						title = title[:67] + "..."
					}
					fmt.Fprintf(t, "%s\t%s\t%s\t%d\t%s\t%s\n", mark, win.ID, win.App, win.PID, ds, title)
				}
				t.Flush()
			})
		},
	}
	op := func(use, id, short string) *cobra.Command {
		return &cobra.Command{
			Use: use + " <window>", Short: short, Args: cobra.ExactArgs(1),
			Example: "  pc windows " + use + " firefox\n  pc windows " + use + " '{c315f18a-6a66-4133-be63-4532378f0a15}'",
			RunE: func(cmd *cobra.Command, args []string) error {
				return RunAction(app, cmd, id, windows.Target{Window: args[0]}, func(w io.Writer, r windows.Result) {
					fmt.Fprintf(w, "%s: %s — %s\n", r.Operation, r.Window.App, r.Window.Title)
				})
			},
		}
	}
	move := &cobra.Command{
		Use: "move <window> <desktop>", Short: "Move a window to a virtual desktop", Args: cobra.ExactArgs(2),
		Example: "  pc windows move firefox 2",
		RunE: func(cmd *cobra.Command, args []string) error {
			n, err := strconv.Atoi(args[1])
			if err != nil {
				return usageError("desktop must be a number")
			}
			return RunAction(app, cmd, "windows.move", windows.Move{Window: args[0], Desktop: n}, func(w io.Writer, r windows.Result) {
				fmt.Fprintf(w, "moved %s — %s to desktop %d\n", r.Window.App, r.Window.Title, n)
			})
		},
	}
	shot := &cobra.Command{
		Use: "screenshot", Short: "Capture the active window to a PNG file", Args: cobra.NoArgs,
		Example: "  pc windows screenshot",
		RunE: func(cmd *cobra.Command, _ []string) error {
			return RunAction(app, cmd, "desktop.screenshot", desktop.ScreenshotInput{Mode: "active_window"}, func(w io.Writer, s desktop.Screenshot) {
				fmt.Fprintln(w, s.Path)
			})
		},
	}
	cmd.AddCommand(list,
		op("focus", "windows.focus", "Focus a window"),
		op("close", "windows.close", "Close a window (asks for confirmation)"),
		op("minimize", "windows.minimize", "Minimize a window"),
		op("maximize", "windows.maximize", "Maximize a window"),
		move, shot)
	return cmd
}
