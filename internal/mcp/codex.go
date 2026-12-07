package mcp

import (
	"fmt"
	"strconv"
	"strings"
)

// ServerName is the name Personal OS registers under in agent configs.
const ServerName = "personal-os"

// CodexSnippet renders the ~/.codex/config.toml entry. The format was verified
// against codex-cli 0.174.0 (`codex mcp add` writes exactly this table).
func CodexSnippet(pcPath string) string {
	return fmt.Sprintf("[mcp_servers.%s]\ncommand = %s\nargs = [\"mcp\", \"serve\"]\n", ServerName, strconv.Quote(pcPath))
}

// CodexAddArgs returns the argv of the official registration command:
//
//	codex mcp add personal-os -- <pc> mcp serve
func CodexAddArgs(pcPath string) []string {
	return []string{"codex", "mcp", "add", ServerName, "--", pcPath, "mcp", "serve"}
}

// GenericSnippet renders the common JSON "mcpServers" shape used by other
// MCP clients (Claude Code, editors).
func GenericSnippet(pcPath string) string {
	return fmt.Sprintf("{\n  \"mcpServers\": {\n    %q: {\n      \"command\": %s,\n      \"args\": [\"mcp\", \"serve\"]\n    }\n  }\n}\n", ServerName, strconv.Quote(pcPath))
}

// ShellQuote quotes argv for display.
func ShellQuote(args []string) string {
	out := make([]string, len(args))
	for i, a := range args {
		if a != "" && !strings.ContainsAny(a, " \t\n'\"\\$`!*?[]{}()<>|&;#~") {
			out[i] = a
			continue
		}
		out[i] = "'" + strings.ReplaceAll(a, "'", `'\''`) + "'"
	}
	return strings.Join(out, " ")
}
