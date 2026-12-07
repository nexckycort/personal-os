package scheduler

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/nexckycort/personal-os/internal/approvals"
)

// Job kinds.
const (
	KindAt    = "at"    // one-shot RFC 3339 time
	KindEvery = "every" // interval (Go duration, >= 1m)
	KindCron  = "cron"  // 5-field cron expression
)

// Missed-run policies, applied when a job is found overdue by more than the
// grace period (daemon stopped, machine suspended or powered off).
const (
	MissedSkip    = "skip"     // do not run; schedule the next occurrence
	MissedRunOnce = "run_once" // run once now, then schedule the next occurrence
)

// Grace is how late a run may be before it counts as missed.
const Grace = 2 * time.Minute

// Spec describes when a job runs.
type Spec struct {
	Kind     string `json:"kind" jsonschema:"at, every or cron"`
	Value    string `json:"value" jsonschema:"RFC 3339 time, Go duration (e.g. 30m) or cron expression"`
	Timezone string `json:"timezone,omitempty" jsonschema:"IANA timezone for cron (default local)"`
	Missed   string `json:"missed,omitempty" jsonschema:"skip (default) or run_once"`
}

// Validate checks a spec.
func (s Spec) Validate() error {
	if s.Missed != "" && s.Missed != MissedSkip && s.Missed != MissedRunOnce {
		return errors.New("missed policy must be skip or run_once")
	}
	if _, err := s.location(); err != nil {
		return err
	}
	switch s.Kind {
	case KindAt:
		if _, err := time.Parse(time.RFC3339, s.Value); err != nil {
			return fmt.Errorf("at: %w", err)
		}
	case KindEvery:
		d, err := time.ParseDuration(s.Value)
		if err != nil || d < time.Minute {
			return errors.New("every: must be a duration of at least 1m")
		}
	case KindCron:
		if _, err := ParseCron(s.Value); err != nil {
			return err
		}
	default:
		return errors.New("schedule kind must be at, every or cron")
	}
	return nil
}

func (s Spec) location() (*time.Location, error) {
	if s.Timezone == "" {
		return time.Local, nil
	}
	loc, err := time.LoadLocation(s.Timezone)
	if err != nil {
		return nil, fmt.Errorf("unknown timezone %q", s.Timezone)
	}
	return loc, nil
}

// Next returns the next run strictly after t (ok=false when none).
func (s Spec) Next(t time.Time) (time.Time, bool) {
	loc, err := s.location()
	if err != nil {
		return time.Time{}, false
	}
	switch s.Kind {
	case KindAt:
		at, err := time.Parse(time.RFC3339, s.Value)
		if err != nil || !at.After(t) {
			return time.Time{}, false
		}
		return at, true
	case KindEvery:
		d, err := time.ParseDuration(s.Value)
		if err != nil || d <= 0 {
			return time.Time{}, false
		}
		return t.Add(d), true
	case KindCron:
		c, err := ParseCron(s.Value)
		if err != nil {
			return time.Time{}, false
		}
		return c.Next(t, loc)
	}
	return time.Time{}, false
}

// Job is a persisted schedule bound to an automation.
type Job struct {
	ID         string     `json:"id"`
	Automation string     `json:"automation"`
	Spec       Spec       `json:"spec"`
	Enabled    bool       `json:"enabled"`
	LastRun    *time.Time `json:"last_run,omitempty"`
	NextRun    *time.Time `json:"next_run,omitempty"`
}

// RunFunc starts an automation run; it should return quickly or block until
// the run ends (the scheduler prevents overlapping runs of the same job).
type RunFunc func(ctx context.Context, automation, trigger string) error

// Scheduler persists and fires jobs.
type Scheduler struct {
	DB  *sql.DB
	Run RunFunc
	Log *slog.Logger
	Now func() time.Time

	mu      sync.Mutex
	running map[string]bool
	wake    chan struct{}
	wg      sync.WaitGroup
}

// New returns a scheduler.
func New(db *sql.DB, run RunFunc, log *slog.Logger) *Scheduler {
	return &Scheduler{DB: db, Run: run, Log: log, running: map[string]bool{}, wake: make(chan struct{}, 1)}
}

func (s *Scheduler) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *Scheduler) warn(msg string, args ...any) {
	if s.Log != nil {
		s.Log.Warn(msg, args...)
	}
}

// Replace atomically replaces the jobs of an automation.
func (s *Scheduler) Replace(ctx context.Context, automation string, specs []Spec, enabled bool) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback() //nolint:errcheck // no-op after a successful Commit
	if _, err := tx.ExecContext(ctx, `DELETE FROM scheduler_jobs WHERE automation = ?`, automation); err != nil {
		return err
	}
	now := s.now()
	for _, sp := range specs {
		if err := sp.Validate(); err != nil {
			return err
		}
		if sp.Missed == "" {
			sp.Missed = MissedSkip
		}
		var next sql.NullInt64
		if n, ok := sp.Next(now); ok {
			next = sql.NullInt64{Int64: n.UnixMilli(), Valid: true}
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO scheduler_jobs(id, automation, kind, value, timezone, missed_policy, enabled, next_run, created_at) VALUES(?,?,?,?,?,?,?,?,?)`,
			approvals.NewID("job"), automation, sp.Kind, sp.Value, sp.Timezone, sp.Missed, enabled, next, now.UnixMilli()); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.Wake()
	return nil
}

// SetEnabled enables or disables all jobs of an automation. Enabling
// recomputes next_run from now, so disabled periods are never replayed.
func (s *Scheduler) SetEnabled(ctx context.Context, automation string, enabled bool) error {
	jobs, err := s.Jobs(ctx, automation)
	if err != nil {
		return err
	}
	now := s.now()
	for _, j := range jobs {
		var next sql.NullInt64
		if n, ok := j.Spec.Next(now); ok {
			next = sql.NullInt64{Int64: n.UnixMilli(), Valid: true}
		}
		if _, err := s.DB.ExecContext(ctx, `UPDATE scheduler_jobs SET enabled = ?, next_run = ? WHERE id = ?`, enabled, next, j.ID); err != nil {
			return err
		}
	}
	s.Wake()
	return nil
}

// Jobs lists jobs (of one automation when name != "").
func (s *Scheduler) Jobs(ctx context.Context, automation string) ([]Job, error) {
	q := `SELECT id, automation, kind, value, timezone, missed_policy, enabled, last_run, next_run FROM scheduler_jobs`
	var args []any
	if automation != "" {
		q += ` WHERE automation = ?`
		args = append(args, automation)
	}
	q += ` ORDER BY automation, created_at`
	rows, err := s.DB.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Job{}
	for rows.Next() {
		var j Job
		var last, next sql.NullInt64
		if err := rows.Scan(&j.ID, &j.Automation, &j.Spec.Kind, &j.Spec.Value, &j.Spec.Timezone, &j.Spec.Missed, &j.Enabled, &last, &next); err != nil {
			return nil, err
		}
		if last.Valid {
			t := time.UnixMilli(last.Int64).UTC()
			j.LastRun = &t
		}
		if next.Valid {
			t := time.UnixMilli(next.Int64).UTC()
			j.NextRun = &t
		}
		out = append(out, j)
	}
	return out, rows.Err()
}

// Wake makes the loop re-evaluate jobs immediately.
func (s *Scheduler) Wake() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// Start runs the scheduling loop until ctx is cancelled.
func (s *Scheduler) Start(ctx context.Context) {
	s.wg.Go(func() {
		for {
			wait := s.Tick(ctx)
			select {
			case <-ctx.Done():
				return
			case <-s.wake:
			case <-time.After(wait):
			}
		}
	})
}

// Wait blocks until the loop and in-flight runs exit.
func (s *Scheduler) Wait() { s.wg.Wait() }

// Tick fires due jobs and returns how long to sleep until the next one
// (bounded to 1 minute so clock jumps and suspends are noticed).
func (s *Scheduler) Tick(ctx context.Context) time.Duration {
	now := s.now()
	jobs, err := s.Jobs(ctx, "")
	if err != nil {
		if s.Log != nil {
			s.Log.Warn("scheduler: list jobs", "err", err)
		}
		return time.Minute
	}
	sleep := time.Minute
	for _, j := range jobs {
		if !j.Enabled || j.NextRun == nil {
			continue
		}
		if j.NextRun.After(now) {
			if d := j.NextRun.Sub(now); d < sleep {
				sleep = d
			}
			continue
		}
		late := now.Sub(*j.NextRun)
		fire := late <= Grace || j.Spec.Missed == MissedRunOnce
		// Always compute the next occurrence from now: missed runs are never
		// replayed one by one.
		var next sql.NullInt64
		if n, ok := j.Spec.Next(now); ok {
			next = sql.NullInt64{Int64: n.UnixMilli(), Valid: true}
			if d := n.Sub(now); d < sleep {
				sleep = d
			}
		}
		enabled := j.Spec.Kind != KindAt // one-shot jobs disable themselves
		if fire {
			// Advance next_run before firing. If that write fails the job is
			// not fired: otherwise it would fire again on every tick.
			if _, err := s.DB.ExecContext(ctx, `UPDATE scheduler_jobs SET last_run = ?, next_run = ?, enabled = ? WHERE id = ?`, now.UnixMilli(), next, enabled, j.ID); err != nil {
				s.warn("scheduler: cannot record run; not firing", "job", j.ID, "automation", j.Automation, "err", err)
				continue
			}
			s.fire(ctx, j, late > Grace)
		} else {
			if _, err := s.DB.ExecContext(ctx, `UPDATE scheduler_jobs SET next_run = ?, enabled = ? WHERE id = ?`, next, enabled, j.ID); err != nil {
				s.warn("scheduler: cannot reschedule missed job", "job", j.ID, "automation", j.Automation, "err", err)
				continue
			}
			if s.Log != nil {
				s.Log.Info("scheduler: skipped missed run", "job", j.ID, "automation", j.Automation, "late", late.String())
			}
		}
	}
	if sleep < time.Second {
		sleep = time.Second
	}
	return sleep
}

func (s *Scheduler) fire(ctx context.Context, j Job, missed bool) {
	s.mu.Lock()
	if s.running[j.ID] {
		s.mu.Unlock()
		if s.Log != nil {
			s.Log.Warn("scheduler: previous run still active, skipping", "job", j.ID, "automation", j.Automation)
		}
		return
	}
	s.running[j.ID] = true
	s.mu.Unlock()
	trigger := "schedule"
	if missed {
		trigger = "schedule(missed)"
	}
	s.wg.Go(func() {
		defer func() {
			s.mu.Lock()
			delete(s.running, j.ID)
			s.mu.Unlock()
		}()
		if err := s.Run(ctx, j.Automation, trigger); err != nil && s.Log != nil {
			s.Log.Warn("scheduler: run failed", "job", j.ID, "automation", j.Automation, "err", err)
		}
	})
}
