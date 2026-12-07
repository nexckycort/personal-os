package mcp

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestCodexConfig(t *testing.T) {
	got := CodexSnippet("/home/u/.local/bin/pc")
	want := "[mcp_servers.personal-os]\ncommand = \"/home/u/.local/bin/pc\"\nargs = [\"mcp\", \"serve\"]\n"
	if got != want {
		t.Fatalf("snippet:\n%s", got)
	}
	args := CodexAddArgs("/x/pc")
	if strings.Join(args, " ") != "codex mcp add personal-os -- /x/pc mcp serve" {
		t.Fatal(args)
	}
	if q := ShellQuote([]string{"a b", "it's", "plain"}); q != `'a b' 'it'\''s' plain` {
		t.Fatal(q)
	}
}

func TestClaudeConfig(t *testing.T) {
	if args := ClaudeAddArgs("/x/pc"); strings.Join(args, " ") != "claude mcp add --scope user personal-os -- /x/pc mcp serve" {
		t.Fatal(args)
	}
	if args := ClaudeGetArgs(); strings.Join(args, " ") != "claude mcp get personal-os" {
		t.Fatal(args)
	}
	// Same entry `claude mcp add --scope user` writes to ~/.claude.json.
	var got struct {
		MCPServers map[string]struct {
			Type    string            `json:"type"`
			Command string            `json:"command"`
			Args    []string          `json:"args"`
			Env     map[string]string `json:"env"`
		} `json:"mcpServers"`
	}
	if err := json.Unmarshal([]byte(ClaudeSnippet(`/home/u/.local/bin/pc`)), &got); err != nil {
		t.Fatal(err)
	}
	e := got.MCPServers["personal-os"]
	if e.Type != "stdio" || e.Command != "/home/u/.local/bin/pc" || strings.Join(e.Args, " ") != "mcp serve" || e.Env == nil {
		t.Fatalf("%+v", e)
	}
}
