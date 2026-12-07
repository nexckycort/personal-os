package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"sync"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/nexckycort/personal-os/internal/buildinfo"
	"github.com/nexckycort/personal-os/internal/protocol"
)

// Daemon is the subset of the daemon client used by the MCP server.
type Daemon interface {
	Actions(ctx context.Context, category string, onlyAllowed bool) (protocol.ActionList, error)
	Execute(ctx context.Context, id string, req protocol.ExecuteRequest) (protocol.ExecuteResponse, error)
}

// Server bridges MCP tool calls to the daemon.
type Server struct {
	d   Daemon
	log *slog.Logger
	srv *sdk.Server

	mu      sync.Mutex
	actions map[string]protocol.Action // tool name → action
	pending map[string]pendingCall     // approval ID → original call
}

type pendingCall struct {
	actionID string
	input    json.RawMessage
	created  time.Time
}

// New returns an MCP server backed by the daemon.
func New(d Daemon, log *slog.Logger) *Server {
	s := &Server{d: d, log: log, actions: map[string]protocol.Action{}, pending: map[string]pendingCall{}}
	s.srv = sdk.NewServer(&sdk.Implementation{Name: "personal-os", Title: "Personal OS", Version: buildinfo.Version}, &sdk.ServerOptions{
		Logger:       log,
		Capabilities: &sdk.ServerCapabilities{Tools: &sdk.ToolCapabilities{ListChanged: true}},
		Instructions: "Personal OS exposes capabilities of the local Linux machine as tools. " +
			"Each tool maps to a daemon action; permissions, approvals and auditing are enforced by the daemon. " +
			"Dangerous actions return an approval_id: a human must approve it before you call " + ExecuteApprovedTool + ". " +
			"Unavailable capabilities return CAPABILITY_UNAVAILABLE; do not retry them.",
	})
	return s
}

// SDK exposes the underlying server (tests use in-memory transports).
func (s *Server) SDK() *sdk.Server { return s.srv }

// Refresh synchronizes the tool set with the actions the daemon allows.
func (s *Server) Refresh(ctx context.Context) error {
	list, err := s.d.Actions(ctx, "", true)
	if err != nil {
		return err
	}
	plan := BuildPlan(list.Actions)
	s.mu.Lock()
	var removed []string
	for name := range s.actions {
		if _, ok := plan.Actions[name]; !ok {
			removed = append(removed, name)
		}
	}
	changed := len(removed) > 0 || len(plan.Actions) != len(s.actions)
	for name, a := range plan.Actions {
		old, ok := s.actions[name]
		if !ok || !sameAction(old, a) {
			changed = true
		}
	}
	hadApproved := s.hasApprovalToolLocked()
	s.actions = plan.Actions
	s.mu.Unlock()
	if !changed {
		return nil
	}
	if len(removed) > 0 {
		s.srv.RemoveTools(removed...)
	}
	hasApproved := false
	for _, t := range plan.Tools {
		if t.Name == ExecuteApprovedTool {
			hasApproved = true
			s.srv.AddTool(t, s.handleExecuteApproved)
			continue
		}
		s.srv.AddTool(t, s.handleAction(t.Name))
	}
	if hadApproved && !hasApproved {
		s.srv.RemoveTools(ExecuteApprovedTool)
	}
	s.log.Info("tools synchronized", "tools", len(plan.Tools), "excluded", len(plan.Excluded))
	return nil
}

func (s *Server) hasApprovalToolLocked() bool {
	for _, a := range s.actions {
		if NeedsApproval(a) {
			return true
		}
	}
	return false
}

func sameAction(a, b protocol.Action) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return bytes.Equal(x, y)
}

// Run serves MCP on t until the client disconnects or ctx is cancelled. The
// tool set is refreshed periodically so newly granted permissions or newly
// available capabilities appear without restarting.
func (s *Server) Run(ctx context.Context, t sdk.Transport, refreshEvery time.Duration) error {
	if err := s.Refresh(ctx); err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	if refreshEvery > 0 {
		go func() {
			tk := time.NewTicker(refreshEvery)
			defer tk.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-tk.C:
					rctx, rc := context.WithTimeout(ctx, 10*time.Second)
					if err := s.Refresh(rctx); err != nil {
						s.log.Warn("tool refresh failed", "err", err)
					}
					rc()
					s.expirePending()
				}
			}
		}()
	}
	return s.srv.Run(ctx, t)
}

func (s *Server) expirePending() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, p := range s.pending {
		if time.Since(p.created) > 24*time.Hour {
			delete(s.pending, id)
		}
	}
}

func (s *Server) action(tool string) (protocol.Action, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	a, ok := s.actions[tool]
	return a, ok
}

func callTimeout(a protocol.Action) time.Duration {
	d := time.Duration(a.TimeoutMS)*time.Millisecond + 5*time.Second
	if a.Mode == protocol.ModeTask || d <= 5*time.Second {
		d = 30 * time.Second // tasks return immediately with a task ID
	}
	return d
}

func (s *Server) handleAction(tool string) sdk.ToolHandler {
	return func(ctx context.Context, req *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
		a, ok := s.action(tool)
		if !ok {
			return errorResult(protocol.Errorf(protocol.CodeActionNotFound, "tool %s is no longer available", tool)), nil
		}
		input := req.Params.Arguments
		if len(bytes.TrimSpace(input)) == 0 || string(bytes.TrimSpace(input)) == "null" {
			input = json.RawMessage(`{}`)
		}
		ctx, cancel := context.WithTimeout(ctx, callTimeout(a))
		defer cancel()
		resp, err := s.d.Execute(ctx, a.ID, protocol.ExecuteRequest{Input: input})
		if err != nil {
			return errorResult(err), nil
		}
		if resp.Status == protocol.ExecApprovalRequired && resp.Approval != nil {
			s.mu.Lock()
			s.pending[resp.Approval.ID] = pendingCall{actionID: a.ID, input: input, created: time.Now()}
			s.mu.Unlock()
		}
		return mapResponse(resp, isObjectSchema(a.OutputSchema) && a.Mode != protocol.ModeTask), nil
	}
}

func (s *Server) handleExecuteApproved(ctx context.Context, req *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
	var in struct {
		ApprovalID string `json:"approval_id"`
	}
	dec := json.NewDecoder(bytes.NewReader(req.Params.Arguments))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil || in.ApprovalID == "" {
		return errorResult(protocol.Errorf(protocol.CodeInvalidInput, "approval_id is required")), nil
	}
	s.mu.Lock()
	p, ok := s.pending[in.ApprovalID]
	s.mu.Unlock()
	if !ok {
		return errorResult(protocol.Errorf(protocol.CodeApprovalInvalid, "approval %s was not requested in this MCP session", in.ApprovalID)), nil
	}
	timeout := 30 * time.Second
	if a, ok := s.action(ToolName(p.actionID)); ok {
		timeout = callTimeout(a)
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	resp, err := s.d.Execute(ctx, p.actionID, protocol.ExecuteRequest{Input: p.input, ApprovalID: in.ApprovalID})
	if err != nil {
		return errorResult(err), nil
	}
	if resp.Error == nil || resp.Error.Code != protocol.CodeApprovalRequired {
		// Approvals are single-use: forget it once it was consumed or refused.
		s.mu.Lock()
		delete(s.pending, in.ApprovalID)
		s.mu.Unlock()
	}
	return mapResponse(resp, true), nil
}

// mapResponse converts a daemon execution response into an MCP tool result.
func mapResponse(resp protocol.ExecuteResponse, structured bool) *sdk.CallToolResult {
	switch resp.Status {
	case protocol.ExecCompleted:
		out := resp.Output
		if len(out) == 0 {
			out = json.RawMessage(`null`)
		}
		r := &sdk.CallToolResult{Content: []sdk.Content{&sdk.TextContent{Text: string(out)}}}
		if structured && isJSONObject(out) {
			r.StructuredContent = out
		}
		return r
	case protocol.ExecAccepted:
		body := map[string]string{"status": "accepted", "execution_id": resp.ExecutionID, "task_id": resp.TaskID,
			"note": "The action runs as a background task; check it with `pc task status " + resp.TaskID + "`."}
		b, _ := json.Marshal(body)
		return &sdk.CallToolResult{Content: []sdk.Content{&sdk.TextContent{Text: string(b)}}}
	case protocol.ExecApprovalRequired:
		id := ""
		summary := ""
		if resp.Approval != nil {
			id, summary = resp.Approval.ID, resp.Approval.Summary
		}
		body := map[string]any{
			"status":       "approval_required",
			"approval_id":  id,
			"action_id":    resp.ActionID,
			"summary":      summary,
			"instructions": fmt.Sprintf("A human must approve this request (pc approvals approve %s, or the dashboard). Then call %s with approval_id %q. You cannot approve it yourself.", id, ExecuteApprovedTool, id),
		}
		if resp.Approval != nil {
			body["expires_at"] = resp.Approval.ExpiresAt
		}
		b, _ := json.MarshalIndent(body, "", "  ")
		return &sdk.CallToolResult{IsError: true, Content: []sdk.Content{&sdk.TextContent{Text: string(b)}}}
	default:
		e := resp.Error
		if e == nil {
			e = protocol.Errorf(protocol.CodeInternal, "action %s failed", resp.ActionID)
		}
		return errorResult(e)
	}
}

func isJSONObject(b []byte) bool {
	b = bytes.TrimSpace(b)
	return len(b) > 0 && b[0] == '{'
}

// errorResult renders an error as an MCP tool error so the model can see it.
func errorResult(err error) *sdk.CallToolResult {
	pe := protocol.AsError(err)
	if pe.Code == protocol.CodeInternal && isUnavailable(err) {
		pe = &protocol.Error{Code: "DAEMON_UNAVAILABLE", Message: "Personal OS daemon is not running; ask the user to run `pc daemon start`"}
	}
	b, _ := json.MarshalIndent(map[string]any{"error": pe}, "", "  ")
	return &sdk.CallToolResult{IsError: true, Content: []sdk.Content{&sdk.TextContent{Text: string(b)}}}
}
