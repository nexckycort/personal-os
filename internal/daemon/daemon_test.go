package daemon

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/nexckycort/personal-os/internal/actions"
	"github.com/nexckycort/personal-os/internal/config"
	"github.com/nexckycort/personal-os/internal/protocol"
	"github.com/nexckycort/personal-os/internal/security"
)

// harness runs the daemon API in-process. Requests carry the caller
// identity in test-only headers that a wrapping middleware converts into the
// context identity normally derived from SO_PEERCRED.
type harness struct {
	t    *testing.T
	core *Core
	srv  *httptest.Server
	ran  map[string]int
}

const (
	hdrKind        = "X-Test-Kind"
	hdrPID         = "X-Test-PID"
	hdrInteractive = "X-Test-Interactive"
)

type caller struct {
	kind        string
	pid         int
	interactive bool
}

var (
	humanCLI = caller{security.KindCLI, 100, true}
	batchCLI = caller{security.KindCLI, 101, false}
	agent    = caller{security.KindMCP, 200, false}
	stranger = caller{security.KindUnknown, 300, false}
	dash     = caller{security.KindDashboard, 400, false}
)

type dangerIn struct {
	Target string `json:"target"`
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	dir := t.TempDir()
	paths := config.Paths{
		ConfigDir: filepath.Join(dir, "cfg"), ConfigFile: filepath.Join(dir, "cfg", "config.toml"),
		DataDir: filepath.Join(dir, "data"), Database: filepath.Join(dir, "data", "pc.db"),
		StateDir: filepath.Join(dir, "state"), CacheDir: filepath.Join(dir, "cache"),
		RuntimeDir: filepath.Join(dir, "run"), Socket: filepath.Join(dir, "run", "d.sock"),
	}
	ctx, cancel := context.WithCancel(context.Background())
	log := slog.New(slog.DiscardHandler)
	core, err := Build(ctx, Options{Paths: paths, Config: config.Default(), Log: log}, DefaultDeps())
	if err != nil {
		t.Fatal(err)
	}
	h := &harness{t: t, core: core, ran: map[string]int{}}

	// Test-only actions on this instance's registry.
	actions.Register(core.Registry, actions.Definition{
		ID: "test.danger", Category: "test", Risk: protocol.RiskDangerous, Permissions: []string{"processes.terminate"},
	}, func(ctx context.Context, in dangerIn, _ *actions.Exec) (map[string]string, error) {
		h.ran[in.Target]++
		return map[string]string{"done": in.Target}, nil
	})
	actions.Register(core.Registry, actions.Definition{
		ID: "test.write", Category: "test", Risk: protocol.RiskWrite, Permissions: []string{"audio.write"},
	}, func(ctx context.Context, _ actions.Empty, _ *actions.Exec) (actions.Empty, error) {
		return actions.Empty{}, nil
	})
	actions.Register(core.Registry, actions.Definition{
		ID: "test.block", Category: "test", Risk: protocol.RiskRead, Permissions: []string{"system.read"}, Mode: protocol.ModeTask, Timeout: time.Minute,
	}, func(ctx context.Context, _ actions.Empty, x *actions.Exec) (actions.Empty, error) {
		x.ReportProgress(0.5, "waiting")
		<-ctx.Done()
		return actions.Empty{}, ctx.Err()
	})

	inject := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		pid, _ := strconv.Atoi(r.Header.Get(hdrPID))
		kind := r.Header.Get(hdrKind)
		id := security.Identity{Kind: kind, PID: pid, UID: os.Getuid(), ID: fmt.Sprintf("%s:%d", kind, pid), Interactive: r.Header.Get(hdrInteractive) == "1"}
		dashboardIdentity(core.API.Handler()).ServeHTTP(w, r.WithContext(security.WithIdentity(r.Context(), id)))
	})
	h.srv = httptest.NewServer(inject)
	t.Cleanup(func() {
		h.srv.Close()
		cancel()
		core.Tasks.Wait(5 * time.Second)
		core.DB.Close()
	})
	return h
}

func (h *harness) do(c caller, method, path string, body any, out any) int {
	h.t.Helper()
	var rdr io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rdr = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, h.srv.URL+path, rdr)
	req.Header.Set(hdrKind, c.kind)
	req.Header.Set(hdrPID, strconv.Itoa(c.pid))
	if c.interactive {
		req.Header.Set(hdrInteractive, "1")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		h.t.Fatal(err)
	}
	defer resp.Body.Close()
	if out != nil {
		json.NewDecoder(resp.Body).Decode(out)
	}
	return resp.StatusCode
}

func (h *harness) exec(c caller, id string, input any, approvalID string) protocol.ExecuteResponse {
	h.t.Helper()
	req := protocol.ExecuteRequest{ApprovalID: approvalID}
	if input != nil {
		req.Input, _ = json.Marshal(input)
	}
	var resp protocol.ExecuteResponse
	h.do(c, http.MethodPost, "/v1/actions/"+id+"/execute", req, &resp)
	return resp
}

func (h *harness) resolve(c caller, id string, approve bool) (int, *protocol.Error) {
	verb := "reject"
	if approve {
		verb = "approve"
	}
	var raw json.RawMessage
	code := h.do(c, http.MethodPost, "/v1/approvals/"+id+"/"+verb, nil, &raw)
	var eb protocol.ErrorBody
	json.Unmarshal(raw, &eb)
	return code, eb.Error
}

func errCode(r protocol.ExecuteResponse) string {
	if r.Error == nil {
		return ""
	}
	return r.Error.Code
}

func TestPermissionEscalation(t *testing.T) {
	h := newHarness(t)
	if r := h.exec(agent, "test.write", nil, ""); errCode(r) != protocol.CodePermissionDenied {
		t.Fatalf("mcp write: %+v", r)
	}
	if r := h.exec(agent, "test.danger", dangerIn{"x"}, ""); errCode(r) != protocol.CodePermissionDenied {
		t.Fatalf("mcp dangerous: %+v", r)
	}
	if r := h.exec(stranger, "system.memory", nil, ""); r.Status != protocol.ExecCompleted {
		t.Fatalf("unknown kind should read system: %+v", r.Error)
	}
	if r := h.exec(stranger, "test.write", nil, ""); errCode(r) != protocol.CodePermissionDenied {
		t.Fatalf("unknown kind write: %+v", r)
	}
	if code := h.do(stranger, http.MethodGet, "/v1/audit", nil, nil); code != http.StatusForbidden {
		t.Fatalf("unknown kind audit: %d", code)
	}
	if h.ran["x"] != 0 {
		t.Fatal("handler ran despite denial")
	}
}

func TestApprovalFlowAndReplay(t *testing.T) {
	h := newHarness(t)
	r := h.exec(humanCLI, "test.danger", dangerIn{"a"}, "")
	if r.Status != protocol.ExecApprovalRequired || r.Approval == nil {
		t.Fatalf("expected approval_required: %+v", r)
	}
	apr := r.Approval.ID

	if code, e := h.resolve(agent, apr, true); code != http.StatusForbidden || e == nil {
		t.Fatalf("mcp approved: %d", code)
	}
	if code, _ := h.resolve(batchCLI, apr, true); code != http.StatusForbidden {
		t.Fatalf("non-interactive cli approved: %d", code)
	}
	if code, e := h.resolve(humanCLI, apr, true); code != http.StatusOK {
		t.Fatalf("approve: %d %v", code, e)
	}
	// Bound to the input.
	if r := h.exec(humanCLI, "test.danger", dangerIn{"b"}, apr); errCode(r) != protocol.CodeApprovalInvalid {
		t.Fatalf("different input: %+v", r.Error)
	}
	// Bound to the requester.
	other := humanCLI
	other.pid = 999
	if r := h.exec(other, "test.danger", dangerIn{"a"}, apr); errCode(r) != protocol.CodeApprovalInvalid {
		t.Fatalf("different requester: %+v", r.Error)
	}
	if r := h.exec(humanCLI, "test.danger", dangerIn{"a"}, apr); r.Status != protocol.ExecCompleted {
		t.Fatalf("approved execution: %+v", r.Error)
	}
	// Replay.
	if r := h.exec(humanCLI, "test.danger", dangerIn{"a"}, apr); errCode(r) != protocol.CodeApprovalInvalid {
		t.Fatalf("replay: %+v", r.Error)
	}
	if h.ran["a"] != 1 || h.ran["b"] != 0 {
		t.Fatalf("ran: %v", h.ran)
	}
}

func TestApprovalRejectedAndPending(t *testing.T) {
	h := newHarness(t)
	r := h.exec(humanCLI, "test.danger", dangerIn{"z"}, "")
	apr := r.Approval.ID
	if r := h.exec(humanCLI, "test.danger", dangerIn{"z"}, apr); errCode(r) != protocol.CodeApprovalRequired {
		t.Fatalf("pending approval used: %+v", r.Error)
	}
	if code, _ := h.resolve(humanCLI, apr, false); code != http.StatusOK {
		t.Fatalf("reject: %d", code)
	}
	if r := h.exec(humanCLI, "test.danger", dangerIn{"z"}, apr); errCode(r) != protocol.CodeApprovalRejected {
		t.Fatalf("rejected approval used: %+v", r.Error)
	}
	if code, _ := h.resolve(humanCLI, apr, true); code != http.StatusConflict {
		t.Fatalf("re-resolve: %d", code)
	}
	if h.ran["z"] != 0 {
		t.Fatal("rejected action ran")
	}
}

func TestDashboardCanApproveOwnRequest(t *testing.T) {
	h := newHarness(t)
	r := h.exec(dash, "test.danger", dangerIn{"d"}, "")
	if r.Approval == nil {
		t.Fatalf("expected approval: %+v", r)
	}
	if code, e := h.resolve(dash, r.Approval.ID, true); code != http.StatusOK {
		t.Fatalf("dashboard approve: %d %v", code, e)
	}
	if r := h.exec(dash, "test.danger", dangerIn{"d"}, r.Approval.ID); r.Status != protocol.ExecCompleted {
		t.Fatalf("dashboard exec: %+v", r.Error)
	}
}

func TestGrantsOnlyFromInteractiveCLI(t *testing.T) {
	h := newHarness(t)
	g := protocol.GrantRequest{Subject: security.KindMCP, Permission: "audio.write"}
	for _, c := range []caller{agent, dash, batchCLI} {
		if code := h.do(c, http.MethodPost, "/v1/permissions/grants", g, nil); code != http.StatusForbidden {
			t.Fatalf("%s granted: %d", c.kind, code)
		}
	}
	if code := h.do(humanCLI, http.MethodPost, "/v1/permissions/grants", protocol.GrantRequest{Subject: "mcp", Permission: "bogus.perm"}, nil); code != http.StatusBadRequest {
		t.Fatalf("unknown permission: %d", code)
	}
	if code := h.do(humanCLI, http.MethodPost, "/v1/permissions/grants", g, nil); code != http.StatusOK {
		t.Fatalf("grant: %d", code)
	}
	if r := h.exec(agent, "test.write", nil, ""); r.Status != protocol.ExecCompleted {
		t.Fatalf("after grant: %+v", r.Error)
	}
	if code := h.do(humanCLI, http.MethodPost, "/v1/permissions/revocations", g, nil); code != http.StatusOK {
		t.Fatalf("revoke: %d", code)
	}
	if r := h.exec(agent, "test.write", nil, ""); errCode(r) != protocol.CodePermissionDenied {
		t.Fatalf("after revoke: %+v", r)
	}
}

func TestDashboardOnBehalfOfOnlyForDashboard(t *testing.T) {
	h := newHarness(t)
	var info protocol.Info
	req, _ := http.NewRequest(http.MethodGet, h.srv.URL+"/v1/info", nil)
	req.Header.Set(hdrKind, security.KindMCP)
	req.Header.Set(hdrPID, "5")
	req.Header.Set(protocol.HeaderOnBehalfOf, "web:evil")
	req.Header.Set(protocol.HeaderRemote, "1")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	json.NewDecoder(resp.Body).Decode(&info)
	resp.Body.Close()
	if info.Client.Kind != security.KindMCP {
		t.Fatalf("non-dashboard peer rewrote identity: %+v", info.Client)
	}

	req, _ = http.NewRequest(http.MethodGet, h.srv.URL+"/v1/info", nil)
	req.Header.Set(hdrKind, security.KindDashboard)
	req.Header.Set(hdrPID, "6")
	req.Header.Set(protocol.HeaderOnBehalfOf, "phone-1")
	req.Header.Set(protocol.HeaderRemote, "1")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	json.NewDecoder(resp.Body).Decode(&info)
	resp.Body.Close()
	if info.Client.Kind != security.KindDashboardRemote || info.Client.ID != "dashboard_remote:phone-1" {
		t.Fatalf("dashboard remote identity: %+v", info.Client)
	}
}

func TestEventsFilteredByPermission(t *testing.T) {
	h := newHarness(t)
	req, _ := http.NewRequest(http.MethodGet, h.srv.URL+"/v1/events", nil)
	req.Header.Set(hdrKind, security.KindMCP)
	req.Header.Set(hdrPID, "7")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	resp, err := http.DefaultClient.Do(req.WithContext(ctx))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	sc := bufio.NewScanner(resp.Body)
	sc.Scan() // ": connected"
	h.core.Bus.Publish("approval.requested", map[string]string{"secret": "1"})
	h.core.Bus.Publish("audit.secret", nil)
	h.core.Bus.Publish("system.metrics.updated", map[string]int{"cpu": 1})
	var types []string
	for sc.Scan() {
		if v, ok := strings.CutPrefix(sc.Text(), "event: "); ok {
			types = append(types, v)
			if v == "system.metrics.updated" {
				break
			}
		}
	}
	if len(types) != 1 || types[0] != "system.metrics.updated" {
		t.Fatalf("mcp received %v", types)
	}
}

func TestOversizedRequest(t *testing.T) {
	h := newHarness(t)
	body := `{"input":{"target":"` + strings.Repeat("a", protocol.MaxRequestBytes) + `"}}`
	req, _ := http.NewRequest(http.MethodPost, h.srv.URL+"/v1/actions/test.danger/execute", strings.NewReader(body))
	req.Header.Set(hdrKind, security.KindCLI)
	req.Header.Set(hdrPID, "8")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("status %d", resp.StatusCode)
	}
}

func TestTaskCancel(t *testing.T) {
	h := newHarness(t)
	r := h.exec(humanCLI, "test.block", nil, "")
	if r.Status != protocol.ExecAccepted || r.TaskID == "" {
		t.Fatalf("task start: %+v", r)
	}
	// The task must survive the client request finishing.
	time.Sleep(50 * time.Millisecond)
	var task protocol.Task
	h.do(humanCLI, http.MethodGet, "/v1/tasks/"+r.TaskID, nil, &task)
	if task.Status != protocol.TaskRunning {
		t.Fatalf("task status %s", task.Status)
	}
	if code := h.do(agent, http.MethodPost, "/v1/tasks/"+r.TaskID+"/cancel", nil, nil); code != http.StatusForbidden {
		t.Fatalf("mcp cancelled a task: %d", code)
	}
	if code := h.do(humanCLI, http.MethodPost, "/v1/tasks/"+r.TaskID+"/cancel", nil, nil); code != http.StatusAccepted {
		t.Fatalf("cancel: %d", code)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		h.do(humanCLI, http.MethodGet, "/v1/tasks/"+r.TaskID, nil, &task)
		if task.Status == protocol.TaskCancelled {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("task not cancelled: %s", task.Status)
}

func TestAuditRecordsExecutions(t *testing.T) {
	h := newHarness(t)
	h.exec(humanCLI, "system.memory", nil, "")
	h.exec(agent, "test.write", nil, "")
	var l protocol.AuditList
	h.do(humanCLI, http.MethodGet, "/v1/audit?limit=10", nil, &l)
	if len(l.Entries) != 2 {
		t.Fatalf("entries: %+v", l.Entries)
	}
	if l.Entries[0].ActionID != "test.write" || l.Entries[0].ErrorCode != protocol.CodePermissionDenied || l.Entries[0].ClientKind != security.KindMCP {
		t.Fatalf("latest entry: %+v", l.Entries[0])
	}
	if l.Entries[0].InputHash == "" {
		t.Fatal("input hash not recorded")
	}
}
