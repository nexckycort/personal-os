package automation

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/nexckycort/personal-os/internal/actions"
	"github.com/nexckycort/personal-os/internal/approvals"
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

// Record is a stored automation.
type Record struct {
	Definition Definition      `json:"definition"`
	Enabled    bool            `json:"enabled"`
	CreatedAt  time.Time       `json:"created_at"`
	UpdatedAt  time.Time       `json:"updated_at"`
	Jobs       []scheduler.Job `json:"jobs"`
}

// Save creates or updates a definition (and its schedule jobs).
func (e *Engine) Save(ctx context.Context, d Definition, create bool, enabled *bool) (Record, error) {
	if err := d.Validate(e.Registry); err != nil {
		return Record{}, protocol.Errorf(protocol.CodeInvalidInput, "%v", err)
	}
	b, _ := json.Marshal(d)
	now := time.Now().UnixMilli()
	if create {
		en := false
		if enabled != nil {
			en = *enabled
		}
		if _, err := e.DB.ExecContext(ctx, `INSERT INTO automations(name, definition, enabled, created_at, updated_at) VALUES(?,?,?,?,?)`, d.Name, string(b), en, now, now); err != nil {
			if strings.Contains(err.Error(), "UNIQUE") || strings.Contains(err.Error(), "constraint") {
				return Record{}, protocol.Errorf(protocol.CodeConflict, "automation %s already exists", d.Name)
			}
			return Record{}, err
		}
	} else {
		res, err := e.DB.ExecContext(ctx, `UPDATE automations SET definition = ?, updated_at = ? WHERE name = ?`, string(b), now, d.Name)
		if err != nil {
			return Record{}, err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return Record{}, protocol.Errorf(protocol.CodeNotFound, "automation %s not found", d.Name)
		}
	}
	rec, err := e.Get(ctx, d.Name)
	if err != nil {
		return rec, err
	}
	if e.Scheduler != nil {
		if err := e.Scheduler.Replace(ctx, d.Name, schedules(d), rec.Enabled); err != nil {
			return rec, err
		}
	}
	e.reloadOrWarn(ctx)
	return e.Get(ctx, d.Name)
}

// Get returns a stored automation.
func (e *Engine) Get(ctx context.Context, name string) (Record, error) {
	var r Record
	var raw string
	var c, u int64
	err := e.DB.QueryRowContext(ctx, `SELECT definition, enabled, created_at, updated_at FROM automations WHERE name = ?`, name).Scan(&raw, &r.Enabled, &c, &u)
	if errors.Is(err, sql.ErrNoRows) {
		return r, protocol.Errorf(protocol.CodeNotFound, "automation %s not found", name)
	}
	if err != nil {
		return r, err
	}
	if err := json.Unmarshal([]byte(raw), &r.Definition); err != nil {
		return r, err
	}
	r.CreatedAt, r.UpdatedAt = time.UnixMilli(c).UTC(), time.UnixMilli(u).UTC()
	r.Jobs = []scheduler.Job{}
	if e.Scheduler != nil {
		if jobs, err := e.Scheduler.Jobs(ctx, name); err == nil {
			r.Jobs = jobs
		}
	}
	return r, nil
}

// List returns all automations.
func (e *Engine) List(ctx context.Context) ([]Record, error) {
	// Names are read first and the cursor closed before the per-row Get
	// queries, so a small connection pool never deadlocks.
	names, err := queryNames(ctx, e.DB, `SELECT name FROM automations ORDER BY name`)
	if err != nil {
		return nil, err
	}
	out := []Record{}
	for _, n := range names {
		if r, err := e.Get(ctx, n); err == nil {
			out = append(out, r)
		}
	}
	return out, nil
}

// Delete removes an automation (history is kept).
func (e *Engine) Delete(ctx context.Context, name string) error {
	e.mu.Lock()
	busy := e.running[name]
	e.mu.Unlock()
	if busy {
		return protocol.Errorf(protocol.CodeConflict, "automation %s is running", name)
	}
	res, err := e.DB.ExecContext(ctx, `DELETE FROM automations WHERE name = ?`, name)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return protocol.Errorf(protocol.CodeNotFound, "automation %s not found", name)
	}
	e.reloadOrWarn(ctx)
	return nil
}

// SetEnabled toggles triggers.
func (e *Engine) SetEnabled(ctx context.Context, name string, enabled bool) (Record, error) {
	res, err := e.DB.ExecContext(ctx, `UPDATE automations SET enabled = ?, updated_at = ? WHERE name = ?`, enabled, time.Now().UnixMilli(), name)
	if err != nil {
		return Record{}, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return Record{}, protocol.Errorf(protocol.CodeNotFound, "automation %s not found", name)
	}
	if e.Scheduler != nil {
		if err := e.Scheduler.SetEnabled(ctx, name, enabled); err != nil {
			return Record{}, err
		}
	}
	e.reloadOrWarn(ctx)
	return e.Get(ctx, name)
}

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

func (e *Engine) runSteps(ctx context.Context, st *runState) error {
	total := 0
	for _, s := range st.def.Steps {
		total += max(1, len(s.Parallel))
	}
	done := 0
	invalid := 0
	for _, s := range st.def.Steps {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if st.opts.Progress != nil {
			st.opts.Progress(float64(done)/float64(total), "step "+s.label())
		}
		if c := s.OnlyIf; c != nil && !st.opts.DryRun {
			st.mu.Lock()
			out := st.byID[c.Step]
			st.mu.Unlock()
			if !fieldEquals(out, c.Field, c.Equals) {
				st.append(StepResult{ID: s.ID, Action: s.Action, Status: "skipped"})
				done += max(1, len(s.Parallel))
				continue
			}
		}
		if len(s.Parallel) > 0 {
			var wg sync.WaitGroup
			results := make([]StepResult, len(s.Parallel))
			for i, sub := range s.Parallel {
				wg.Go(func() {
					results[i] = e.execStep(ctx, st, sub.asStep())
				})
			}
			wg.Wait()
			var firstErr error
			for i, r := range results {
				st.append(r)
				if r.Error != nil && !s.Parallel[i].ContinueOnError && firstErr == nil && r.Status != "ok" {
					firstErr = fmt.Errorf("parallel step %s failed: %w", r.Action, r.Error)
				}
			}
			done += len(s.Parallel)
			if st.opts.DryRun {
				for _, r := range results {
					if r.Error != nil {
						invalid++
					}
				}
				continue
			}
			if firstErr != nil && !s.ContinueOnError {
				return firstErr
			}
			continue
		}
		r := e.execStep(ctx, st, s)
		st.append(r)
		done++
		if st.opts.DryRun {
			// Dry-run checks every step and reports all problems.
			if r.Error != nil {
				invalid++
			}
			continue
		}
		if r.Error != nil && !s.ContinueOnError {
			return fmt.Errorf("step %s failed: %w", s.label(), r.Error)
		}
	}
	if invalid > 0 {
		var probs []string
		st.mu.Lock()
		for _, r := range st.rec.Steps {
			if r.Error != nil {
				probs = append(probs, r.Action+": "+r.Error.Message)
			}
		}
		st.mu.Unlock()
		return protocol.Errorf(protocol.CodeInvalidInput, "dry-run found %d invalid step(s): %s", invalid, strings.Join(probs, "; "))
	}
	if st.opts.Progress != nil {
		st.opts.Progress(1, "done")
	}
	return nil
}

func (st *runState) append(r StepResult) {
	st.mu.Lock()
	defer st.mu.Unlock()
	st.rec.Steps = append(st.rec.Steps, r)
	if r.ID != "" && r.output != nil {
		st.byID[r.ID] = r.output
	}
}

func retryable(code string) bool {
	switch code {
	case protocol.CodeTimeout, protocol.CodeExternalFailure, protocol.CodeBusy, protocol.CodeInternal, protocol.CodeCapabilityUnavailable:
		return true
	}
	return false
}

func (e *Engine) execStep(ctx context.Context, st *runState, s Step) StepResult {
	start := time.Now()
	res := StepResult{ID: s.ID, Action: s.Action}
	finish := func() StepResult { res.DurationMS = time.Since(start).Milliseconds(); return res }

	inputAny, err := substitute(s.Input, st.vars)
	if err != nil {
		res.Status, res.Error = RunFailed, protocol.Errorf(protocol.CodeInvalidInput, "%v", err)
		return finish()
	}
	input, _ := json.Marshal(inputAny)

	if s.Action == RunAction {
		return e.execNested(ctx, st, s, input, start)
	}

	if st.opts.DryRun {
		res.Status = "ok"
		if err := e.dryCheck(ctx, st.ident, s.Action, input); err != nil {
			res.Status, res.Error = "invalid", protocol.AsError(err)
		}
		return finish()
	}

	var timeout time.Duration
	if s.Timeout != "" {
		timeout, _ = time.ParseDuration(s.Timeout)
	}
	approvalID := ""
	for attempt := 0; attempt <= s.Retries; attempt++ {
		res.Attempts = attempt + 1
		sctx, cancel := ctx, context.CancelFunc(func() {})
		if timeout > 0 {
			sctx, cancel = context.WithTimeout(ctx, timeout)
		}
		out, perr := e.execOnce(sctx, st, s, input, &res, &approvalID)
		cancel()
		if perr == nil {
			res.Status, res.Error, res.output = RunCompleted, nil, out
			return finish()
		}
		res.Error = perr
		if res.Status != "approval_pending" {
			res.Status = RunFailed
		}
		if ctx.Err() != nil || !retryable(perr.Code) || attempt == s.Retries {
			break
		}
		select {
		case <-ctx.Done():
		case <-time.After(time.Duration(1<<attempt) * e.PollInterval):
		}
	}
	return finish()
}

// execOnce executes through the dispatcher, handling approvals and tasks.
func (e *Engine) execOnce(ctx context.Context, st *runState, s Step, input json.RawMessage, res *StepResult, approvalID *string) (json.RawMessage, *protocol.Error) {
	req := protocol.ExecuteRequest{Input: input, ApprovalID: *approvalID}
	resp := e.Exec.Execute(ctx, st.ident, approvals.NewID("req"), s.Action, req)
	res.ExecutionID = resp.ExecutionID
	if resp.Status == protocol.ExecApprovalRequired && resp.Approval != nil {
		res.ApprovalID = resp.Approval.ID
		if st.policy != OnApprovalWait {
			res.Status = "approval_pending"
			return nil, protocol.Errorf(protocol.CodeApprovalRequired, "step %s requires approval %s (policy: fail)", s.label(), resp.Approval.ID).WithDetail("approval_id", resp.Approval.ID)
		}
		e.setStatus(ctx, st, RunWaiting)
		if st.opts.Progress != nil {
			st.opts.Progress(-1, "waiting for approval "+resp.Approval.ID)
		}
		if err := e.waitApproval(ctx, resp.Approval.ID); err != nil {
			return nil, protocol.AsError(err)
		}
		e.setStatus(ctx, st, RunRunning)
		*approvalID = resp.Approval.ID
		req.ApprovalID = resp.Approval.ID
		resp = e.Exec.Execute(ctx, st.ident, approvals.NewID("req"), s.Action, req)
		res.ExecutionID = resp.ExecutionID
		*approvalID = "" // consumed
	}
	switch resp.Status {
	case protocol.ExecCompleted:
		return resp.Output, nil
	case protocol.ExecAccepted:
		res.TaskID = resp.TaskID
		return e.waitTask(ctx, resp.TaskID)
	}
	if resp.Error != nil {
		return nil, resp.Error
	}
	return nil, protocol.Errorf(protocol.CodeInternal, "unexpected execution status %q", resp.Status)
}

func (e *Engine) waitApproval(ctx context.Context, id string) error {
	t := time.NewTicker(e.PollInterval)
	defer t.Stop()
	for {
		a, err := e.Approvals.Get(ctx, id)
		if err != nil {
			return err
		}
		switch a.Status {
		case protocol.ApprovalApproved:
			return nil
		case protocol.ApprovalRejected:
			return protocol.Errorf(protocol.CodeApprovalRejected, "approval %s was rejected", id)
		case protocol.ApprovalExpired, protocol.ApprovalConsumed:
			return protocol.Errorf(protocol.CodeApprovalInvalid, "approval %s is %s", id, a.Status)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-t.C:
		}
	}
}

func (e *Engine) waitTask(ctx context.Context, id string) (json.RawMessage, *protocol.Error) {
	t := time.NewTicker(e.PollInterval)
	defer t.Stop()
	for {
		task, err := e.Tasks.Get(ctx, id)
		if err != nil {
			return nil, protocol.AsError(err)
		}
		switch task.Status {
		case protocol.TaskCompleted:
			return task.Result, nil
		case protocol.TaskFailed, protocol.TaskCancelled, protocol.TaskInterrupted:
			if task.Error != nil {
				return nil, task.Error
			}
			return nil, protocol.Errorf(protocol.CodeExternalFailure, "task %s %s", id, task.Status)
		}
		select {
		case <-ctx.Done():
			return nil, protocol.Errorf(protocol.CodeCancelled, "stopped waiting for task %s (it keeps running)", id)
		case <-t.C:
		}
	}
}

// dryCheck validates an invocation without executing it.
func (e *Engine) dryCheck(ctx context.Context, ident security.Identity, actionID string, input json.RawMessage) error {
	a, ok := e.Registry.Get(actionID)
	if !ok {
		return protocol.Errorf(protocol.CodeActionNotFound, "unknown action %q", actionID)
	}
	if err := e.Auth.Check(ctx, ident, a.Def.Permissions); err != nil {
		return err
	}
	if err := a.Validate(input); err != nil {
		return err
	}
	if av := e.Registry.Availability(ctx, a); av.Status == protocol.Unavailable {
		return protocol.ErrUnavailable(a.Def.Capability+" is unavailable", av.Reason)
	}
	return nil
}

// execNested runs automation.run inline (keeping depth/recursion tracking)
// after checking the caller may execute automations.
func (e *Engine) execNested(ctx context.Context, st *runState, s Step, input json.RawMessage, start time.Time) StepResult {
	res := StepResult{ID: s.ID, Action: s.Action, Attempts: 1}
	var in RunInput
	if err := json.Unmarshal(input, &in); err != nil || in.Name == "" {
		res.Status, res.Error = RunFailed, protocol.Errorf(protocol.CodeInvalidInput, "automation.run needs a name")
	} else if err := e.Auth.Check(ctx, st.ident, []string{"automation.execute"}); err != nil {
		res.Status, res.Error = RunFailed, protocol.AsError(err)
	} else {
		o := RunOptions{Trigger: "automation:" + st.def.Name, Variables: in.Variables, DryRun: st.opts.DryRun || in.DryRun}
		rr, err := e.run(ctx, in.Name, o, st.depth+1, st.stack)
		res.ExecutionID = rr.ID
		res.Status = RunCompleted
		if st.opts.DryRun {
			res.Status = "ok"
		}
		if err != nil {
			res.Status, res.Error = RunFailed, protocol.AsError(err)
		} else {
			res.output, _ = json.Marshal(map[string]any{"status": rr.Status, "run_id": rr.ID})
		}
	}
	res.DurationMS = time.Since(start).Milliseconds()
	return res
}

// History returns past runs.
func (e *Engine) History(ctx context.Context, name string, limit int) ([]RunRecord, error) {
	if limit <= 0 || limit > 500 {
		limit = 50
	}
	q := `SELECT id, automation, trigger, status, dry_run, started_at, finished_at, steps, error FROM automation_runs`
	var args []any
	if name != "" {
		q += ` WHERE automation = ?`
		args = append(args, name)
	}
	q += ` ORDER BY started_at DESC LIMIT ?`
	args = append(args, limit)
	rows, err := e.DB.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []RunRecord{}
	for rows.Next() {
		var r RunRecord
		var started int64
		var finished sql.NullInt64
		var steps string
		var errStr sql.NullString
		if err := rows.Scan(&r.ID, &r.Automation, &r.Trigger, &r.Status, &r.DryRun, &started, &finished, &steps, &errStr); err != nil {
			return nil, err
		}
		r.StartedAt = time.UnixMilli(started).UTC()
		if finished.Valid {
			t := time.UnixMilli(finished.Int64).UTC()
			r.FinishedAt = &t
		}
		if err := json.Unmarshal([]byte(steps), &r.Steps); err != nil {
			r.Steps = nil // corrupted history row: show the run without steps
		}
		if r.Steps == nil {
			r.Steps = []StepResult{}
		}
		if errStr.Valid {
			var pe protocol.Error
			if json.Unmarshal([]byte(errStr.String), &pe) == nil {
				r.Error = &pe
			}
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// HandleEvent starts event-triggered automations with debounce and rate
// limiting. Only enabled automations are considered.
func (e *Engine) HandleEvent(ctx context.Context, ev protocol.Event) {
	for _, p := range forbiddenEventPrefixes {
		if strings.HasPrefix(ev.Type, p) {
			return
		}
	}
	now := time.Now()
	e.mu.Lock()
	var toRun []string
	for name, c := range e.cache {
		if !c.enabled {
			continue
		}
		for _, t := range c.def.Triggers {
			if t.Type != "event" || !EventMatches(t.Event, ev.Type) {
				continue
			}
			deb := DefaultDebounce
			if t.Debounce != "" {
				deb, _ = time.ParseDuration(t.Debounce)
			}
			if now.Sub(e.lastEvent[name]) < deb {
				break
			}
			recent := e.eventRuns[name][:0]
			for _, ts := range e.eventRuns[name] {
				if now.Sub(ts) < time.Minute {
					recent = append(recent, ts)
				}
			}
			e.eventRuns[name] = recent
			if len(recent) >= MaxEventRuns {
				if e.Log != nil {
					e.Log.Warn("automation event rate limit reached", "automation", name, "event", ev.Type)
				}
				break
			}
			e.lastEvent[name] = now
			e.eventRuns[name] = append(e.eventRuns[name], now)
			toRun = append(toRun, name)
			break
		}
	}
	e.mu.Unlock()
	for _, name := range toRun {
		go func() {
			if _, err := e.Run(ctx, name, RunOptions{Trigger: "event:" + ev.Type}); err != nil && e.Log != nil {
				e.Log.Warn("event-triggered automation failed", "automation", name, "event", ev.Type, "err", err)
			}
		}()
	}
}

// ListenEvents subscribes to the bus until ctx ends.
func (e *Engine) ListenEvents(ctx context.Context) {
	if e.Bus == nil {
		return
	}
	sub := e.Bus.Subscribe(256)
	go func() {
		defer sub.Close()
		for {
			select {
			case <-ctx.Done():
				return
			case ev, ok := <-sub.C:
				if !ok {
					return
				}
				e.HandleEvent(ctx, ev)
			}
		}
	}()
}

// ScheduledRun adapts Run for the scheduler. Scheduled runs only happen
// while the automation is enabled.
func (e *Engine) ScheduledRun(ctx context.Context, name, trigger string) error {
	e.mu.Lock()
	c, ok := e.cache[name]
	e.mu.Unlock()
	if !ok || !c.enabled {
		return nil
	}
	_, err := e.Run(ctx, name, RunOptions{Trigger: trigger})
	return err
}

func queryNames(ctx context.Context, db *sql.DB, query string) ([]string, error) {
	rows, err := db.QueryContext(ctx, query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var names []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			return nil, err
		}
		names = append(names, n)
	}
	return names, rows.Err()
}
