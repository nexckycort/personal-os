// Package permissions implements per-client-kind authorization.
//
// Each client kind has a default permission set. Additional permissions can be
// granted persistently (stored in SQLite) with `pc permissions grant`.
package permissions

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/nexckycort/personal-os/internal/protocol"
	"github.com/nexckycort/personal-os/internal/security"
)

// Known permissions. Actions must only use permissions from this list.
var Known = []string{
	"system.read",
	"processes.read", "processes.terminate",
	"audio.read", "audio.write",
	"media.read", "media.write",
	"network.read", "network.write",
	"bluetooth.read", "bluetooth.write",
	"display.read", "display.write",
	"desktop.windows.read", "desktop.windows.write", "desktop.screenshot", "desktop.input",
	"applications.read", "applications.launch", "applications.close",
	"notifications.send",
	"files.read", "files.write", "files.trash",
	"clipboard.read", "clipboard.write",
	"services.read", "services.write",
	"packages.read", "packages.install", "packages.remove", "packages.update",
	"storage.read",
	"containers.read", "containers.write",
	"workspace.read", "workspace.execute", "workspace.configure",
	"automation.read", "automation.execute", "automation.configure",
	"tasks.read", "tasks.cancel",
	"power.lock", "power.suspend", "power.reboot", "power.shutdown", "power.profile", "power.battery",
	"audit.read",
	"approvals.read", "approvals.resolve",
	"permissions.read", "permissions.write",
}

// baseRead is the safe, non-sensitive read set.
var baseRead = []string{
	"system.read", "processes.read", "audio.read", "media.read", "network.read",
	"bluetooth.read", "display.read", "desktop.windows.read", "applications.read",
	"services.read", "packages.read", "storage.read", "containers.read",
	"workspace.read", "automation.read", "tasks.read",
}

// Defaults returns the default permission set for a client kind.
//
//   - cli: the human at the terminal; every permission (dangerous actions still
//     need an approval).
//   - dashboard: local browser session; every permission except permission
//     management (approvals still apply).
//   - dashboard_remote: read-only by default.
//   - mcp: non-sensitive reads only. Writes must be granted explicitly.
//   - automation: nothing by default; automations carry explicit grants.
//   - unknown: system.read only.
func Defaults(kind string) []string {
	switch kind {
	case security.KindCLI, security.KindInternal:
		return slices.Clone(Known)
	case security.KindDashboard:
		out := make([]string, 0, len(Known))
		for _, p := range Known {
			if p != "permissions.write" {
				out = append(out, p)
			}
		}
		return out
	case security.KindDashboardRemote:
		return append(slices.Clone(baseRead), "approvals.read")
	case security.KindMCP:
		return slices.Clone(baseRead)
	case security.KindUnknown:
		return []string{"system.read"}
	default:
		return nil
	}
}

// Subjects that grants can target.
var Subjects = []string{security.KindCLI, security.KindDashboard, security.KindDashboardRemote, security.KindMCP, security.KindAutomation, security.KindUnknown}

// Engine evaluates permissions.
type Engine struct {
	db *sql.DB
}

// New returns an engine backed by db.
func New(db *sql.DB) *Engine { return &Engine{db: db} }

// IsKnown reports whether p is a known permission.
func IsKnown(p string) bool { return slices.Contains(Known, p) }

// Granted returns explicit grants for a subject.
func (e *Engine) Granted(ctx context.Context, subject string) ([]string, error) {
	rows, err := e.db.QueryContext(ctx, `SELECT permission FROM permission_grants WHERE subject = ?`, subject)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// Effective returns default + granted permissions for an identity.
func (e *Engine) Effective(ctx context.Context, id security.Identity) (map[string]bool, error) {
	set := map[string]bool{}
	for _, p := range Defaults(id.Kind) {
		set[p] = true
	}
	g, err := e.Granted(ctx, id.Kind)
	if err != nil {
		return nil, err
	}
	for _, p := range g {
		set[p] = true
	}
	return set, nil
}

// Check returns PERMISSION_DENIED unless every required permission is held.
func (e *Engine) Check(ctx context.Context, id security.Identity, required []string) error {
	eff, err := e.Effective(ctx, id)
	if err != nil {
		return err
	}
	var missing []string
	for _, p := range required {
		if !eff[p] {
			missing = append(missing, p)
		}
	}
	if len(missing) > 0 {
		return protocol.Errorf(protocol.CodePermissionDenied, "client kind %q lacks permission %s", id.Kind, strings.Join(missing, ", ")).
			WithDetail("missing", missing).WithDetail("client_kind", id.Kind)
	}
	return nil
}

// Grant persists a permission for a subject.
func (e *Engine) Grant(ctx context.Context, subject, perm string) error {
	if err := validate(subject, perm); err != nil {
		return err
	}
	_, err := e.db.ExecContext(ctx, `INSERT OR IGNORE INTO permission_grants(subject, permission, created_at) VALUES(?,?,?)`, subject, perm, time.Now().UnixMilli())
	return err
}

// Revoke removes a persisted grant. Defaults cannot be revoked.
func (e *Engine) Revoke(ctx context.Context, subject, perm string) error {
	if err := validate(subject, perm); err != nil {
		return err
	}
	res, err := e.db.ExecContext(ctx, `DELETE FROM permission_grants WHERE subject = ? AND permission = ?`, subject, perm)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return protocol.Errorf(protocol.CodeNotFound, "no explicit grant of %s to %s (defaults cannot be revoked)", perm, subject)
	}
	return nil
}

func validate(subject, perm string) error {
	if !slices.Contains(Subjects, subject) {
		return protocol.Errorf(protocol.CodeInvalidInput, "unknown subject %q (valid: %s)", subject, strings.Join(Subjects, ", "))
	}
	if !IsKnown(perm) {
		return protocol.Errorf(protocol.CodeInvalidInput, "unknown permission %q", perm)
	}
	return nil
}

// List returns all defaults and grants.
func (e *Engine) List(ctx context.Context) (protocol.PermissionList, error) {
	out := protocol.PermissionList{Known: slices.Clone(Known)}
	for _, s := range Subjects {
		for _, p := range Defaults(s) {
			out.Grants = append(out.Grants, protocol.Grant{Subject: s, Permission: p, Source: "default"})
		}
	}
	rows, err := e.db.QueryContext(ctx, `SELECT subject, permission, created_at FROM permission_grants`)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var g protocol.Grant
		var ms int64
		if err := rows.Scan(&g.Subject, &g.Permission, &ms); err != nil {
			return out, err
		}
		g.Source = "granted"
		g.CreatedAt = time.UnixMilli(ms).UTC()
		out.Grants = append(out.Grants, g)
	}
	sort.SliceStable(out.Grants, func(i, j int) bool {
		if out.Grants[i].Subject != out.Grants[j].Subject {
			return out.Grants[i].Subject < out.Grants[j].Subject
		}
		return out.Grants[i].Permission < out.Grants[j].Permission
	})
	return out, rows.Err()
}

// CanApprove reports whether an identity may resolve approvals requested by
// requesterKind. Only humans approve: the CLI at an interactive terminal or a
// dashboard session. Agents and automations never approve, and remote
// dashboards need the explicit approvals.resolve grant.
func (e *Engine) CanApprove(ctx context.Context, approver security.Identity, requesterID string) error {
	switch approver.Kind {
	case security.KindCLI:
		if !approver.Interactive {
			return protocol.Errorf(protocol.CodePermissionDenied, "approvals from the CLI require an interactive terminal")
		}
	case security.KindDashboard, security.KindDashboardRemote, security.KindInternal:
	default:
		return protocol.Errorf(protocol.CodePermissionDenied, "client kind %q cannot resolve approvals", approver.Kind)
	}
	// Human clients (interactive CLI, dashboard sessions) may confirm their own
	// requests: that is the confirmation step. Agents and automations can never
	// approve anything, so an agent cannot self-approve.
	_ = requesterID
	return e.Check(ctx, approver, []string{"approvals.resolve"})
}

// ValidateDefinitionPermissions panics if an action uses an unknown permission.
func ValidateDefinitionPermissions(actionID string, perms []string) {
	for _, p := range perms {
		if !IsKnown(p) {
			panic(fmt.Sprintf("action %s uses unknown permission %q", actionID, p))
		}
	}
}
