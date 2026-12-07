package automation_test

import (
	"context"
	"errors"
	"log/slog"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nexckycort/personal-os/internal/actions"
	"github.com/nexckycort/personal-os/internal/approvals"
	"github.com/nexckycort/personal-os/internal/audit"
	"github.com/nexckycort/personal-os/internal/automation"
	"github.com/nexckycort/personal-os/internal/daemon"
	"github.com/nexckycort/personal-os/internal/database"
	"github.com/nexckycort/personal-os/internal/events"
	"github.com/nexckycort/personal-os/internal/permissions"
	"github.com/nexckycort/personal-os/internal/protocol"
	"github.com/nexckycort/personal-os/internal/scheduler"
	"github.com/nexckycort/personal-os/internal/security"
	"github.com/nexckycort/personal-os/internal/tasks"
)

type VolIn struct {
	Volume int `json:"volume"`
}
type VolOut struct {
	Volume int  `json:"volume"`
	Muted  bool `json:"muted"`
}

type env struct {
	eng    *automation.Engine
	perms  *permissions.Engine
	aprs   *approvals.Store
	reg    *actions.Registry
	calls  sync.Map
	flaky  atomic.Int32
	volume atomic.Int32
}

func (e *env) count(id string) int {
	v, _ := e.calls.LoadOrStore(id, new(atomic.Int32))
	return int(v.(*atomic.Int32).Load())
}

func (e *env) inc(id string) {
	v, _ := e.calls.LoadOrStore(id, new(atomic.Int32))
	v.(*atomic.Int32).Add(1)
}

func setup(t *testing.T) *env {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	db, err := database.Open(ctx, filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	e := &env{}
	reg := actions.NewRegistry()
	reg.AddCapability(actions.Capability{ID: "test"})
	base := actions.Definition{Category: "test", Capability: "test", Risk: protocol.RiskWrite, Permissions: []string{"audio.write"}, Timeout: 5 * time.Second}
	d := base
	d.ID, d.Idempotent = "test.volume.set", true
	actions.Register(reg, d, func(ctx context.Context, in VolIn, _ *actions.Exec) (VolOut, error) {
		e.inc("test.volume.set")
		e.volume.Store(int32(in.Volume))
		return VolOut{Volume: in.Volume, Muted: in.Volume == 0}, nil
	})
	d = base
	d.ID, d.Idempotent = "test.flaky", true
	actions.Register(reg, d, func(ctx context.Context, _ actions.Empty, _ *actions.Exec) (actions.Empty, error) {
		e.inc("test.flaky")
		if e.flaky.Add(-1) >= 0 {
			return actions.Empty{}, protocol.Errorf(protocol.CodeExternalFailure, "transient")
		}
		return actions.Empty{}, nil
	})
	d = base
	d.ID = "test.nonidem"
	actions.Register(reg, d, func(ctx context.Context, _ actions.Empty, _ *actions.Exec) (actions.Empty, error) {
		e.inc("test.nonidem")
		return actions.Empty{}, nil
	})
	d = base
	d.ID, d.Risk, d.Permissions = "test.danger", protocol.RiskDangerous, []string{"power.reboot"}
	actions.Register(reg, d, func(ctx context.Context, _ actions.Empty, _ *actions.Exec) (actions.Empty, error) {
		e.inc("test.danger")
		return actions.Empty{}, nil
	})
	d = base
	d.ID, d.Mode = "test.slow", protocol.ModeTask
	actions.Register(reg, d, func(ctx context.Context, _ actions.Empty, _ *actions.Exec) (VolOut, error) {
		time.Sleep(50 * time.Millisecond)
		e.inc("test.slow")
		return VolOut{Volume: 7}, nil
	})
	bus := events.New()
	log := slog.New(slog.DiscardHandler)
	e.perms = permissions.New(db.DB)
	e.aprs = approvals.New(db.DB, time.Minute)
	tm := tasks.New(ctx, db.DB, bus)
	disp := &daemon.Dispatcher{Registry: reg, Permissions: e.perms, Approvals: e.aprs, Audit: audit.New(db.DB), Bus: bus, Tasks: tm, Log: log, RequireApprovals: true}
	e.eng = &automation.Engine{DB: db.DB, Registry: reg, Exec: disp, Auth: e.perms, Approvals: e.aprs, Tasks: tm, Bus: bus, Log: log, PollInterval: 10 * time.Millisecond}
	e.eng.Scheduler = scheduler.New(db.DB, e.eng.ScheduledRun, log)
	if err := e.eng.Init(ctx); err != nil {
		t.Fatal(err)
	}
	automation.Register(reg, e.eng)
	e.reg = reg
	return e
}

func (e *env) grant(t *testing.T, perms ...string) {
	for _, p := range perms {
		if err := e.perms.Grant(context.Background(), security.KindAutomation, p); err != nil {
			t.Fatal(err)
		}
	}
}

func create(t *testing.T, e *env, d automation.Definition) {
	t.Helper()
	if _, err := e.eng.Save(context.Background(), d, true, nil); err != nil {
		t.Fatal(err)
	}
}

func errCode(err error) string {
	if pe, ok := errors.AsType[*protocol.Error](err); ok {
		return pe.Code
	}
	return ""
}

func TestPermissionsRequireGrant(t *testing.T) {
	e := setup(t)
	create(t, e, automation.Definition{Name: "work", Steps: []automation.Step{{Action: "test.volume.set", Input: map[string]any{"volume": 30}}}})
	rr, err := e.eng.Run(context.Background(), "work", automation.RunOptions{})
	if err == nil || rr.Steps[0].Error.Code != protocol.CodePermissionDenied || e.count("test.volume.set") != 0 {
		t.Fatalf("ran without grant: %+v %v", rr, err)
	}
	e.grant(t, "audio.write")
	rr, err = e.eng.Run(context.Background(), "work", automation.RunOptions{})
	if err != nil || rr.Status != automation.RunCompleted || e.volume.Load() != 30 {
		t.Fatalf("%+v %v", rr, err)
	}
	h, _ := e.eng.History(context.Background(), "work", 10)
	if len(h) != 2 || h[0].Status != "completed" || h[1].Status != "failed" {
		t.Fatalf("history %+v", h)
	}
}

func TestVariablesConditionsParallelTasks(t *testing.T) {
	e := setup(t)
	e.grant(t, "audio.write")
	create(t, e, automation.Definition{
		Name:      "mode",
		Variables: map[string]string{"vol": "0"},
		Steps: []automation.Step{
			{ID: "set", Action: "test.volume.set", Input: map[string]any{"volume": "${vol}"}},
			{ID: "only", Action: "test.nonidem", OnlyIf: &automation.Condition{Step: "set", Field: "muted", Equals: true}},
			{Parallel: []automation.Substep{{Action: "test.slow"}, {Action: "test.nonidem"}}},
		},
	})
	rr, err := e.eng.Run(context.Background(), "mode", automation.RunOptions{Variables: map[string]string{"vol": "0"}})
	if err != nil {
		t.Fatalf("%v %+v", err, rr)
	}
	if e.count("test.nonidem") != 2 || e.count("test.slow") != 1 || rr.Steps[3].TaskID == "" && rr.Steps[2].TaskID == "" {
		t.Fatalf("%+v", rr.Steps)
	}
	rr, err = e.eng.Run(context.Background(), "mode", automation.RunOptions{Variables: map[string]string{"vol": "40"}})
	if err != nil || rr.Steps[1].Status != "skipped" || e.volume.Load() != 40 {
		t.Fatalf("%+v %v", rr.Steps, err)
	}
	if _, err := e.eng.Run(context.Background(), "mode", automation.RunOptions{Variables: map[string]string{"nope": "1"}}); errCode(err) != protocol.CodeInvalidInput {
		t.Fatalf("unknown var: %v", err)
	}
}

func TestValidation(t *testing.T) {
	e := setup(t)
	bad := []automation.Definition{
		{Name: "a", Steps: []automation.Step{{Action: "test.nonidem", Retries: 2}}},
		{Name: "a", Steps: []automation.Step{{Action: "nope.action"}}},
		{Name: "a", Steps: []automation.Step{{Action: "test.flaky", Input: map[string]any{"x": "${undef}"}}}},
		{Name: "a", Steps: []automation.Step{{Action: "automation.run", Input: map[string]any{"name": "a"}}}},
		{Name: "a", Steps: []automation.Step{{Action: "test.flaky"}}, Triggers: []automation.Trigger{{Type: "event", Event: "action.completed"}}},
		{Name: "a", Steps: []automation.Step{{Action: "test.flaky", OnlyIf: &automation.Condition{Step: "later", Field: "x"}}, {ID: "later", Action: "test.flaky"}}},
		{Name: "a", Steps: []automation.Step{{Action: "test.flaky"}}, Triggers: []automation.Trigger{{Type: "schedule", Schedule: &scheduler.Spec{Kind: "every", Value: "1s"}}}},
	}
	for i, d := range bad {
		if _, err := e.eng.Save(context.Background(), d, true, nil); err == nil {
			t.Errorf("case %d accepted", i)
		}
	}
}

func TestRetriesOnlyIdempotent(t *testing.T) {
	e := setup(t)
	e.grant(t, "audio.write")
	e.flaky.Store(2)
	create(t, e, automation.Definition{Name: "r", Steps: []automation.Step{{Action: "test.flaky", Retries: 3}}})
	rr, err := e.eng.Run(context.Background(), "r", automation.RunOptions{})
	if err != nil || rr.Steps[0].Attempts != 3 {
		t.Fatalf("%+v %v", rr, err)
	}
}

func TestApprovalPolicies(t *testing.T) {
	e := setup(t)
	e.grant(t, "power.reboot")
	create(t, e, automation.Definition{Name: "fail", Steps: []automation.Step{{Action: "test.danger"}}})
	rr, err := e.eng.Run(context.Background(), "fail", automation.RunOptions{})
	if errCode(err) == "" || rr.Steps[0].Status != "approval_pending" || e.count("test.danger") != 0 {
		t.Fatalf("%+v %v", rr, err)
	}
	// The automation itself can never approve.
	ap, _ := e.aprs.Get(context.Background(), rr.Steps[0].ApprovalID)
	if err := e.perms.CanApprove(context.Background(), security.Identity{Kind: security.KindAutomation, ID: "automation:fail"}, ap.RequestedBy); err == nil {
		t.Fatal("automation could approve")
	}

	create(t, e, automation.Definition{Name: "wait", OnApproval: "wait", Steps: []automation.Step{{Action: "test.danger"}}})
	done := make(chan automation.RunRecord, 1)
	go func() {
		rr, _ := e.eng.Run(context.Background(), "wait", automation.RunOptions{})
		done <- rr
	}()
	var pending protocol.Approval
	for i := 0; i < 200 && pending.ID == ""; i++ {
		list, _ := e.aprs.List(context.Background(), true, 10)
		for _, a := range list {
			if a.RequestedBy == "automation:wait" {
				pending = a
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	if pending.ID == "" {
		t.Fatal("no approval requested")
	}
	if _, err := e.aprs.Resolve(context.Background(), pending.ID, "cli:1", true); err != nil {
		t.Fatal(err)
	}
	rr = <-done
	if rr.Status != automation.RunCompleted || e.count("test.danger") != 1 {
		t.Fatalf("%+v", rr)
	}
}

func TestDryRunAndGuards(t *testing.T) {
	e := setup(t)
	create(t, e, automation.Definition{Name: "dry", Steps: []automation.Step{{Action: "test.volume.set", Input: map[string]any{"volume": 5}}, {Action: "test.nonidem"}}})
	rr, err := e.eng.Run(context.Background(), "dry", automation.RunOptions{DryRun: true})
	if err == nil || rr.Steps[0].Status != "invalid" || rr.Steps[1].Status != "invalid" || e.count("test.volume.set") != 0 {
		t.Fatalf("dry-run without grants: %+v %v", rr.Steps, err)
	}
	e.grant(t, "audio.write")
	rr, err = e.eng.Run(context.Background(), "dry", automation.RunOptions{DryRun: true})
	if err != nil || e.count("test.volume.set") != 0 {
		t.Fatalf("%+v %v", rr, err)
	}
	// Nested recursion a -> b -> a is rejected at run time.
	e.grant(t, "automation.execute")
	create(t, e, automation.Definition{Name: "b", Steps: []automation.Step{{Action: "test.nonidem"}}})
	create(t, e, automation.Definition{Name: "a", Steps: []automation.Step{{Action: "automation.run", Input: map[string]any{"name": "b"}}}})
	e.eng.Save(context.Background(), automation.Definition{Name: "b", Steps: []automation.Step{{Action: "automation.run", Input: map[string]any{"name": "a"}}}}, false, nil)
	rr, err = e.eng.Run(context.Background(), "a", automation.RunOptions{})
	if err == nil {
		t.Fatalf("recursion ran: %+v", rr)
	}
}

func TestNoDuplicateRuns(t *testing.T) {
	e := setup(t)
	e.grant(t, "audio.write")
	create(t, e, automation.Definition{Name: "slow", Steps: []automation.Step{{Action: "test.slow"}}})
	var wg sync.WaitGroup
	var conflicts atomic.Int32
	for range 3 {
		wg.Go(func() {
			if _, err := e.eng.Run(context.Background(), "slow", automation.RunOptions{}); errCode(err) == protocol.CodeConflict {
				conflicts.Add(1)
			}
		})
	}
	wg.Wait()
	if conflicts.Load() != 2 {
		t.Fatalf("conflicts=%d", conflicts.Load())
	}
}

func TestEventTriggerDebounce(t *testing.T) {
	e := setup(t)
	e.grant(t, "audio.write")
	en := true
	if _, err := e.eng.Save(context.Background(), automation.Definition{Name: "ev", Steps: []automation.Step{{Action: "test.nonidem"}},
		Triggers: []automation.Trigger{{Type: "event", Event: "network.*", Debounce: "1h"}}}, true, &en); err != nil {
		t.Fatal(err)
	}
	for range 20 {
		e.eng.HandleEvent(context.Background(), protocol.Event{Type: "network.connected"})
	}
	e.eng.HandleEvent(context.Background(), protocol.Event{Type: "action.completed"})
	time.Sleep(200 * time.Millisecond)
	if n := e.count("test.nonidem"); n != 1 {
		t.Fatalf("event storm: %d runs", n)
	}
}

func TestRunActionViaRegistry(t *testing.T) {
	e := setup(t)
	a, ok := e.reg.Get("automation.run")
	if !ok || a.Def.Mode != protocol.ModeTask || !a.Def.DryRun {
		t.Fatal("automation.run misregistered")
	}
}
