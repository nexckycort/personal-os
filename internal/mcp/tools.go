// Package mcp implements the Personal OS MCP server (stdio).
//
// The MCP server is a client of the daemon: it lists the actions the daemon
// allows for the "mcp" client kind and exposes one MCP tool per action. Tool
// calls are forwarded to POST /v1/actions/{id}/execute. Permissions,
// validation, approvals and auditing are enforced by the daemon; this package
// never executes capabilities and can never approve anything.
package mcp

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/nexckycort/personal-os/internal/protocol"
)

// ToolName maps an action ID to its stable MCP tool name (dots → underscores).
func ToolName(actionID string) string { return strings.ReplaceAll(actionID, ".", "_") }

// Built-in tool names that are not backed by a single action.
const (
	ExecuteApprovedTool = "personal_os_execute_approved"
)

// Eligible reports whether an action should be exposed as a tool and why not.
func Eligible(a protocol.Action) (bool, string) {
	if !a.Allowed {
		return false, "not permitted for this client"
	}
	if a.Availability.Status == protocol.Unavailable {
		return false, "unavailable: " + a.Availability.Reason
	}
	return true, ""
}

// NeedsApproval reports whether calls will require a human approval.
func NeedsApproval(a protocol.Action) bool {
	return a.RequiresConfirmation || a.Risk == protocol.RiskDangerous
}

// Description renders a tool description with the operational metadata an
// agent needs to decide whether and how to call it.
func Description(a protocol.Action) string {
	var b strings.Builder
	b.WriteString(a.Description)
	if !strings.HasSuffix(a.Description, ".") {
		b.WriteString(".")
	}
	fmt.Fprintf(&b, "\n\nPersonal OS action %s. Risk: %s. Permissions: %s.", a.ID, a.Risk, strings.Join(a.Permissions, ", "))
	if a.Availability.Status != protocol.Available {
		fmt.Fprintf(&b, " Availability: %s", a.Availability.Status)
		if a.Availability.Reason != "" {
			fmt.Fprintf(&b, " (%s)", a.Availability.Reason)
		}
		b.WriteString(".")
	}
	if a.Privileged {
		b.WriteString(" Requires elevated privileges (polkit).")
	}
	if a.Mode == protocol.ModeTask {
		b.WriteString(" Runs as a background task; the result contains a task_id.")
	}
	if NeedsApproval(a) {
		fmt.Fprintf(&b, " Requires human approval: the first call returns an approval_id; after a human approves it (`pc approvals approve <id>` or the dashboard), call %s with that approval_id.", ExecuteApprovedTool)
	}
	return b.String()
}

// Tool is an MCP tool definition (tools/list result entry).
type Tool struct {
	Name         string           `json:"name"`
	Title        string           `json:"title,omitempty"`
	Description  string           `json:"description,omitempty"`
	InputSchema  json.RawMessage  `json:"inputSchema"`
	OutputSchema json.RawMessage  `json:"outputSchema,omitempty"`
	Annotations  *ToolAnnotations `json:"annotations,omitempty"`
}

// ToolAnnotations are behavioural hints for clients.
type ToolAnnotations struct {
	Title           string `json:"title,omitempty"`
	ReadOnlyHint    bool   `json:"readOnlyHint,omitempty"`
	DestructiveHint *bool  `json:"destructiveHint,omitempty"`
	IdempotentHint  bool   `json:"idempotentHint,omitempty"`
	OpenWorldHint   *bool  `json:"openWorldHint,omitempty"`
}

// Content is a text content block of a tool result.
type Content struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

// CallToolResult is the result of tools/call.
type CallToolResult struct {
	Content           []Content       `json:"content"`
	StructuredContent json.RawMessage `json:"structuredContent,omitempty"`
	IsError           bool            `json:"isError,omitempty"`
}

func textResult(text string, isError bool) *CallToolResult {
	return &CallToolResult{Content: []Content{{Type: "text", Text: text}}, IsError: isError}
}

// ToolFor converts an action into an MCP tool definition.
func ToolFor(a protocol.Action) *Tool {
	t := &Tool{
		Name:        ToolName(a.ID),
		Title:       a.Name,
		Description: Description(a),
		InputSchema: schemaOrEmpty(a.InputSchema),
		Annotations: &ToolAnnotations{
			Title:          a.Name,
			ReadOnlyHint:   a.Risk == protocol.RiskRead,
			IdempotentHint: a.Idempotent,
			OpenWorldHint:  new(false),
		},
	}
	if a.Risk != protocol.RiskRead {
		t.Annotations.DestructiveHint = new(a.Risk == protocol.RiskDangerous)
	}
	// MCP requires structuredContent to be an object when an output schema is
	// declared; only advertise object schemas (task-mode actions return a
	// task envelope instead, so they get no output schema).
	if a.Mode != protocol.ModeTask && isObjectSchema(a.OutputSchema) {
		t.OutputSchema = a.OutputSchema
	}
	return t
}

func schemaOrEmpty(raw json.RawMessage) json.RawMessage {
	if isObjectSchema(raw) {
		return raw
	}
	return json.RawMessage(`{"type":"object","additionalProperties":false}`)
}

func isObjectSchema(raw json.RawMessage) bool {
	if len(raw) == 0 {
		return false
	}
	var m map[string]any
	if json.Unmarshal(raw, &m) != nil {
		return false
	}
	return m["type"] == "object"
}

// executeApprovedTool is the built-in tool used to run an approved request.
func executeApprovedTool() *Tool {
	return &Tool{
		Name:  ExecuteApprovedTool,
		Title: "Execute an approved Personal OS request",
		Description: "Executes a previously requested Personal OS action after a human approved it. " +
			"Pass the approval_id returned by the original tool call. The exact same action and input are re-sent; " +
			"the daemon verifies the approval (action, input, requesting client, expiry, single use). " +
			"If the approval is still pending the result says so; ask the user to approve it with `pc approvals approve <id>` or in the dashboard. " +
			"This tool cannot approve anything.",
		InputSchema: json.RawMessage(`{"type":"object","properties":{"approval_id":{"type":"string","description":"Approval ID returned by the original call"}},"required":["approval_id"],"additionalProperties":false}`),
		Annotations: &ToolAnnotations{Title: "Execute approved request", DestructiveHint: new(true), OpenWorldHint: new(false)},
	}
}

// Plan is the set of tools generated from an action list.
type Plan struct {
	Tools    []*Tool
	Actions  map[string]protocol.Action // by tool name
	Excluded map[string]string          // action ID → reason
}

// BuildPlan computes the tools to expose.
func BuildPlan(actions []protocol.Action) Plan {
	p := Plan{Actions: map[string]protocol.Action{}, Excluded: map[string]string{}}
	approvalNeeded := false
	for _, a := range actions {
		if ok, why := Eligible(a); !ok {
			p.Excluded[a.ID] = why
			continue
		}
		t := ToolFor(a)
		p.Tools = append(p.Tools, t)
		p.Actions[t.Name] = a
		if NeedsApproval(a) {
			approvalNeeded = true
		}
	}
	if approvalNeeded {
		p.Tools = append(p.Tools, executeApprovedTool())
	}
	sort.Slice(p.Tools, func(i, j int) bool { return p.Tools[i].Name < p.Tools[j].Name })
	return p
}
