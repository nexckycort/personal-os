// Command pc is the single Personal OS binary: CLI, daemon (`pc daemon
// serve`), dashboard server (`pc dash serve`) and MCP server (`pc mcp serve`).
package main

import (
	"os"

	"github.com/nexckycort/personal-os/internal/cli"
)

func main() {
	os.Exit(cli.Main(os.Args[1:]))
}
