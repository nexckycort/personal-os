package contract

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/nexckycort/personal-os/internal/protocol"
	"github.com/nexckycort/personal-os/internal/schema"
)

type op struct {
	Method, Path, Summary, Tag string
	Request                    string // schema name of the JSON body
	Response                   string // schema name of the 2xx response
	Status                     int
	Query                      []string
	PathParams                 []string
	SSE                        bool
}

// daemonOps mirrors internal/daemon/server.go Handler.
var daemonOps = []op{
	{"GET", "/v1/health", "Daemon liveness and version", "core", "", "Health", 200, nil, nil, false},
	{"GET", "/v1/info", "Daemon information and caller identity", "core", "", "Info", 200, nil, nil, false},
	{"GET", "/v1/capabilities", "Detected environment and capability availability", "core", "", "Capabilities", 200, nil, nil, false},
	{"GET", "/v1/actions", "List registered actions", "actions", "", "ActionList", 200, []string{"category", "allowed"}, nil, false},
	{"GET", "/v1/actions/{id}", "Describe an action", "actions", "", "Action", 200, nil, []string{"id"}, false},
	{"POST", "/v1/actions/{id}/execute", "Execute an action", "actions", "ExecuteRequest", "ExecuteResponse", 200, nil, []string{"id"}, false},
	{"GET", "/v1/tasks", "List tasks", "tasks", "", "TaskList", 200, []string{"status", "cursor", "limit"}, nil, false},
	{"GET", "/v1/tasks/{id}", "Get a task", "tasks", "", "Task", 200, nil, []string{"id"}, false},
	{"POST", "/v1/tasks/{id}/cancel", "Cancel a running task", "tasks", "", "Task", 202, nil, []string{"id"}, false},
	{"GET", "/v1/events", "Server-Sent Events stream", "events", "", "Event", 200, []string{"types"}, nil, true},
	{"GET", "/v1/metrics", "Daemon runtime metrics", "core", "", "Metrics", 200, nil, nil, false},
	{"GET", "/v1/approvals", "List approvals", "approvals", "", "ApprovalList", 200, []string{"status", "limit"}, nil, false},
	{"GET", "/v1/approvals/{id}", "Get an approval", "approvals", "", "Approval", 200, nil, []string{"id"}, false},
	{"POST", "/v1/approvals/{id}/approve", "Approve (human clients only)", "approvals", "", "Approval", 200, nil, []string{"id"}, false},
	{"POST", "/v1/approvals/{id}/reject", "Reject (human clients only)", "approvals", "", "Approval", 200, nil, []string{"id"}, false},
	{"GET", "/v1/audit", "Audit log (newest first)", "audit", "", "AuditList", 200, []string{"action", "client", "status", "cursor", "limit"}, nil, false},
	{"GET", "/v1/permissions", "Default and granted permissions", "permissions", "", "PermissionList", 200, nil, nil, false},
	{"POST", "/v1/permissions/grants", "Grant a permission (interactive CLI only)", "permissions", "GrantRequest", "GrantRequest", 200, nil, nil, false},
	{"POST", "/v1/permissions/revocations", "Revoke a permission (interactive CLI only)", "permissions", "GrantRequest", "GrantRequest", 200, nil, nil, false},
}

// DashboardOps is the allowlisted web API (internal/dashboard/routes.go).
var DashboardOps = []op{
	{"GET", "/api/session", "Current web session and CSRF token", "dashboard", "", "SessionInfo", 200, nil, nil, false},
	{"POST", "/api/logout", "End the web session", "dashboard", "", "", 204, nil, nil, false},
	{"GET", "/api/health", "Daemon health", "dashboard", "", "Health", 200, nil, nil, false},
	{"GET", "/api/info", "Daemon info", "dashboard", "", "Info", 200, nil, nil, false},
	{"GET", "/api/capabilities", "Capabilities", "dashboard", "", "Capabilities", 200, nil, nil, false},
	{"GET", "/api/actions", "List actions", "dashboard", "", "ActionList", 200, []string{"category", "allowed"}, nil, false},
	{"GET", "/api/actions/{id}", "Describe an action", "dashboard", "", "Action", 200, nil, []string{"id"}, false},
	{"POST", "/api/actions/{id}/execute", "Execute an action", "dashboard", "ExecuteRequest", "ExecuteResponse", 200, nil, []string{"id"}, false},
	{"GET", "/api/tasks", "List tasks", "dashboard", "", "TaskList", 200, []string{"status", "cursor", "limit"}, nil, false},
	{"GET", "/api/tasks/{id}", "Get a task", "dashboard", "", "Task", 200, nil, []string{"id"}, false},
	{"POST", "/api/tasks/{id}/cancel", "Cancel a task", "dashboard", "", "Task", 202, nil, []string{"id"}, false},
	{"GET", "/api/approvals", "List approvals", "dashboard", "", "ApprovalList", 200, []string{"status"}, nil, false},
	{"POST", "/api/approvals/{id}/approve", "Approve", "dashboard", "", "Approval", 200, nil, []string{"id"}, false},
	{"POST", "/api/approvals/{id}/reject", "Reject", "dashboard", "", "Approval", 200, nil, []string{"id"}, false},
	{"GET", "/api/audit", "Audit log", "dashboard", "", "AuditList", 200, []string{"action", "client", "status", "cursor", "limit"}, nil, false},
	{"GET", "/api/metrics", "Daemon metrics", "dashboard", "", "Metrics", 200, nil, nil, false},
	{"GET", "/api/permissions", "Permissions (read-only)", "dashboard", "", "PermissionList", 200, nil, nil, false},
	{"GET", "/api/events", "Server-Sent Events relay", "dashboard", "", "Event", 200, []string{"types"}, nil, true},
}

func openAPI(schemas map[string]*schema.Schema) ([]byte, error) {
	var b strings.Builder
	b.WriteString("# GENERATED by `make generate` from internal/protocol. DO NOT EDIT.\n")
	b.WriteString("openapi: 3.1.0\ninfo:\n  title: Personal OS API\n")
	fmt.Fprintf(&b, "  version: \"%d\"\n", protocol.Version)
	b.WriteString("  description: |\n")
	b.WriteString("    Internal daemon API served over the Unix socket $XDG_RUNTIME_DIR/personal-os/daemon.sock\n")
	b.WriteString("    (paths under /v1) and the restricted dashboard web API (paths under /api).\n")
	b.WriteString("    Daemon clients are authenticated with SO_PEERCRED; dashboard clients with an\n")
	b.WriteString("    HttpOnly session cookie plus the X-CSRF-Token header on unsafe methods.\n")
	b.WriteString("paths:\n")
	all := append(append([]op{}, daemonOps...), DashboardOps...)
	byPath := map[string][]op{}
	var order []string
	for _, o := range all {
		if _, ok := byPath[o.Path]; !ok {
			order = append(order, o.Path)
		}
		byPath[o.Path] = append(byPath[o.Path], o)
	}
	for _, p := range order {
		fmt.Fprintf(&b, "  %s:\n", p)
		for _, o := range byPath[p] {
			fmt.Fprintf(&b, "    %s:\n", strings.ToLower(o.Method))
			fmt.Fprintf(&b, "      summary: %s\n", yamlString(o.Summary))
			fmt.Fprintf(&b, "      operationId: %s\n", opID(o))
			fmt.Fprintf(&b, "      tags: [%s]\n", o.Tag)
			if len(o.PathParams)+len(o.Query) > 0 {
				b.WriteString("      parameters:\n")
				for _, pp := range o.PathParams {
					fmt.Fprintf(&b, "        - {name: %s, in: path, required: true, schema: {type: string}}\n", pp)
				}
				for _, q := range o.Query {
					fmt.Fprintf(&b, "        - {name: %s, in: query, required: false, schema: {type: string}}\n", q)
				}
			}
			if o.Request != "" {
				fmt.Fprintf(&b, "      requestBody:\n        required: true\n        content:\n          application/json:\n            schema: {$ref: '#/components/schemas/%s'}\n", o.Request)
			}
			b.WriteString("      responses:\n")
			fmt.Fprintf(&b, "        '%d':\n          description: OK\n", o.Status)
			switch {
			case o.SSE:
				fmt.Fprintf(&b, "          content:\n            text/event-stream:\n              schema: {$ref: '#/components/schemas/%s'}\n", o.Response)
			case o.Response != "":
				fmt.Fprintf(&b, "          content:\n            application/json:\n              schema: {$ref: '#/components/schemas/%s'}\n", o.Response)
			}
			b.WriteString("        default:\n          description: Structured error\n          content:\n            application/json:\n              schema: {$ref: '#/components/schemas/ApiErrorBody'}\n")
		}
	}
	b.WriteString("components:\n  schemas:\n")
	for _, n := range named {
		raw, err := json.Marshal(schemas[n.Name])
		if err != nil {
			return nil, err
		}
		fmt.Fprintf(&b, "    %s:\n", n.Name)
		if err := jsonToYAML(&b, raw, 6); err != nil {
			return nil, err
		}
	}
	return []byte(b.String()), nil
}

func opID(o op) string {
	parts := strings.FieldsFunc(o.Path, func(r rune) bool { return r == '/' || r == '{' || r == '}' })
	id := strings.ToLower(o.Method)
	var idSb271 strings.Builder
	for _, p := range parts {
		idSb271.WriteString(strings.ToUpper(p[:1]) + p[1:])
	}
	id += idSb271.String()
	return id
}

func yamlString(s string) string { return strconv.Quote(s) }
