package permissions

import (
	"context"
	"path/filepath"
	"slices"
	"testing"

	"github.com/nexckycort/personal-os/internal/database"
	"github.com/nexckycort/personal-os/internal/security"
)

func TestDefaults(t *testing.T) {
	mcp := Defaults(security.KindMCP)
	for _, p := range []string{"clipboard.read", "files.read", "desktop.screenshot", "audio.write", "approvals.resolve", "permissions.write"} {
		if slices.Contains(mcp, p) {
			t.Errorf("mcp has %s by default", p)
		}
	}
	if slices.Contains(Defaults(security.KindDashboard), "permissions.write") {
		t.Error("dashboard can change permissions")
	}
	if len(Defaults(security.KindAutomation)) != 0 {
		t.Error("automation has defaults")
	}
	if got := Defaults(security.KindUnknown); len(got) != 1 || got[0] != "system.read" {
		t.Errorf("unknown: %v", got)
	}
	for _, k := range Subjects {
		for _, p := range Defaults(k) {
			if !IsKnown(p) {
				t.Errorf("%s default %s unknown", k, p)
			}
		}
	}
}

func TestCanApprove(t *testing.T) {
	db, err := database.Open(context.Background(), filepath.Join(t.TempDir(), "p.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	e := New(db.DB)
	ctx := context.Background()
	cases := []struct {
		id security.Identity
		ok bool
	}{
		{security.Identity{Kind: security.KindCLI, Interactive: true}, true},
		{security.Identity{Kind: security.KindCLI}, false},
		{security.Identity{Kind: security.KindMCP, Interactive: true}, false},
		{security.Identity{Kind: security.KindAutomation}, false},
		{security.Identity{Kind: security.KindUnknown, Interactive: true}, false},
		{security.Identity{Kind: security.KindDashboard}, true},
		{security.Identity{Kind: security.KindDashboardRemote}, false}, // needs explicit grant
	}
	for _, c := range cases {
		if err := e.CanApprove(ctx, c.id, "x"); (err == nil) != c.ok {
			t.Errorf("%+v: err=%v", c.id, err)
		}
	}
	if err := e.Grant(ctx, security.KindDashboardRemote, "approvals.resolve"); err != nil {
		t.Fatal(err)
	}
	if err := e.CanApprove(ctx, security.Identity{Kind: security.KindDashboardRemote}, "x"); err != nil {
		t.Fatal(err)
	}
	if err := e.Revoke(ctx, security.KindMCP, "system.read"); err == nil {
		t.Fatal("revoking a default should fail")
	}
}
