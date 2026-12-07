package cli

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/spf13/cobra"

	"github.com/nexckycort/personal-os/internal/dashboard"
)

func init() { addCommand(newAuthCmd) }

// Dashboard web credentials are held by the running dashboard server and
// managed through its private control socket.
func newAuthCmd(app *App) *cobra.Command {
	cmd := &cobra.Command{Use: "auth", Short: "Manage dashboard sessions and paired devices"}
	sessions := &cobra.Command{
		Use: "sessions", Short: "List active dashboard web sessions", Args: cobra.NoArgs,
		Example: "  pc auth sessions\n  pc auth sessions --json",
		RunE: func(cmd *cobra.Command, _ []string) error {
			st, err := authState(cmd, app)
			if err != nil {
				return err
			}
			return app.Output(st.Sessions, func(w io.Writer) {
				if len(st.Sessions) == 0 {
					fmt.Fprintln(w, "no active sessions")
					return
				}
				t := Table(w)
				fmt.Fprintln(t, "ID\tKIND\tDEVICE\tIP\tCREATED\tLAST SEEN\tEXPIRES")
				for _, s := range st.Sessions {
					kind := "local"
					if s.Remote {
						kind = "remote"
					}
					fmt.Fprintf(t, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n", s.ID, kind, dashOr(s.DeviceID), s.RemoteIP,
						s.CreatedAt.Local().Format("01-02 15:04"), s.LastSeen.Local().Format("15:04:05"), s.ExpiresAt.Local().Format("01-02 15:04"))
				}
				t.Flush()
			})
		},
	}
	clients := &cobra.Command{
		Use: "clients", Short: "List paired remote devices", Args: cobra.NoArgs,
		Example: "  pc auth clients",
		RunE: func(cmd *cobra.Command, _ []string) error {
			st, err := authState(cmd, app)
			if err != nil {
				return err
			}
			return app.Output(st.Devices, func(w io.Writer) {
				if len(st.Devices) == 0 {
					fmt.Fprintln(w, "no paired devices (pair one with `pc dash pair` in remote mode)")
					return
				}
				t := Table(w)
				fmt.Fprintln(t, "ID\tNAME\tSTATUS\tPAIRED\tLAST SEEN")
				for _, d := range st.Devices {
					status := "active"
					if d.Revoked {
						status = "revoked"
					}
					fmt.Fprintf(t, "%s\t%s\t%s\t%s\t%s\n", d.ID, d.Name, app.statusColor(status), d.CreatedAt.Local().Format("2006-01-02"), d.LastSeen.Local().Format("01-02 15:04"))
				}
				t.Flush()
			})
		},
	}
	revoke := &cobra.Command{
		Use: "revoke <session-id|device-id>", Short: "Revoke a web session or a paired device", Args: cobra.ExactArgs(1),
		Example: "  pc auth revoke dev_abcd1234\n  pc auth revoke k3j4h5g6f7d8s9a0",
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, cancel := context.WithTimeout(cmd.Context(), 10*time.Second)
			defer cancel()
			var out map[string]string
			if err := app.controlCall(ctx, http.MethodPost, "/revoke", map[string]string{"id": args[0]}, &out); err != nil {
				return err
			}
			return app.Output(out, func(w io.Writer) { fmt.Fprintf(w, "revoked %s\n", args[0]) })
		},
	}
	cmd.AddCommand(sessions, clients, revoke)
	return cmd
}

func authState(cmd *cobra.Command, app *App) (dashboard.AuthState, error) {
	ctx, cancel := context.WithTimeout(cmd.Context(), 10*time.Second)
	defer cancel()
	var st dashboard.AuthState
	err := app.controlCall(ctx, http.MethodGet, "/sessions", nil, &st)
	return st, err
}

func dashOr(s string) string {
	if s == "" {
		return "-"
	}
	return s
}
