package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/nexckycort/personal-os/internal/buildinfo"
	"github.com/nexckycort/personal-os/internal/protocol"
)

// SupportedVersions are the MCP protocol revisions this server speaks,
// newest first. The first entry is offered when the client asks for an
// unknown revision.
var SupportedVersions = []string{"2025-11-25", "2025-06-18", "2025-03-26", "2024-11-05"}

// maxInFlight bounds concurrently executing requests per connection.
const maxInFlight = 16

const instructions = "Personal OS exposes capabilities of the local Linux machine as tools. " +
	"Each tool maps to a daemon action; permissions, approvals and auditing are enforced by the daemon. " +
	"Dangerous actions return an approval_id: a human must approve it before you call " + ExecuteApprovedTool + ". " +
	"Unavailable capabilities return CAPABILITY_UNAVAILABLE; do not retry them."

// Daemon is the subset of the daemon client used by the MCP server.
type Daemon interface {
	Actions(ctx context.Context, category string, onlyAllowed bool) (protocol.ActionList, error)
	Execute(ctx context.Context, id string, req protocol.ExecuteRequest) (protocol.ExecuteResponse, error)
}

// Server bridges MCP tool calls (JSON-RPC 2.0 over stdio) to the daemon.
type Server struct {
	d   Daemon
	log *slog.Logger

	mu       sync.Mutex
	actions  map[string]protocol.Action // tool name → action
	tools    []*Tool
	pending  map[string]pendingCall        // approval ID → original call
	inflight map[string]context.CancelFunc // request id → cancel

	wmu         sync.Mutex
	out         io.Writer // nil until Serve starts
	initialized atomic.Bool
}

type pendingCall struct {
	actionID string
	input    json.RawMessage
	created  time.Time
}

// New returns an MCP server backed by the daemon.
func New(d Daemon, log *slog.Logger) *Server {
	return &Server{d: d, log: log, actions: map[string]protocol.Action{}, pending: map[string]pendingCall{}, inflight: map[string]context.CancelFunc{}}
}

// Tools returns the current tool set.
func (s *Server) Tools() []*Tool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.tools)
}

// Refresh synchronizes the tool set with the actions the daemon allows and
// notifies an initialized client (notifications/tools/list_changed) when the
// set changed.
func (s *Server) Refresh(ctx context.Context) error {
	list, err := s.d.Actions(ctx, "", true)
	if err != nil {
		return err
	}
	plan := BuildPlan(list.Actions)
	s.mu.Lock()
	changed := len(plan.Actions) != len(s.actions) || len(plan.Tools) != len(s.tools)
	for name, a := range plan.Actions {
		if old, ok := s.actions[name]; !ok || !sameAction(old, a) {
			changed = true
		}
	}
	s.actions, s.tools = plan.Actions, plan.Tools
	s.mu.Unlock()
	if !changed {
		return nil
	}
	s.log.Info("tools synchronized", "tools", len(plan.Tools), "excluded", len(plan.Excluded))
	if s.initialized.Load() {
		s.notify("notifications/tools/list_changed", nil)
	}
	return nil
}

func sameAction(a, b protocol.Action) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return bytes.Equal(x, y)
}

// Serve speaks MCP over r/w (newline-delimited JSON-RPC) until r reaches EOF
// or ctx is cancelled. The tool set is refreshed every refreshEvery so newly
// granted permissions or newly available capabilities appear without
// restarting (0 disables periodic refresh).
func (s *Server) Serve(ctx context.Context, r io.Reader, w io.Writer, refreshEvery time.Duration) error {
	if err := s.Refresh(ctx); err != nil {
		return err
	}
	s.wmu.Lock()
	s.out = w
	s.wmu.Unlock()

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	if refreshEvery > 0 {
		go s.refreshLoop(ctx, refreshEvery)
	}

	type inLine struct {
		data    []byte
		tooLong bool
	}
	lines := make(chan inLine)
	readErr := make(chan error, 1)
	go func() {
		br := bufio.NewReaderSize(r, 64<<10)
		for {
			data, tooLong, err := readLine(br, maxMessageBytes)
			if len(bytes.TrimSpace(data)) > 0 || tooLong {
				select {
				case lines <- inLine{data: data, tooLong: tooLong}:
				case <-ctx.Done():
					return
				}
			}
			if err != nil {
				readErr <- err
				return
			}
		}
	}()

	sem := make(chan struct{}, maxInFlight)
	var wg sync.WaitGroup
	defer wg.Wait()
	defer cancel()
	for {
		select {
		case <-ctx.Done():
			return nil
		case err := <-readErr:
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		case line := <-lines:
			if line.tooLong {
				s.respondError(nil, newRPCError(codeParseError, "message exceeds %d bytes", maxMessageBytes))
				continue
			}
			m, perr := decodeMessage(line.data)
			if perr != nil {
				var id json.RawMessage
				if m != nil && validID(m.ID) {
					id = m.ID
				}
				s.respondError(id, perr)
				continue
			}
			if m == nil {
				continue
			}
			switch {
			case m.isNotification():
				s.handleNotification(m)
			case m.isRequest():
				select {
				case sem <- struct{}{}:
				case <-ctx.Done():
					return nil
				}
				rctx, rcancel := context.WithCancel(ctx)
				key := idKey(m.ID)
				s.mu.Lock()
				s.inflight[key] = rcancel
				s.mu.Unlock()
				wg.Go(func() {
					defer func() {
						s.mu.Lock()
						delete(s.inflight, key)
						s.mu.Unlock()
						rcancel()
						<-sem
					}()
					s.handleRequest(rctx, m)
				})
			default:
				// Responses from the client: this server sends no requests.
			}
		}
	}
}

// readLine reads one '\n'-terminated line of at most limit bytes. A longer
// line is discarded and reported with tooLong=true.
func readLine(br *bufio.Reader, limit int) (line []byte, tooLong bool, err error) {
	var buf []byte
	for {
		frag, err := br.ReadSlice('\n')
		if len(buf)+len(frag) > limit {
			tooLong = true
		} else {
			buf = append(buf, frag...)
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		if tooLong {
			return nil, true, err
		}
		return buf, false, err
	}
}

func (s *Server) refreshLoop(ctx context.Context, every time.Duration) {
	tk := time.NewTicker(every)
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
}

func (s *Server) handleNotification(m *message) {
	switch m.Method {
	case "notifications/initialized":
		s.initialized.Store(true)
	case "notifications/cancelled":
		var p struct {
			RequestID json.RawMessage `json:"requestId"`
			Reason    string          `json:"reason"`
		}
		if decodeParams(m.Params, &p) != nil || len(p.RequestID) == 0 {
			return
		}
		s.mu.Lock()
		cancel := s.inflight[idKey(p.RequestID)]
		s.mu.Unlock()
		if cancel != nil {
			s.log.Info("request cancelled by client", "id", string(p.RequestID), "reason", p.Reason)
			cancel()
		}
	}
}

type initializeParams struct {
	ProtocolVersion string          `json:"protocolVersion"`
	Capabilities    json.RawMessage `json:"capabilities"`
	ClientInfo      struct {
		Name    string `json:"name"`
		Version string `json:"version"`
	} `json:"clientInfo"`
}

type initializeResult struct {
	ProtocolVersion string         `json:"protocolVersion"`
	Capabilities    map[string]any `json:"capabilities"`
	ServerInfo      map[string]any `json:"serverInfo"`
	Instructions    string         `json:"instructions,omitempty"`
}

// NegotiateVersion returns the client's revision when supported, else ours.
func NegotiateVersion(requested string) string {
	if slices.Contains(SupportedVersions, requested) {
		return requested
	}
	return SupportedVersions[0]
}

func (s *Server) handleRequest(ctx context.Context, m *message) {
	var (
		result any
		rerr   *rpcError
	)
	switch m.Method {
	case "initialize":
		var p initializeParams
		if rerr = decodeParams(m.Params, &p); rerr != nil {
			break
		}
		s.log.Info("client initialized", "client", p.ClientInfo.Name, "client_version", p.ClientInfo.Version, "protocol", p.ProtocolVersion)
		result = initializeResult{
			ProtocolVersion: NegotiateVersion(p.ProtocolVersion),
			Capabilities:    map[string]any{"tools": map[string]bool{"listChanged": true}},
			ServerInfo:      map[string]any{"name": "personal-os", "title": "Personal OS", "version": buildinfo.Version},
			Instructions:    instructions,
		}
		// Treat a successful initialize as initialized even if the client
		// never sends notifications/initialized (stored before responding so
		// a pipelined tools/list cannot race the flag).
		s.initialized.Store(true)
	case "ping":
		result = struct{}{}
	case "tools/list":
		if !s.initialized.Load() {
			rerr = newRPCError(codeNotInitialized, "server not initialized: send initialize first")
			break
		}
		var p struct {
			Cursor string `json:"cursor"`
		}
		if rerr = decodeParams(m.Params, &p); rerr != nil {
			break
		}
		if p.Cursor != "" {
			rerr = newRPCError(codeInvalidParams, "invalid cursor")
			break
		}
		result = map[string]any{"tools": s.Tools()}
	case "tools/call":
		if !s.initialized.Load() {
			rerr = newRPCError(codeNotInitialized, "server not initialized: send initialize first")
			break
		}
		result, rerr = s.callTool(ctx, m.Params)
	default:
		rerr = newRPCError(codeMethodNotFound, "method not found: %s", m.Method)
	}
	if rerr != nil {
		s.respondError(m.ID, rerr)
		return
	}
	s.respond(m.ID, result)
}

func (s *Server) callTool(ctx context.Context, params json.RawMessage) (*CallToolResult, *rpcError) {
	var p struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	}
	if rerr := decodeParams(params, &p); rerr != nil {
		return nil, rerr
	}
	if p.Name == "" {
		return nil, newRPCError(codeInvalidParams, "name is required")
	}
	args := bytes.TrimSpace(p.Arguments)
	if len(args) == 0 || bytes.Equal(args, []byte("null")) {
		args = []byte(`{}`)
	}
	if args[0] != '{' || !json.Valid(args) {
		return nil, newRPCError(codeInvalidParams, "arguments must be a JSON object")
	}
	if p.Name == ExecuteApprovedTool && s.hasTool(ExecuteApprovedTool) {
		return s.executeApproved(ctx, args), nil
	}
	a, ok := s.action(p.Name)
	if !ok {
		return nil, newRPCError(codeInvalidParams, "unknown tool: %s", p.Name)
	}
	return s.runAction(ctx, a, args), nil
}

func (s *Server) hasTool(name string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, t := range s.tools {
		if t.Name == name {
			return true
		}
	}
	return false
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

func (s *Server) runAction(ctx context.Context, a protocol.Action, input json.RawMessage) *CallToolResult {
	ctx, cancel := context.WithTimeout(ctx, callTimeout(a))
	defer cancel()
	resp, err := s.d.Execute(ctx, a.ID, protocol.ExecuteRequest{Input: input})
	if err != nil {
		return errorResult(err)
	}
	if resp.Status == protocol.ExecApprovalRequired && resp.Approval != nil {
		s.mu.Lock()
		s.pending[resp.Approval.ID] = pendingCall{actionID: a.ID, input: input, created: time.Now()}
		s.mu.Unlock()
	}
	return mapResponse(resp, isObjectSchema(a.OutputSchema) && a.Mode != protocol.ModeTask)
}

func (s *Server) executeApproved(ctx context.Context, args json.RawMessage) *CallToolResult {
	var in struct {
		ApprovalID string `json:"approval_id"`
	}
	dec := json.NewDecoder(bytes.NewReader(args))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil || in.ApprovalID == "" {
		return errorResult(protocol.Errorf(protocol.CodeInvalidInput, "approval_id is required"))
	}
	s.mu.Lock()
	p, ok := s.pending[in.ApprovalID]
	s.mu.Unlock()
	if !ok {
		return errorResult(protocol.Errorf(protocol.CodeApprovalInvalid, "approval %s was not requested in this MCP session", in.ApprovalID))
	}
	timeout := 30 * time.Second
	if a, ok := s.action(ToolName(p.actionID)); ok {
		timeout = callTimeout(a)
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	resp, err := s.d.Execute(ctx, p.actionID, protocol.ExecuteRequest{Input: p.input, ApprovalID: in.ApprovalID})
	if err != nil {
		return errorResult(err)
	}
	if resp.Error == nil || resp.Error.Code != protocol.CodeApprovalRequired {
		// Approvals are single-use: forget it once it was consumed or refused.
		s.mu.Lock()
		delete(s.pending, in.ApprovalID)
		s.mu.Unlock()
	}
	return mapResponse(resp, true)
}

// mapResponse converts a daemon execution response into an MCP tool result.
func mapResponse(resp protocol.ExecuteResponse, structured bool) *CallToolResult {
	switch resp.Status {
	case protocol.ExecCompleted:
		out := resp.Output
		if len(out) == 0 {
			out = json.RawMessage(`null`)
		}
		r := textResult(string(out), false)
		if structured && isJSONObject(out) {
			r.StructuredContent = out
		}
		return r
	case protocol.ExecAccepted:
		body := map[string]string{"status": "accepted", "execution_id": resp.ExecutionID, "task_id": resp.TaskID,
			"note": "The action runs as a background task; check it with `pc task status " + resp.TaskID + "`."}
		b, _ := json.Marshal(body)
		return textResult(string(b), false)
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
		return textResult(string(b), true)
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
func errorResult(err error) *CallToolResult {
	pe := protocol.AsError(err)
	if pe.Code == protocol.CodeInternal && isUnavailable(err) {
		pe = &protocol.Error{Code: "DAEMON_UNAVAILABLE", Message: "Personal OS daemon is not running; ask the user to run `pc daemon start`"}
	}
	b, _ := json.MarshalIndent(map[string]any{"error": pe}, "", "  ")
	return textResult(string(b), true)
}

// write sends one message; writes are serialized.
func (s *Server) write(m message) {
	m.JSONRPC = "2.0"
	b, err := json.Marshal(m)
	if err != nil {
		s.log.Error("encode message", "err", err)
		return
	}
	b = append(b, '\n')
	s.wmu.Lock()
	defer s.wmu.Unlock()
	if s.out == nil {
		return
	}
	if _, err := s.out.Write(b); err != nil {
		s.log.Warn("write to client failed", "err", err)
	}
}

func (s *Server) respond(id json.RawMessage, result any) {
	b, err := json.Marshal(result)
	if err != nil {
		s.respondError(id, newRPCError(codeInternalError, "encode result: %v", err))
		return
	}
	s.write(message{ID: id, Result: b})
}

func (s *Server) respondError(id json.RawMessage, e *rpcError) {
	if len(id) == 0 {
		id = json.RawMessage("null")
	}
	s.write(message{ID: id, Error: e})
}

func (s *Server) notify(method string, params any) {
	var raw json.RawMessage
	if params != nil {
		b, err := json.Marshal(params)
		if err != nil {
			return
		}
		raw = b
	}
	s.write(message{Method: method, Params: raw})
}
