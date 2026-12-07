package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nexckycort/personal-os/internal/protocol"
)

// fakeDaemon simulates approval handling and slow calls.
type fakeDaemon struct {
	mu       sync.Mutex
	actions  []protocol.Action
	approved map[string]bool
	calls    []protocol.ExecuteRequest
	// block, when set, makes Execute wait for ctx cancellation.
	block     bool
	cancelled atomic.Bool
}

func (f *fakeDaemon) Actions(context.Context, string, bool) (protocol.ActionList, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return protocol.ActionList{Actions: append([]protocol.Action(nil), f.actions...)}, nil
}

func (f *fakeDaemon) Execute(ctx context.Context, id string, req protocol.ExecuteRequest) (protocol.ExecuteResponse, error) {
	f.mu.Lock()
	f.calls = append(f.calls, req)
	block := f.block
	f.mu.Unlock()
	if block {
		<-ctx.Done()
		f.cancelled.Store(true)
		return protocol.ExecuteResponse{}, ctx.Err()
	}
	f.mu.Lock()
	defer f.mu.Unlock()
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

// rpcClient is a minimal in-process MCP client over pipes.
type rpcClient struct {
	t      *testing.T
	w      io.WriteCloser
	nextID atomic.Int64
	mu     sync.Mutex
	waits  map[string]chan message
	notifs chan message
	done   chan error
}

func startServer(t *testing.T, s *Server) *rpcClient {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	cr, sw := io.Pipe() // server → client
	sr, cw := io.Pipe() // client → server
	c := &rpcClient{t: t, w: cw, waits: map[string]chan message{}, notifs: make(chan message, 16), done: make(chan error, 1)}
	go func() {
		c.done <- s.Serve(ctx, sr, sw, 0)
		sw.Close()
	}()
	go func() {
		br := bufio.NewReader(cr)
		for {
			line, err := br.ReadBytes('\n')
			if err != nil {
				return
			}
			var m message
			if json.Unmarshal(line, &m) != nil {
				t.Errorf("server wrote invalid JSON: %q", line)
				continue
			}
			if m.Method != "" {
				c.notifs <- m
				continue
			}
			c.mu.Lock()
			ch := c.waits[idKey(m.ID)]
			c.mu.Unlock()
			if ch != nil {
				ch <- m
			} else {
				c.notifs <- m // unsolicited (e.g. parse error with id null)
			}
		}
	}()
	t.Cleanup(func() {
		cw.Close()
		cancel()
		select {
		case <-c.done:
		case <-time.After(5 * time.Second):
			t.Error("server did not stop")
		}
	})
	return c
}

func (c *rpcClient) send(raw string) {
	c.t.Helper()
	if _, err := io.WriteString(c.w, raw+"\n"); err != nil {
		c.t.Fatal(err)
	}
}

// start sends a request and returns a channel for its response.
func (c *rpcClient) start(method string, params any) (string, chan message) {
	c.t.Helper()
	id := strconv.FormatInt(c.nextID.Add(1), 10)
	ch := make(chan message, 1)
	c.mu.Lock()
	c.waits[id] = ch
	c.mu.Unlock()
	b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": json.Number(id), "method": method, "params": params})
	c.send(string(b))
	return id, ch
}

func (c *rpcClient) call(method string, params any) message {
	c.t.Helper()
	_, ch := c.start(method, params)
	select {
	case m := <-ch:
		return m
	case <-time.After(5 * time.Second):
		c.t.Fatalf("no response to %s", method)
		return message{}
	}
}

func (c *rpcClient) initialize() {
	c.t.Helper()
	r := c.call("initialize", map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{}, "clientInfo": map[string]any{"name": "test", "version": "1"}})
	if r.Error != nil {
		c.t.Fatalf("initialize: %v", r.Error)
	}
	c.send(`{"jsonrpc":"2.0","method":"notifications/initialized"}`)
}

func (c *rpcClient) callTool(name string, args any) CallToolResult {
	c.t.Helper()
	r := c.call("tools/call", map[string]any{"name": name, "arguments": args})
	if r.Error != nil {
		c.t.Fatalf("tools/call %s: %v", name, r.Error)
	}
	var res CallToolResult
	if err := json.Unmarshal(r.Result, &res); err != nil {
		c.t.Fatal(err)
	}
	return res
}

func (c *rpcClient) listTools() []Tool {
	c.t.Helper()
	r := c.call("tools/list", nil)
	if r.Error != nil {
		c.t.Fatalf("tools/list: %v", r.Error)
	}
	var res struct {
		Tools []Tool `json:"tools"`
	}
	if err := json.Unmarshal(r.Result, &res); err != nil {
		c.t.Fatal(err)
	}
	return res.Tools
}

func TestInitializeNegotiation(t *testing.T) {
	c := startServer(t, New(&fakeDaemon{}, quiet))
	for _, tc := range []struct{ asked, want string }{
		{"2025-06-18", "2025-06-18"},
		{"2024-11-05", "2024-11-05"},
		{"2099-01-01", SupportedVersions[0]},
	} {
		r := c.call("initialize", map[string]any{"protocolVersion": tc.asked, "capabilities": map[string]any{}, "clientInfo": map[string]any{"name": "t", "version": "1"}})
		var res initializeResult
		if r.Error != nil || json.Unmarshal(r.Result, &res) != nil {
			t.Fatalf("initialize: %+v", r)
		}
		if res.ProtocolVersion != tc.want {
			t.Errorf("asked %s got %s want %s", tc.asked, res.ProtocolVersion, tc.want)
		}
		if res.ServerInfo["name"] != "personal-os" || res.Capabilities["tools"] == nil {
			t.Errorf("bad initialize result: %+v", res)
		}
	}
}

func TestProtocolErrors(t *testing.T) {
	c := startServer(t, New(&fakeDaemon{actions: []protocol.Action{act("system.memory", protocol.RiskRead, true, protocol.Available)}}, quiet))

	// Before initialize, tools/* are refused but ping works.
	if r := c.call("tools/list", nil); r.Error == nil || r.Error.Code != codeNotInitialized {
		t.Fatalf("tools/list before init: %+v", r)
	}
	if r := c.call("ping", nil); r.Error != nil {
		t.Fatalf("ping: %+v", r.Error)
	}
	c.initialize()

	if r := c.call("bogus/method", nil); r.Error == nil || r.Error.Code != codeMethodNotFound {
		t.Fatalf("unknown method: %+v", r)
	}
	if r := c.call("tools/call", map[string]any{"name": "system_memory", "arguments": []int{1}}); r.Error == nil || r.Error.Code != codeInvalidParams {
		t.Fatalf("non-object arguments: %+v", r)
	}
	if r := c.call("tools/call", map[string]any{"name": "nope"}); r.Error == nil || r.Error.Code != codeInvalidParams {
		t.Fatalf("unknown tool: %+v", r)
	}
	if r := c.call("tools/call", map[string]any{"name": 5}); r.Error == nil || r.Error.Code != codeInvalidParams {
		t.Fatalf("wrong param type: %+v", r)
	}

	// Malformed JSON → parse error with id null.
	c.send(`{"jsonrpc":"2.0","id":1,"method":`)
	select {
	case m := <-c.notifs:
		if m.Error == nil || m.Error.Code != codeParseError || string(m.ID) != "null" {
			t.Fatalf("parse error: %+v", m)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no parse error")
	}

	// A notification gets no response; the next request is still answered.
	c.send(`{"jsonrpc":"2.0","method":"notifications/unknown"}`)
	if r := c.call("ping", nil); r.Error != nil {
		t.Fatal(r.Error)
	}
	select {
	case m := <-c.notifs:
		t.Fatalf("unexpected message after notification: %+v", m)
	default:
	}
}

func TestCancellation(t *testing.T) {
	f := &fakeDaemon{actions: []protocol.Action{act("system.memory", protocol.RiskRead, true, protocol.Available)}, block: true}
	c := startServer(t, New(f, quiet))
	c.initialize()
	id, ch := c.start("tools/call", map[string]any{"name": "system_memory", "arguments": map[string]any{}})
	deadline := time.Now().Add(5 * time.Second)
	for {
		f.mu.Lock()
		n := len(f.calls)
		f.mu.Unlock()
		if n > 0 || time.Now().After(deadline) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	c.send(`{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":` + id + `,"reason":"test"}}`)
	select {
	case <-ch: // a response after cancellation is allowed; the call must end
	case <-time.After(5 * time.Second):
		t.Fatal("cancelled call did not finish")
	}
	if !f.cancelled.Load() {
		t.Fatal("daemon call was not cancelled")
	}
}

func TestApprovalFlowOverMCP(t *testing.T) {
	f := &fakeDaemon{actions: []protocol.Action{act("power.reboot", protocol.RiskDangerous, true, protocol.Available)}, approved: map[string]bool{}}
	c := startServer(t, New(f, quiet))
	c.initialize()

	res := c.callTool("power_reboot", map[string]any{"volume": 1})
	if !res.IsError || !strings.Contains(res.Content[0].Text, "apr_x") {
		t.Fatalf("first call: %+v", res)
	}
	// Still pending: tool reports it, approval stays usable.
	if res = c.callTool(ExecuteApprovedTool, map[string]any{"approval_id": "apr_x"}); !res.IsError {
		t.Fatalf("pending: %+v", res)
	}
	f.mu.Lock()
	f.approved["apr_x"] = true
	f.mu.Unlock()
	if res = c.callTool(ExecuteApprovedTool, map[string]any{"approval_id": "apr_x"}); res.IsError {
		t.Fatalf("approved: %+v", res)
	}
	f.mu.Lock()
	last := f.calls[len(f.calls)-1]
	f.mu.Unlock()
	if last.ApprovalID != "apr_x" || string(last.Input) != `{"volume":1}` {
		t.Fatalf("re-sent request = %+v (input %s)", last, last.Input)
	}
	// Consumed: unknown to the session now.
	if res = c.callTool(ExecuteApprovedTool, map[string]any{"approval_id": "apr_x"}); !res.IsError {
		t.Fatal("approval reuse should fail locally")
	}
	if res = c.callTool(ExecuteApprovedTool, map[string]any{"approval_id": "apr_other"}); !res.IsError {
		t.Fatal("unknown approval should fail")
	}
}

func TestRefreshListChanged(t *testing.T) {
	f := &fakeDaemon{actions: []protocol.Action{
		act("system.memory", protocol.RiskRead, true, protocol.Available),
		act("system.uptime", protocol.RiskRead, true, protocol.Available),
	}}
	s := New(f, quiet)
	c := startServer(t, s)
	c.initialize()
	if got := len(c.listTools()); got != 2 {
		t.Fatalf("tools = %d", got)
	}
	f.mu.Lock()
	f.actions = f.actions[:1]
	f.mu.Unlock()
	if err := s.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	select {
	case m := <-c.notifs:
		if m.Method != "notifications/tools/list_changed" {
			t.Fatalf("got %+v", m)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no list_changed notification")
	}
	tools := c.listTools()
	if len(tools) != 1 || tools[0].Name != "system_memory" {
		t.Fatalf("tools after refresh: %+v", tools)
	}
	// No change → no notification.
	if err := s.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	select {
	case m := <-c.notifs:
		t.Fatalf("unexpected %+v", m)
	case <-time.After(100 * time.Millisecond):
	}
}

func FuzzDecodeMessage(f *testing.F) {
	for _, s := range []string{
		`{"jsonrpc":"2.0","id":1,"method":"ping"}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":"a","result":{}}`,
		`[{"jsonrpc":"2.0"}]`, `{`, ``, `{"jsonrpc":"1.0","id":null}`,
	} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, b []byte) {
		m, err := decodeMessage(b)
		if err == nil && m != nil && m.Method == "" && len(m.ID) == 0 {
			t.Fatalf("accepted message without method or id: %q", b)
		}
	})
}
