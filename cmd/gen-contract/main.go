// Command gen-contract writes the generated API contract files
// (api/schemas, api/openapi.yaml, apps/dashboard/src/api/types.gen.ts) from
// the Go wire types. Run from the repository root: `make generate`.
package main

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/nexckycort/personal-os/internal/contract"
)

func main() {
	err := contract.WriteAll(func(p string, b []byte) error {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil { //nolint:gosec // G301: generated sources are checked into the repo
			return err
		}
		return os.WriteFile(p, b, 0o644) //nolint:gosec // G306: generated sources are checked into the repo
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, "gen-contract:", err)
		os.Exit(1)
	}
}
