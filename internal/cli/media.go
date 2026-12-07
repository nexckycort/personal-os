package cli

import (
	"fmt"
	"io"
	"time"

	"github.com/spf13/cobra"

	"github.com/nexckycort/personal-os/internal/capabilities/media"
)

func init() { addCommand(newMediaCmd) }

func printPlayer(w io.Writer, p media.Player) {
	track := p.Title
	if p.Artist != "" {
		track = p.Artist + " — " + track
	}
	pos := ""
	if p.LengthMS > 0 {
		pos = fmt.Sprintf(" [%s / %s]", (time.Duration(p.PositionMS) * time.Millisecond).Truncate(time.Second), (time.Duration(p.LengthMS) * time.Millisecond).Truncate(time.Second))
	}
	fmt.Fprintf(w, "%s (%s): %s %s%s\n", p.Identity, p.ID, p.Status, track, pos)
}

func newMediaCmd(app *App) *cobra.Command {
	cmd := &cobra.Command{Use: "media", Short: "Control media players (MPRIS)"}
	var player string
	status := &cobra.Command{
		Use: "status", Short: "Show the active player and track", Args: cobra.NoArgs,
		Example: "  pc media status\n  pc media status --player spotify",
		RunE: func(cmd *cobra.Command, _ []string) error {
			return RunAction(app, cmd, "media.status", media.Target{Player: player}, func(w io.Writer, p media.Player) { printPlayer(w, p) })
		},
	}
	status.Flags().StringVarP(&player, "player", "p", "", "player id or name")
	players := &cobra.Command{
		Use: "players", Short: "List running players", Args: cobra.NoArgs, Example: "  pc media players --json",
		RunE: func(cmd *cobra.Command, _ []string) error {
			return RunAction(app, cmd, "media.players", nil, func(w io.Writer, l media.PlayerList) {
				if len(l.Players) == 0 {
					fmt.Fprintln(w, "no media players running")
				}
				for _, p := range l.Players {
					printPlayer(w, p)
				}
			})
		},
	}
	cmd.AddCommand(status, players)
	for _, c := range []struct{ use, id, short string }{
		{"play", "media.play", "Start or resume playback"},
		{"pause", "media.pause", "Pause playback"},
		{"toggle", "media.toggle", "Toggle play/pause"},
		{"next", "media.next", "Next track"},
		{"previous", "media.previous", "Previous track"},
		{"stop", "media.stop", "Stop playback"},
	} {
		sub := &cobra.Command{
			Use: c.use, Short: c.short, Args: cobra.NoArgs, Example: "  pc media " + c.use,
			RunE: func(cmd *cobra.Command, _ []string) error {
				return RunAction(app, cmd, c.id, media.Target{Player: player}, func(w io.Writer, p media.Player) { printPlayer(w, p) })
			},
		}
		sub.Flags().StringVarP(&player, "player", "p", "", "player id or name")
		cmd.AddCommand(sub)
	}
	return cmd
}
