// Package protocol defines the versioned wire contract shared by the daemon
// and every client (CLI, dashboard server, MCP server).
//
// These Go types are the single source of truth: the OpenAPI document and the
// dashboard TypeScript types are generated from them (see `make generate`).
package protocol

import (
	"encoding/json"
	"time"
)

// Version is the protocol major version. Incompatible changes bump it.
const Version = 1

// Header names used on the internal API.
const (
	HeaderProtocol  = "X-PC-Protocol"
	HeaderRequestID = "X-Request-ID"
	// HeaderOnBehalfOf is only honoured when the peer process is the
	// dashboard server; it carries the authenticated web subject.
	HeaderOnBehalfOf = "X-PC-On-Behalf-Of"
	// HeaderRemote marks a dashboard request coming from a remote device.
	HeaderRemote = "X-PC-Remote"
)

// MaxRequestBytes bounds every request body accepted by the daemon.
const MaxRequestBytes = 1 << 20

// Health is returned by GET /v1/health.
type Health struct {
	Status    string    `json:"status"`
	Version   string    `json:"version"`
	Protocol  int       `json:"protocol"`
	PID       int       `json:"pid"`
	StartedAt time.Time `json:"started_at"`
	UptimeSec int64     `json:"uptime_seconds"`
}

// ClientInfo describes the authenticated caller as the daemon sees it.
type ClientInfo struct {
	ID          string `json:"id"`
	Kind        string `json:"kind"`
	PID         int    `json:"pid"`
	UID         int    `json:"uid"`
	Interactive bool   `json:"interactive"`
}

// Info is returned by GET /v1/info.
type Info struct {
	Version   string     `json:"version"`
	Commit    string     `json:"commit"`
	Protocol  int        `json:"protocol"`
	Socket    string     `json:"socket"`
	Database  string     `json:"database"`
	Config    string     `json:"config"`
	Actions   int        `json:"actions"`
	Client    ClientInfo `json:"client"`
	StartedAt time.Time  `json:"started_at"`
}

// AvailabilityStatus values for capabilities and actions.
const (
	Available          = "available"
	Unavailable        = "unavailable"
	Degraded           = "degraded"
	PermissionRequired = "permission_required"
)

// Availability describes whether a capability can currently be used.
type Availability struct {
	Status  string            `json:"status"`
	Reason  string            `json:"reason,omitempty"`
	Details map[string]string `json:"details,omitempty"`
}

// Capability is one entry of GET /v1/capabilities.
type Capability struct {
	ID           string       `json:"id"`
	Description  string       `json:"description"`
	Availability Availability `json:"availability"`
	Actions      []string     `json:"actions"`
}

// Capabilities is returned by GET /v1/capabilities.
type Capabilities struct {
	Environment  map[string]any `json:"environment"`
	Capabilities []Capability   `json:"capabilities"`
}

// Risk levels.
const (
	RiskRead      = "read"
	RiskWrite     = "write"
	RiskDangerous = "dangerous"
)

// Execution modes.
const (
	ModeSync = "sync"
	ModeTask = "task"
)

// Action describes a registered action (GET /v1/actions[/{id}]).
type Action struct {
	ID                   string          `json:"id"`
	Name                 string          `json:"name"`
	Description          string          `json:"description"`
	Category             string          `json:"category"`
	Capability           string          `json:"capability"`
	Risk                 string          `json:"risk"`
	Permissions          []string        `json:"permissions"`
	Privileged           bool            `json:"privileged"`
	TimeoutMS            int64           `json:"timeout_ms"`
	Dependencies         []string        `json:"dependencies,omitempty"`
	Platforms            []string        `json:"platforms"`
	RequiresConfirmation bool            `json:"requires_confirmation"`
	DryRun               bool            `json:"dry_run"`
	Idempotent           bool            `json:"idempotent"`
	Mode                 string          `json:"mode"`
	InputSchema          json.RawMessage `json:"input_schema"`
	OutputSchema         json.RawMessage `json:"output_schema"`
	Availability         Availability    `json:"availability"`
	Allowed              bool            `json:"allowed"`
}

// ActionList is returned by GET /v1/actions.
type ActionList struct {
	Actions []Action `json:"actions"`
}

// ExecuteRequest is the body of POST /v1/actions/{id}/execute.
type ExecuteRequest struct {
	Input      json.RawMessage `json:"input,omitempty"`
	DryRun     bool            `json:"dry_run,omitempty"`
	ApprovalID string          `json:"approval_id,omitempty"`
	// Background forces task mode for actions that support it.
	Background bool `json:"background,omitempty"`
}

// Execution statuses.
const (
	ExecCompleted        = "completed"
	ExecFailed           = "failed"
	ExecApprovalRequired = "approval_required"
	ExecAccepted         = "accepted" // running as a task
)

// ExecuteResponse is returned by POST /v1/actions/{id}/execute.
type ExecuteResponse struct {
	ExecutionID string          `json:"execution_id"`
	ActionID    string          `json:"action_id"`
	Status      string          `json:"status"`
	DryRun      bool            `json:"dry_run,omitempty"`
	Output      json.RawMessage `json:"output,omitempty"`
	TaskID      string          `json:"task_id,omitempty"`
	Approval    *Approval       `json:"approval,omitempty"`
	Error       *Error          `json:"error,omitempty"`
	DurationMS  int64           `json:"duration_ms"`
}

// Task statuses.
const (
	TaskPending            = "pending"
	TaskRunning            = "running"
	TaskWaitingForApproval = "waiting_for_approval"
	TaskCompleted          = "completed"
	TaskFailed             = "failed"
	TaskCancelled          = "cancelled"
	TaskInterrupted        = "interrupted"
)

// Task is a long-running action execution.
type Task struct {
	ID          string          `json:"id"`
	ActionID    string          `json:"action_id"`
	ExecutionID string          `json:"execution_id"`
	ClientID    string          `json:"client_id"`
	Status      string          `json:"status"`
	Progress    *float64        `json:"progress,omitempty"`
	Message     string          `json:"message,omitempty"`
	CreatedAt   time.Time       `json:"created_at"`
	StartedAt   *time.Time      `json:"started_at,omitempty"`
	FinishedAt  *time.Time      `json:"finished_at,omitempty"`
	Result      json.RawMessage `json:"result,omitempty"`
	Error       *Error          `json:"error,omitempty"`
}

// TaskList is returned by GET /v1/tasks.
type TaskList struct {
	Tasks      []Task `json:"tasks"`
	NextCursor string `json:"next_cursor,omitempty"`
}

// Approval statuses.
const (
	ApprovalPending  = "pending"
	ApprovalApproved = "approved"
	ApprovalRejected = "rejected"
	ApprovalExpired  = "expired"
	ApprovalConsumed = "consumed"
)

// Approval binds a confirmation to an exact action invocation.
type Approval struct {
	ID          string          `json:"id"`
	ActionID    string          `json:"action_id"`
	InputHash   string          `json:"input_hash"`
	Input       json.RawMessage `json:"input,omitempty"`
	RequestedBy string          `json:"requested_by"`
	ExecutionID string          `json:"execution_id"`
	Status      string          `json:"status"`
	CreatedAt   time.Time       `json:"created_at"`
	ExpiresAt   time.Time       `json:"expires_at"`
	ResolvedBy  string          `json:"resolved_by,omitempty"`
	ResolvedAt  *time.Time      `json:"resolved_at,omitempty"`
	Risk        string          `json:"risk"`
	Summary     string          `json:"summary"`
}

// ApprovalList is returned by GET /v1/approvals.
type ApprovalList struct {
	Approvals []Approval `json:"approvals"`
}

// AuditEntry is one row of the audit log.
type AuditEntry struct {
	ID          int64     `json:"id"`
	Time        time.Time `json:"time"`
	RequestID   string    `json:"request_id"`
	ExecutionID string    `json:"execution_id"`
	ClientID    string    `json:"client_id"`
	ClientKind  string    `json:"client_kind"`
	ActionID    string    `json:"action_id"`
	Risk        string    `json:"risk"`
	Status      string    `json:"status"`
	ErrorCode   string    `json:"error_code,omitempty"`
	DurationMS  int64     `json:"duration_ms"`
	DryRun      bool      `json:"dry_run"`
	InputHash   string    `json:"input_hash,omitempty"`
}

// AuditList is returned by GET /v1/audit.
type AuditList struct {
	Entries    []AuditEntry `json:"entries"`
	NextCursor string       `json:"next_cursor,omitempty"`
}

// Event is delivered over GET /v1/events (SSE).
type Event struct {
	ID   string          `json:"id"`
	Type string          `json:"type"`
	Time time.Time       `json:"time"`
	Data json.RawMessage `json:"data,omitempty"`
}

// Grant is a permission granted to a client kind.
type Grant struct {
	Subject    string    `json:"subject"`
	Permission string    `json:"permission"`
	Source     string    `json:"source"` // "default" or "granted"
	CreatedAt  time.Time `json:"created_at,omitzero"`
}

// PermissionList is returned by GET /v1/permissions.
type PermissionList struct {
	Known  []string `json:"known"`
	Grants []Grant  `json:"grants"`
}

// GrantRequest is the body of POST /v1/permissions/grants.
type GrantRequest struct {
	Subject    string `json:"subject"`
	Permission string `json:"permission"`
}
