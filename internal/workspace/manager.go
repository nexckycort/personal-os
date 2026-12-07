package workspace

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/nexckycort/personal-os/internal/events"
	"github.com/nexckycort/personal-os/internal/platform/linux"
	"github.com/nexckycort/personal-os/internal/protocol"
)

// Containers starts/stops engine containers for a workspace.
type Containers interface {
	Start(ctx context.Context, name string) error
	Stop(ctx context.Context, name string) error
}

// Manager owns workspace definitions and their runtime.
type Manager struct {
	DB         *sql.DB
	FS         linux.FS
	Runner     linux.Runner
	Systemd    Systemd
	Bus        *events.Bus
	Containers Containers // may be nil
	Log        *slog.Logger
	Now        func() time.Time

	mu   sync.Mutex
	busy map[string]bool // workspaces with a start/stop in progress
}

// Record is a stored workspace.
type Record struct {
	Definition    Definition `json:"definition"`
	CreatedAt     time.Time  `json:"created_at"`
	UpdatedAt     time.Time  `json:"updated_at"`
	LastState     string     `json:"last_state"`
	LastStartedAt *time.Time `json:"last_started_at,omitempty"`
}

func (m *Manager) now() time.Time {
	if m.Now != nil {
		return m.Now()
	}
	return time.Now()
}

// Save inserts or updates a definition.
func (m *Manager) Save(ctx context.Context, d Definition, create bool) error {
	if err := d.Validate(); err != nil {
		return protocol.Errorf(protocol.CodeInvalidInput, "%v", err)
	}
	b, _ := json.Marshal(d)
	now := m.now().UnixMilli()
	if create {
		_, err := m.DB.ExecContext(ctx, `INSERT INTO workspaces(name, definition, created_at, updated_at) VALUES(?,?,?,?)`, d.Name, string(b), now, now)
		if err != nil && isUnique(err) {
			return protocol.Errorf(protocol.CodeConflict, "workspace %s already exists", d.Name)
		}
		return err
	}
	res, err := m.DB.ExecContext(ctx, `UPDATE workspaces SET definition = ?, updated_at = ? WHERE name = ?`, string(b), now, d.Name)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return protocol.Errorf(protocol.CodeNotFound, "workspace %s not found", d.Name)
	}
	return nil
}

func isUnique(err error) bool {
	return err != nil && (strings.Contains(err.Error(), "UNIQUE") || strings.Contains(err.Error(), "constraint failed"))
}

// Get returns a stored workspace.
func (m *Manager) Get(ctx context.Context, name string) (Record, error) {
	var r Record
	var def string
	var created, updated int64
	var started sql.NullInt64
	err := m.DB.QueryRowContext(ctx, `SELECT definition, created_at, updated_at, last_state, last_started_at FROM workspaces WHERE name = ?`, name).
		Scan(&def, &created, &updated, &r.LastState, &started)
	if errors.Is(err, sql.ErrNoRows) {
		return r, protocol.Errorf(protocol.CodeNotFound, "workspace %s not found", name)
	}
	if err != nil {
		return r, err
	}
	if err := json.Unmarshal([]byte(def), &r.Definition); err != nil {
		return r, err
	}
	r.CreatedAt, r.UpdatedAt = time.UnixMilli(created).UTC(), time.UnixMilli(updated).UTC()
	if started.Valid {
		t := time.UnixMilli(started.Int64).UTC()
		r.LastStartedAt = &t
	}
	return r, nil
}

// List returns all workspaces.
func (m *Manager) List(ctx context.Context) ([]Record, error) {
	// Names are read first and the cursor closed before the per-row Get
	// queries, so a small connection pool never deadlocks.
	names, err := queryNames(ctx, m.DB, `SELECT name FROM workspaces ORDER BY name`)
	if err != nil {
		return nil, err
	}
	out := []Record{}
	for _, n := range names {
		r, err := m.Get(ctx, n)
		if err == nil {
			out = append(out, r)
		}
	}
	return out, nil
}

// Delete removes a stopped workspace.
func (m *Manager) Delete(ctx context.Context, name string) error {
	st, err := m.Status(ctx, name)
	if err != nil {
		return err
	}
	if st.State != "stopped" {
		return protocol.Errorf(protocol.CodeConflict, "workspace %s is %s; stop it first", name, st.State)
	}
	_, err = m.DB.ExecContext(ctx, `DELETE FROM workspaces WHERE name = ?`, name)
	return err
}

// ProcessStatus is the runtime view of one process.
type ProcessStatus struct {
	Name   string `json:"name"`
	Unit   string `json:"unit"`
	State  string `json:"state"`
	Sub    string `json:"sub_state"`
	PID    int    `json:"pid,omitempty"`
	Port   int    `json:"port,omitempty"`
	Health string `json:"health"`
	Result string `json:"result,omitempty"`
	Since  string `json:"since,omitempty"`
}

// Status is the runtime view of a workspace.
type Status struct {
	Name      string          `json:"name"`
	State     string          `json:"state" jsonschema:"running, partial, stopped or failed"`
	Processes []ProcessStatus `json:"processes"`
	URLs      []string        `json:"urls"`
}

func (m *Manager) units(d Definition) []string {
	u := make([]string, len(d.Processes))
	for i, p := range d.Processes {
		u[i] = UnitName(d.Name, p.Name)
	}
	return u
}

// Status queries systemd for the live state.
func (m *Manager) Status(ctx context.Context, name string) (Status, error) {
	r, err := m.Get(ctx, name)
	if err != nil {
		return Status{}, err
	}
	d := r.Definition
	st := Status{Name: name, Processes: []ProcessStatus{}, URLs: d.URLs}
	if st.URLs == nil {
		st.URLs = []string{}
	}
	for _, a := range d.Applications {
		if a.URL != "" {
			st.URLs = append(st.URLs, a.URL)
		}
	}
	states, err := m.Systemd.States(ctx, m.units(d))
	if err != nil {
		return st, err
	}
	running, failed := 0, 0
	for i, p := range d.Processes {
		u := states[i]
		ps := ProcessStatus{Name: p.Name, Unit: u.Unit, State: u.ActiveState, Sub: u.SubState, PID: u.MainPID, Port: p.Port, Result: u.Result, Since: u.Since, Health: "n/a"}
		if u.Running() {
			running++
			ps.Health = healthStatus(ctx, p)
		} else if u.ActiveState == "failed" {
			failed++
		}
		st.Processes = append(st.Processes, ps)
	}
	switch {
	case len(d.Processes) == 0:
		st.State = r.LastState
	case running == len(d.Processes):
		st.State = "running"
	case failed > 0:
		st.State = "failed"
	case running > 0:
		st.State = "partial"
	default:
		st.State = "stopped"
	}
	return st, nil
}

func (m *Manager) lock(name string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.busy == nil {
		m.busy = map[string]bool{}
	}
	if m.busy[name] {
		return protocol.Errorf(protocol.CodeConflict, "workspace %s has an operation in progress", name)
	}
	m.busy[name] = true
	return nil
}

func (m *Manager) unlock(name string) {
	m.mu.Lock()
	delete(m.busy, name)
	m.mu.Unlock()
}

// StartOptions tune Start.
type StartOptions struct {
	OpenURLs bool
	Progress func(float64, string)
}

// StartResult summarizes a start.
type StartResult struct {
	Name    string   `json:"name"`
	Started []string `json:"started"`
	Skipped []string `json:"skipped" jsonschema:"processes already running"`
	Opened  []string `json:"opened,omitempty"`
	Status  Status   `json:"status"`
}

func progress(o StartOptions, f float64, msg string) {
	if o.Progress != nil {
		o.Progress(f, msg)
	}
}

// Start starts containers then processes in dependency order, waiting for
// each process's readiness before starting its dependents.
func (m *Manager) Start(ctx context.Context, name string, o StartOptions) (StartResult, error) {
	if err := m.lock(name); err != nil {
		return StartResult{}, err
	}
	defer m.unlock(name)
	r, err := m.Get(ctx, name)
	if err != nil {
		return StartResult{}, err
	}
	d := r.Definition
	order, err := d.Order()
	if err != nil {
		return StartResult{}, protocol.Errorf(protocol.CodeInvalidInput, "%v", err)
	}
	res := StartResult{Name: name, Started: []string{}, Skipped: []string{}}
	states, err := m.Systemd.States(ctx, m.units(d))
	if err != nil {
		return res, err
	}
	runningUnit := map[string]bool{}
	for _, s := range states {
		runningUnit[s.Unit] = s.Running()
	}
	// Port conflicts: a declared port already listening while our unit is not
	// running belongs to something else.
	listening := ListeningPorts(m.FS)
	var conflicts []string
	for _, p := range order {
		if p.Port > 0 && listening[p.Port] && !runningUnit[UnitName(name, p.Name)] {
			conflicts = append(conflicts, fmt.Sprintf("%s:%d", p.Name, p.Port))
		}
	}
	if len(conflicts) > 0 {
		return res, protocol.Errorf(protocol.CodeConflict, "ports already in use by other processes: %v", conflicts).WithDetail("conflicts", conflicts)
	}
	// Resolve executables up front so nothing starts if one is missing.
	exes := map[string][2]string{}
	for _, p := range order {
		exe, path, err := ResolveExecutable(p, d.Env)
		if err != nil {
			return res, err
		}
		exes[p.Name] = [2]string{exe, path}
	}
	total := float64(len(order) + len(d.Containers) + 1)
	step := 0.0
	if m.Containers != nil {
		for _, c := range d.Containers {
			progress(o, step/total, "starting container "+c)
			if err := m.Containers.Start(ctx, c); err != nil {
				return res, fmt.Errorf("container %s: %w", c, err)
			}
			step++
		}
	} else if len(d.Containers) > 0 {
		return res, protocol.ErrUnavailable("workspace declares containers but no container engine is available", "containers capability unavailable")
	}
	for _, p := range order {
		unit := UnitName(name, p.Name)
		if runningUnit[unit] {
			res.Skipped = append(res.Skipped, p.Name)
			step++
			continue
		}
		progress(o, step/total, "starting "+p.Name)
		args := RunArgs(d, p, exes[p.Name][0], exes[p.Name][1])
		if err := m.Systemd.Start(ctx, args, unit); err != nil {
			return res, fmt.Errorf("start %s: %w", p.Name, err)
		}
		res.Started = append(res.Started, p.Name)
		if err := m.waitReady(ctx, d, p); err != nil {
			return res, err
		}
		step++
	}
	if o.OpenURLs {
		for _, a := range d.Applications {
			if a.URL == "" {
				continue
			}
			if _, err := m.Runner.Run(ctx, linux.Command{Name: "xdg-open", Args: []string{a.URL}, Timeout: 10 * time.Second}); err == nil {
				res.Opened = append(res.Opened, a.URL)
			}
		}
	}
	now := m.now().UnixMilli()
	m.recordState(ctx, name, `UPDATE workspaces SET last_state = 'running', last_started_at = ? WHERE name = ?`, now, name)
	if m.Bus != nil {
		m.Bus.Publish("workspace.started", map[string]any{"name": name, "started": res.Started})
	}
	progress(o, 1, "started")
	res.Status, _ = m.Status(ctx, name)
	return res, nil
}

// waitReady waits for the unit to be active and its health check to pass.
func (m *Manager) waitReady(ctx context.Context, d Definition, p Process) error {
	deadline := time.Now().Add(healthTimeout(p))
	unit := UnitName(d.Name, p.Name)
	for {
		st, err := m.Systemd.States(ctx, []string{unit})
		if err != nil {
			return err
		}
		// systemd-run returns once the unit started, so an inactive unit
		// here means the process already exited.
		if len(st) == 1 && (st[0].ActiveState == "failed" || st[0].ActiveState == "inactive") {
			return protocol.Errorf(protocol.CodeExternalFailure, "process %s exited during start (result %s); see pc ws logs %s", p.Name, st[0].Result, d.Name)
		}
		if len(st) == 1 && st[0].Running() && checkHealth(ctx, p) == nil {
			return nil
		}
		if time.Now().After(deadline) {
			return protocol.Errorf(protocol.CodeTimeout, "process %s did not become ready within %s", p.Name, healthTimeout(p))
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(300 * time.Millisecond):
		}
	}
}

// StopResult summarizes a stop.
type StopResult struct {
	Name    string   `json:"name"`
	Stopped []string `json:"stopped"`
}

// Stop stops processes in reverse dependency order, then containers.
func (m *Manager) Stop(ctx context.Context, name string) (StopResult, error) {
	if err := m.lock(name); err != nil {
		return StopResult{}, err
	}
	defer m.unlock(name)
	r, err := m.Get(ctx, name)
	if err != nil {
		return StopResult{}, err
	}
	d := r.Definition
	order, err := d.Order()
	if err != nil {
		return StopResult{}, err
	}
	res := StopResult{Name: name, Stopped: []string{}}
	states, err := m.Systemd.States(ctx, m.units(d))
	if err != nil {
		return res, err
	}
	active := map[string]bool{}
	for _, s := range states {
		active[s.Unit] = s.Running() || s.ActiveState == "deactivating"
	}
	var errs []error
	for _, o := range slices.Backward(order) {
		unit := UnitName(name, o.Name)
		if !active[unit] {
			continue
		}
		if err := m.Systemd.Stop(ctx, unit); err != nil {
			errs = append(errs, err)
			continue
		}
		res.Stopped = append(res.Stopped, o.Name)
	}
	if m.Containers != nil {
		for _, v := range slices.Backward(d.Containers) {
			if err := m.Containers.Stop(ctx, v); err != nil {
				errs = append(errs, err)
			}
		}
	}
	m.recordState(ctx, name, `UPDATE workspaces SET last_state = 'stopped', last_stopped_at = ? WHERE name = ?`, m.now().UnixMilli(), name)
	if m.Bus != nil {
		m.Bus.Publish("workspace.stopped", map[string]any{"name": name, "stopped": res.Stopped})
	}
	return res, errors.Join(errs...)
}

// recordState persists informational state (live state always comes from
// systemd), so a failed write is logged rather than failing the operation.
func (m *Manager) recordState(ctx context.Context, name, query string, args ...any) {
	if _, err := m.DB.ExecContext(ctx, query, args...); err != nil {
		m.warn("workspace state write failed", "workspace", name, "err", err)
	}
}

func (m *Manager) warn(msg string, args ...any) {
	if m.Log != nil {
		m.Log.Warn(msg, args...)
	}
}

// Reconcile refreshes last_state from systemd after a daemon restart. Units
// keep running independently of the daemon, so nothing is restarted.
func (m *Manager) Reconcile(ctx context.Context) {
	list, err := m.List(ctx)
	if err != nil {
		m.warn("workspace reconcile: list failed", "err", err)
		return
	}
	for _, r := range list {
		st, err := m.Status(ctx, r.Definition.Name)
		if err != nil {
			continue
		}
		if st.State != r.LastState {
			m.recordState(ctx, r.Definition.Name, `UPDATE workspaces SET last_state = ? WHERE name = ?`, st.State, r.Definition.Name)
			if m.Log != nil {
				m.Log.Info("workspace reconciled", "workspace", r.Definition.Name, "recorded", r.LastState, "actual", st.State)
			}
		}
	}
}

// Logs returns journald lines of the workspace's units.
func (m *Manager) Logs(ctx context.Context, name, process string, lines int, after string) ([]LogLine, string, error) {
	r, err := m.Get(ctx, name)
	if err != nil {
		return nil, "", err
	}
	units := m.units(r.Definition)
	if process != "" {
		units = nil
		for _, p := range r.Definition.Processes {
			if p.Name == process {
				units = []string{UnitName(name, p.Name)}
			}
		}
		if units == nil {
			return nil, "", protocol.Errorf(protocol.CodeNotFound, "workspace %s has no process %s", name, process)
		}
	}
	if len(units) == 0 {
		return []LogLine{}, "", nil
	}
	return m.Systemd.Logs(ctx, units, lines, after)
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
