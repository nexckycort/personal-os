package cli

import (
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/nexckycort/personal-os/internal/capabilities/storage"
)

func init() { addCommand(newDiskCmd) }

func scPrintBlock(tw io.Writer, d storage.BlockDevice) {
	fmt.Fprintf(tw, "%s%s\t%s\t%s\t%s\t%s\t%s\n", strings.Repeat("  ", d.Depth), d.Name, d.Type, Bytes(d.Size), d.FSType, strings.Join(d.Mountpoints, ","), strings.TrimSpace(d.Model+" "+d.Transport))
}

func newDiskCmd(app *App) *cobra.Command {
	cmd := &cobra.Command{Use: "disk", Aliases: []string{"storage"}, Short: "Disks, mounts, usage and SMART health (read-only)"}
	var all bool
	list := &cobra.Command{
		Use: "list", Short: "Block devices and partitions", Args: cobra.NoArgs, Example: "  pc disk list\n  pc disk list --all --json",
		RunE: func(c *cobra.Command, _ []string) error {
			return RunAction(app, c, "storage.disks", storage.DisksInput{All: all}, func(w io.Writer, d storage.Disks) {
				tw := Table(w)
				fmt.Fprintln(tw, "NAME\tTYPE\tSIZE\tFS\tMOUNTS\tMODEL")
				for _, dv := range d.Devices {
					scPrintBlock(tw, dv)
				}
				tw.Flush()
			})
		},
	}
	list.Flags().BoolVar(&all, "all", false, "include zram/loop devices")
	usage := &cobra.Command{
		Use: "usage", Short: "Filesystem usage", Args: cobra.NoArgs, Example: "  pc disk usage",
		RunE: func(c *cobra.Command, _ []string) error {
			return RunAction(app, c, "storage.usage", storage.UsageInput{}, func(w io.Writer, u storage.UsageOutput) {
				tw := Table(w)
				fmt.Fprintln(tw, "MOUNT\tFS\tSIZE\tUSED\tAVAIL\tUSE%\tSOURCE")
				for _, f := range u.Filesystems {
					fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s %.1f%%\t%s\n", f.MountPoint, f.FSType, Bytes(f.Total), Bytes(f.Used), Bytes(f.Available), scBar(f.UsedPercent, 10), f.UsedPercent, f.Source)
				}
				tw.Flush()
			})
		},
	}
	var mountsAll bool
	mounts := &cobra.Command{
		Use: "mounts", Short: "Mounted filesystems", Args: cobra.NoArgs, Example: "  pc disk mounts --all",
		RunE: func(c *cobra.Command, _ []string) error {
			return RunAction(app, c, "storage.mounts", storage.MountsInput{All: mountsAll}, func(w io.Writer, m storage.MountsOutput) {
				tw := Table(w)
				fmt.Fprintln(tw, "MOUNT\tFS\tSOURCE\tOPTIONS")
				for _, x := range m.Mounts {
					fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", x.MountPoint, x.FSType, x.Source, scTrunc(x.Options, 50))
				}
				tw.Flush()
			})
		},
	}
	mounts.Flags().BoolVar(&mountsAll, "all", false, "include pseudo filesystems")
	var dev string
	health := &cobra.Command{
		Use: "health [device]", Short: "SMART health via smartctl (usually needs root)", Args: cobra.MaximumNArgs(1),
		Example: "  pc disk health\n  pc disk health /dev/nvme0n1",
		RunE: func(c *cobra.Command, args []string) error {
			if len(args) == 1 {
				dev = args[0]
			}
			return RunAction(app, c, "storage.health", storage.HealthInput{Device: dev}, func(w io.Writer, h storage.Health) {
				tw := Table(w)
				fmt.Fprintln(tw, "DEVICE\tMODEL\tSMART\tTEMP\tHOURS\tNOTE")
				for _, r := range h.Devices {
					smart, note := "-", ""
					if r.Passed != nil {
						smart = map[bool]string{true: "PASSED", false: "FAILED"}[*r.Passed]
					}
					if r.Error != nil {
						note = r.Error.Code + ": " + r.Error.Message
					}
					hours := "-"
					if r.PowerOnHours != nil {
						hours = strconv.FormatInt(*r.PowerOnHours, 10)
					}
					fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", r.Device, r.Model, smart, scOpt(r.TemperatureC, "%.0f°C"), hours, note)
				}
				tw.Flush()
				fmt.Fprintf(w, "status: %s\n", app.statusColor(h.Status))
			})
		},
	}
	cmd.AddCommand(list, usage, mounts, health)
	return cmd
}
