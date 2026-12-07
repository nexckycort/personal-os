// Package contract generates the published API contract from the Go wire
// types in internal/protocol (the single source of truth):
//
//   - api/schemas/<Type>.json   JSON Schema per wire type
//   - api/openapi.yaml          OpenAPI 3.1 for the daemon API (Unix socket)
//     and the dashboard web API (/api/...)
//   - apps/dashboard/src/api/types.gen.ts  TypeScript types for the SPA
//
// Run `make generate` (or `go run ./cmd/gen-contract`). TestGeneratedUpToDate
// fails when the committed files are stale.
package contract

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"reflect"
	"sort"
	"strconv"
	"strings"

	"github.com/google/jsonschema-go/jsonschema"

	"github.com/nexckycort/personal-os/internal/daemon"
	"github.com/nexckycort/personal-os/internal/dashboard"
	"github.com/nexckycort/personal-os/internal/protocol"
)

// named lists every exported wire type, in output order.
var named = []struct {
	Name string
	Type reflect.Type
}{
	{"ApiError", reflect.TypeFor[protocol.Error]()},
	{"ApiErrorBody", reflect.TypeFor[protocol.ErrorBody]()},
	{"Health", reflect.TypeFor[protocol.Health]()},
	{"ClientInfo", reflect.TypeFor[protocol.ClientInfo]()},
	{"Info", reflect.TypeFor[protocol.Info]()},
	{"Availability", reflect.TypeFor[protocol.Availability]()},
	{"Capability", reflect.TypeFor[protocol.Capability]()},
	{"Capabilities", reflect.TypeFor[protocol.Capabilities]()},
	{"Action", reflect.TypeFor[protocol.Action]()},
	{"ActionList", reflect.TypeFor[protocol.ActionList]()},
	{"ExecuteRequest", reflect.TypeFor[protocol.ExecuteRequest]()},
	{"ExecuteResponse", reflect.TypeFor[protocol.ExecuteResponse]()},
	{"Task", reflect.TypeFor[protocol.Task]()},
	{"TaskList", reflect.TypeFor[protocol.TaskList]()},
	{"Approval", reflect.TypeFor[protocol.Approval]()},
	{"ApprovalList", reflect.TypeFor[protocol.ApprovalList]()},
	{"AuditEntry", reflect.TypeFor[protocol.AuditEntry]()},
	{"AuditList", reflect.TypeFor[protocol.AuditList]()},
	{"Event", reflect.TypeFor[protocol.Event]()},
	{"Grant", reflect.TypeFor[protocol.Grant]()},
	{"PermissionList", reflect.TypeFor[protocol.PermissionList]()},
	{"GrantRequest", reflect.TypeFor[protocol.GrantRequest]()},
	{"Metrics", reflect.TypeFor[daemon.DaemonMetrics]()},
	{"SessionInfo", reflect.TypeFor[dashboard.SessionInfo]()},
}

// Schemas returns the JSON Schema of every named type. References between
// named types use "#/components/schemas/<Name>".
func Schemas() (map[string]*jsonschema.Schema, error) {
	out := map[string]*jsonschema.Schema{}
	for _, n := range named {
		ts := map[reflect.Type]*jsonschema.Schema{
			reflect.TypeFor[json.RawMessage](): {Description: "arbitrary JSON value"},
		}
		for _, o := range named {
			if o.Type != n.Type {
				ts[o.Type] = &jsonschema.Schema{Ref: "#/components/schemas/" + o.Name}
			}
		}
		s, err := jsonschema.ForType(n.Type, &jsonschema.ForOptions{TypeSchemas: ts})
		if err != nil {
			return nil, fmt.Errorf("%s: %w", n.Name, err)
		}
		s.Title = n.Name
		fixNullableRefs(s)
		out[n.Name] = s
	}
	return out, nil
}

// fixNullableRefs rewrites {"type":["null"],"$ref":X} (pointer to a named
// type) into {"anyOf":[{"$ref":X},{"type":"null"}]}.
func fixNullableRefs(s *jsonschema.Schema) {
	if s == nil {
		return
	}
	if s.Ref != "" && (len(s.Types) > 0 || s.Type != "") {
		ref := s.Ref
		s.Ref, s.Types, s.Type = "", nil, ""
		s.AnyOf = []*jsonschema.Schema{{Ref: ref}, {Type: "null"}}
		return
	}
	for _, p := range s.Properties {
		fixNullableRefs(p)
	}
	fixNullableRefs(s.Items)
	fixNullableRefs(s.AdditionalProperties)
}

// Files returns every generated file keyed by repository-relative path.
func Files() (map[string][]byte, error) {
	schemas, err := Schemas()
	if err != nil {
		return nil, err
	}
	files := map[string][]byte{}
	for _, n := range named {
		b, err := json.MarshalIndent(schemas[n.Name], "", "  ")
		if err != nil {
			return nil, err
		}
		// Standalone files reference siblings by file name.
		b = bytes.ReplaceAll(b, []byte(`"#/components/schemas/`), []byte(`"./`))
		b = refSuffix(b)
		files["api/schemas/"+n.Name+".json"] = append(b, '\n')
	}
	oa, err := openAPI(schemas)
	if err != nil {
		return nil, err
	}
	files["api/openapi.yaml"] = oa
	files["apps/dashboard/src/api/types.gen.ts"] = typescript(schemas)
	return files, nil
}

// refSuffix turns "./Name" refs into "./Name.json".
func refSuffix(b []byte) []byte {
	var out bytes.Buffer
	for {
		i := bytes.Index(b, []byte(`"$ref": "./`))
		if i < 0 {
			out.Write(b)
			return out.Bytes()
		}
		j := i + len(`"$ref": "./`)
		k := bytes.IndexByte(b[j:], '"')
		out.Write(b[:j+k])
		out.WriteString(".json")
		b = b[j+k:]
	}
}

// ---------------------------------------------------------------- OpenAPI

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

func openAPI(schemas map[string]*jsonschema.Schema) ([]byte, error) {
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

// jsonToYAML renders ordered JSON as block YAML at the given indent.
func jsonToYAML(w *strings.Builder, raw []byte, indent int) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	v, err := readOrdered(dec)
	if err != nil {
		return err
	}
	writeYAML(w, v, indent)
	return nil
}

type kv struct {
	k string
	v any
}

func readOrdered(dec *json.Decoder) (any, error) {
	t, err := dec.Token()
	if err != nil {
		return nil, err
	}
	switch d := t.(type) {
	case json.Delim:
		if d == '{' {
			var obj []kv
			for dec.More() {
				kt, err := dec.Token()
				if err != nil {
					return nil, err
				}
				v, err := readOrdered(dec)
				if err != nil {
					return nil, err
				}
				obj = append(obj, kv{kt.(string), v})
			}
			_, err := dec.Token()
			if obj == nil {
				obj = []kv{}
			}
			return obj, err
		}
		var arr []any
		for dec.More() {
			v, err := readOrdered(dec)
			if err != nil {
				return nil, err
			}
			arr = append(arr, v)
		}
		_, err := dec.Token()
		if arr == nil {
			arr = []any{}
		}
		return arr, err
	default:
		return t, nil
	}
}

func scalar(v any) string {
	switch x := v.(type) {
	case nil:
		return "null"
	case bool:
		return strconv.FormatBool(x)
	case json.Number:
		return x.String()
	case string:
		return strconv.Quote(x)
	}
	return fmt.Sprint(v)
}

func writeYAML(w *strings.Builder, v any, indent int) {
	pad := strings.Repeat(" ", indent)
	switch x := v.(type) {
	case []kv:
		if len(x) == 0 {
			w.WriteString(pad + "{}\n")
			return
		}
		for _, e := range x {
			key := e.k
			if strings.ContainsAny(key, "$:#") {
				key = strconv.Quote(key)
			}
			switch c := e.v.(type) {
			case []kv:
				if len(c) == 0 {
					fmt.Fprintf(w, "%s%s: {}\n", pad, key)
					continue
				}
				fmt.Fprintf(w, "%s%s:\n", pad, key)
				writeYAML(w, c, indent+2)
			case []any:
				if len(c) == 0 {
					fmt.Fprintf(w, "%s%s: []\n", pad, key)
					continue
				}
				fmt.Fprintf(w, "%s%s:\n", pad, key)
				writeYAML(w, c, indent+2)
			default:
				fmt.Fprintf(w, "%s%s: %s\n", pad, key, scalar(c))
			}
		}
	case []any:
		for _, e := range x {
			switch c := e.(type) {
			case []kv, []any:
				var sub strings.Builder
				writeYAML(&sub, c, indent+2)
				s := sub.String()
				w.WriteString(pad + "- " + strings.TrimPrefix(s, strings.Repeat(" ", indent+2)))
			default:
				fmt.Fprintf(w, "%s- %s\n", pad, scalar(c))
			}
		}
	default:
		fmt.Fprintf(w, "%s%s\n", pad, scalar(x))
	}
}

// ------------------------------------------------------------- TypeScript

func typescript(schemas map[string]*jsonschema.Schema) []byte {
	var b strings.Builder
	b.WriteString("// GENERATED by `make generate` from internal/protocol (Go). DO NOT EDIT.\n")
	b.WriteString("/* eslint-disable */\n\n")
	fmt.Fprintf(&b, "export const PROTOCOL_VERSION = %d;\n\n", protocol.Version)
	for _, n := range named {
		s := schemas[n.Name]
		if s.Description != "" {
			fmt.Fprintf(&b, "/** %s */\n", s.Description)
		}
		fmt.Fprintf(&b, "export interface %s %s\n\n", n.Name, tsObject(s, 0))
	}
	writeConsts(&b, "ErrorCode", []string{
		protocol.CodeInternal, protocol.CodeInvalidRequest, protocol.CodeInvalidInput, protocol.CodeNotFound,
		protocol.CodeActionNotFound, protocol.CodeCapabilityUnavailable, protocol.CodePermissionDenied,
		protocol.CodeUnauthenticated, protocol.CodeApprovalRequired, protocol.CodeApprovalInvalid,
		protocol.CodeApprovalRejected, protocol.CodeDryRunUnsupported, protocol.CodeTimeout, protocol.CodeCancelled,
		protocol.CodeConflict, protocol.CodeAmbiguous, protocol.CodePrivilegeRequired, protocol.CodeProtocolMismatch,
		protocol.CodeTooLarge, protocol.CodeBusy, protocol.CodeExternalFailure,
	})
	writeConsts(&b, "AvailabilityStatus", []string{protocol.Available, protocol.Unavailable, protocol.Degraded, protocol.PermissionRequired})
	writeConsts(&b, "Risk", []string{protocol.RiskRead, protocol.RiskWrite, protocol.RiskDangerous})
	writeConsts(&b, "ExecStatus", []string{protocol.ExecCompleted, protocol.ExecFailed, protocol.ExecApprovalRequired, protocol.ExecAccepted})
	writeConsts(&b, "TaskStatus", []string{protocol.TaskPending, protocol.TaskRunning, protocol.TaskWaitingForApproval, protocol.TaskCompleted, protocol.TaskFailed, protocol.TaskCancelled, protocol.TaskInterrupted})
	writeConsts(&b, "ApprovalStatus", []string{protocol.ApprovalPending, protocol.ApprovalApproved, protocol.ApprovalRejected, protocol.ApprovalExpired, protocol.ApprovalConsumed})
	return []byte(b.String())
}

func writeConsts(b *strings.Builder, name string, vals []string) {
	quoted := make([]string, len(vals))
	for i, v := range vals {
		quoted[i] = strconv.Quote(v)
	}
	fmt.Fprintf(b, "export type %s = %s;\n", name, strings.Join(quoted, " | "))
	fmt.Fprintf(b, "export const %sValues: readonly %s[] = [%s] as const;\n\n", name, name, strings.Join(quoted, ", "))
}

func tsObject(s *jsonschema.Schema, depth int) string {
	if len(s.Properties) == 0 {
		if s.AdditionalProperties != nil && s.AdditionalProperties.Not == nil {
			return "{ [key: string]: " + tsType(s.AdditionalProperties, depth) + " }"
		}
		return "{}"
	}
	req := map[string]bool{}
	for _, r := range s.Required {
		req[r] = true
	}
	keys := append([]string{}, s.PropertyOrder...)
	seen := map[string]bool{}
	for _, k := range keys {
		seen[k] = true
	}
	var rest []string
	for k := range s.Properties {
		if !seen[k] {
			rest = append(rest, k)
		}
	}
	sort.Strings(rest)
	keys = append(keys, rest...)
	pad := strings.Repeat("  ", depth+1)
	var b strings.Builder
	b.WriteString("{\n")
	for _, k := range keys {
		p, ok := s.Properties[k]
		if !ok {
			continue
		}
		if p.Description != "" && p.Ref == "" {
			fmt.Fprintf(&b, "%s/** %s */\n", pad, p.Description)
		}
		opt := "?"
		if req[k] {
			opt = ""
		}
		fmt.Fprintf(&b, "%s%s%s: %s;\n", pad, k, opt, tsType(p, depth+1))
	}
	b.WriteString(strings.Repeat("  ", depth) + "}")
	return b.String()
}

func tsType(s *jsonschema.Schema, depth int) string {
	if s == nil {
		return "unknown"
	}
	if s.Ref != "" {
		return strings.TrimPrefix(s.Ref, "#/components/schemas/")
	}
	if len(s.AnyOf) > 0 {
		var parts []string
		for _, a := range s.AnyOf {
			parts = append(parts, tsType(a, depth))
		}
		return strings.Join(parts, " | ")
	}
	types := s.Types
	if s.Type != "" {
		types = []string{s.Type}
	}
	if len(types) == 0 {
		return "unknown"
	}
	var parts []string
	for _, t := range types {
		switch t {
		case "string":
			parts = append(parts, "string")
		case "integer", "number":
			parts = append(parts, "number")
		case "boolean":
			parts = append(parts, "boolean")
		case "null":
			parts = append(parts, "null")
		case "array":
			it := tsType(s.Items, depth)
			if strings.ContainsAny(it, " |") {
				it = "(" + it + ")"
			}
			parts = append(parts, it+"[]")
		case "object":
			parts = append(parts, tsObject(s, depth))
		default:
			parts = append(parts, "unknown")
		}
	}
	return strings.Join(parts, " | ")
}

// WriteAll is used by cmd/gen-contract.
func WriteAll(write func(path string, data []byte) error) error {
	files, err := Files()
	if err != nil {
		return err
	}
	paths := make([]string, 0, len(files))
	for p := range files {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	for _, p := range paths {
		if err := write(p, files[p]); err != nil {
			return err
		}
	}
	return nil
}

var _ = io.Discard
