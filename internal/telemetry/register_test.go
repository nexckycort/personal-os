package telemetry_test

import (
	"context"
	"testing"

	"github.com/nexckycort/personal-os/internal/actions"
	"github.com/nexckycort/personal-os/internal/capabilities"
	"github.com/nexckycort/personal-os/internal/capabilities/network"
	"github.com/nexckycort/personal-os/internal/capabilities/packages"
	"github.com/nexckycort/personal-os/internal/capabilities/power"
	"github.com/nexckycort/personal-os/internal/capabilities/processes"
	"github.com/nexckycort/personal-os/internal/capabilities/services"
	"github.com/nexckycort/personal-os/internal/capabilities/storage"
	"github.com/nexckycort/personal-os/internal/capabilities/system"
	"github.com/nexckycort/personal-os/internal/config"
	"github.com/nexckycort/personal-os/internal/discovery"
	"github.com/nexckycort/personal-os/internal/permissions"
	"github.com/nexckycort/personal-os/internal/platform/linux"
	"github.com/nexckycort/personal-os/internal/telemetry"
)

// TestRegisterAll ensures every system-control action registers (schemas
// infer, IDs valid, permissions known) without touching the host.
func TestRegisterAll(t *testing.T) {
	r := linux.ExecRunner{}
	d := capabilities.Deps{FS: linux.HostFS, Runner: r, Env: discovery.NewCache(linux.HostFS, r, 0), Config: config.Default()}
	reg := actions.NewRegistry()
	system.Register(reg, d)
	processes.Register(reg, d)
	storage.Register(reg, d)
	services.Register(reg, d)
	packages.Register(reg, d)
	network.Register(reg, d)
	telemetry.Register(reg, d) // no BaseCtx: collector not started
	power.RegisterWith(reg, d, nil)
	if n := len(reg.List()); n < 45 {
		t.Fatalf("expected at least 45 actions, got %d", n)
	}
	for _, a := range reg.List() {
		permissions.ValidateDefinitionPermissions(a.Def.ID, a.Def.Permissions)
		d := reg.Describe(context.Background(), a)
		if len(d.InputSchema) == 0 || len(d.OutputSchema) == 0 {
			t.Errorf("%s: missing schema", a.Def.ID)
		}
		if a.Def.Risk == "dangerous" && a.Def.DryRun && a.Def.Mode != "task" && a.Def.Category != "packages" {
			t.Errorf("%s: unexpected dry-run on dangerous sync action", a.Def.ID)
		}
	}
}
