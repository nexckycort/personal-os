package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/nexckycort/personal-os/internal/mcp"
	"github.com/nexckycort/personal-os/internal/permissions"
	"github.com/nexckycort/personal-os/internal/protocol"
	"github.com/nexckycort/personal-os/internal/security"
)

func init() { addCommand(newMCPCmd) }

// MCPTool is one row of `pc mcp tools --json`.
type MCPTool struct {
	Name          string   `json:"name"`
	ActionID      string   `json:"action_id"`
	Risk          string   `json:"risk"`
	Permissions   []string `json:"permissions"`
	Availability  string   `json:"availability"`
	AllowedForMCP bool     `json:"allowed_for_mcp"`
	Exposed       bool     `json:"exposed"`
	Approval      bool     `json:"requires_approval"`
	Reason        string   `json:"reason,omitempty"`
}

func newMCPCmd(app *App) *cobra.Command {
	cmd := &cobra.Command{Use: "mcp", Short: "Model Context Protocol server for AI agents"}

	serve := &cobra.Command{
		Use:   "serve",
		Short: "Run the MCP server on stdio (launched by the agent, e.g. Codex)",
		Long: "Runs an MCP server over stdin/stdout. It is a client of the daemon: tools are generated from the\n" +
			"actions the daemon allows for the \"mcp\" client kind. stdout carries only the protocol; logs go to stderr.",
		Example: "  pc mcp serve",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			level := slog.LevelWarn
			if app.Verbose {
				level = slog.LevelDebug
			}
			log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: level}))
			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			return mcp.ServeStdio(ctx, app.Paths().Socket, log)
		},
	}

	tools := &cobra.Command{
		Use:     "tools",
		Short:   "List the MCP tools generated for agents",
		Long:    "Shows every action, the MCP tool name it maps to, and whether it is exposed to MCP agents\n(allowed for the \"mcp\" client kind and not unavailable). Grant more with `pc permissions grant mcp <perm>`.",
		Example: "  pc mcp tools\n  pc mcp tools --json",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx, cancel := app.Ctx(cmd)
			defer cancel()
			acts, err := app.Client().Actions(ctx, "", false)
			if err != nil {
				return err
			}
			perms, err := app.Client().Permissions(ctx)
			if err != nil {
				return err
			}
			rows := mcpToolRows(acts.Actions, perms)
			return app.Output(rows, func(w io.Writer) {
				t := Table(w)
				fmt.Fprintln(t, "TOOL\tRISK\tEXPOSED\tAPPROVAL\tREASON")
				n := 0
				for _, r := range rows {
					if r.Exposed {
						n++
					}
					fmt.Fprintf(t, "%s\t%s\t%v\t%v\t%s\n", r.Name, r.Risk, r.Exposed, r.Approval, r.Reason)
				}
				t.Flush()
				fmt.Fprintf(w, "\n%d of %d actions exposed to MCP agents.\n", n, len(rows))
			})
		},
	}

	var clientName string
	config := &cobra.Command{
		Use:     "config",
		Short:   "Print the configuration to register this MCP server in an agent",
		Example: "  pc mcp config\n  pc mcp config --client generic",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			pc, err := pcPath()
			if err != nil {
				return err
			}
			var text string
			switch clientName {
			case "codex":
				text = "# ~/.codex/config.toml\n" + mcp.CodexSnippet(pc) + "\n# or: " + mcp.ShellQuote(mcp.CodexAddArgs(pc)) + "\n"
			case "generic", "json":
				text = mcp.GenericSnippet(pc)
			default:
				return usageError("unknown --client %q (codex, generic)", clientName)
			}
			out := map[string]any{"client": clientName, "command": pc, "args": []string{"mcp", "serve"}, "snippet": text}
			return app.Output(out, func(w io.Writer) { fmt.Fprint(w, text) })
		},
	}
	config.Flags().StringVar(&clientName, "client", "codex", "agent client: codex or generic")

	var yes bool
	install := &cobra.Command{
		Use:   "install codex",
		Short: "Register the MCP server in Codex (asks for confirmation)",
		Long: "Runs the official `codex mcp add personal-os -- <pc> mcp serve`, which edits Codex's config.toml.\n" +
			"The exact change is shown first and requires confirmation. --yes only skips this prompt; it does not\n" +
			"change any Personal OS permission (the MCP client still gets the read-only defaults).",
		Example:   "  pc mcp install codex\n  pc mcp install codex --yes",
		Args:      cobra.ExactArgs(1),
		ValidArgs: []string{"codex"},
		RunE: func(cmd *cobra.Command, args []string) error {
			if args[0] != "codex" {
				return usageError("only `codex` is supported; use `pc mcp config --client generic` for other agents")
			}
			if _, err := exec.LookPath("codex"); err != nil {
				return &exitError{code: ExitUnavailable, err: errors.New("codex is not installed (not found in PATH)")}
			}
			pc, err := pcPath()
			if err != nil {
				return err
			}
			argv := mcp.CodexAddArgs(pc)
			fmt.Fprintf(app.Stderr, "This will run:\n  %s\nwhich adds to Codex's config.toml:\n%s\n", mcp.ShellQuote(argv), indentText(mcp.CodexSnippet(pc)))
			if !yes {
				if !isTerminal(app.Stdin) {
					return &exitError{code: ExitApproval, err: errors.New("confirmation required: re-run in a terminal or pass --yes")}
				}
				fmt.Fprint(app.Stderr, "Proceed? [y/N] ")
				line, _ := bufio.NewReader(app.Stdin).ReadString('\n')
				if a := strings.ToLower(strings.TrimSpace(line)); a != "y" && a != "yes" {
					return &exitError{code: ExitApproval, err: errors.New("cancelled")}
				}
			}
			ctx, cancel := context.WithTimeout(cmd.Context(), app.Timeout)
			defer cancel()
			c := exec.CommandContext(ctx, argv[0], argv[1:]...)
			c.Stdout, c.Stderr = app.Stderr, app.Stderr
			if err := c.Run(); err != nil {
				return fmt.Errorf("codex mcp add failed: %w", err)
			}
			out := map[string]any{"client": "codex", "installed": true, "command": argv}
			return app.Output(out, func(w io.Writer) {
				fmt.Fprintln(w, "Registered personal-os in Codex. Verify with: codex mcp get personal-os")
			})
		},
	}
	install.Flags().BoolVar(&yes, "yes", false, "skip the confirmation prompt for this config change")

	cmd.AddCommand(serve, tools, config, install)
	return cmd
}

func mcpToolRows(actions []protocol.Action, perms protocol.PermissionList) []MCPTool {
	eff := map[string]bool{}
	for _, g := range perms.Grants {
		if g.Subject == security.KindMCP {
			eff[g.Permission] = true
		}
	}
	if len(perms.Grants) == 0 { // older daemon: fall back to defaults
		for _, p := range permissions.Defaults(security.KindMCP) {
			eff[p] = true
		}
	}
	rows := make([]MCPTool, 0, len(actions))
	for _, a := range actions {
		r := MCPTool{Name: mcp.ToolName(a.ID), ActionID: a.ID, Risk: a.Risk, Permissions: a.Permissions,
			Availability: a.Availability.Status, Approval: mcp.NeedsApproval(a), AllowedForMCP: true}
		var missing []string
		for _, p := range a.Permissions {
			if !eff[p] {
				missing = append(missing, p)
			}
		}
		if len(missing) > 0 {
			r.AllowedForMCP = false
			r.Reason = "needs grant: " + strings.Join(missing, ", ")
		} else if a.Availability.Status == protocol.Unavailable {
			r.Reason = "unavailable: " + a.Availability.Reason
		}
		r.Exposed = r.AllowedForMCP && a.Availability.Status != protocol.Unavailable
		rows = append(rows, r)
	}
	return rows
}

// pcPath returns the absolute path of the installed pc binary, preferring
// ~/.local/bin/pc when it is this same binary.
func pcPath() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	exe, _ = filepath.EvalSymlinks(exe)
	if home, err := os.UserHomeDir(); err == nil {
		installed := filepath.Join(home, ".local", "bin", "pc")
		if a, err1 := os.Stat(installed); err1 == nil {
			if b, err2 := os.Stat(exe); err2 == nil && os.SameFile(a, b) {
				return installed, nil
			}
		}
	}
	return exe, nil
}

func indentText(s string) string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	for i, l := range lines {
		lines[i] = "  " + l
	}
	return strings.Join(lines, "\n")
}
