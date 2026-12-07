package mcp

import (
	"encoding/json"
	"log/slog"
	"strings"
	"testing"

	"github.com/nexckycort/personal-os/internal/protocol"
)

var quiet = slog.New(slog.DiscardHandler)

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
	if r.IsError || len(r.StructuredContent) == 0 {
		t.Fatalf("completed: %+v", r)
	}
	r = mapResponse(protocol.ExecuteResponse{Status: protocol.ExecFailed, Error: protocol.Errorf(protocol.CodePermissionDenied, "no")}, true)
	if !r.IsError || !strings.Contains(r.Content[0].Text, "PERMISSION_DENIED") {
		t.Fatalf("failed: %+v", r)
	}
	r = mapResponse(protocol.ExecuteResponse{Status: protocol.ExecApprovalRequired, ActionID: "power.reboot", Approval: &protocol.Approval{ID: "apr_1"}}, true)
	txt := r.Content[0].Text
	if !r.IsError || !strings.Contains(txt, "apr_1") || !strings.Contains(txt, ExecuteApprovedTool) {
		t.Fatalf("approval: %s", txt)
	}
}
