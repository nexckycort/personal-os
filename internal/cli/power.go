package cli

import (
	"encoding/json"
	"fmt"
	"io"

	"github.com/spf13/cobra"

	"github.com/nexckycort/personal-os/internal/capabilities/power"
)

func init() {
	for _, p := range []struct{ use, id, short string }{
		{"lock", "power.lock", "Lock the graphical session"},
		{"suspend", "power.suspend", "Suspend the computer (asks for confirmation)"},
		{"reboot", "power.reboot", "Reboot the computer (asks for confirmation)"},
		{"shutdown", "power.shutdown", "Power off the computer (asks for confirmation)"},
	} {
		addCommand(func(app *App) *cobra.Command {
			return &cobra.Command{
				Use: p.use, Short: p.short, Args: cobra.NoArgs, Example: "  pc " + p.use,
				RunE: func(c *cobra.Command, _ []string) error {
					return RunAction(app, c, p.id, nil, func(w io.Writer, r power.Result) {
						if !app.Quiet {
							fmt.Fprintf(w, "%s: ok\n", p.use)
						}
					})
				},
			}
		})
	}
}

func jsonMarshal(v any) ([]byte, error) { return json.Marshal(v) }
