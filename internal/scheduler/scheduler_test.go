package scheduler

import (
	"context"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/nexckycort/personal-os/internal/database"
)

func mustTime(s string) time.Time {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		panic(err)
	}
	return t
}

func TestCronNext(t *testing.T) {
	utc := time.UTC
	cases := []struct{ expr, from, want string }{
		{"*/15 * * * *", "2024-01-01T10:07:30Z", "2024-01-01T10:15:00Z"},
		{"0 9 * * mon-fri", "2024-01-06T10:00:00Z", "2024-01-08T09:00:00Z"}, // Sat -> Mon
		{"30 2 1 * *", "2024-01-31T00:00:00Z", "2024-02-01T02:30:00Z"},
		{"0 0 29 2 *", "2023-03-01T00:00:00Z", "2024-02-29T00:00:00Z"},
		{"0 12 * * 7", "2024-01-01T00:00:00Z", "2024-01-07T12:00:00Z"},   // 7 = Sunday
		{"0 0 13 * fri", "2024-01-01T00:00:00Z", "2024-01-05T00:00:00Z"}, // dom OR dow
		{"@hourly", "2024-01-01T10:59:00Z", "2024-01-01T11:00:00Z"},
		{"5,10-12/2 * * jan *", "2024-02-01T00:00:00Z", "2025-01-01T00:05:00Z"},
	}
	for _, c := range cases {
		cr, err := ParseCron(c.expr)
		if err != nil {
			t.Fatalf("%s: %v", c.expr, err)
		}
		got, ok := cr.Next(mustTime(c.from), utc)
		if !ok || !got.Equal(mustTime(c.want)) {
			t.Errorf("%s from %s = %s, want %s", c.expr, c.from, got, c.want)
		}
	}
	for _, bad := range []string{"", "* * * *", "60 * * * *", "* 24 * * *", "*/0 * * * *", "5-1 * * * *", "x * * * *"} {
		if _, err := ParseCron(bad); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}

func TestCronTimezone(t *testing.T) {
	bog, err := time.LoadLocation("America/Bogota")
	if err != nil {
		t.Skip("tzdata unavailable")
	}
	cr, _ := ParseCron("0 8 * * *")
	got, _ := cr.Next(mustTime("2024-01-01T12:00:00Z"), bog) // 07:00 in Bogota
	if !got.Equal(mustTime("2024-01-01T13:00:00Z")) {
		t.Fatalf("got %s", got.UTC())
	}
}

func newSched(t *testing.T) (*Scheduler, *[]string, *time.Time) {
	db, err := database.Open(context.Background(), filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	db.Exec(`INSERT INTO automations(name, definition, enabled, created_at, updated_at) VALUES('a','{}',1,0,0)`)
	var mu sync.Mutex
	runs := &[]string{}
	now := mustTime("2024-01-01T10:00:00Z")
	s := New(db.DB, func(_ context.Context, a, trig string) error {
		mu.Lock()
		*runs = append(*runs, a+":"+trig)
		mu.Unlock()
		return nil
	}, nil)
	s.Now = func() time.Time { return now }
	return s, runs, &now
}

func TestTickFiresAndSkipsMissed(t *testing.T) {
	ctx := context.Background()
	s, runs, now := newSched(t)
	if err := s.Replace(ctx, "a", []Spec{{Kind: KindEvery, Value: "10m"}}, true); err != nil {
		t.Fatal(err)
	}
	*now = now.Add(10 * time.Minute)
	s.Tick(ctx)
	s.Wait()
	if len(*runs) != 1 {
		t.Fatalf("runs=%v", *runs)
	}
	// Machine off for 3 hours: skip policy runs nothing and does not replay 18 runs.
	*now = now.Add(3 * time.Hour)
	s.Tick(ctx)
	s.Wait()
	if len(*runs) != 1 {
		t.Fatalf("missed run replayed: %v", *runs)
	}
	jobs, _ := s.Jobs(ctx, "a")
	if !jobs[0].NextRun.Equal(now.Add(10 * time.Minute)) {
		t.Fatalf("next=%v", jobs[0].NextRun)
	}
	// run_once policy fires exactly once.
	s.Replace(ctx, "a", []Spec{{Kind: KindEvery, Value: "10m", Missed: MissedRunOnce}}, true)
	*now = now.Add(5 * time.Hour)
	s.Tick(ctx)
	s.Wait()
	s.Tick(ctx)
	s.Wait()
	if len(*runs) != 2 || (*runs)[1] != "a:schedule(missed)" {
		t.Fatalf("runs=%v", *runs)
	}
}

func TestAtDisablesAndDisabledNotRun(t *testing.T) {
	ctx := context.Background()
	s, runs, now := newSched(t)
	s.Replace(ctx, "a", []Spec{{Kind: KindAt, Value: now.Add(time.Minute).Format(time.RFC3339)}}, true)
	*now = now.Add(time.Minute)
	s.Tick(ctx)
	s.Wait()
	*now = now.Add(time.Hour)
	s.Tick(ctx)
	s.Wait()
	if len(*runs) != 1 {
		t.Fatalf("runs=%v", *runs)
	}
	jobs, _ := s.Jobs(ctx, "a")
	if jobs[0].Enabled {
		t.Fatal("one-shot job still enabled")
	}
	s.Replace(ctx, "a", []Spec{{Kind: KindEvery, Value: "1m"}}, false)
	*now = now.Add(time.Minute)
	s.Tick(ctx)
	s.Wait()
	if len(*runs) != 1 {
		t.Fatal("disabled job ran")
	}
}

func TestNoOverlap(t *testing.T) {
	ctx := context.Background()
	s, _, now := newSched(t)
	block := make(chan struct{})
	n := 0
	var mu sync.Mutex
	s.Run = func(context.Context, string, string) error { mu.Lock(); n++; mu.Unlock(); <-block; return nil }
	s.Replace(ctx, "a", []Spec{{Kind: KindEvery, Value: "1m"}}, true)
	for range 3 {
		*now = now.Add(time.Minute)
		s.Tick(ctx)
	}
	close(block)
	s.Wait()
	if n != 1 {
		t.Fatalf("overlapping runs: %d", n)
	}
}

func TestSpecValidate(t *testing.T) {
	for _, bad := range []Spec{{Kind: "x"}, {Kind: KindEvery, Value: "5s"}, {Kind: KindAt, Value: "tomorrow"}, {Kind: KindCron, Value: "* * *"}, {Kind: KindCron, Value: "* * * * *", Timezone: "Mars/Base"}, {Kind: KindEvery, Value: "1h", Missed: "all"}} {
		if bad.Validate() == nil {
			t.Errorf("accepted %+v", bad)
		}
	}
}
