package cli

import (
	"fmt"
	"io"

	"github.com/spf13/cobra"

	"github.com/nexckycort/personal-os/internal/capabilities/bluetooth"
)

func init() { addCommand(newBTCmd) }

func printBTDevices(w io.Writer, ds []bluetooth.Device) {
	t := Table(w)
	fmt.Fprintln(t, "ADDRESS\tNAME\tPAIRED\tCONNECTED\tBATTERY")
	for _, d := range ds {
		bat := "-"
		if d.Battery != nil {
			bat = fmt.Sprintf("%d%%", *d.Battery)
		}
		fmt.Fprintf(t, "%s\t%s\t%v\t%v\t%s\n", d.Address, d.Name, d.Paired, d.Connected, bat)
	}
	t.Flush()
}

func newBTCmd(app *App) *cobra.Command {
	cmd := &cobra.Command{Use: "bt", Aliases: []string{"bluetooth"}, Short: "Bluetooth adapters and devices (BlueZ)"}
	printStatus := func(w io.Writer, s bluetooth.Status) {
		for _, a := range s.Adapters {
			fmt.Fprintf(w, "%s %s powered=%v discovering=%v\n", a.Name, a.Address, a.Powered, a.Discovering)
		}
		if len(s.Connected) > 0 {
			fmt.Fprintln(w, "Connected:")
			printBTDevices(w, s.Connected)
		}
	}
	status := &cobra.Command{
		Use: "status", Short: "Adapter state and connected devices", Args: cobra.NoArgs, Example: "  pc bt status",
		RunE: func(cmd *cobra.Command, _ []string) error {
			return RunAction(app, cmd, "bluetooth.status", nil, printStatus)
		},
	}
	devices := &cobra.Command{
		Use: "devices", Short: "Known devices", Args: cobra.NoArgs, Example: "  pc bt devices --json",
		RunE: func(cmd *cobra.Command, _ []string) error {
			return RunAction(app, cmd, "bluetooth.devices", nil, func(w io.Writer, l bluetooth.DeviceList) { printBTDevices(w, l.Devices) })
		},
	}
	var secs int
	scan := &cobra.Command{
		Use: "scan", Short: "Discover nearby devices", Args: cobra.NoArgs, Example: "  pc bt scan --seconds 10",
		RunE: func(cmd *cobra.Command, _ []string) error {
			return RunAction(app, cmd, "bluetooth.scan", bluetooth.ScanInput{Seconds: secs}, func(w io.Writer, l bluetooth.DeviceList) { printBTDevices(w, l.Devices) })
		},
	}
	scan.Flags().IntVar(&secs, "seconds", 8, "discovery duration (1-30)")
	dev := func(use, id, short string) *cobra.Command {
		return &cobra.Command{
			Use: use + " <device>", Short: short, Args: cobra.ExactArgs(1), Example: "  pc bt " + use + " AA:BB:CC:DD:EE:FF\n  pc bt " + use + " \"WH-1000XM4\"",
			RunE: func(cmd *cobra.Command, args []string) error {
				return RunAction(app, cmd, id, bluetooth.DeviceInput{Device: args[0]}, func(w io.Writer, d bluetooth.Device) {
					fmt.Fprintf(w, "%s %s paired=%v connected=%v\n", d.Name, d.Address, d.Paired, d.Connected)
				})
			},
		}
	}
	power := func(use, id string) *cobra.Command {
		return &cobra.Command{
			Use: use, Short: "Turn Bluetooth " + use, Args: cobra.NoArgs, Example: "  pc bt " + use,
			RunE: func(cmd *cobra.Command, _ []string) error { return RunAction(app, cmd, id, nil, printStatus) },
		}
	}
	cmd.AddCommand(status, devices, scan,
		dev("connect", "bluetooth.connect", "Connect a paired device"),
		dev("disconnect", "bluetooth.disconnect", "Disconnect a device"),
		dev("pair", "bluetooth.pair", "Pair a discovered device (asks for confirmation)"),
		power("on", "bluetooth.power.on"), power("off", "bluetooth.power.off"))
	return cmd
}
