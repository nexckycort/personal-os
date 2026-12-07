package cli

import (
	"fmt"
	"io"

	"github.com/spf13/cobra"

	"github.com/nexckycort/personal-os/internal/capabilities/display"
)

func init() { addCommand(newDisplayCmd) }

func newDisplayCmd(app *App) *cobra.Command {
	cmd := &cobra.Command{Use: "display", Short: "Monitors and brightness"}
	list := &cobra.Command{
		Use: "list", Short: "List displays", Args: cobra.NoArgs, Example: "  pc display list --json",
		RunE: func(cmd *cobra.Command, _ []string) error {
			return RunAction(app, cmd, "display.list", nil, func(w io.Writer, l display.List) {
				t := Table(w)
				fmt.Fprintln(t, "NAME\tCONNECTED\tENABLED\tPRIMARY\tMODE\tSCALE\tPOSITION")
				for _, d := range l.Displays {
					mode := "-"
					if d.Width > 0 {
						mode = fmt.Sprintf("%dx%d", d.Width, d.Height)
						if d.RefreshHz > 0 {
							mode += fmt.Sprintf("@%.0f", d.RefreshHz)
						}
					}
					fmt.Fprintf(t, "%s\t%v\t%v\t%v\t%s\t%g\t%d,%d\n", d.Name, d.Connected, d.Enabled, d.Primary, mode, d.Scale, d.X, d.Y)
				}
				t.Flush()
			})
		},
	}
	var disp string
	bright := &cobra.Command{Use: "brightness", Short: "Get or set brightness"}
	bget := &cobra.Command{
		Use: "get", Short: "Show brightness", Args: cobra.NoArgs, Example: "  pc display brightness get",
		RunE: func(cmd *cobra.Command, _ []string) error {
			return RunAction(app, cmd, "display.brightness.get", display.GetInput{Display: disp}, func(w io.Writer, l display.BrightnessList) {
				for _, p := range l.Panels {
					fmt.Fprintf(w, "%s (%s, %s): %d%%\n", p.Label, p.ID, p.Backend, p.Percent)
				}
			})
		},
	}
	bset := &cobra.Command{
		Use: "set <percent>", Short: "Set brightness (1-100)", Args: cobra.ExactArgs(1),
		Example: "  pc display brightness set 50\n  pc display brightness set 70 --display dell",
		RunE: func(cmd *cobra.Command, args []string) error {
			v, err := parsePercent(args[0], 1, 100)
			if err != nil {
				return err
			}
			return RunAction(app, cmd, "display.brightness.set", display.SetInput{Percent: v, Display: disp}, func(w io.Writer, p display.Panel) {
				fmt.Fprintf(w, "%s: %d%%\n", p.Label, p.Percent)
			})
		},
	}
	for _, c := range []*cobra.Command{bget, bset} {
		c.Flags().StringVar(&disp, "display", "", "panel id or label")
	}
	bright.AddCommand(bget, bset)
	cmd.AddCommand(list, bright)
	return cmd
}
