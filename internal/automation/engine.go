package automation

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/nexckycort/personal-os/internal/actions"
	"github.com/nexckycort/personal-os/internal/events"
	"github.com/nexckycort/personal-os/internal/protocol"
	"github.com/nexckycort/personal-os/internal/scheduler"
	"github.com/nexckycort/personal-os/internal/security"
)

// Executor is the daemon Dispatcher.
type Executor interface {
	Execute(ctx context.Context, id security.Identity, requestID, actionID string, req protocol.ExecuteRequest) protocol.ExecuteResponse
}

// Authorizer checks permissions (the daemon permission engine).
type Authorizer interface {
	Check(ctx context.Context, id security.Identity, required []string) error
}

// ApprovalReader reads approvals.
type ApprovalReader interface {
	Get(ctx context.Context, id string) (protocol.Approval, error)
}

// TaskReader reads tasks.
type TaskReader interface {
	Get(ctx context.Context, id string) (protocol.Task, error)
}

// Engine stores and runs automations.
type Engine struct {
	DB        *sql.DB
	Registry  *actions.Registry
	Exec      Executor
	Auth      Authorizer
	Approvals ApprovalReader
	Tasks     TaskReader
	Bus       *events.Bus
	Scheduler *scheduler.Scheduler
	Log       *slog.Logger
	// PollInterval for approvals and tasks (tests shorten it).
	PollInterval time.Duration

	mu        sync.Mutex
	running   map[string]bool
	sem       chan struct{}
	cache     map[string]cached
	lastEvent map[string]time.Time
	eventRuns map[string][]time.Time
}

type cached struct {
	def     Definition
	enabled bool
}

// Init prepares internal state and loads definitions.
func (e *Engine) Init(ctx context.Context) error {
	e.running = map[string]bool{}
	e.sem = make(chan struct{}, MaxConcurrent)
	e.lastEvent = map[string]time.Time{}
	e.eventRuns = map[string][]time.Time{}
	if e.PollInterval == 0 {
		e.PollInterval = time.Second
	}
	// Runs left active by a previous daemon are marked interrupted, never retried.
	if _, err := e.DB.ExecContext(ctx, `UPDATE automation_runs SET status = 'interrupted', finished_at = ? WHERE status IN ('running','waiting_for_approval')`, time.Now().UnixMilli()); err != nil {
		return fmt.Errorf("reconcile automation runs: %w", err)
	}
	return e.reload(ctx)
}

func (e *Engine) reload(ctx context.Context) error {
	rows, err := e.DB.QueryContext(ctx, `SELECT definition, enabled FROM automations`)
	if err != nil {
		return err
	}
	defer rows.Close()
	m := map[string]cached{}
	for rows.Next() {
		var raw string
		var c cached
		if err := rows.Scan(&raw, &c.enabled); err != nil {
			return err
		}
		if json.Unmarshal([]byte(raw), &c.def) == nil {
			m[c.def.Name] = c
		}
	}
	e.mu.Lock()
	e.cache = m
	e.mu.Unlock()
	return rows.Err()
}

func schedules(d Definition) []scheduler.Spec {
	var out []scheduler.Spec
	for _, t := range d.Triggers {
		if t.Type == "schedule" && t.Schedule != nil {
			out = append(out, *t.Schedule)
		}
	}
	return out
}
