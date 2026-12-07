package cli

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"

	"github.com/nexckycort/personal-os/internal/protocol"
	"github.com/nexckycort/personal-os/internal/skills"
	embedded "github.com/nexckycort/personal-os/skills"
)

func init() { addCommand(newSkillCmd) }

func skillCatalog() (*skills.Catalog, error) { return skills.NewCatalog(embedded.FS) }

// skillTargets resolves --agent/--dir into target directories. Without flags
// it returns every detected agent (whose home directory exists).
func skillTargets(agents []string, dir string) ([]skills.Target, error) {
	if dir != "" {
		return []skills.Target{{Agent: "custom", Dir: dir, Exists: true}}, nil
	}
	if len(agents) > 0 {
		var out []skills.Target
		for _, a := range agents {
			t, err := skills.TargetFor(a)
			if err != nil {
				return nil, err
			}
			out = append(out, t)
		}
		return out, nil
	}
	var out []skills.Target
	for _, t := range skills.Targets() {
		if t.Exists {
			out = append(out, t)
		}
	}
	if len(out) == 0 {
		return nil, &exitError{code: ExitUnavailable, err: errors.New("no supported agent detected (~/.codex, ~/.claude or ~/.agents); use --dir")}
	}
	return out, nil
}

func newSkillCmd(app *App) *cobra.Command {
	cmd := &cobra.Command{Use: "skill", Aliases: []string{"skills"}, Short: "Agent Skills that teach AI agents to use Personal OS"}

	list := &cobra.Command{
		Use: "list", Short: "List the skills shipped with pc", Args: cobra.NoArgs,
		Example: "  pc skill list\n  pc skill list --json",
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := skillCatalog()
			if err != nil {
				return err
			}
			l := c.List()
			return app.Output(l, func(w io.Writer) {
				t := Table(w)
				fmt.Fprintln(t, "NAME\tDESCRIPTION")
				for _, s := range l {
					d := []rune(s.Description)
					if len(d) > 90 {
						d = append(d[:87], []rune("...")...)
					}
					fmt.Fprintf(t, "%s\t%s\n", s.Name, string(d))
				}
				t.Flush()
			})
		},
	}

	inspect := &cobra.Command{
		Use: "inspect <name>", Short: "Show a skill's SKILL.md", Args: cobra.ExactArgs(1),
		Example: "  pc skill inspect system-manager",
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := skillCatalog()
			if err != nil {
				return err
			}
			s, err := c.Get(args[0])
			if err != nil {
				return err
			}
			body, err := c.ReadFile(s.Name, "SKILL.md")
			if err != nil {
				return err
			}
			out := map[string]any{"name": s.Name, "description": s.Description, "files": s.Files, "hash": s.Hash, "skill_md": string(body)}
			return app.Output(out, func(w io.Writer) {
				fmt.Fprint(w, string(body))
				fmt.Fprintf(w, "\n%s\n", app.dim("files: "+strings.Join(s.Files, ", ")))
			})
		},
	}

	var agents []string
	var dir string
	var force bool
	addTargetFlags := func(c *cobra.Command) {
		c.Flags().StringSliceVar(&agents, "agent", nil, "agent: codex, claude, agents (default: every detected agent)")
		c.Flags().StringVar(&dir, "dir", "", "install into this skills directory instead")
	}

	confirm := func(prompt string) bool {
		if !isTerminal(app.Stdin) {
			return false
		}
		fmt.Fprintf(app.Stderr, "%s [y/N] ", prompt)
		line, _ := bufio.NewReader(app.Stdin).ReadString('\n')
		a := strings.ToLower(strings.TrimSpace(line))
		return a == "y" || a == "yes"
	}

	install := &cobra.Command{
		Use:     "install [name...]",
		Short:   "Install skills into agent skill directories",
		Long:    "Installs the given skills (all when none are named). Existing skills that were not installed by\nPersonal OS, or were modified locally, are never overwritten without confirmation.",
		Example: "  pc skill install\n  pc skill install system-manager --agent codex\n  pc skill install --dir ./my-skills",
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := skillCatalog()
			if err != nil {
				return err
			}
			names := args
			if len(names) == 0 {
				for _, s := range c.List() {
					names = append(names, s.Name)
				}
			}
			targets, err := skillTargets(agents, dir)
			if err != nil {
				return err
			}
			var results []skills.SkillStatus
			var failed bool
			for _, t := range targets {
				for _, n := range names {
					st, err := c.Install(n, t.Dir, force)
					if errors.Is(err, skills.ErrConflict) && confirm(fmt.Sprintf("%s is %s. Overwrite?", st.Dir, st.Status)) {
						st, err = c.Install(n, t.Dir, true)
					}
					if err != nil {
						if _, ok := errors.AsType[*protocol.Error](err); ok {
							return err
						}
						fmt.Fprintln(app.Stderr, "skip:", err)
						failed = true
						continue
					}
					results = append(results, st)
				}
			}
			if err := app.Output(results, func(w io.Writer) {
				for _, r := range results {
					fmt.Fprintf(w, "%s  %s\n", app.statusColor(r.Status), r.Dir)
				}
			}); err != nil {
				return err
			}
			if failed {
				return &exitError{code: ExitError, err: errors.New("some skills were not installed (use --force to overwrite)"), silent: app.JSON}
			}
			return nil
		},
	}
	addTargetFlags(install)
	install.Flags().BoolVar(&force, "force", false, "overwrite existing skills without asking")

	uninstall := &cobra.Command{
		Use: "uninstall <name...>", Short: "Remove installed skills", Args: cobra.MinimumNArgs(1),
		Example: "  pc skill uninstall system-manager --agent codex",
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := skillCatalog()
			if err != nil {
				return err
			}
			targets, err := skillTargets(agents, dir)
			if err != nil {
				return err
			}
			var results []skills.SkillStatus
			for _, t := range targets {
				for _, n := range args {
					st, err := c.Uninstall(n, t.Dir, force)
					if errors.Is(err, skills.ErrConflict) && confirm(fmt.Sprintf("%s is %s. Remove anyway?", st.Dir, st.Status)) {
						st, err = c.Uninstall(n, t.Dir, true)
					}
					var pe *protocol.Error
					if errors.As(err, &pe) && pe.Code == protocol.CodeNotFound && len(targets) > 1 {
						continue
					}
					if err != nil {
						return err
					}
					results = append(results, st)
				}
			}
			return app.Output(results, func(w io.Writer) {
				for _, r := range results {
					fmt.Fprintf(w, "removed  %s\n", r.Dir)
				}
			})
		},
	}
	addTargetFlags(uninstall)
	uninstall.Flags().BoolVar(&force, "force", false, "remove even if modified or not installed by Personal OS")

	status := &cobra.Command{
		Use: "status", Short: "Show where skills are installed and whether they are up to date", Args: cobra.NoArgs,
		Example: "  pc skill status\n  pc skill status --agent claude --json",
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := skillCatalog()
			if err != nil {
				return err
			}
			targets := skills.Targets()
			if dir != "" || len(agents) > 0 {
				if targets, err = skillTargets(agents, dir); err != nil {
					return err
				}
			}
			type row struct {
				Agent string `json:"agent"`
				skills.SkillStatus
			}
			var rows []row
			for _, t := range targets {
				if !t.Exists {
					continue
				}
				for _, s := range c.List() {
					st, err := c.Status(s.Name, t.Dir)
					if err != nil {
						return err
					}
					rows = append(rows, row{Agent: t.Agent, SkillStatus: st})
				}
			}
			return app.Output(rows, func(w io.Writer) {
				t := Table(w)
				fmt.Fprintln(t, "AGENT\tSKILL\tSTATUS\tPATH")
				for _, r := range rows {
					fmt.Fprintf(t, "%s\t%s\t%s\t%s\n", r.Agent, r.Skill, skillStatusColor(app, r.Status), r.Dir)
				}
				t.Flush()
			})
		},
	}
	addTargetFlags(status)

	cmd.AddCommand(list, inspect, install, uninstall, status)
	return cmd
}

func skillStatusColor(app *App, s string) string {
	switch s {
	case skills.StatusUpToDate:
		return app.green(s)
	case skills.StatusOutdated, skills.StatusModified:
		return app.yellow(s)
	case skills.StatusForeign:
		return app.red(s)
	}
	return app.dim(s)
}
