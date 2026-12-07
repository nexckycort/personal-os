package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/nexckycort/personal-os/internal/capabilities/containers"
)

func init() { addCommand(newDockerCmd) }

func newDockerCmd(app *App) *cobra.Command {
	cmd := &cobra.Command{Use: "docker", Aliases: []string{"containers"}, Short: "Manage Docker/Podman containers through the engine API"}
	var all bool
	list := &cobra.Command{
		Use: "list", Short: "List containers", Args: cobra.NoArgs, Example: "  pc docker list\n  pc docker list --all --json",
		RunE: func(cmd *cobra.Command, _ []string) error {
			return RunAction(app, cmd, "containers.list", map[string]bool{"all": all}, func(w io.Writer, out containers.ListOutput) {
				if len(out.Containers) == 0 {
					fmt.Fprintln(w, "no containers")
					return
				}
				t := Table(w)
				fmt.Fprintln(t, "NAME\tSTATE\tIMAGE\tSTATUS\tPORTS")
				for _, c := range out.Containers {
					fmt.Fprintf(t, "%s\t%s\t%s\t%s\t%s\n", c.Name, app.statusColor(c.State), c.Image, c.Status, strings.Join(c.Ports, ", "))
				}
				t.Flush()
			})
		},
	}
	list.Flags().BoolVarP(&all, "all", "a", false, "include stopped containers")

	var timeout int
	lifecycle := func(verb string) *cobra.Command {
		c := &cobra.Command{
			Use: verb + " <container>", Short: strings.ToUpper(verb[:1]) + verb[1:] + " a container", Example: "  pc docker " + verb + " api", Args: cobra.ExactArgs(1),
			RunE: func(cmd *cobra.Command, args []string) error {
				in := map[string]any{"container": args[0]}
				if timeout > 0 {
					in["timeout"] = timeout
				}
				return RunAction(app, cmd, "containers."+verb, in, func(w io.Writer, r containers.LifecycleOutput) {
					if !r.Changed {
						fmt.Fprintf(w, "%s: already in the requested state\n", r.Name)
						return
					}
					fmt.Fprintf(w, "%s: %s ok\n", r.Name, verb)
				})
			},
		}
		if verb != "start" {
			c.Flags().IntVar(&timeout, "time", 0, "seconds to wait before killing (default 10)")
		}
		return c
	}
	inspect := &cobra.Command{
		Use: "inspect <container>", Short: "Show the engine inspect document (env values redacted)", Example: "  pc docker inspect api", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			var out map[string]any
			if err := app.Call(cmd, "containers.inspect", map[string]string{"container": args[0]}, &out); err != nil {
				return err
			}
			b, _ := json.MarshalIndent(out, "", "  ")
			fmt.Fprintln(app.Stdout, string(b))
			return nil
		},
	}
	var tail int
	var follow bool
	logs := &cobra.Command{
		Use: "logs <container>", Short: "Show container logs", Example: "  pc docker logs api --tail 50\n  pc docker logs api --follow", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			var since int64
			for {
				in := map[string]any{"container": args[0], "tail": tail}
				if since > 0 {
					in["since"] = since
					in["tail"] = 2000
				}
				next := time.Now().Unix()
				var out containers.LogsOutput
				if err := app.Call(cmd, "containers.logs", in, &out); err != nil {
					return err
				}
				if app.JSON && !follow {
					return app.PrintJSON(out)
				}
				for _, l := range out.Lines {
					switch {
					case app.JSON:
						b, _ := json.Marshal(l)
						fmt.Fprintln(app.Stdout, string(b))
					case l.Stream == "stderr":
						fmt.Fprintln(app.Stdout, app.red(l.Text))
					default:
						fmt.Fprintln(app.Stdout, l.Text)
					}
				}
				if !follow {
					return nil
				}
				// Polling with second resolution: lines within the boundary
				// second may be repeated or missed (best effort).
				since = next
				select {
				case <-cmd.Context().Done():
					return nil
				case <-time.After(2 * time.Second):
				}
			}
		},
	}
	logs.Flags().IntVarP(&tail, "tail", "n", 200, "number of lines")
	logs.Flags().BoolVarP(&follow, "follow", "f", false, "poll for new lines")

	stats := &cobra.Command{
		Use: "stats [container]", Short: "One-shot resource usage", Example: "  pc docker stats\n  pc docker stats api", Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			in := map[string]string{}
			if len(args) == 1 {
				in["container"] = args[0]
			}
			return RunAction(app, cmd, "containers.stats", in, func(w io.Writer, out containers.StatsOutput) {
				t := Table(w)
				fmt.Fprintln(t, "NAME\tCPU\tMEMORY\tNET RX/TX\tPIDS")
				for _, s := range out.Stats {
					fmt.Fprintf(t, "%s\t%.2f%%\t%s / %s\t%s / %s\t%d\n", s.Name, s.CPUPercent, Bytes(s.MemoryUsage), Bytes(s.MemoryLimit), Bytes(s.NetRx), Bytes(s.NetTx), s.PIDs)
				}
				t.Flush()
			})
		},
	}
	images := &cobra.Command{
		Use: "images", Short: "List images", Args: cobra.NoArgs, Example: "  pc docker images",
		RunE: func(cmd *cobra.Command, _ []string) error {
			return RunAction(app, cmd, "containers.images", nil, func(w io.Writer, out containers.ImagesOutput) {
				t := Table(w)
				fmt.Fprintln(t, "ID\tTAGS\tSIZE\tCREATED")
				for _, im := range out.Images {
					fmt.Fprintf(t, "%s\t%s\t%s\t%s\n", im.ID, strings.Join(im.Tags, ", "), SizeBytes(im.Size), im.Created.Local().Format("2006-01-02"))
				}
				t.Flush()
			})
		},
	}
	cmd.AddCommand(list, lifecycle("start"), lifecycle("stop"), lifecycle("restart"), inspect, logs, stats, images)
	return cmd
}
