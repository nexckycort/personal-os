package tasks

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/nexckycort/personal-os/internal/database"
	"github.com/nexckycort/personal-os/internal/events"
	"github.com/nexckycort/personal-os/internal/protocol"
)

func setup(t *testing.T) (*Manager, context.CancelFunc) {
	t.Helper()
	db, err := database.Open(context.Background(), filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	ctx, cancel := context.WithCancel(context.Background())
	return New(ctx, db.DB, events.New()), cancel
}

func waitStatus(t *testing.T, m *Manager, id, want string) protocol.Task {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		tk, err := m.Get(context.Background(), id)
		if err == nil && tk.Status == want {
			return tk
		}
		time.Sleep(10 * time.Millisecond)
	}
	tk, _ := m.Get(context.Background(), id)
	t.Fatalf("status %s, want %s", tk.Status, want)
	return tk
}

func TestCompleteFailCancelInterrupt(t *testing.T) {
	m, stop := setup(t)
	ctx := context.Background()
	ok, _ := m.Start(ctx, Spec{ActionID: "a.ok", Run: func(ctx context.Context, p func(float64, string)) (any, error) {
		p(1, "done")
		return map[string]int{"n": 1}, nil
	}})
	tk := waitStatus(t, m, ok, protocol.TaskCompleted)
	if string(tk.Result) != `{"n":1}` || tk.FinishedAt == nil {
		t.Fatalf("result %s", tk.Result)
	}
	bad, _ := m.Start(ctx, Spec{ActionID: "a.bad", Run: func(context.Context, func(float64, string)) (any, error) {
		return nil, errors.New("boom")
	}})
	if tk := waitStatus(t, m, bad, protocol.TaskFailed); tk.Error == nil {
		t.Fatal("error not stored")
	}
	panicky, _ := m.Start(ctx, Spec{ActionID: "a.panic", Run: func(context.Context, func(float64, string)) (any, error) { panic("x") }})
	waitStatus(t, m, panicky, protocol.TaskFailed)

	block := func(ctx context.Context, _ func(float64, string)) (any, error) { <-ctx.Done(); return nil, ctx.Err() }
	c, _ := m.Start(ctx, Spec{ActionID: "a.block", Run: block})
	waitStatus(t, m, c, protocol.TaskRunning)
	if err := m.Cancel(ctx, c); err != nil {
		t.Fatal(err)
	}
	waitStatus(t, m, c, protocol.TaskCancelled)
	if err := m.Cancel(ctx, c); err == nil {
		t.Fatal("cancelling a finished task should fail")
	}

	to, _ := m.Start(ctx, Spec{ActionID: "a.timeout", Timeout: 50 * time.Millisecond, Run: block})
	if tk := waitStatus(t, m, to, protocol.TaskFailed); tk.Error == nil || tk.Error.Code != protocol.CodeTimeout {
		t.Fatalf("timeout error: %+v", tk.Error)
	}

	i, _ := m.Start(ctx, Spec{ActionID: "a.block", Run: block})
	waitStatus(t, m, i, protocol.TaskRunning)
	stop() // daemon shutdown
	waitStatus(t, m, i, protocol.TaskInterrupted)
	if !m.Wait(time.Second) {
		t.Fatal("tasks still running")
	}
}

func TestReconcileMarksInterrupted(t *testing.T) {
	m, stop := setup(t)
	defer stop()
	ctx := context.Background()
	for _, st := range []string{protocol.TaskRunning, protocol.TaskPending, protocol.TaskCompleted} {
		if _, err := m.db.ExecContext(ctx, `INSERT INTO tasks(id, action_id, execution_id, client_id, status, created_at) VALUES(?,?,?,?,?,?)`,
			"t-"+st, "a.b", "e", "cli:1", st, time.Now().UnixMilli()); err != nil {
			t.Fatal(err)
		}
	}
	n, err := m.Reconcile(ctx)
	if err != nil || n != 2 {
		t.Fatalf("reconciled %d, %v", n, err)
	}
	if tk, _ := m.Get(ctx, "t-running"); tk.Status != protocol.TaskInterrupted {
		t.Fatalf("running → %s", tk.Status)
	}
	if tk, _ := m.Get(ctx, "t-completed"); tk.Status != protocol.TaskCompleted {
		t.Fatalf("completed → %s", tk.Status)
	}
	l, err := m.List(ctx, protocol.TaskInterrupted, "", 1)
	if err != nil || len(l.Tasks) != 1 || l.NextCursor == "" {
		t.Fatalf("pagination: %+v %v", l, err)
	}
}
