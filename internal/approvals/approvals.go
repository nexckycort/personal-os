// Package approvals stores confirmation requests for dangerous actions.
//
// An approval is bound to the action ID, the SHA-256 of the canonical input,
// the requesting client, an execution ID and an expiry. It can be consumed
// exactly once, which prevents replay.
package approvals

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"time"

	"github.com/nexckycort/personal-os/internal/protocol"
)

// Store persists approvals.
type Store struct {
	db  *sql.DB
	ttl time.Duration
	now func() time.Time
}

// New returns a store.
func New(db *sql.DB, ttl time.Duration) *Store {
	return &Store{db: db, ttl: ttl, now: time.Now}
}

// HashInput returns the binding hash for an action invocation.
func HashInput(actionID string, canonicalInput []byte) string {
	h := sha256.New()
	h.Write([]byte(actionID))
	h.Write([]byte{0})
	h.Write(canonicalInput)
	return hex.EncodeToString(h.Sum(nil))
}

// NewID returns a random identifier with a prefix.
func NewID(prefix string) string {
	var b [12]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	return prefix + "_" + hex.EncodeToString(b[:])
}

// Request creates a pending approval.
type Request struct {
	ActionID      string
	Input         json.RawMessage // canonical
	RequestedBy   string
	RequesterKind string
	ExecutionID   string
	Risk          string
	Summary       string
}

// Create inserts a pending approval.
func (s *Store) Create(ctx context.Context, r Request) (protocol.Approval, error) {
	now := s.now().UTC()
	a := protocol.Approval{
		ID:          NewID("apr"),
		ActionID:    r.ActionID,
		InputHash:   HashInput(r.ActionID, r.Input),
		Input:       r.Input,
		RequestedBy: r.RequestedBy,
		ExecutionID: r.ExecutionID,
		Status:      protocol.ApprovalPending,
		CreatedAt:   now,
		ExpiresAt:   now.Add(s.ttl),
		Risk:        r.Risk,
		Summary:     r.Summary,
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO approvals(id, action_id, input_hash, input, requested_by, requester_kind, execution_id, status, risk, summary, created_at, expires_at)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?)`,
		a.ID, a.ActionID, a.InputHash, string(r.Input), a.RequestedBy, r.RequesterKind, a.ExecutionID, a.Status, a.Risk, a.Summary, a.CreatedAt.UnixMilli(), a.ExpiresAt.UnixMilli())
	return a, err
}

const cols = `id, action_id, input_hash, input, requested_by, execution_id, status, risk, summary, created_at, expires_at, resolved_by, resolved_at`

func scan(row interface{ Scan(...any) error }) (protocol.Approval, error) {
	var a protocol.Approval
	var input string
	var created, expires int64
	var resolvedAt sql.NullInt64
	if err := row.Scan(&a.ID, &a.ActionID, &a.InputHash, &input, &a.RequestedBy, &a.ExecutionID, &a.Status, &a.Risk, &a.Summary, &created, &expires, &a.ResolvedBy, &resolvedAt); err != nil {
		return a, err
	}
	a.Input = json.RawMessage(input)
	a.CreatedAt = time.UnixMilli(created).UTC()
	a.ExpiresAt = time.UnixMilli(expires).UTC()
	if resolvedAt.Valid {
		t := time.UnixMilli(resolvedAt.Int64).UTC()
		a.ResolvedAt = &t
	}
	return a, nil
}

// Get returns one approval, marking it expired if needed.
func (s *Store) Get(ctx context.Context, id string) (protocol.Approval, error) {
	a, err := scan(s.db.QueryRowContext(ctx, `SELECT `+cols+` FROM approvals WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return a, protocol.Errorf(protocol.CodeNotFound, "approval %s not found", id)
	}
	if err == nil && a.Status == protocol.ApprovalPending && s.now().After(a.ExpiresAt) {
		a.Status = protocol.ApprovalExpired
	}
	return a, err
}

// List returns approvals, pending first when pendingOnly is false.
func (s *Store) List(ctx context.Context, pendingOnly bool, limit int) ([]protocol.Approval, error) {
	if _, err := s.db.ExecContext(ctx, `UPDATE approvals SET status = ? WHERE status = ? AND expires_at < ?`, protocol.ApprovalExpired, protocol.ApprovalPending, s.now().UnixMilli()); err != nil {
		return nil, err
	}
	q := `SELECT ` + cols + ` FROM approvals`
	args := []any{}
	if pendingOnly {
		q += ` WHERE status = ?`
		args = append(args, protocol.ApprovalPending)
	}
	q += ` ORDER BY created_at DESC LIMIT ?`
	args = append(args, limit)
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []protocol.Approval{}
	for rows.Next() {
		a, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// Resolve approves or rejects a pending, unexpired approval.
func (s *Store) Resolve(ctx context.Context, id, approver string, approve bool) (protocol.Approval, error) {
	status := protocol.ApprovalRejected
	if approve {
		status = protocol.ApprovalApproved
	}
	now := s.now()
	res, err := s.db.ExecContext(ctx, `UPDATE approvals SET status = ?, resolved_by = ?, resolved_at = ? WHERE id = ? AND status = ? AND expires_at >= ?`,
		status, approver, now.UnixMilli(), id, protocol.ApprovalPending, now.UnixMilli())
	if err != nil {
		return protocol.Approval{}, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		a, gerr := s.Get(ctx, id)
		if gerr != nil {
			return a, gerr
		}
		return a, protocol.Errorf(protocol.CodeConflict, "approval %s is %s", id, a.Status)
	}
	return s.Get(ctx, id)
}

// Consume atomically marks an approved approval as used, verifying that it
// matches the exact action, input and requester.
func (s *Store) Consume(ctx context.Context, id, actionID string, canonicalInput []byte, requester string) error {
	hash := HashInput(actionID, canonicalInput)
	now := s.now()
	res, err := s.db.ExecContext(ctx, `UPDATE approvals SET status = ? WHERE id = ? AND status = ? AND action_id = ? AND input_hash = ? AND requested_by = ? AND expires_at >= ?`,
		protocol.ApprovalConsumed, id, protocol.ApprovalApproved, actionID, hash, requester, now.UnixMilli())
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 1 {
		return nil
	}
	a, gerr := s.Get(ctx, id)
	if gerr != nil {
		return protocol.Errorf(protocol.CodeApprovalInvalid, "approval %s not found", id)
	}
	switch {
	case a.Status == protocol.ApprovalRejected:
		return protocol.Errorf(protocol.CodeApprovalRejected, "approval %s was rejected", id)
	case a.Status == protocol.ApprovalPending:
		return protocol.Errorf(protocol.CodeApprovalRequired, "approval %s is still pending", id).WithDetail("approval_id", id)
	case a.ActionID != actionID || a.InputHash != hash:
		return protocol.Errorf(protocol.CodeApprovalInvalid, "approval %s does not match this action and input", id)
	case a.RequestedBy != requester:
		return protocol.Errorf(protocol.CodeApprovalInvalid, "approval %s belongs to another client", id)
	default:
		return protocol.Errorf(protocol.CodeApprovalInvalid, "approval %s is %s", id, a.Status)
	}
}
