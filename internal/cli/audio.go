package cli

import (
	"fmt"
	"io"
	"strconv"

	"github.com/spf13/cobra"

	"github.com/nexckycort/personal-os/internal/capabilities/audio"
)

func init() { addCommand(newAudioCmd) }

func printDevices(app *App, w io.Writer, ds []audio.Device) {
	t := Table(w)
	fmt.Fprintln(t, "\tID\tVOLUME\tMUTE\tDEVICE")
	for _, d := range ds {
		mark := ""
		if d.Default {
			mark = "*"
		}
		fmt.Fprintf(t, "%s\t%d\t%d%%\t%v\t%s\n", mark, d.ID, d.Volume, d.Mute, d.Description)
	}
	t.Flush()
}

func printVolume(app *App, w io.Writer, s audio.VolumeState) {
	m := ""
	if s.Mute {
		m = " " + app.yellow("(muted)")
	}
	dry := ""
	if !s.Applied {
		dry = app.dim(" [dry-run]")
	}
	fmt.Fprintf(w, "%s: %d%%%s%s\n", s.Description, s.Volume, m, dry)
}

func parsePercent(s string, lo, hi int) (int, error) {
	v, err := strconv.Atoi(s)
	if err != nil || v < lo || v > hi {
		return 0, usageError("expected a number between %d and %d, got %q", lo, hi, s)
	}
	return v, nil
}

func newAudioCmd(app *App) *cobra.Command {
	cmd := &cobra.Command{Use: "audio", Short: "Volume, mute and audio devices (PipeWire)"}
	var device string
	var input bool
	target := func(c *cobra.Command) {
		c.Flags().StringVarP(&device, "device", "d", "", "device id, node name or description substring (default device when empty)")
		c.Flags().BoolVar(&input, "input", false, "act on the default input (microphone) instead of the output")
	}

	status := &cobra.Command{
		Use: "status", Short: "Default output/input with volume and mute", Args: cobra.NoArgs,
		Example: "  pc audio status\n  pc audio status --json",
		RunE: func(cmd *cobra.Command, _ []string) error {
			return RunAction(app, cmd, "audio.status", nil, func(w io.Writer, s audio.Status) {
				fmt.Fprintf(w, "Server: %s\n", s.Server)
				for _, d := range []*audio.Device{s.Output, s.Input} {
					if d == nil {
						continue
					}
					m := ""
					if d.Mute {
						m = " " + app.yellow("(muted)")
					}
					fmt.Fprintf(w, "%-7s %d%%%s  %s\n", d.Kind+":", d.Volume, m, d.Description)
				}
			})
		},
	}
	devices := &cobra.Command{
		Use: "devices", Short: "All audio outputs and inputs", Args: cobra.NoArgs, Example: "  pc audio devices",
		RunE: func(cmd *cobra.Command, _ []string) error {
			return RunAction(app, cmd, "audio.devices", nil, func(w io.Writer, l audio.DeviceList) {
				fmt.Fprintln(w, "Outputs:")
				printDevices(app, w, l.Outputs)
				fmt.Fprintln(w, "\nInputs:")
				printDevices(app, w, l.Inputs)
			})
		},
	}

	volume := &cobra.Command{Use: "volume", Short: "Get or change the volume"}
	vget := &cobra.Command{
		Use: "get", Short: "Show the volume", Args: cobra.NoArgs, Example: "  pc audio volume get\n  pc audio volume get --input",
		RunE: func(cmd *cobra.Command, _ []string) error {
			return RunAction(app, cmd, "audio.volume.get", audio.Target{Device: device, Input: input}, func(w io.Writer, s audio.VolumeState) { printVolume(app, w, s) })
		},
	}
	target(vget)
	vset := &cobra.Command{
		Use: "set <percent>", Short: "Set the volume (0-150)", Args: cobra.ExactArgs(1),
		Example: "  pc audio volume set 30\n  pc audio volume set 50 --device hdmi\n  pc audio volume set 30 --dry-run",
		RunE: func(cmd *cobra.Command, args []string) error {
			v, err := parsePercent(args[0], 0, audio.MaxVolume)
			if err != nil {
				return err
			}
			return RunAction(app, cmd, "audio.volume.set", audio.VolumeSet{Volume: v, Device: device, Input: input}, func(w io.Writer, s audio.VolumeState) { printVolume(app, w, s) })
		},
	}
	target(vset)
	step := func(use, id, short string) *cobra.Command {
		c := &cobra.Command{
			Use: use + " [step]", Short: short, Args: cobra.MaximumNArgs(1),
			Example: "  pc audio volume " + use + " 10",
			RunE: func(cmd *cobra.Command, args []string) error {
				n := 5
				if len(args) == 1 {
					var err error
					if n, err = parsePercent(args[0], 1, 100); err != nil {
						return err
					}
				}
				return RunAction(app, cmd, id, audio.VolumeStep{Step: n, Device: device, Input: input}, func(w io.Writer, s audio.VolumeState) { printVolume(app, w, s) })
			},
		}
		target(c)
		return c
	}
	volume.AddCommand(vget, vset, step("up", "audio.volume.up", "Raise the volume (default step 5)"), step("down", "audio.volume.down", "Lower the volume (default step 5)"))

	mute := func(use, id, short string) *cobra.Command {
		c := &cobra.Command{
			Use: use, Short: short, Args: cobra.NoArgs, Example: "  pc audio " + use + "\n  pc audio " + use + " --input",
			RunE: func(cmd *cobra.Command, _ []string) error {
				return RunAction(app, cmd, id, audio.Target{Device: device, Input: input}, func(w io.Writer, s audio.VolumeState) { printVolume(app, w, s) })
			},
		}
		target(c)
		return c
	}

	sel := func(use, listID, setID string, outputs bool) *cobra.Command {
		g := &cobra.Command{Use: use, Short: "List or select audio " + use + "s"}
		g.AddCommand(&cobra.Command{
			Use: "list", Short: "List " + use + " devices", Args: cobra.NoArgs, Example: "  pc audio " + use + " list",
			RunE: func(cmd *cobra.Command, _ []string) error {
				return RunAction(app, cmd, listID, nil, func(w io.Writer, l audio.DeviceList) {
					if outputs {
						printDevices(app, w, l.Outputs)
					} else {
						printDevices(app, w, l.Inputs)
					}
				})
			},
		}, &cobra.Command{
			Use: "set <device>", Short: "Make a device the default " + use, Args: cobra.ExactArgs(1),
			Example: "  pc audio " + use + " set 61\n  pc audio " + use + " set speaker",
			RunE: func(cmd *cobra.Command, args []string) error {
				return RunAction(app, cmd, setID, audio.SelectDevice{Device: args[0]}, func(w io.Writer, d audio.Device) {
					fmt.Fprintf(w, "default %s: %s (id %d)\n", d.Kind, d.Description, d.ID)
				})
			},
		})
		return g
	}
	cmd.AddCommand(status, devices, volume,
		mute("mute", "audio.mute", "Mute the default output (or --input)"),
		mute("unmute", "audio.unmute", "Unmute the default output (or --input)"),
		sel("output", "audio.outputs.list", "audio.outputs.set", true),
		sel("input", "audio.inputs.list", "audio.inputs.set", false))
	return cmd
}
