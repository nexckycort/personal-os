package cli

import (
	"fmt"
	"io"
	"strconv"

	"github.com/spf13/cobra"

	"github.com/nexckycort/personal-os/internal/capabilities/power"
)

func init() {
	addCommand(newPowerCmd)
	addCommand(newHelperCmd)
}

func printProfiles(app *App, w io.Writer, st power.ProfileStatus) {
	for _, p := range st.Profiles {
		mark := "  "
		if p.Active {
			mark = app.color("32", "* ")
		}
		extra := ""
		if p.Degraded != "" && p.Degraded != "no" {
			extra = app.yellow(" (degraded: " + p.Degraded + ")")
		}
		fmt.Fprintf(w, "%s%s%s\n", mark, p.Name, extra)
	}
}

func printChargeLimits(w io.Writer, out power.ChargeLimitOutput) {
	if len(out.Batteries) == 0 {
		fmt.Fprintln(w, "no battery supports a charge limit")
		return
	}
	t := Table(w)
	fmt.Fprintln(t, "BATTERY\tSTOP AT\tRESUME BELOW")
	for _, b := range out.Batteries {
		start := "-"
		if b.Start != nil {
			start = strconv.Itoa(*b.Start) + "%"
		}
		fmt.Fprintf(t, "%s\t%d%%\t%s\n", b.Battery, b.End, start)
	}
	t.Flush()
}

func newPowerCmd(app *App) *cobra.Command {
	cmd := &cobra.Command{Use: "power", Short: "Power profile and battery charge limit (see also pc lock/suspend/reboot/shutdown)"}

	profile := &cobra.Command{
		Use:   "profile [power-saver|balanced|performance]",
		Short: "Show or switch the power profile",
		Example: `  pc power profile
  pc power profile power-saver
  pc power profile performance --json`,
		Args:      cobra.MaximumNArgs(1),
		ValidArgs: []string{"power-saver", "balanced", "performance"},
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 0 {
				return RunAction(app, cmd, "power.profile.get", nil, func(w io.Writer, st power.ProfileStatus) { printProfiles(app, w, st) })
			}
			return RunAction(app, cmd, "power.profile.set", power.ProfileInput{Profile: args[0]}, func(w io.Writer, st power.ProfileStatus) {
				printProfiles(app, w, st)
			})
		},
	}

	var start int
	var battery string
	charge := &cobra.Command{
		Use:   "charge-limit [percent]",
		Short: "Show or set the battery charge limit (asks for confirmation and your password)",
		Long: `Without arguments, shows each battery's charge thresholds. With a percent,
stops charging at that level (e.g. 80 to extend battery life; 100 removes the
limit). Writing the threshold needs root: the daemon asks for confirmation and
then polkit asks for your password (pkexec). Some firmware resets the limit on
reboot; KDE Power Management can also manage it.`,
		Example: `  pc power charge-limit
  pc power charge-limit 80
  pc power charge-limit 80 --start 75
  pc power charge-limit 100`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 0 {
				return RunAction(app, cmd, "power.battery.charge_limit.get", nil, func(w io.Writer, out power.ChargeLimitOutput) { printChargeLimits(w, out) })
			}
			end, err := strconv.Atoi(args[0])
			if err != nil {
				return usageError("percent must be a number between 20 and 100")
			}
			in := power.ChargeLimitInput{End: end, Battery: battery}
			if cmd.Flags().Changed("start") {
				in.Start = &start
			}
			return RunAction(app, cmd, "power.battery.charge_limit.set", in, func(w io.Writer, out power.ChargeLimitOutput) { printChargeLimits(w, out) })
		},
	}
	charge.Flags().IntVar(&start, "start", 0, "resume charging below this percent (batteries that support it)")
	charge.Flags().StringVar(&battery, "battery", "", "battery name, e.g. BAT0 (default: the only one)")

	cmd.AddCommand(profile, charge)
	return cmd
}

// newHelperCmd holds privileged helpers that the daemon runs through pkexec.
// They are hidden: users never call them directly.
func newHelperCmd(*App) *cobra.Command {
	cmd := &cobra.Command{Use: "helper", Short: "Privileged helpers run by the daemon via pkexec", Hidden: true}
	var battery string
	var start, end int
	charge := &cobra.Command{
		Use: "charge-limit", Short: "Write battery charge thresholds (root)", Args: cobra.NoArgs, Hidden: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			var s *int
			if cmd.Flags().Changed("start") {
				s = &start
			}
			return power.WriteChargeLimit("/sys", battery, s, end)
		},
	}
	charge.Flags().StringVar(&battery, "battery", "", "battery name")
	charge.Flags().IntVar(&start, "start", 0, "start threshold")
	charge.Flags().IntVar(&end, "end", 0, "end threshold")
	cmd.AddCommand(charge)
	return cmd
}
