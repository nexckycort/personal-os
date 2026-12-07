package cli

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/spf13/cobra"
	"golang.org/x/sys/unix"

	"github.com/nexckycort/personal-os/internal/capabilities/network"
)

func init() { addCommand(newWifiCmd) }

// scReadSecret reads a line from the terminal with echo disabled.
func scReadSecret(app *App, prompt string) (string, error) {
	f, ok := app.Stdin.(*os.File)
	if !ok || !isTerminal(f) {
		return "", usageError("no terminal to prompt for the password; use --password-stdin")
	}
	fd := int(f.Fd())
	old, err := unix.IoctlGetTermios(fd, unix.TCGETS)
	if err != nil {
		return "", err
	}
	noEcho := *old
	noEcho.Lflag &^= unix.ECHO
	if err := unix.IoctlSetTermios(fd, unix.TCSETS, &noEcho); err != nil {
		return "", err
	}
	defer func() { _ = unix.IoctlSetTermios(fd, unix.TCSETS, old) }() // best-effort echo restore
	fmt.Fprint(app.Stderr, prompt)
	line, err := bufio.NewReader(f).ReadString('\n')
	fmt.Fprintln(app.Stderr)
	return strings.TrimRight(line, "\r\n"), err
}

func newWifiCmd(app *App) *cobra.Command {
	cmd := &cobra.Command{Use: "wifi", Short: "Wi-Fi via NetworkManager"}
	status := &cobra.Command{
		Use: "status", Short: "Radio state and current network", Args: cobra.NoArgs, Example: "  pc wifi status",
		RunE: func(c *cobra.Command, _ []string) error {
			return RunAction(app, c, "network.wifi.status", nil, func(w io.Writer, s network.WifiStatus) {
				cur := "-"
				if s.Connected != nil {
					cur = fmt.Sprintf("%s (%d%%, %s)", s.Connected.SSID, s.Connected.Signal, s.Connected.Freq)
				}
				KV(w, "Enabled", s.Enabled, "Hardware", s.Hardware, "Device", s.Device, "Connected", cur)
			})
		},
	}
	var rescan bool
	scan := &cobra.Command{
		Use: "scan", Short: "Visible networks", Args: cobra.NoArgs, Example: "  pc wifi scan\n  pc wifi scan --rescan --json",
		RunE: func(c *cobra.Command, _ []string) error {
			return RunAction(app, c, "network.wifi.scan", network.ScanInput{Rescan: rescan}, func(w io.Writer, o network.ScanOutput) {
				tw := Table(w)
				fmt.Fprintln(tw, " \tSSID\tSIGNAL\tSECURITY\tCHAN\tBSSID")
				for _, n := range o.Networks {
					mark := " "
					if n.InUse {
						mark = "*"
					}
					fmt.Fprintf(tw, "%s\t%s\t%d%%\t%s\t%d\t%s\n", mark, n.SSID, n.Signal, n.Security, n.Channel, n.BSSID)
				}
				tw.Flush()
			})
		},
	}
	scan.Flags().BoolVar(&rescan, "rescan", false, "force a fresh scan")
	var ask, fromStdin, hidden bool
	connect := &cobra.Command{
		Use: "connect <ssid>", Short: "Connect to a network (the password is prompted, never passed as an argument)", Args: cobra.ExactArgs(1),
		Example: "  pc wifi connect HomeNet           # saved or open network\n  pc wifi connect CafeNet --ask     # prompt for the passphrase\n  pass show wifi | pc wifi connect CafeNet --password-stdin",
		RunE: func(c *cobra.Command, args []string) error {
			in := network.ConnectInput{SSID: args[0], Hidden: hidden}
			switch {
			case fromStdin:
				line, err := bufio.NewReader(app.Stdin).ReadString('\n')
				if err != nil && err != io.EOF {
					return err
				}
				in.Password = strings.TrimRight(line, "\r\n")
			case ask:
				pw, err := scReadSecret(app, "Passphrase for "+args[0]+": ")
				if err != nil {
					return err
				}
				in.Password = pw
			}
			return RunAction(app, c, "network.wifi.connect", in, func(w io.Writer, r network.WifiResult) {
				fmt.Fprintf(w, "connected %s to %s\n", r.Device, r.SSID)
			})
		},
	}
	connect.Flags().BoolVar(&ask, "ask", false, "prompt for the passphrase on the terminal")
	connect.Flags().BoolVar(&fromStdin, "password-stdin", false, "read the passphrase from stdin")
	connect.Flags().BoolVar(&hidden, "hidden", false, "the network is hidden")
	simple := func(use, id, short string) *cobra.Command {
		return &cobra.Command{Use: use, Short: short, Args: cobra.NoArgs, Example: "  pc wifi " + use,
			RunE: func(c *cobra.Command, _ []string) error {
				return RunAction(app, c, id, nil, func(w io.Writer, r network.WifiResult) { fmt.Fprintf(w, "%s: ok\n", r.Action) })
			}}
	}
	cmd.AddCommand(status, scan, connect,
		simple("disconnect", "network.wifi.disconnect", "Disconnect Wi-Fi (asks for confirmation)"),
		simple("on", "network.wifi.on", "Turn the Wi-Fi radio on"),
		simple("off", "network.wifi.off", "Turn the Wi-Fi radio off (asks for confirmation)"))
	return cmd
}
