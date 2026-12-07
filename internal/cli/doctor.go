package cli

import (
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"

	"github.com/nexckycort/personal-os/internal/dashboard"
	"github.com/nexckycort/personal-os/internal/doctor"
	"github.com/nexckycort/personal-os/internal/skills"
)

func init() {
	addCommand(newDoctorCmd)
	doctor.DashboardAssets = func() (bool, string) {
		if _, built := dashboard.Assets(); built {
			return true, "built dashboard assets embedded"
		}
		return false, "only placeholder assets embedded (dashboard not built)"
	}
	doctor.SkillsStatus = func() (int, string, error) {
		cat, err := skillCatalog()
		if err != nil {
			return 0, "", err
		}
		n := 0
		var where []string
		for _, t := range skills.Targets() {
			if !t.Exists {
				continue
			}
			c := 0
			for _, sk := range cat.List() {
				if st, err := cat.Status(sk.Name, t.Dir); err == nil && st.Status != skills.StatusMissing && st.Status != skills.StatusForeign {
					c++
				}
			}
			if c > 0 {
				where = append(where, fmt.Sprintf("%s: %d", t.Agent, c))
			}
			n += c
		}
		return n, fmt.Sprintf("%d skill installations (%s)", n, strings.Join(where, ", ")), nil
	}
}

func newDoctorCmd(app *App) *cobra.Command {
	return &cobra.Command{
		Use:   "doctor",
		Short: "Diagnose the installation (read-only; works with the daemon stopped)",
		Long: `Doctor checks the installation, configuration, systemd units, socket, directories,
database, graphical session environment, dashboard assets, tools, MCP and skills.
It never repairs or modifies anything. Exit code 1 when any check fails.`,
		Example: "  pc doctor\n  pc doctor --json",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			rep := doctor.Run(cmd.Context(), doctor.DefaultEnv(app.Paths()))
			err := app.Output(rep, func(w io.Writer) {
				t := Table(w)
				group := ""
				for _, c := range rep.Checks {
					g := ""
					if c.Group != group {
						g, group = c.Group, c.Group
					}
					hint := ""
					if c.Hint != "" && c.Status != doctor.OK {
						hint = app.dim("→ " + c.Hint)
					}
					fmt.Fprintf(t, "%s\t%s\t%s\t%s %s\n", g, c.Name, app.statusColor(map[string]string{doctor.OK: "ok", doctor.Warn: "warn", doctor.Fail: "fail"}[c.Status]), c.Message, hint)
				}
				t.Flush()
				fmt.Fprintf(w, "\n%d ok, %d warnings, %d failures\n", rep.OK, rep.Warn, rep.Fail)
			})
			if err != nil {
				return err
			}
			if rep.Fail > 0 {
				return &exitError{code: ExitError, silent: true}
			}
			return nil
		},
	}
}
