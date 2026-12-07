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

	"github.com/nexckycort/personal-os/internal/daemon"
	"github.com/nexckycort/personal-os/internal/dashboard"
	"github.com/nexckycort/personal-os/internal/protocol"
	"github.com/nexckycort/personal-os/internal/schema"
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
func Schemas() (map[string]*schema.Schema, error) {
	out := map[string]*schema.Schema{}
	for _, n := range named {
		ts := map[reflect.Type]*schema.Schema{
			reflect.TypeFor[json.RawMessage](): {Description: "arbitrary JSON value"},
		}
		for _, o := range named {
			if o.Type != n.Type {
				ts[o.Type] = &schema.Schema{Ref: "#/components/schemas/" + o.Name}
			}
		}
		s, err := schema.ForType(n.Type, &schema.ForOptions{TypeSchemas: ts})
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
func fixNullableRefs(s *schema.Schema) {
	if s == nil {
		return
	}
	if s.Ref != "" && (len(s.Types) > 0 || s.Type != "") {
		ref := s.Ref
		s.Ref, s.Types, s.Type = "", nil, ""
		s.AnyOf = []*schema.Schema{{Ref: ref}, {Type: "null"}}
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
