package audit

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/nexckycort/personal-os/internal/database"
	"github.com/nexckycort/personal-os/internal/protocol"
)

func TestListPaginatePrune(t *testing.T) {
	ctx := context.Background()
	db, err := database.Open(ctx, filepath.Join(t.TempDir(), "a.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	l := New(db.DB)
	old := time.Now().Add(-48 * time.Hour)
	for i := range 5 {
		e := protocol.AuditEntry{ActionID: "a.b", ClientID: "cli:1", Status: "completed"}
		if i == 0 {
			e.Time = old
		}
		if i == 4 {
			e.ActionID, e.Status = "c.d", "failed"
		}
		if err := l.Record(ctx, e); err != nil {
			t.Fatal(err)
		}
	}
	p1, _ := l.List(ctx, Query{Limit: 2})
	if len(p1.Entries) != 2 || p1.NextCursor == "" || p1.Entries[0].ActionID != "c.d" {
		t.Fatalf("%+v", p1)
	}
	p2, _ := l.List(ctx, Query{Limit: 10, Cursor: p1.NextCursor})
	if len(p2.Entries) != 3 || p2.NextCursor != "" {
		t.Fatalf("%+v", p2)
	}
	f, _ := l.List(ctx, Query{Status: "failed"})
	if len(f.Entries) != 1 {
		t.Fatal("filter")
	}
	if _, err := l.List(ctx, Query{Cursor: "x"}); err == nil {
		t.Fatal("bad cursor accepted")
	}
	n, _ := l.Prune(ctx, 24*time.Hour)
	if n != 1 {
		t.Fatalf("pruned %d", n)
	}
}
