package automation

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/nexckycort/personal-os/internal/approvals"
	"github.com/nexckycort/personal-os/internal/protocol"
	"github.com/nexckycort/personal-os/internal/security"
)

// StepResult is recorded per executed step. Action outputs are deliberately
// not stored (they can contain sensitive data).
type StepResult struct {
	ID          string          `json:"id,omitempty"`
	Action      string          `json:"action"`
	Status      string          `json:"status" jsonschema:"completed, failed, skipped, approval_pending, ok (dry-run) or invalid (dry-run)"`
	ExecutionID string          `json:"execution_id,omitempty"`
	TaskID      string          `json:"task_id,omitempty"`
	ApprovalID  string          `json:"approval_id,omitempty"`
	Attempts    int             `json:"attempts"`
	DurationMS  int64           `json:"duration_ms"`
	Error       *protocol.Error `json:"error,omitempty"`
	output      json.RawMessage
}

// Run statuses.
const (
	RunRunning     = "running"
	RunWaiting     = "waiting_for_approval"
	RunCompleted   = "completed"
	RunFailed      = "failed"
	RunCancelled   = "cancelled"
	RunInterrupted = "interrupted"
)

// RunRecord is one execution of an automation.
type RunRecord struct {
	ID         string          `json:"id"`
	Automation string          `json:"automation"`
	Trigger    string          `json:"trigger"`
	Status     string          `json:"status"`
	DryRun     bool            `json:"dry_run"`
	StartedAt  time.Time       `json:"started_at"`
	FinishedAt *time.Time      `json:"finished_at,omitempty"`
	Steps      []StepResult    `json:"steps"`
	Error      *protocol.Error `json:"error,omitempty"`
}

// RunOptions configure a run.
type RunOptions struct {
	Trigger   string
	Variables map[string]string
	DryRun    bool
	Progress  func(float64, string)
}

type runState struct {
	rec    *RunRecord
	def    Definition
	vars   map[string]string
	ident  security.Identity
	depth  int
	stack  []string
	opts   RunOptions
	mu     sync.Mutex
	byID   map[string]json.RawMessage
	policy string
}

// Run executes an automation and blocks until it ends.
func (e *Engine) Run(ctx context.Context, name string, o RunOptions) (RunRecord, error) {
	select {
	case e.sem <- struct{}{}:
		defer func() { <-e.sem }()
	default:
		return RunRecord{}, protocol.Errorf(protocol.CodeBusy, "too many automations running (max %d)", MaxConcurrent)
	}
	return e.run(ctx, name, o, 0, nil)
}

func (e *Engine) run(ctx context.Context, name string, o RunOptions, depth int, stack []string) (RunRecord, error) {
	if depth > MaxDepth {
		return RunRecord{}, protocol.Errorf(protocol.CodeInvalidInput, "automation nesting deeper than %d", MaxDepth)
	}
	if slices.Contains(stack, name) {
		return RunRecord{}, protocol.Errorf(protocol.CodeInvalidInput, "automation recursion: %s -> %s", strings.Join(stack, " -> "), name)
	}
	rec, err := e.Get(ctx, name)
	if err != nil {
		return RunRecord{}, err
	}
	// Re-validate: actions may have changed since the definition was saved.
	if err := rec.Definition.Validate(e.Registry); err != nil {
		return RunRecord{}, protocol.Errorf(protocol.CodeInvalidInput, "automation %s is no longer valid: %v", name, err)
	}
	e.mu.Lock()
	if e.running[name] {
		e.mu.Unlock()
		return RunRecord{}, protocol.Errorf(protocol.CodeConflict, "automation %s is already running", name)
	}
	e.running[name] = true
	e.mu.Unlock()
	defer func() {
		e.mu.Lock()
		delete(e.running, name)
		e.mu.Unlock()
	}()

	vars := map[string]string{}
	maps.Copy(vars, rec.Definition.Variables)
	for k, v := range o.Variables {
		if _, ok := vars[k]; !ok {
			return RunRecord{}, protocol.Errorf(protocol.CodeInvalidInput, "unknown variable %q (declare it in the definition)", k)
		}
		vars[k] = v
	}
	if o.Trigger == "" {
		o.Trigger = "manual"
	}
	rr := &RunRecord{ID: approvals.NewID("run"), Automation: name, Trigger: o.Trigger, Status: RunRunning, DryRun: o.DryRun, StartedAt: time.Now().UTC(), Steps: []StepResult{}}
	st := &runState{
		rec: rr, def: rec.Definition, vars: vars, depth: depth, stack: append(append([]string{}, stack...), name), opts: o,
		ident:  security.Identity{Kind: security.KindAutomation, ID: "automation:" + name, Subject: name},
		byID:   map[string]json.RawMessage{},
		policy: rec.Definition.OnApproval,
	}
	// Without a history row the run would be invisible; refuse to start.
	if _, err := e.DB.ExecContext(ctx, `INSERT INTO automation_runs(id, automation, trigger, status, dry_run, started_at) VALUES(?,?,?,?,?,?)`, rr.ID, name, rr.Trigger, rr.Status, rr.DryRun, rr.StartedAt.UnixMilli()); err != nil {
		return *rr, fmt.Errorf("record automation run: %w", err)
	}
	e.publish("automation.started", map[string]any{"run_id": rr.ID, "automation": name, "trigger": rr.Trigger, "dry_run": o.DryRun})

	runErr := e.runSteps(ctx, st)
	fin := time.Now().UTC()
	rr.FinishedAt = &fin
	switch {
	case runErr == nil:
		rr.Status = RunCompleted
	case ctx.Err() != nil:
		rr.Status = RunCancelled
		rr.Error = protocol.Errorf(protocol.CodeCancelled, "run cancelled")
	default:
		rr.Status = RunFailed
		rr.Error = protocol.AsError(runErr).WithDetail("run_id", rr.ID)
	}
	stepsJSON, _ := json.Marshal(rr.Steps)
	var errJSON sql.NullString
	if rr.Error != nil {
		b, _ := json.Marshal(rr.Error)
		errJSON = sql.NullString{String: string(b), Valid: true}
	}
	e.persist(context.WithoutCancel(ctx), "finish run "+rr.ID, `UPDATE automation_runs SET status = ?, finished_at = ?, steps = ?, error = ? WHERE id = ?`, rr.Status, fin.UnixMilli(), string(stepsJSON), errJSON, rr.ID)
	evt := "automation.completed"
	if rr.Status != RunCompleted {
		evt = "automation.failed"
	}
	e.publish(evt, map[string]any{"run_id": rr.ID, "automation": name, "status": rr.Status})
	if runErr != nil {
		return *rr, rr.Error
	}
	return *rr, nil
}

// persist runs a state-tracking write whose failure must not abort the run
// but must never be silent.
func (e *Engine) persist(ctx context.Context, what, query string, args ...any) {
	if _, err := e.DB.ExecContext(ctx, query, args...); err != nil {
		e.warn("automation state write failed", "op", what, "err", err)
	}
}

// reloadOrWarn refreshes the trigger cache after a committed change.
func (e *Engine) reloadOrWarn(ctx context.Context) {
	if err := e.reload(ctx); err != nil {
		e.warn("automation cache reload failed", "err", err)
	}
}

func (e *Engine) warn(msg string, args ...any) {
	if e.Log != nil {
		e.Log.Warn(msg, args...)
	}
}

func (e *Engine) publish(t string, data any) {
	if e.Bus != nil {
		e.Bus.Publish(t, data)
	}
}

func (e *Engine) setStatus(ctx context.Context, st *runState, status string) {
	st.mu.Lock()
	st.rec.Status = status
	st.mu.Unlock()
	e.persist(ctx, "update run "+st.rec.ID, `UPDATE automation_runs SET status = ? WHERE id = ?`, status, st.rec.ID)
}
