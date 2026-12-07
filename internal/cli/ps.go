package cli

import (
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/nexckycort/personal-os/internal/capabilities/processes"
)

func init() { addCommand(newPsCmd) }

func scTrunc(s string, n int) string {
	if len([]rune(s)) <= n {
		return s
	}
	return string([]rune(s)[:n-1]) + "…"
}

func scPrintProcs(w io.Writer, l processes.List) {
	tw := Table(w)
	fmt.Fprintln(tw, "PID\tUSER\tCPU%\tMEM%\tRSS\tSTATE\tCOMMAND")
	for _, p := range l.Processes {
		fmt.Fprintf(tw, "%d\t%s\t%.1f\t%.1f\t%s\t%s\t%s\n", p.PID, scTrunc(p.User, 12), p.CPUPercent, p.MemPercent, Bytes(p.RSSBytes), p.State, scTrunc(p.Command, 70))
	}
	tw.Flush()
	if l.Total > len(l.Processes) {
		fmt.Fprintf(w, "(%d of %d processes)\n", len(l.Processes), l.Total)
	}
}

func newPsCmd(app *App) *cobra.Command {
	cmd := &cobra.Command{Use: "ps", Aliases: []string{"processes"}, Short: "List, inspect and terminate processes"}
	var in processes.ListInput
	list := &cobra.Command{
		Use: "list", Short: "List processes", Args: cobra.NoArgs,
		Example: "  pc ps list\n  pc ps list --sort mem --limit 20\n  pc ps list --filter firefox --json",
		RunE: func(c *cobra.Command, _ []string) error {
			return RunAction(app, c, "processes.list", in, func(w io.Writer, l processes.List) { scPrintProcs(w, l) })
		},
	}
	f := list.Flags()
	f.StringVar(&in.Sort, "sort", "cpu", "sort by cpu, mem, pid, name or start")
	f.IntVarP(&in.Limit, "limit", "n", 50, "maximum processes")
	f.StringVar(&in.Filter, "filter", "", "substring of name or command")
	f.StringVar(&in.User, "user", "", "only this user's processes")

	var topN int
	var interval time.Duration
	var iterations int
	top := &cobra.Command{
		Use: "top", Short: "Top processes by CPU, refreshed periodically", Args: cobra.NoArgs,
		Example: "  pc ps top\n  pc ps top -n 15 --interval 2s --iterations 5",
		RunE: func(c *cobra.Command, _ []string) error {
			for i := 0; iterations == 0 || i < iterations; i++ {
				var l processes.List
				if err := app.Call(c, "processes.list", processes.ListInput{Sort: "cpu", Limit: topN, SampleMS: int(min(interval, 5*time.Second) / time.Millisecond)}, &l); err != nil {
					return err
				}
				if app.JSON {
					if err := app.PrintJSON(l); err != nil {
						return err
					}
				} else {
					if isTerminal(app.Stdout) {
						fmt.Fprint(app.Stdout, "\x1b[H\x1b[2J")
					}
					fmt.Fprintf(app.Stdout, "%s — %d processes\n\n", time.Now().Format("15:04:05"), l.Total)
					scPrintProcs(app.Stdout, l)
				}
				select {
				case <-c.Context().Done():
					return nil // Ctrl+C ends `top` normally
				default:
				}
			}
			return nil
		},
	}
	top.Flags().IntVarP(&topN, "lines", "n", 20, "number of processes")
	top.Flags().DurationVar(&interval, "interval", 2*time.Second, "refresh interval (also the CPU sampling window, max 5s)")
	top.Flags().IntVar(&iterations, "iterations", 0, "stop after N refreshes (0 = until interrupted)")

	inspect := &cobra.Command{
		Use: "inspect <pid>", Short: "Show details of a process", Args: cobra.ExactArgs(1),
		Example: "  pc ps inspect 1234 --json",
		RunE: func(c *cobra.Command, args []string) error {
			pid, err := strconv.Atoi(args[0])
			if err != nil {
				return usageError("pid must be a number")
			}
			return RunAction(app, c, "processes.inspect", processes.PIDInput{PID: pid}, func(w io.Writer, d processes.Details) {
				files := "-"
				if d.OpenFiles != nil {
					files = strconv.Itoa(*d.OpenFiles)
				}
				KV(w, "PID", d.PID, "Parent", d.PPID, "Name", d.Name, "User", d.User, "State", d.State, "Command", d.Command,
					"Executable", d.Exe, "Working dir", d.Cwd, "Started", d.StartTime.Local().Format(time.RFC3339), "Start ticks", d.StartTicks,
					"Threads", d.Threads, "RSS", Bytes(d.RSSBytes), "Open files", files, "Cgroup", d.CgroupPath,
					"Children", strings.Trim(fmt.Sprint(d.Children), "[]"))
			})
		},
	}
	var signal string
	kill := &cobra.Command{
		Use: "kill <pid>", Short: "Terminate a process (SIGTERM by default; asks for confirmation)", Args: cobra.ExactArgs(1),
		Example: "  pc ps kill 1234\n  pc ps kill 1234 --signal KILL",
		RunE: func(c *cobra.Command, args []string) error {
			pid, err := strconv.Atoi(args[0])
			if err != nil {
				return usageError("pid must be a number")
			}
			// Pin the identity we are confirming against PID reuse.
			var d processes.Details
			if err := app.Call(c, "processes.inspect", processes.PIDInput{PID: pid}, &d); err != nil {
				return err
			}
			in := processes.TerminateInput{PID: pid, StartTicks: d.StartTicks, Signal: signal}
			return RunAction(app, c, "processes.terminate", in, func(w io.Writer, r processes.TerminateResult) {
				fmt.Fprintf(w, "sent %s to %d (%s)\n", r.Signal, r.PID, r.Name)
			})
		},
	}
	kill.Flags().StringVarP(&signal, "signal", "s", "TERM", "TERM, INT, HUP or KILL (KILL must be explicit)")
	cmd.AddCommand(list, top, inspect, kill)
	return cmd
}
