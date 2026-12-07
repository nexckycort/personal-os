package cli

import (
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"

	"github.com/nexckycort/personal-os/internal/capabilities/applications"
)

func init() { addCommand(newAppsCmd) }

func printEntries(w io.Writer, es []applications.Entry) {
	t := Table(w)
	fmt.Fprintln(t, "ID\tNAME\tDESCRIPTION")
	for _, e := range es {
		desc := e.GenericName
		if desc == "" {
			desc = e.Comment
		}
		fmt.Fprintf(t, "%s\t%s\t%s\n", strings.TrimSuffix(e.ID, ".desktop"), e.Name, desc)
	}
	t.Flush()
}

func newAppsCmd(app *App) *cobra.Command {
	cmd := &cobra.Command{Use: "apps", Short: "Installed and running applications"}
	var all bool
	list := &cobra.Command{
		Use: "list", Short: "List installed applications", Args: cobra.NoArgs, Example: "  pc apps list\n  pc apps list --all --json",
		RunE: func(cmd *cobra.Command, _ []string) error {
			return RunAction(app, cmd, "applications.list", applications.ListInput{IncludeHidden: all}, func(w io.Writer, l applications.EntryList) {
				printEntries(w, l.Applications)
			})
		},
	}
	list.Flags().BoolVar(&all, "all", false, "include hidden (NoDisplay) entries")
	search := &cobra.Command{
		Use: "search <query>", Short: "Search installed applications", Args: cobra.ExactArgs(1), Example: "  pc apps search firefox",
		RunE: func(cmd *cobra.Command, args []string) error {
			return RunAction(app, cmd, "applications.search", applications.SearchInput{Query: args[0]}, func(w io.Writer, l applications.EntryList) {
				if len(l.Applications) == 0 {
					fmt.Fprintln(w, "no matches")
					return
				}
				printEntries(w, l.Applications)
			})
		},
	}
	running := &cobra.Command{
		Use: "running", Short: "List running applications", Args: cobra.NoArgs, Example: "  pc apps running",
		RunE: func(cmd *cobra.Command, _ []string) error {
			return RunAction(app, cmd, "applications.running", nil, func(w io.Writer, l applications.RunningList) {
				t := Table(w)
				fmt.Fprintln(t, "ID\tNAME\tWINDOWS\tPIDS")
				for _, r := range l.Applications {
					fmt.Fprintf(t, "%s\t%s\t%d\t%s\n", r.ID, r.Name, r.Windows, strings.Trim(fmt.Sprint(r.PIDs), "[]"))
				}
				t.Flush()
			})
		},
	}
	open := &cobra.Command{
		Use: "open <app>", Aliases: []string{"launch"}, Short: "Launch an application", Args: cobra.ExactArgs(1),
		Example: "  pc apps open firefox\n  pc apps open org.kde.konsole",
		RunE: func(cmd *cobra.Command, args []string) error {
			return RunAction(app, cmd, "applications.launch", applications.TargetInput{App: args[0]}, func(w io.Writer, l applications.Launched) {
				fmt.Fprintf(w, "launched %s (%s)\n", l.Name, l.ID)
			})
		},
	}
	var force bool
	closeCmd := &cobra.Command{
		Use: "close <app>", Short: "Close a running application (asks for confirmation)", Args: cobra.ExactArgs(1),
		Example: "  pc apps close firefox\n  pc apps close org.kde.konsole --force",
		RunE: func(cmd *cobra.Command, args []string) error {
			return RunAction(app, cmd, "applications.close", applications.CloseInput{App: args[0], Force: force}, func(w io.Writer, c applications.Closed) {
				if c.Method == "windows" {
					fmt.Fprintf(w, "asked %d window(s) of %s to close\n", c.WindowsClosed, c.Name)
				} else {
					fmt.Fprintf(w, "sent SIGTERM to %s (pids %v)\n", c.Name, c.SignalledPIDs)
				}
			})
		},
	}
	closeCmd.Flags().BoolVar(&force, "force", false, "SIGTERM the processes instead of closing windows")
	cmd.AddCommand(list, search, running, open, closeCmd)
	return cmd
}
