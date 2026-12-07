package cli

import (
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/nexckycort/personal-os/internal/capabilities/system"
	"github.com/nexckycort/personal-os/internal/telemetry"
)

func init() { addCommand(newSysCmd) }

func scOpt(p *float64, format string) string {
	if p == nil {
		return "-"
	}
	return fmt.Sprintf(format, *p)
}

func scBar(pct float64, width int) string {
	n := int(pct / 100 * float64(width))
	n = max(0, min(width, n))
	return "[" + strings.Repeat("#", n) + strings.Repeat(".", width-n) + "]"
}

func newSysCmd(app *App) *cobra.Command {
	cmd := &cobra.Command{Use: "sys", Aliases: []string{"system"}, Short: "System information, resources and health"}
	simple := func(use, short, example string, run func(cmd *cobra.Command) error) *cobra.Command {
		return &cobra.Command{Use: use, Short: short, Example: example, Args: cobra.NoArgs, RunE: func(c *cobra.Command, _ []string) error { return run(c) }}
	}
	cmd.AddCommand(
		simple("info", "Operating system, kernel, hardware and session", "  pc sys info\n  pc sys info --json", func(c *cobra.Command) error {
			return RunAction(app, c, "system.info", nil, func(w io.Writer, i system.Info) {
				KV(w, "Host", i.Hostname, "OS", i.Distribution, "Kernel", i.Kernel, "Arch", i.Architecture,
					"Session", strings.TrimSpace(i.SessionType+" "+i.Desktop+" "+i.Compositor), "CPU", fmt.Sprintf("%s (%d threads)", i.CPUModel, i.CPUCores),
					"Memory", Bytes(i.MemoryTotal), "Booted", i.BootTime.Local().Format("2006-01-02 15:04"))
			})
		}),
		simple("memory", "RAM and swap usage", "  pc sys memory\n  pc sys memory --json", func(c *cobra.Command) error {
			return RunAction(app, c, "system.memory", nil, func(w io.Writer, m system.Memory) {
				swapPct := 0.0
				if m.SwapTotal > 0 {
					swapPct = float64(m.SwapUsed) / float64(m.SwapTotal) * 100
				}
				KV(w, "Memory", fmt.Sprintf("%s %s / %s (%.1f%%)", scBar(m.UsedPercent, 20), Bytes(m.Used), Bytes(m.Total), m.UsedPercent),
					"Available", Bytes(m.Available), "Cached", Bytes(m.Cached), "Buffers", Bytes(m.Buffers),
					"Swap", fmt.Sprintf("%s %s / %s (%.1f%%)", scBar(swapPct, 20), Bytes(m.SwapUsed), Bytes(m.SwapTotal), swapPct))
			})
		}),
		scCPUCmd(app),
		simple("temperatures", "Temperature sensors", "  pc sys temperatures", func(c *cobra.Command) error {
			return RunAction(app, c, "system.temperatures", nil, func(w io.Writer, t system.Temperatures) {
				if len(t.Sensors) == 0 {
					fmt.Fprintln(w, "no temperature sensors found")
					return
				}
				tw := Table(w)
				fmt.Fprintln(tw, "CHIP\tSENSOR\tTEMP\tCRITICAL")
				for _, s := range t.Sensors {
					fmt.Fprintf(tw, "%s\t%s\t%.1f°C\t%s\n", s.Chip, s.Label, s.Celsius, scOpt(s.Critical, "%.0f°C"))
				}
				tw.Flush()
			})
		}),
		simple("battery", "Battery and AC adapter", "  pc sys battery", func(c *cobra.Command) error {
			return RunAction(app, c, "system.battery", nil, func(w io.Writer, p system.Power) {
				if !p.Present {
					fmt.Fprintln(w, "no battery present")
					return
				}
				for _, b := range p.Batteries {
					ac := "-"
					if p.ACOnline != nil {
						ac = strconv.FormatBool(*p.ACOnline)
					}
					KV(w, "Battery", b.Name, "Status", b.Status, "Charge", scOpt(b.CapacityPct, "%.0f%%"), "Power", scOpt(b.PowerW, "%.1f W"),
						"Remaining", scOpt(b.TimeRemainingMin, "%.0f min"), "Health", scOpt(b.HealthPct, "%.0f%%"), "Energy", scOpt(b.EnergyNowWh, "%.1f Wh")+" / "+scOpt(b.EnergyFullWh, "%.1f Wh"),
						"AC online", ac)
				}
			})
		}),
		simple("metrics", "Telemetry snapshot (CPU, memory, I/O, temperatures, battery)", "  pc sys metrics --json", func(c *cobra.Command) error {
			return RunAction(app, c, "system.metrics", nil, func(w io.Writer, m system.Metrics) {
				KV(w, "CPU", fmt.Sprintf("%.1f%% (load %.2f)", m.CPU.UsagePercent, m.CPU.Load.Load1),
					"Memory", fmt.Sprintf("%s / %s (%.1f%%)", Bytes(m.Memory.Used), Bytes(m.Memory.Total), m.Memory.UsedPercent),
					"Swap", fmt.Sprintf("%s / %s", Bytes(m.Memory.SwapUsed), Bytes(m.Memory.SwapTotal)),
					"CPU temp", scOpt(m.Temperatures.CPUCelsius, "%.1f°C"), "Battery", scOpt(m.Battery.Percent, "%.0f%%")+" "+m.Battery.Status)
				tw := Table(w)
				fmt.Fprintln(tw, "\nDISK\tREAD/s\tWRITE/s")
				for _, d := range m.Disks {
					fmt.Fprintf(tw, "%s\t%s\t%s\n", d.Device, Bytes(uint64(d.ReadBps)), Bytes(uint64(d.WriteBps)))
				}
				fmt.Fprintln(tw, "\nINTERFACE\tRX/s\tTX/s")
				for _, n := range m.Network {
					fmt.Fprintf(tw, "%s\t%s\t%s\n", n.Interface, Bytes(uint64(n.RxBps)), Bytes(uint64(n.TxBps)))
				}
				tw.Flush()
			})
		}),
		scHistoryCmd(app),
		simple("health", "Health checks (memory, load, temperatures, disks, systemd units)", "  pc sys health\n  pc sys health --json", func(c *cobra.Command) error {
			var rep system.HealthReport
			if err := app.Call(c, "system.health", nil, &rep); err != nil {
				return err
			}
			if err := app.Output(rep, func(w io.Writer) {
				tw := Table(w)
				for _, ch := range rep.Checks {
					fmt.Fprintf(tw, "%s\t%s\t%s\n", app.statusColor(scCheckWord(ch.Status)), ch.ID, ch.Message)
				}
				tw.Flush()
				fmt.Fprintf(w, "\noverall: %s\n", app.statusColor(scCheckWord(rep.Status)))
			}); err != nil {
				return err
			}
			if rep.Status == system.CheckFail {
				return &exitError{code: ExitError, silent: true}
			}
			return nil
		}),
	)
	return cmd
}

func scCheckWord(s string) string {
	if s == system.CheckOK {
		return "ok"
	}
	return s
}

func scCPUCmd(app *App) *cobra.Command {
	var sample int
	c := &cobra.Command{
		Use: "cpu", Short: "CPU utilization (total and per core), frequency and load", Args: cobra.NoArgs,
		Example: "  pc sys cpu\n  pc sys cpu --sample 1000 --json",
		RunE: func(cmd *cobra.Command, _ []string) error {
			return RunAction(app, cmd, "system.cpu", system.CPUInput{SampleMS: sample}, func(w io.Writer, c system.CPU) {
				KV(w, "Model", c.Model, "Threads", c.Cores, "Usage", fmt.Sprintf("%s %.1f%%", scBar(c.UsagePercent, 20), c.UsagePercent),
					"Load", fmt.Sprintf("%.2f %.2f %.2f", c.Load.Load1, c.Load.Load5, c.Load.Load15),
					"Frequency", fmt.Sprintf("avg %.0f MHz, max %.0f MHz", c.FreqAvgMHz, c.FreqMaxMHz))
				tw := Table(w)
				for i, p := range c.PerCore {
					fmt.Fprintf(tw, "  cpu%d\t%s\t%5.1f%%\n", i, scBar(p, 20), p)
				}
				tw.Flush()
			})
		},
	}
	c.Flags().IntVar(&sample, "sample", 0, "sampling window in milliseconds (default 250)")
	return c
}

func scHistoryCmd(app *App) *cobra.Command {
	var in telemetry.HistoryInput
	c := &cobra.Command{
		Use: "history", Short: "Stored telemetry history (requires telemetry.history = true)", Args: cobra.NoArgs,
		Example: "  pc sys history --since 6h --json",
		RunE: func(cmd *cobra.Command, _ []string) error {
			return RunAction(app, cmd, "system.metrics.history", in, func(w io.Writer, h telemetry.History) {
				if !h.Enabled {
					fmt.Fprintln(w, "telemetry history is disabled; set [telemetry] history = true in config.toml")
				}
				tw := Table(w)
				fmt.Fprintln(tw, "TIME\tCPU\tMEMORY\tRX/s\tTX/s")
				for _, p := range h.Points {
					fmt.Fprintf(tw, "%s\t%.1f%%\t%s\t%s\t%s\n", p.Time.Local().Format("01-02 15:04:05"), p.CPU, Bytes(p.MemUsed), Bytes(uint64(p.RxBps)), Bytes(uint64(p.TxBps)))
				}
				tw.Flush()
			})
		},
	}
	c.Flags().StringVar(&in.Since, "since", "", "how far back (e.g. 15m, 6h, 7d; default 1h)")
	c.Flags().IntVar(&in.Points, "points", 0, "maximum points (default 300)")
	return c
}
