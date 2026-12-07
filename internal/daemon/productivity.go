package daemon

import (
	"context"

	"github.com/nexckycort/personal-os/internal/actions"
	"github.com/nexckycort/personal-os/internal/approvals"
	"github.com/nexckycort/personal-os/internal/automation"
	"github.com/nexckycort/personal-os/internal/capabilities"
	"github.com/nexckycort/personal-os/internal/permissions"
	"github.com/nexckycort/personal-os/internal/scheduler"
	"github.com/nexckycort/personal-os/internal/tasks"
)

// wireProductivity registers the automation actions and starts the
// scheduler and event-trigger listener under the daemon lifetime context.
func wireProductivity(ctx context.Context, reg *actions.Registry, d capabilities.Deps, disp *Dispatcher, perms *permissions.Engine, aprs *approvals.Store, tm *tasks.Manager) error {
	eng := &automation.Engine{
		DB: d.DB.DB, Registry: reg, Exec: disp, Auth: perms, Approvals: aprs, Tasks: tm, Bus: d.Bus, Log: d.Log,
	}
	sched := scheduler.New(d.DB.DB, eng.ScheduledRun, d.Log)
	eng.Scheduler = sched
	if err := eng.Init(ctx); err != nil {
		return err
	}
	automation.Register(reg, eng)
	for _, a := range reg.List() {
		permissions.ValidateDefinitionPermissions(a.Def.ID, a.Def.Permissions)
	}
	sched.Start(ctx)
	eng.ListenEvents(ctx)
	return nil
}
