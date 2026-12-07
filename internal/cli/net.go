package cli

import (
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"

	"github.com/nexckycort/personal-os/internal/capabilities/network"
)

func init() { addCommand(newNetCmd) }

func newNetCmd(app *App) *cobra.Command {
	cmd := &cobra.Command{Use: "net", Aliases: []string{"network"}, Short: "Network status, interfaces, sockets and routes"}
	status := &cobra.Command{
		Use: "status", Short: "NetworkManager state and active connections", Args: cobra.NoArgs, Example: "  pc net status --json",
		RunE: func(c *cobra.Command, _ []string) error {
			return RunAction(app, c, "network.status", nil, func(w io.Writer, s network.Status) {
				gw := "-"
				if s.DefaultRoute != nil {
					gw = s.DefaultRoute.Gateway + " via " + s.DefaultRoute.Dev
				}
				KV(w, "State", app.statusColor(s.State), "Connectivity", s.Connectivity, "Networking", s.Networking, "Wi-Fi", s.Wifi, "Default route", gw)
				var phys []string
				for _, a := range s.Active {
					if a.Type != "bridge" && a.Type != "loopback" {
						phys = append(phys, fmt.Sprintf("%s (%s on %s)", a.Name, a.Type, a.Device))
					}
				}
				fmt.Fprintf(w, "Active: %s\n", strings.Join(phys, ", "))
			})
		},
	}
	var all bool
	ifaces := &cobra.Command{
		Use: "interfaces", Short: "Network interfaces and addresses", Args: cobra.NoArgs, Example: "  pc net interfaces\n  pc net interfaces --all",
		RunE: func(c *cobra.Command, _ []string) error {
			return RunAction(app, c, "network.interfaces", network.InterfacesInput{All: all}, func(w io.Writer, o network.InterfacesOutput) {
				tw := Table(w)
				fmt.Fprintln(tw, "NAME\tKIND\tSTATE\tADDRESSES\tRX\tTX")
				for _, it := range o.Interfaces {
					var as []string
					for _, a := range it.Addresses {
						as = append(as, fmt.Sprintf("%s/%d", a.Address, a.PrefixLen))
					}
					fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", it.Name, it.Kind, it.State, strings.Join(as, " "), Bytes(it.RxBytes), Bytes(it.TxBytes))
				}
				tw.Flush()
			})
		},
	}
	ifaces.Flags().BoolVar(&all, "all", false, "include loopback, bridges and veth")
	var in network.ConnectionsInput
	conns := &cobra.Command{
		Use: "connections", Short: "TCP/UDP sockets", Args: cobra.NoArgs, Example: "  pc net connections --state listen",
		RunE: func(c *cobra.Command, _ []string) error {
			return RunAction(app, c, "network.connections", in, func(w io.Writer, o network.ConnectionsOutput) {
				tw := Table(w)
				fmt.Fprintln(tw, "PROTO\tLOCAL\tREMOTE\tSTATE\tPROCESS")
				for _, s := range o.Sockets {
					proc := ""
					if s.PID > 0 {
						proc = fmt.Sprintf("%s(%d)", s.Process, s.PID)
					}
					fmt.Fprintf(tw, "%s\t%s:%d\t%s:%d\t%s\t%s\n", s.Proto, s.LocalAddr, s.LocalPort, s.RemoteAddr, s.RemotePort, s.State, proc)
				}
				tw.Flush()
			})
		},
	}
	conns.Flags().StringVar(&in.State, "state", "all", "listen, established or all")
	conns.Flags().StringVar(&in.Proto, "proto", "all", "tcp, udp or all")
	routes := &cobra.Command{
		Use: "routes", Short: "Routing tables", Args: cobra.NoArgs, Example: "  pc net routes",
		RunE: func(c *cobra.Command, _ []string) error {
			return RunAction(app, c, "network.routes", nil, func(w io.Writer, o network.RoutesOutput) {
				tw := Table(w)
				fmt.Fprintln(tw, "DST\tGATEWAY\tDEV\tPROTO\tMETRIC")
				for _, r := range o.Routes {
					fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%d\n", r.Dst, r.Gateway, r.Dev, r.Protocol, r.Metric)
				}
				tw.Flush()
			})
		},
	}
	cmd.AddCommand(status, ifaces, conns, routes)
	return cmd
}
