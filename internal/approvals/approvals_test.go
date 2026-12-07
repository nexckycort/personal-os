package approvals

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/nexckycort/personal-os/internal/database"
	"github.com/nexckycort/personal-os/internal/protocol"
)

func newStore(t *testing.T) (*Store, *time.Time) {
	t.Helper()
	db, err := database.Open(context.Background(), filepath.Join(t.TempDir(), "a.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	now := time.Now()
	s := New(db.DB, time.Minute)
	s.now = func() time.Time { return now }
	return s, &now
}

func code(err error) string {
	if pe, ok := errors.AsType[*protocol.Error](err); ok {
		return pe.Code
	}
	return ""
}

func TestConsumeExactlyOnce(t *testing.T) {
	ctx := context.Background()
	s, _ := newStore(t)
	in := []byte(`{"pid":1}`)
	a, err := s.Create(ctx, Request{ActionID: "x.y", Input: in, RequestedBy: "cli:1", Risk: "dangerous"})
	if err != nil {
		t.Fatal(err)
	}
	if code(s.Consume(ctx, a.ID, "x.y", in, "cli:1")) != protocol.CodeApprovalRequired {
		t.Fatal("pending approval consumed")
	}
	if _, err := s.Resolve(ctx, a.ID, "cli:1", true); err != nil {
		t.Fatal(err)
	}
	if code(s.Consume(ctx, a.ID, "x.z", in, "cli:1")) != protocol.CodeApprovalInvalid {
		t.Fatal("other action accepted")
	}
	if code(s.Consume(ctx, a.ID, "x.y", []byte(`{"pid":2}`), "cli:1")) != protocol.CodeApprovalInvalid {
		t.Fatal("other input accepted")
	}
	if code(s.Consume(ctx, a.ID, "x.y", in, "mcp:2")) != protocol.CodeApprovalInvalid {
		t.Fatal("other requester accepted")
	}
	if err := s.Consume(ctx, a.ID, "x.y", in, "cli:1"); err != nil {
		t.Fatal(err)
	}
	if code(s.Consume(ctx, a.ID, "x.y", in, "cli:1")) != protocol.CodeApprovalInvalid {
		t.Fatal("replay accepted")
	}
}

func TestExpiry(t *testing.T) {
	ctx := context.Background()
	s, now := newStore(t)
	in := []byte(`{}`)
	a, _ := s.Create(ctx, Request{ActionID: "x.y", Input: in, RequestedBy: "cli:1"})
	b, _ := s.Create(ctx, Request{ActionID: "x.y", Input: in, RequestedBy: "cli:1"})
	if _, err := s.Resolve(ctx, b.ID, "cli:1", true); err != nil {
		t.Fatal(err)
	}
	*now = now.Add(2 * time.Minute)
	if _, err := s.Resolve(ctx, a.ID, "cli:1", true); code(err) != protocol.CodeConflict {
		t.Fatalf("expired approval resolved: %v", err)
	}
	got, _ := s.Get(ctx, a.ID)
	if got.Status != protocol.ApprovalExpired {
		t.Fatalf("status %s", got.Status)
	}
	if code(s.Consume(ctx, b.ID, "x.y", in, "cli:1")) != protocol.CodeApprovalInvalid {
		t.Fatal("expired approved approval consumed")
	}
	l, err := s.List(ctx, true, 10)
	if err != nil || len(l) != 0 {
		t.Fatalf("pending list after expiry: %v %v", l, err)
	}
}

func TestHashBindsAction(t *testing.T) {
	if HashInput("a.b", []byte("{}")) == HashInput("a.c", []byte("{}")) {
		t.Fatal("hash ignores action")
	}
}
