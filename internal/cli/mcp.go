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

// mcpClient describes how an agent registers the MCP server.
type mcpClient struct {
	name, bin, file, verify, remove string
	add                             func(pc string) []string
	snippet                         func(pc string) string
	// exists, when set, is an argv that succeeds if the server is already
	// registered (claude mcp add refuses duplicates; codex overwrites).
	exists []string
}

var mcpClients = map[string]mcpClient{
	"codex": {
		name: "Codex", bin: "codex", file: "~/.codex/config.toml",
		verify: "codex mcp get personal-os", remove: "codex mcp remove personal-os",
		add: mcp.CodexAddArgs, snippet: mcp.CodexSnippet,
	},
	"claude": {
		name: "Claude Code", bin: "claude", file: "~/.claude.json (user scope)",
		verify: "claude mcp get personal-os", remove: "claude mcp remove --scope user personal-os",
		add: mcp.ClaudeAddArgs, snippet: mcp.ClaudeSnippet, exists: mcp.ClaudeGetArgs(),
	},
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
		Example: "  pc mcp config\n  pc mcp config --client claude\n  pc mcp config --client generic",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			pc, err := pcPath()
			if err != nil {
				return err
			}
			var text string
			if c, ok := mcpClients[clientName]; ok {
				text = "# " + c.file + "\n" + c.snippet(pc) + "\n# or: " + mcp.ShellQuote(c.add(pc)) + "\n"
			} else if clientName == "generic" || clientName == "json" {
				text = mcp.GenericSnippet(pc)
			} else {
				return usageError("unknown --client %q (codex, claude, generic)", clientName)
			}
			out := map[string]any{"client": clientName, "command": pc, "args": []string{"mcp", "serve"}, "snippet": text}
			return app.Output(out, func(w io.Writer) { fmt.Fprint(w, text) })
		},
	}
	config.Flags().StringVar(&clientName, "client", "codex", "agent client: codex, claude or generic")

	var yes bool
	install := &cobra.Command{
		Use:   "install <codex|claude>",
		Short: "Register the MCP server in Codex or Claude Code (asks for confirmation)",
		Long: "Runs the agent's official command, which edits its configuration:\n" +
			"  codex:  codex mcp add personal-os -- <pc> mcp serve                 (~/.codex/config.toml)\n" +
			"  claude: claude mcp add --scope user personal-os -- <pc> mcp serve   (~/.claude.json, all projects)\n" +
			"The exact change is shown first and requires confirmation. --yes only skips this prompt; it does not\n" +
			"change any Personal OS permission (the MCP client still gets the read-only defaults).",
		Example:   "  pc mcp install codex\n  pc mcp install claude\n  pc mcp install claude --yes",
		Args:      cobra.ExactArgs(1),
		ValidArgs: []string{"codex", "claude"},
		RunE: func(cmd *cobra.Command, args []string) error {
			c, ok := mcpClients[args[0]]
			if !ok {
				return usageError("unknown agent %q: use codex or claude (or `pc mcp config --client generic` for others)", args[0])
			}
			if _, err := exec.LookPath(c.bin); err != nil {
				return &exitError{code: ExitUnavailable, err: fmt.Errorf("%s is not installed (%s not found in PATH)", c.name, c.bin)}
			}
			pc, err := pcPath()
			if err != nil {
				return err
			}
			ctx, cancel := context.WithTimeout(cmd.Context(), app.Timeout)
			defer cancel()
			result := map[string]any{"client": args[0], "command": c.add(pc)}
			if c.exists != nil && exec.CommandContext(ctx, c.exists[0], c.exists[1:]...).Run() == nil {
				result["installed"], result["already_registered"] = true, true
				return app.Output(result, func(w io.Writer) {
					fmt.Fprintf(w, "personal-os is already registered in %s (check: %s; replace: %s)\n", c.name, c.verify, c.remove)
				})
			}
			argv := c.add(pc)
			fmt.Fprintf(app.Stderr, "This will run:\n  %s\nwhich adds to %s:\n%s\n", mcp.ShellQuote(argv), c.file, indentText(c.snippet(pc)))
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
			x := exec.CommandContext(ctx, argv[0], argv[1:]...)
			x.Stdout, x.Stderr = app.Stderr, app.Stderr
			if err := x.Run(); err != nil {
				return fmt.Errorf("%s failed: %w", strings.Join(argv[:3], " "), err)
			}
			result["installed"] = true
			return app.Output(result, func(w io.Writer) {
				fmt.Fprintf(w, "Registered personal-os in %s. Verify with: %s\n", c.name, c.verify)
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
