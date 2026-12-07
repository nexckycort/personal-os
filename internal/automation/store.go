package automation

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/nexckycort/personal-os/internal/protocol"
	"github.com/nexckycort/personal-os/internal/scheduler"
)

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
