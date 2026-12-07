// Package capabilities holds the dependencies shared by every domain
// capability package (internal/capabilities/<domain>).
//
// Each domain package exposes:
//
//	func Register(r *actions.Registry, d capabilities.Deps)
//
// which adds its capability (availability check) and typed actions. The
// daemon wires them in internal/daemon/register.go.
package capabilities

import (
	"context"
	"log/slog"
	"strings"

	"github.com/nexckycort/personal-os/internal/config"
	"github.com/nexckycort/personal-os/internal/database"
	"github.com/nexckycort/personal-os/internal/discovery"
	"github.com/nexckycort/personal-os/internal/events"
	"github.com/nexckycort/personal-os/internal/platform/linux"
	"github.com/nexckycort/personal-os/internal/protocol"
)

// Deps are injected into capability packages. Tests construct them with
// fixture filesystems and fake runners.
type Deps struct {
	FS     linux.FS
	Runner linux.Runner
	Env    *discovery.Cache
	Bus    *events.Bus
	Config config.Config
	Paths  config.Paths
	DB     *database.DB // may be nil in unit tests
	Log    *slog.Logger
	// BaseCtx is the daemon lifetime context (for background workers).
	BaseCtx context.Context
}

// RequireTools returns an availability check that requires every tool.
func RequireTools(r linux.Runner, tools ...string) func(context.Context) protocol.Availability {
	return func(context.Context) protocol.Availability {
		var missing []string
		for _, t := range tools {
			if !linux.Has(r, t) {
				missing = append(missing, t)
			}
		}
		if len(missing) > 0 {
			d := map[string]string{}
			for _, m := range missing {
				d["missing_"+m] = m
			}
			return protocol.Availability{Status: protocol.Unavailable, Reason: "missing tools: " + strings.Join(missing, ", "), Details: d}
		}
		return protocol.Availability{Status: protocol.Available}
	}
}
