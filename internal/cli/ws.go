package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/BurntSushi/toml"
	"github.com/spf13/cobra"

	"github.com/nexckycort/personal-os/internal/protocol"
	"github.com/nexckycort/personal-os/internal/workspace"
)

func init() { addCommand(newWsCmd) }

// loadDefinitionFile reads a JSON (.json or leading '{') or TOML file into v.
func loadDefinitionFile(app *App, path string, v any) error {
	var b []byte
	var err error
	if path == "-" {
		b, err = io.ReadAll(io.LimitReader(app.Stdin, protocol.MaxRequestBytes))
	} else {
		b, err = os.ReadFile(path)
	}
	if err != nil {
		return usageError("read %s: %v", path, err)
	}
	trimmed := strings.TrimSpace(string(b))
	if strings.HasSuffix(path, ".json") || strings.HasPrefix(trimmed, "{") {
		dec := json.NewDecoder(strings.NewReader(trimmed))
		dec.DisallowUnknownFields()
		if err := dec.Decode(v); err != nil {
			return usageError("parse %s: %v", path, err)
		}
		return nil
	}
	md, err := toml.Decode(trimmed, v)
	if err != nil {
		return usageError("parse %s: %v", path, err)
	}
	if und := md.Undecoded(); len(und) > 0 {
		return usageError("parse %s: unknown key %q", path, und[0].String())
	}
	return nil
}

// runTaskAction executes an action that may run as a task and, unless
// noWait, polls the task until it ends, reporting progress on stderr.
func runTaskAction[O any](app *App, cmd *cobra.Command, id string, input any, noWait bool, human func(w io.Writer, out O)) error {
	raw, err := json.Marshal(input)
	if err != nil {
		return err
	}
	resp, err := app.Execute(cmd, id, raw, false)
	if err != nil {
		return err
	}
	var out O
	if resp.TaskID == "" {
		if len(resp.Output) > 0 {
			if err := json.Unmarshal(resp.Output, &out); err != nil {
				return err
			}
		}
		return app.Output(out, func(w io.Writer) { human(w, out) })
	}
	if noWait {
		return app.Output(resp, func(w io.Writer) {
			fmt.Fprintf(w, "started task %s (pc task status %s)\n", resp.TaskID, resp.TaskID)
		})
	}
	showProgress := !app.JSON && !app.Quiet && isTerminal(app.Stderr)
	lastMsg := ""
	for {
		ctx, cancel := context.WithTimeout(cmd.Context(), 10*time.Second)
		t, err := app.Client().Task(ctx, resp.TaskID)
		cancel()
		if err != nil {
			return err
		}
		if showProgress && t.Message != "" && t.Message != lastMsg {
			lastMsg = t.Message
			p := ""
			if t.Progress != nil {
				p = fmt.Sprintf(" %3.0f%%", *t.Progress*100)
			}
			fmt.Fprintf(app.Stderr, "%s%s %s\n", app.dim("…"), p, t.Message)
		}
		switch t.Status {
		case protocol.TaskCompleted:
			if len(t.Result) > 0 {
				if err := json.Unmarshal(t.Result, &out); err != nil {
					return err
				}
			}
			return app.Output(out, func(w io.Writer) { human(w, out) })
		case protocol.TaskFailed, protocol.TaskCancelled, protocol.TaskInterrupted:
			if t.Error != nil {
				return t.Error
			}
			return fmt.Errorf("task %s %s", t.ID, t.Status)
		}
		select {
		case <-cmd.Context().Done():
			fmt.Fprintf(app.Stderr, "stopped waiting; task %s keeps running (pc task cancel %s)\n", t.ID, t.ID)
			return &exitError{code: ExitCancelled, silent: true}
		case <-time.After(400 * time.Millisecond):
		}
	}
}

func printWsStatus(app *App, w io.Writer, st workspace.Status) {
	fmt.Fprintf(w, "%s: %s\n", st.Name, app.statusColor(st.State))
	if len(st.Processes) > 0 {
		t := Table(w)
		fmt.Fprintln(t, "PROCESS\tSTATE\tPID\tPORT\tHEALTH\tUNIT")
		for _, p := range st.Processes {
			port := "-"
			if p.Port > 0 {
				port = strconv.Itoa(p.Port)
			}
			pid := "-"
			if p.PID > 0 {
				pid = strconv.Itoa(p.PID)
			}
			fmt.Fprintf(t, "%s\t%s\t%s\t%s\t%s\t%s\n", p.Name, app.statusColor(p.State), pid, port, p.Health, p.Unit)
		}
		t.Flush()
	}
	for _, u := range st.URLs {
		fmt.Fprintf(w, "url: %s\n", u)
	}
}

func newWsCmd(app *App) *cobra.Command {
	cmd := &cobra.Command{Use: "ws", Aliases: []string{"workspace"}, Short: "Manage development workspaces (processes run as systemd user units)"}
	nameArg := func(use, short, example string, run func(cmd *cobra.Command, name string) error) *cobra.Command {
		return &cobra.Command{Use: use + " <name>", Short: short, Example: example, Args: cobra.ExactArgs(1),
			RunE: func(cmd *cobra.Command, args []string) error { return run(cmd, args[0]) }}
	}

	list := &cobra.Command{
		Use: "list", Short: "List workspaces", Args: cobra.NoArgs, Example: "  pc ws list\n  pc ws list --json",
		RunE: func(cmd *cobra.Command, _ []string) error {
			return RunAction(app, cmd, "workspace.list", nil, func(w io.Writer, out workspace.ListOutput) {
				if len(out.Workspaces) == 0 {
					fmt.Fprintln(w, "no workspaces (create one with pc ws create <file>)")
					return
				}
				t := Table(w)
				fmt.Fprintln(t, "NAME\tSTATE\tPROCESSES\tROOT")
				for _, s := range out.Workspaces {
					fmt.Fprintf(t, "%s\t%s\t%d\t%s\n", s.Name, app.statusColor(s.State), s.Processes, s.Root)
				}
				t.Flush()
			})
		},
	}

	save := func(verb, id string) *cobra.Command {
		return &cobra.Command{
			Use: verb + " <file>", Short: strings.ToUpper(verb[:1]) + verb[1:] + " a workspace from a JSON or TOML file",
			Example: "  pc ws " + verb + " ./vornway.toml\n  pc ws " + verb + " vornway.json",
			Args:    cobra.ExactArgs(1),
			RunE: func(cmd *cobra.Command, args []string) error {
				var d workspace.Definition
				if err := loadDefinitionFile(app, args[0], &d); err != nil {
					return err
				}
				if d.Root != "" && !filepath.IsAbs(d.Root) && !strings.HasPrefix(d.Root, "~") {
					if abs, err := filepath.Abs(filepath.Join(filepath.Dir(args[0]), d.Root)); err == nil {
						d.Root = abs
					}
				}
				return RunAction(app, cmd, id, map[string]any{"definition": d}, func(w io.Writer, r workspace.Record) {
					fmt.Fprintf(w, "workspace %s saved (%d processes)\n", r.Definition.Name, len(r.Definition.Processes))
				})
			},
		}
	}

	inspect := nameArg("inspect", "Show a workspace definition", "  pc ws inspect vornway", func(cmd *cobra.Command, name string) error {
		return RunAction(app, cmd, "workspace.inspect", map[string]string{"name": name}, func(w io.Writer, r workspace.Record) {
			d := r.Definition
			KV(w, "Name", d.Name, "Description", d.Description, "Root", d.Root, "State", app.statusColor(r.LastState), "Containers", strings.Join(d.Containers, ", "))
			for _, p := range d.Processes {
				fmt.Fprintf(w, "  %s: %s %s", p.Name, p.Command, strings.Join(p.Args, " "))
				if p.Port > 0 {
					fmt.Fprintf(w, " (port %d)", p.Port)
				}
				if len(p.DependsOn) > 0 {
					fmt.Fprintf(w, " after %s", strings.Join(p.DependsOn, ","))
				}
				fmt.Fprintln(w)
			}
		})
	})

	status := nameArg("status", "Live status of a workspace", "  pc ws status vornway --json", func(cmd *cobra.Command, name string) error {
		return RunAction(app, cmd, "workspace.status", map[string]string{"name": name}, func(w io.Writer, st workspace.Status) { printWsStatus(app, w, st) })
	})

	var open, noWait bool
	start := nameArg("start", "Start a workspace (waits for health checks)", "  pc ws start vornway\n  pc ws start vornway --open", func(cmd *cobra.Command, name string) error {
		return runTaskAction(app, cmd, "workspace.start", map[string]any{"name": name, "open": open}, noWait, func(w io.Writer, r workspace.StartResult) {
			if len(r.Started) > 0 {
				fmt.Fprintf(w, "started: %s\n", strings.Join(r.Started, ", "))
			}
			if len(r.Skipped) > 0 {
				fmt.Fprintf(w, "already running: %s\n", strings.Join(r.Skipped, ", "))
			}
			printWsStatus(app, w, r.Status)
		})
	})
	start.Flags().BoolVar(&open, "open", false, "open application URLs after start")
	start.Flags().BoolVar(&noWait, "no-wait", false, "return the task ID immediately")

	restart := nameArg("restart", "Restart a workspace", "  pc ws restart vornway", func(cmd *cobra.Command, name string) error {
		return runTaskAction(app, cmd, "workspace.restart", map[string]any{"name": name, "open": open}, noWait, func(w io.Writer, r workspace.RestartOutput) {
			fmt.Fprintf(w, "stopped: %s\nstarted: %s\n", strings.Join(r.Stopped.Stopped, ", "), strings.Join(r.Started.Started, ", "))
		})
	})
	restart.Flags().BoolVar(&noWait, "no-wait", false, "return the task ID immediately")

	stop := nameArg("stop", "Stop a workspace", "  pc ws stop vornway", func(cmd *cobra.Command, name string) error {
		return RunAction(app, cmd, "workspace.stop", map[string]string{"name": name}, func(w io.Writer, r workspace.StopResult) {
			if len(r.Stopped) == 0 {
				fmt.Fprintln(w, "nothing was running")
				return
			}
			fmt.Fprintf(w, "stopped: %s\n", strings.Join(r.Stopped, ", "))
		})
	})

	del := nameArg("delete", "Delete a stopped workspace definition", "  pc ws delete vornway", func(cmd *cobra.Command, name string) error {
		return RunAction(app, cmd, "workspace.delete", map[string]string{"name": name}, func(w io.Writer, r workspace.DeleteOutput) {
			fmt.Fprintf(w, "deleted %s\n", r.Name)
		})
	})

	var lines int
	var process string
	var follow bool
	logs := nameArg("logs", "Show workspace process logs from journald", "  pc ws logs vornway\n  pc ws logs vornway --process api --follow", func(cmd *cobra.Command, name string) error {
		cursor := ""
		for {
			in := map[string]any{"name": name, "lines": lines}
			if process != "" {
				in["process"] = process
			}
			if cursor != "" {
				in["after_cursor"] = cursor
				in["lines"] = 5000
			}
			var out workspace.LogsOutput
			if err := app.Call(cmd, "workspace.logs", in, &out); err != nil {
				return err
			}
			if app.JSON && !follow {
				return app.PrintJSON(out)
			}
			for _, l := range out.Lines {
				if app.JSON {
					b, _ := json.Marshal(l)
					fmt.Fprintln(app.Stdout, string(b))
					continue
				}
				unit := strings.TrimSuffix(strings.TrimPrefix(l.Unit, "pc-ws-"+name+"-"), ".service")
				fmt.Fprintf(app.Stdout, "%s %s %s\n", app.dim(l.Time.Local().Format("15:04:05")), unit, l.Message)
			}
			if out.Cursor != "" {
				cursor = out.Cursor
			}
			if !follow {
				return nil
			}
			select {
			case <-cmd.Context().Done():
				return nil
			case <-time.After(time.Second):
			}
		}
	})
	logs.Flags().IntVarP(&lines, "lines", "n", 200, "number of lines")
	logs.Flags().StringVar(&process, "process", "", "only this process")
	logs.Flags().BoolVarP(&follow, "follow", "f", false, "keep printing new lines")

	cmd.AddCommand(list, save("create", "workspace.create"), save("update", "workspace.update"), inspect, status, start, stop, restart, logs, del)
	return cmd
}
