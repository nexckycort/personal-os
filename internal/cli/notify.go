package cli

import (
	"fmt"
	"io"

	"github.com/spf13/cobra"

	"github.com/nexckycort/personal-os/internal/capabilities/notifications"
)

func init() { addCommand(newNotifyCmd) }

func newNotifyCmd(app *App) *cobra.Command {
	cmd := &cobra.Command{Use: "notify", Short: "Desktop notifications"}
	var in notifications.SendInput
	send := &cobra.Command{
		Use: "send <summary>", Short: "Show a desktop notification", Args: cobra.ExactArgs(1),
		Example: "  pc notify send \"Build completed\"\n  pc notify send \"Personal OS\" --body \"Everything is working\" --urgency low",
		RunE: func(cmd *cobra.Command, args []string) error {
			in.Summary = args[0]
			return RunAction(app, cmd, "notifications.send", in, func(w io.Writer, s notifications.Sent) {
				if !app.Quiet {
					fmt.Fprintf(w, "sent notification %d\n", s.ID)
				}
			})
		},
	}
	f := send.Flags()
	f.StringVarP(&in.Body, "body", "b", "", "body text")
	f.StringVarP(&in.Urgency, "urgency", "u", "", "low, normal or critical")
	f.StringVar(&in.Icon, "icon", "", "icon name")
	f.IntVar(&in.TimeoutMS, "timeout-ms", 0, "expiration in milliseconds (0 = server default)")
	cmd.AddCommand(send)
	return cmd
}
