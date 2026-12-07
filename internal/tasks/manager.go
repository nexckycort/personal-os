// Package tasks runs long-lived action executions independently of the
// client connection that started them, and persists their state.
//
// Tasks run under the daemon's lifetime context, not the request context, so
// a client disconnecting (dashboard closed, CLI interrupted) does not cancel
// them. They are cancelled only explicitly (`pc task cancel`) or on daemon
// shutdown, in which case they are recorded as "interrupted". Interrupted
// tasks are never retried automatically.
package tasks

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"strconv"
	"sync"
	"time"

	"github.com/nexckycort/personal-os/internal/approvals"
	"github.com/nexckycort/personal-os/internal/events"
	"github.com/nexckycort/personal-os/internal/protocol"
)

// Manager owns running tasks.
type Manager struct {
	db      *sql.DB
	bus     *events.Bus
	baseCtx context.Context
	mu      sync.Mutex
	running map[string]context.CancelCauseFunc
	wg      sync.WaitGroup
	// Log receives failures to persist task state. Defaults to slog.Default.
	Log *slog.Logger
}

var errUserCancel = errors.New("cancelled by client")

// New returns a manager. baseCtx is the daemon lifetime context.
func New(baseCtx context.Context, db *sql.DB, bus *events.Bus) *Manager {
	return &Manager{db: db, bus: bus, baseCtx: baseCtx, running: map[string]context.CancelCauseFunc{}, Log: slog.Default()}
}

// Reconcile marks tasks left unfinished by a previous daemon as interrupted.
func (m *Manager) Reconcile(ctx context.Context) (int64, error) {
	res, err := m.db.ExecContext(ctx, `UPDATE tasks SET status = ?, finished_at = ?, message = 'daemon restarted while task was active' WHERE status IN (?,?,?)`,
		protocol.TaskInterrupted, time.Now().UnixMilli(), protocol.TaskPending, protocol.TaskRunning, protocol.TaskWaitingForApproval)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// Spec describes a task to start.
type Spec struct {
	ActionID    string
	ExecutionID string
	ClientID    string
	Timeout     time.Duration
	Run         func(ctx context.Context, progress func(float64, string)) (any, error)
	// OnDone is called after the task finishes (for auditing).
	OnDone func(status string, err error, duration time.Duration)
}

// Start persists and launches a task, returning its ID.
func (m *Manager) Start(ctx context.Context, s Spec) (string, error) {
	id := approvals.NewID("task")
	now := time.Now()
	if _, err := m.db.ExecContext(ctx, `INSERT INTO tasks(id, action_id, execution_id, client_id, status, created_at) VALUES(?,?,?,?,?,?)`,
		id, s.ActionID, s.ExecutionID, s.ClientID, protocol.TaskPending, now.UnixMilli()); err != nil {
		return "", err
	}
	// Tasks deliberately do not inherit the request context: they must outlive
	// the client connection that started them (see package doc).
	tctx, cancel := context.WithCancelCause(m.baseCtx)
	if s.Timeout > 0 {
		var tcancel context.CancelFunc
		tctx, tcancel = context.WithTimeout(tctx, s.Timeout)
		prev := cancel
		cancel = func(cause error) { prev(cause); tcancel() }
	}
	m.mu.Lock()
	m.running[id] = cancel
	m.mu.Unlock()
	m.wg.Add(1)
	go m.run(tctx, id, s, cancel) //nolint:contextcheck // tasks run under the daemon lifetime context, not the request
	return id, nil
}

func (m *Manager) run(ctx context.Context, id string, s Spec, cancel context.CancelCauseFunc) {
	defer m.wg.Done()
	defer func() {
		m.mu.Lock()
		delete(m.running, id)
		m.mu.Unlock()
		cancel(nil)
	}()
	started := time.Now()
	bg := context.WithoutCancel(ctx)
	m.update(bg, id, "start", `UPDATE tasks SET status = ?, started_at = ? WHERE id = ?`, protocol.TaskRunning, started.UnixMilli(), id)
	m.bus.Publish("task.started", map[string]string{"task_id": id, "action_id": s.ActionID})

	var lastProgress time.Time
	progress := func(f float64, msg string) {
		if f < 0 {
			f = 0
		} else if f > 1 {
			f = 1
		}
		// Throttle DB writes; always publish the event.
		if time.Since(lastProgress) > 500*time.Millisecond || f == 1 {
			lastProgress = time.Now()
			m.update(bg, id, "progress", `UPDATE tasks SET progress = ?, message = ? WHERE id = ?`, f, msg, id)
		}
		m.bus.Publish("task.progress", map[string]any{"task_id": id, "progress": f, "message": msg})
	}

	result, err := safeRun(ctx, s.Run, progress)
	status := protocol.TaskCompleted
	var perr *protocol.Error
	switch {
	case err == nil:
	case errors.Is(context.Cause(ctx), errUserCancel):
		status = protocol.TaskCancelled
		perr = protocol.Errorf(protocol.CodeCancelled, "task cancelled")
	case m.baseCtx.Err() != nil:
		status = protocol.TaskInterrupted
		perr = protocol.Errorf(protocol.CodeCancelled, "daemon shutting down")
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		status = protocol.TaskFailed
		perr = protocol.Errorf(protocol.CodeTimeout, "task timed out")
	default:
		status = protocol.TaskFailed
		perr = protocol.AsError(err)
	}
	var resJSON, errJSON sql.NullString
	if err == nil && result != nil {
		if b, merr := json.Marshal(result); merr == nil {
			resJSON = sql.NullString{String: string(b), Valid: true}
		}
	}
	if perr != nil {
		b, _ := json.Marshal(perr)
		errJSON = sql.NullString{String: string(b), Valid: true}
	}
	m.update(bg, id, "finish", `UPDATE tasks SET status = ?, finished_at = ?, result = ?, error = ? WHERE id = ?`, status, time.Now().UnixMilli(), resJSON, errJSON, id)
	evt := "task." + status
	m.bus.Publish(evt, map[string]any{"task_id": id, "action_id": s.ActionID, "status": status})
	if s.OnDone != nil {
		var doneErr error
		if perr != nil {
			doneErr = perr
		}
		s.OnDone(status, doneErr, time.Since(started))
	}
}

// update persists task state. A failed write cannot be returned to anyone
// (the task runs detached), so it is logged loudly instead of being dropped:
// otherwise a task could stay "running" in the database forever.
func (m *Manager) update(ctx context.Context, id, stage, query string, args ...any) {
	if _, err := m.db.ExecContext(ctx, query, args...); err != nil {
		m.Log.ErrorContext(ctx, "task state write failed", "task_id", id, "stage", stage, "err", err)
	}
}

func safeRun(ctx context.Context, fn func(context.Context, func(float64, string)) (any, error), p func(float64, string)) (res any, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = protocol.Errorf(protocol.CodeInternal, "task panicked: %v", r)
		}
	}()
	return fn(ctx, p)
}

// Cancel requests cancellation of a running task.
func (m *Manager) Cancel(ctx context.Context, id string) error {
	m.mu.Lock()
	cancel, ok := m.running[id]
	m.mu.Unlock()
	if !ok {
		t, err := m.Get(ctx, id)
		if err != nil {
			return err
		}
		return protocol.Errorf(protocol.CodeConflict, "task %s is %s", id, t.Status)
	}
	cancel(errUserCancel)
	return nil
}

// Wait blocks until all running tasks finish (used on shutdown).
func (m *Manager) Wait(timeout time.Duration) bool {
	done := make(chan struct{})
	go func() { m.wg.Wait(); close(done) }()
	select {
	case <-done:
		return true
	case <-time.After(timeout):
		return false
	}
}

const cols = `id, action_id, execution_id, client_id, status, progress, message, created_at, started_at, finished_at, result, error`

func scan(row interface{ Scan(...any) error }) (protocol.Task, error) {
	var t protocol.Task
	var progress sql.NullFloat64
	var created int64
	var started, finished sql.NullInt64
	var result, errStr sql.NullString
	if err := row.Scan(&t.ID, &t.ActionID, &t.ExecutionID, &t.ClientID, &t.Status, &progress, &t.Message, &created, &started, &finished, &result, &errStr); err != nil {
		return t, err
	}
	t.CreatedAt = time.UnixMilli(created).UTC()
	if progress.Valid {
		t.Progress = &progress.Float64
	}
	if started.Valid {
		v := time.UnixMilli(started.Int64).UTC()
		t.StartedAt = &v
	}
	if finished.Valid {
		v := time.UnixMilli(finished.Int64).UTC()
		t.FinishedAt = &v
	}
	if result.Valid {
		t.Result = json.RawMessage(result.String)
	}
	if errStr.Valid {
		var pe protocol.Error
		if json.Unmarshal([]byte(errStr.String), &pe) == nil {
			t.Error = &pe
		}
	}
	return t, nil
}

// Get returns a task.
func (m *Manager) Get(ctx context.Context, id string) (protocol.Task, error) {
	t, err := scan(m.db.QueryRowContext(ctx, `SELECT `+cols+` FROM tasks WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return t, protocol.Errorf(protocol.CodeNotFound, "task %s not found", id)
	}
	return t, err
}

// List returns tasks newest first with cursor pagination (cursor = created_at
// millis of the last item).
func (m *Manager) List(ctx context.Context, status, cursor string, limit int) (protocol.TaskList, error) {
	if limit <= 0 || limit > 500 {
		limit = 50
	}
	q := `SELECT ` + cols + ` FROM tasks WHERE 1=1`
	var args []any
	if status != "" {
		q += ` AND status = ?`
		args = append(args, status)
	}
	if cursor != "" {
		c, err := strconv.ParseInt(cursor, 10, 64)
		if err != nil {
			return protocol.TaskList{}, protocol.Errorf(protocol.CodeInvalidRequest, "invalid cursor")
		}
		q += ` AND created_at < ?`
		args = append(args, c)
	}
	q += ` ORDER BY created_at DESC LIMIT ?`
	args = append(args, limit+1)
	rows, err := m.db.QueryContext(ctx, q, args...)
	if err != nil {
		return protocol.TaskList{}, err
	}
	defer rows.Close()
	out := protocol.TaskList{Tasks: []protocol.Task{}}
	for rows.Next() {
		t, err := scan(rows)
		if err != nil {
			return out, err
		}
		out.Tasks = append(out.Tasks, t)
	}
	if len(out.Tasks) > limit {
		out.Tasks = out.Tasks[:limit]
		out.NextCursor = strconv.FormatInt(out.Tasks[limit-1].CreatedAt.UnixMilli(), 10)
	}
	return out, rows.Err()
}
