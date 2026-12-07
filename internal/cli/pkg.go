package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"time"

	"github.com/spf13/cobra"

	"github.com/nexckycort/personal-os/internal/capabilities/packages"
	"github.com/nexckycort/personal-os/internal/protocol"
)

func init() { addCommand(newPkgCmd) }

func scPrintPkgs(w io.Writer, l packages.ListOutput) {
	tw := Table(w)
	for _, p := range l.Packages {
		inst := ""
		if p.Installed && p.Repo != "" {
			inst = "[installed]"
		}
		name := p.Name
		if p.Repo != "" {
			name = p.Repo + "/" + p.Name
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", name, p.Version, inst, scTrunc(p.Description, 70))
	}
	tw.Flush()
	fmt.Fprintf(w, "%d packages\n", len(l.Packages))
}

func scPrintChange(w io.Writer, r packages.ChangeOutput) {
	if r.DryRun {
		fmt.Fprintf(w, "dry-run: %v\n", r.Command)
		if len(r.Plan) == 0 {
			fmt.Fprintln(w, "nothing to do")
		}
		for _, p := range r.Plan {
			fmt.Fprintln(w, "  "+p)
		}
		return
	}
	fmt.Fprintln(w, r.Output)
}

func newPkgCmd(app *App) *cobra.Command {
	cmd := &cobra.Command{Use: "pkg", Aliases: []string{"packages"}, Short: "pacman packages (changes require approval and polkit)"}
	simple := func(use, short, example, id string) *cobra.Command {
		return &cobra.Command{Use: use, Short: short, Example: example, Args: cobra.NoArgs,
			RunE: func(c *cobra.Command, _ []string) error { return RunAction(app, c, id, nil, scPrintPkgs) }}
	}
	search := &cobra.Command{
		Use: "search <query>", Short: "Search repositories", Args: cobra.ExactArgs(1), Example: "  pc pkg search firefox",
		RunE: func(c *cobra.Command, args []string) error {
			return RunAction(app, c, "packages.search", packages.SearchInput{Query: args[0]}, scPrintPkgs)
		},
	}
	info := &cobra.Command{
		Use: "info <name>", Short: "Package details and dependencies", Args: cobra.ExactArgs(1), Example: "  pc pkg info firefox",
		RunE: func(c *cobra.Command, args []string) error {
			return RunAction(app, c, "packages.info", packages.NameInput{Name: args[0]}, func(w io.Writer, i packages.InfoOutput) {
				keys := make([]string, 0, len(i.Fields))
				for k := range i.Fields {
					keys = append(keys, k)
				}
				sort.Strings(keys)
				pairs := []any{"Installed", i.Installed}
				for _, k := range keys {
					pairs = append(pairs, k, i.Fields[k])
				}
				KV(w, pairs...)
			})
		},
	}
	updates := &cobra.Command{
		Use: "updates", Short: "Pending updates (checkupdates; does not sync the system database)", Args: cobra.NoArgs, Example: "  pc pkg updates",
		RunE: func(c *cobra.Command, _ []string) error {
			return RunAction(app, c, "packages.updates", nil, func(w io.Writer, u packages.UpdatesOutput) {
				tw := Table(w)
				for _, x := range u.Updates {
					fmt.Fprintf(tw, "%s\t%s\t->\t%s\n", x.Name, x.OldVersion, x.NewVersion)
				}
				tw.Flush()
				fmt.Fprintf(w, "%d updates\n", len(u.Updates))
			})
		},
	}
	targets := func(verb, id, short string) *cobra.Command {
		return &cobra.Command{
			Use: verb + " <package>...", Short: short, Args: cobra.MinimumNArgs(1),
			Example: fmt.Sprintf("  pc pkg %s firefox\n  pc pkg %s firefox --dry-run", verb, verb),
			RunE: func(c *cobra.Command, args []string) error {
				return scRunPkgChange(app, c, id, packages.TargetsInput{Packages: args})
			},
		}
	}
	update := &cobra.Command{
		Use: "update", Short: "Full system upgrade (pacman -Syu; requires approval and polkit)", Args: cobra.NoArgs,
		Example: "  pc pkg update --dry-run\n  pc pkg update",
		RunE:    func(c *cobra.Command, _ []string) error { return scRunPkgChange(app, c, "packages.update", nil) },
	}
	cmd.AddCommand(simple("list", "Installed packages", "  pc pkg list --json", "packages.list"), search, info, updates,
		simple("orphans", "Packages no longer required", "  pc pkg orphans", "packages.orphans"),
		targets("install", "packages.install", "Install packages (pacman -S --needed; requires approval and polkit)"),
		targets("remove", "packages.remove", "Remove packages (pacman -Rs; requires approval and polkit)"), update)
	return cmd
}

// scRunPkgChange starts a package task (or its dry-run, which also runs as
// a task) and waits for it. Interrupting only stops waiting; the task keeps
// running in the daemon (pc task status <id>).
func scRunPkgChange(app *App, c *cobra.Command, id string, input any) error {
	var raw []byte
	if input != nil {
		raw, _ = jsonMarshal(input)
	}
	resp, err := app.Execute(c, id, raw, false)
	if err != nil {
		return err
	}
	if resp.TaskID == "" {
		var out packages.ChangeOutput
		if err := json.Unmarshal(resp.Output, &out); err != nil {
			return fmt.Errorf("decode %s output: %w", id, err)
		}
		return app.Output(out, func(w io.Writer) { scPrintChange(w, out) })
	}
	if !app.Quiet && !app.JSON {
		fmt.Fprintf(app.Stderr, "task %s started; waiting (Ctrl+C stops waiting, not the task)\n", resp.TaskID)
	}
	for {
		select {
		case <-c.Context().Done():
			fmt.Fprintf(app.Stderr, "still running: pc task status %s\n", resp.TaskID)
			return nil
		case <-time.After(500 * time.Millisecond):
		}
		ctx, cancel := context.WithTimeout(c.Context(), 10*time.Second)
		t, err := app.Client().Task(ctx, resp.TaskID)
		cancel()
		if err != nil {
			return err
		}
		switch t.Status {
		case protocol.TaskPending, protocol.TaskRunning, protocol.TaskWaitingForApproval:
			continue
		}
		if t.Error != nil {
			return t.Error
		}
		var out packages.ChangeOutput
		if err := json.Unmarshal(t.Result, &out); err != nil {
			return fmt.Errorf("decode task %s result: %w", t.ID, err)
		}
		return app.Output(out, func(w io.Writer) { scPrintChange(w, out) })
	}
}
