package mcp

import (
	"fmt"
	"strconv"
)

// ClaudeAddArgs returns the argv of Claude Code's registration command, in
// user scope so the server is available in every project:
//
//	claude mcp add --scope user personal-os -- <pc> mcp serve
func ClaudeAddArgs(pcPath string) []string {
	return []string{"claude", "mcp", "add", "--scope", "user", ServerName, "--", pcPath, "mcp", "serve"}
}

// ClaudeGetArgs returns the argv that reports whether the server is already
// registered (exit status 0 when it is).
func ClaudeGetArgs() []string {
	return []string{"claude", "mcp", "get", ServerName}
}

// ClaudeSnippet renders the "mcpServers" entry that `claude mcp add --scope
// user` writes to ~/.claude.json (verified against Claude Code 2.1.337).
func ClaudeSnippet(pcPath string) string {
	return fmt.Sprintf("{\n  \"mcpServers\": {\n    %q: {\n      \"type\": \"stdio\",\n      \"command\": %s,\n      \"args\": [\"mcp\", \"serve\"],\n      \"env\": {}\n    }\n  }\n}\n", ServerName, strconv.Quote(pcPath))
}
