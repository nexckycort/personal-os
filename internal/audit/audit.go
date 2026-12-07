// Package audit records every action execution attempt.
//
// Inputs are never stored verbatim: only a SHA-256 binding hash, so that
// sensitive values (paths, clipboard contents, secrets) do not leak into the
// audit log.
package audit

import (
	"context"
	"database/sql"
	"strconv"
	"time"

	"github.com/nexckycort/personal-os/internal/protocol"
)

// Log writes and reads audit entries.
type Log struct{ db *sql.DB }

// New returns an audit log.
func New(db *sql.DB) *Log { return &Log{db: db} }

// Record appends an entry.
func (l *Log) Record(ctx context.Context, e protocol.AuditEntry) error {
	if e.Time.IsZero() {
		e.Time = time.Now()
	}
	_, err := l.db.ExecContext(ctx, `INSERT INTO audit_log(time, request_id, execution_id, client_id, client_kind, action_id, risk, status, error_code, duration_ms, dry_run, input_hash)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?)`,
		e.Time.UnixMilli(), e.RequestID, e.ExecutionID, e.ClientID, e.ClientKind, e.ActionID, e.Risk, e.Status, e.ErrorCode, e.DurationMS, e.DryRun, e.InputHash)
	return err
}

// Query filters for List.
type Query struct {
	ActionID string
	ClientID string
	Status   string
	Cursor   string // entries with id < cursor
	Limit    int
}

// List returns entries newest first.
func (l *Log) List(ctx context.Context, q Query) (protocol.AuditList, error) {
	if q.Limit <= 0 || q.Limit > 500 {
		q.Limit = 50
	}
	sqlq := `SELECT id, time, request_id, execution_id, client_id, client_kind, action_id, risk, status, error_code, duration_ms, dry_run, input_hash FROM audit_log WHERE 1=1`
	var args []any
	if q.ActionID != "" {
		sqlq += ` AND action_id = ?`
		args = append(args, q.ActionID)
	}
	if q.ClientID != "" {
		sqlq += ` AND client_id = ?`
		args = append(args, q.ClientID)
	}
	if q.Status != "" {
		sqlq += ` AND status = ?`
		args = append(args, q.Status)
	}
	if q.Cursor != "" {
		c, err := strconv.ParseInt(q.Cursor, 10, 64)
		if err != nil {
			return protocol.AuditList{}, protocol.Errorf(protocol.CodeInvalidRequest, "invalid cursor")
		}
		sqlq += ` AND id < ?`
		args = append(args, c)
	}
	sqlq += ` ORDER BY id DESC LIMIT ?`
	args = append(args, q.Limit+1)
	rows, err := l.db.QueryContext(ctx, sqlq, args...)
	if err != nil {
		return protocol.AuditList{}, err
	}
	defer rows.Close()
	out := protocol.AuditList{Entries: []protocol.AuditEntry{}}
	for rows.Next() {
		var e protocol.AuditEntry
		var ms int64
		if err := rows.Scan(&e.ID, &ms, &e.RequestID, &e.ExecutionID, &e.ClientID, &e.ClientKind, &e.ActionID, &e.Risk, &e.Status, &e.ErrorCode, &e.DurationMS, &e.DryRun, &e.InputHash); err != nil {
			return out, err
		}
		e.Time = time.UnixMilli(ms).UTC()
		out.Entries = append(out.Entries, e)
	}
	if len(out.Entries) > q.Limit {
		out.Entries = out.Entries[:q.Limit]
		out.NextCursor = strconv.FormatInt(out.Entries[q.Limit-1].ID, 10)
	}
	return out, rows.Err()
}

// Prune deletes entries older than retention.
func (l *Log) Prune(ctx context.Context, retention time.Duration) (int64, error) {
	res, err := l.db.ExecContext(ctx, `DELETE FROM audit_log WHERE time < ?`, time.Now().Add(-retention).UnixMilli())
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}
