package mcp

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"strings"
	"sync"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"personal-os/internal/protocol"
)

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

func act(id, risk string, allowed bool, avail string) protocol.Action {
	return protocol.Action{
		ID: id, Name: id, Description: "desc of " + id, Risk: risk, Permissions: []string{"x.read"},
		Allowed: allowed, Availability: protocol.Availability{Status: avail}, Mode: protocol.ModeSync,
		RequiresConfirmation: risk == protocol.RiskDangerous, Idempotent: risk == protocol.RiskRead, TimeoutMS: 1000,
		InputSchema:  json.RawMessage(`{"type":"object","properties":{"volume":{"type":"integer"}},"additionalProperties":false}`),
		OutputSchema: json.RawMessage(`{"type":"object","properties":{"ok":{"type":"boolean"}}}`),
	}
}

func TestBuildPlan(t *testing.T) {
	p := BuildPlan([]protocol.Action{
		act("system.memory", protocol.RiskRead, true, protocol.Available),
		act("audio.volume.set", protocol.RiskWrite, true, protocol.Degraded),
		act("power.reboot", protocol.RiskDangerous, true, protocol.Available),
		act("clipboard.get", protocol.RiskRead, false, protocol.Available),
		act("windows.list", protocol.RiskRead, true, protocol.Unavailable),
	})
	var names []string
	for _, tl := range p.Tools {
		names = append(names, tl.Name)
	}
	want := "audio_volume_set,personal_os_execute_approved,power_reboot,system_memory"
	if got := strings.Join(names, ","); got != want {
		t.Fatalf("tools = %s, want %s", got, want)
	}
	if p.Excluded["clipboard.get"] == "" || p.Excluded["windows.list"] == "" {
		t.Fatalf("excluded = %v", p.Excluded)
	}
	mem := p.Tools[3]
	if !mem.Annotations.ReadOnlyHint || !mem.Annotations.IdempotentHint || mem.Annotations.DestructiveHint != nil {
		t.Errorf("read annotations wrong: %+v", mem.Annotations)
	}
	if mem.OutputSchema == nil {
		t.Error("object output schema should be advertised")
	}
	reboot := p.Tools[2]
	if reboot.Annotations.ReadOnlyHint || reboot.Annotations.DestructiveHint == nil || !*reboot.Annotations.DestructiveHint {
		t.Errorf("dangerous annotations wrong: %+v", reboot.Annotations)
	}
	if !strings.Contains(reboot.Description, "approval") || !strings.Contains(reboot.Description, "Risk: dangerous") {
		t.Errorf("description lacks approval/risk info: %s", reboot.Description)
	}
	vol := p.Tools[0]
	if vol.Annotations.DestructiveHint == nil || *vol.Annotations.DestructiveHint {
		t.Errorf("write should be non-destructive: %+v", vol.Annotations)
	}
	if !strings.Contains(vol.Description, "degraded") {
		t.Errorf("description should mention degraded availability")
	}
}

func TestBuildPlanNoApprovalTool(t *testing.T) {
	p := BuildPlan([]protocol.Action{act("system.memory", protocol.RiskRead, true, protocol.Available)})
	if len(p.Tools) != 1 {
		t.Fatalf("got %d tools", len(p.Tools))
	}
}

func TestTaskModeHasNoOutputSchema(t *testing.T) {
	a := act("pkg.update", protocol.RiskWrite, true, protocol.Available)
	a.Mode = protocol.ModeTask
	if ToolFor(a).OutputSchema != nil {
		t.Fatal("task-mode tools must not declare an output schema")
	}
}

func TestMapResponse(t *testing.T) {
	r := mapResponse(protocol.ExecuteResponse{Status: protocol.ExecCompleted, Output: json.RawMessage(`{"ok":true}`)}, true)
	if r.IsError || r.StructuredContent == nil {
		t.Fatalf("completed: %+v", r)
	}
	r = mapResponse(protocol.ExecuteResponse{Status: protocol.ExecFailed, Error: protocol.Errorf(protocol.CodePermissionDenied, "no")}, true)
	if !r.IsError || !strings.Contains(r.Content[0].(*sdk.TextContent).Text, "PERMISSION_DENIED") {
		t.Fatalf("failed: %+v", r)
	}
	r = mapResponse(protocol.ExecuteResponse{Status: protocol.ExecApprovalRequired, ActionID: "power.reboot", Approval: &protocol.Approval{ID: "apr_1"}}, true)
	txt := r.Content[0].(*sdk.TextContent).Text
	if !r.IsError || !strings.Contains(txt, "apr_1") || !strings.Contains(txt, ExecuteApprovedTool) {
		t.Fatalf("approval: %s", txt)
	}
}

// fakeDaemon simulates approval handling.
type fakeDaemon struct {
	mu       sync.Mutex
	actions  []protocol.Action
	approved map[string]bool
	calls    []protocol.ExecuteRequest
}

func (f *fakeDaemon) Actions(context.Context, string, bool) (protocol.ActionList, error) {
	return protocol.ActionList{Actions: f.actions}, nil
}

func (f *fakeDaemon) Execute(_ context.Context, id string, req protocol.ExecuteRequest) (protocol.ExecuteResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, req)
	if id == "power.reboot" {
		if req.ApprovalID == "" {
			return protocol.ExecuteResponse{ActionID: id, Status: protocol.ExecApprovalRequired, Approval: &protocol.Approval{ID: "apr_x"},
				Error: protocol.Errorf(protocol.CodeApprovalRequired, "needs approval")}, nil
		}
		if !f.approved[req.ApprovalID] {
			return protocol.ExecuteResponse{ActionID: id, Status: protocol.ExecFailed, Error: protocol.Errorf(protocol.CodeApprovalRequired, "pending")}, nil
		}
	}
	return protocol.ExecuteResponse{ActionID: id, Status: protocol.ExecCompleted, Output: json.RawMessage(`{"ok":true}`)}, nil
}

func connect(t *testing.T, s *Server) *sdk.ClientSession {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	st, ct := sdk.NewInMemoryTransports()
	go s.Run(ctx, st, 0)
	if err := s.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	c := sdk.NewClient(&sdk.Implementation{Name: "test", Version: "1"}, nil)
	cs, err := c.Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cs.Close() })
	return cs
}

func TestApprovalFlowOverMCP(t *testing.T) {
	f := &fakeDaemon{actions: []protocol.Action{act("power.reboot", protocol.RiskDangerous, true, protocol.Available)}, approved: map[string]bool{}}
	cs := connect(t, New(f, quiet))
	ctx := context.Background()

	res, err := cs.CallTool(ctx, &sdk.CallToolParams{Name: "power_reboot", Arguments: map[string]any{"volume": 1}})
	if err != nil || !res.IsError || !strings.Contains(res.Content[0].(*sdk.TextContent).Text, "apr_x") {
		t.Fatalf("first call: %v %+v", err, res)
	}
	// Still pending: tool reports it, approval stays usable.
	res, err = cs.CallTool(ctx, &sdk.CallToolParams{Name: ExecuteApprovedTool, Arguments: map[string]any{"approval_id": "apr_x"}})
	if err != nil || !res.IsError {
		t.Fatalf("pending: %v %+v", err, res)
	}
	f.mu.Lock()
	f.approved["apr_x"] = true
	f.mu.Unlock()
	res, err = cs.CallTool(ctx, &sdk.CallToolParams{Name: ExecuteApprovedTool, Arguments: map[string]any{"approval_id": "apr_x"}})
	if err != nil || res.IsError {
		t.Fatalf("approved: %v %+v", err, res)
	}
	last := f.calls[len(f.calls)-1]
	if last.ApprovalID != "apr_x" || string(last.Input) != `{"volume":1}` {
		t.Fatalf("re-sent request = %+v (input %s)", last, last.Input)
	}
	// Consumed: unknown to the session now.
	res, _ = cs.CallTool(ctx, &sdk.CallToolParams{Name: ExecuteApprovedTool, Arguments: map[string]any{"approval_id": "apr_x"}})
	if !res.IsError {
		t.Fatal("approval reuse should fail locally")
	}
	// Unknown approval IDs are rejected.
	res, _ = cs.CallTool(ctx, &sdk.CallToolParams{Name: ExecuteApprovedTool, Arguments: map[string]any{"approval_id": "apr_other"}})
	if !res.IsError {
		t.Fatal("unknown approval should fail")
	}
}

func TestRefreshRemovesTools(t *testing.T) {
	f := &fakeDaemon{actions: []protocol.Action{
		act("system.memory", protocol.RiskRead, true, protocol.Available),
		act("system.uptime", protocol.RiskRead, true, protocol.Available),
	}}
	s := New(f, quiet)
	cs := connect(t, s)
	ctx := context.Background()
	f.actions = f.actions[:1]
	if err := s.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	lt, err := cs.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(lt.Tools) != 1 || lt.Tools[0].Name != "system_memory" {
		t.Fatalf("tools after refresh: %v", lt.Tools)
	}
}
