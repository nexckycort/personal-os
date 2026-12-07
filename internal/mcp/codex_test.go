package mcp

import (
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
