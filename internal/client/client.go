// Package client is the Go client of the daemon's internal API over the Unix
// socket. The CLI, dashboard server and MCP server all use it.
package client

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/nexckycort/personal-os/internal/protocol"
	"github.com/nexckycort/personal-os/internal/transport"
)

// ErrDaemonUnavailable means the socket could not be reached.
var ErrDaemonUnavailable = errors.New("daemon unavailable")

// UnavailableError wraps connection failures with guidance.
type UnavailableError struct {
	Socket string
	Err    error
}

func (e *UnavailableError) Error() string {
	return fmt.Sprintf("Personal OS daemon is not running (socket %s): %v\n\nStart it with:\n  pc daemon start      # systemd user service\n  pc daemon serve      # foreground, for debugging", e.Socket, e.Err)
}

func (e *UnavailableError) Unwrap() error { return ErrDaemonUnavailable }

// Client talks to the daemon.
type Client struct {
	Socket string
	http   *http.Client
	stream *http.Client
	// Header is added to every request (the dashboard sets on-behalf-of).
	Header http.Header
}

// New returns a client for the socket. timeout bounds non-streaming calls.
func New(socket string, timeout time.Duration) *Client {
	tr := &http.Transport{DialContext: transport.Dialer(socket), MaxIdleConns: 8, IdleConnTimeout: 30 * time.Second}
	return &Client{
		Socket: socket,
		http:   &http.Client{Transport: tr, Timeout: timeout},
		stream: &http.Client{Transport: tr},
		Header: http.Header{},
	}
}

// WithHeader returns a shallow copy with an extra header (thread-safe use).
func (c *Client) WithHeader(k, v string) *Client {
	cp := *c
	cp.Header = c.Header.Clone()
	cp.Header.Set(k, v)
	return &cp
}

func (c *Client) do(ctx context.Context, hc *http.Client, method, path string, body any, out any) (int, error) {
	var rdr io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return 0, err
		}
		rdr = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://pc"+path, rdr)
	if err != nil {
		return 0, err
	}
	maps.Copy(req.Header, c.Header)
	req.Header.Set(protocol.HeaderProtocol, strconv.Itoa(protocol.Version))
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := hc.Do(req)
	if err != nil {
		if isConnErr(err) {
			return 0, &UnavailableError{Socket: c.Socket, Err: unwrapSyscall(err)}
		}
		if ctx.Err() != nil || errors.Is(err, context.DeadlineExceeded) {
			return 0, protocol.Errorf(protocol.CodeTimeout, "request to daemon timed out")
		}
		return 0, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	if err != nil {
		return resp.StatusCode, err
	}
	if resp.StatusCode >= 400 {
		// Execute returns an ExecuteResponse even on failure.
		if out != nil {
			if er, ok := out.(*protocol.ExecuteResponse); ok {
				if json.Unmarshal(b, er) == nil && er.Error != nil {
					return resp.StatusCode, nil
				}
			}
		}
		var eb protocol.ErrorBody
		if json.Unmarshal(b, &eb) == nil && eb.Error != nil {
			return resp.StatusCode, eb.Error
		}
		return resp.StatusCode, fmt.Errorf("daemon returned HTTP %d", resp.StatusCode)
	}
	if out != nil {
		if err := json.Unmarshal(b, out); err != nil {
			return resp.StatusCode, fmt.Errorf("decode response: %w", err)
		}
	}
	return resp.StatusCode, nil
}

func isConnErr(err error) bool {
	return errors.Is(err, syscall.ENOENT) || errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, syscall.EACCES)
}

func unwrapSyscall(err error) error {
	for _, e := range []error{syscall.ENOENT, syscall.ECONNREFUSED, syscall.EACCES} {
		if errors.Is(err, e) {
			return e
		}
	}
	return err
}

func (c *Client) get(ctx context.Context, path string, out any) error {
	_, err := c.do(ctx, c.http, http.MethodGet, path, nil, out)
	return err
}

// Health calls GET /v1/health.
func (c *Client) Health(ctx context.Context) (protocol.Health, error) {
	var h protocol.Health
	return h, c.get(ctx, "/v1/health", &h)
}

// Info calls GET /v1/info.
func (c *Client) Info(ctx context.Context) (protocol.Info, error) {
	var v protocol.Info
	return v, c.get(ctx, "/v1/info", &v)
}

// Capabilities calls GET /v1/capabilities.
func (c *Client) Capabilities(ctx context.Context) (protocol.Capabilities, error) {
	var v protocol.Capabilities
	return v, c.get(ctx, "/v1/capabilities", &v)
}

// Actions calls GET /v1/actions.
func (c *Client) Actions(ctx context.Context, category string, onlyAllowed bool) (protocol.ActionList, error) {
	q := url.Values{}
	if category != "" {
		q.Set("category", category)
	}
	if onlyAllowed {
		q.Set("allowed", "true")
	}
	var v protocol.ActionList
	return v, c.get(ctx, "/v1/actions?"+q.Encode(), &v)
}

// Action calls GET /v1/actions/{id}.
func (c *Client) Action(ctx context.Context, id string) (protocol.Action, error) {
	var v protocol.Action
	return v, c.get(ctx, "/v1/actions/"+url.PathEscape(id), &v)
}

// Execute runs an action. A failed action returns a response with Error set
// and a nil error; transport/API errors return a non-nil error.
func (c *Client) Execute(ctx context.Context, id string, req protocol.ExecuteRequest) (protocol.ExecuteResponse, error) {
	var v protocol.ExecuteResponse
	_, err := c.do(ctx, c.http, http.MethodPost, "/v1/actions/"+url.PathEscape(id)+"/execute", req, &v)
	return v, err
}

// Call executes an action with a typed input and decodes the output. Action
// failures are returned as *protocol.Error.
func (c *Client) Call(ctx context.Context, id string, input any, out any) error {
	var raw json.RawMessage
	if input != nil {
		b, err := json.Marshal(input)
		if err != nil {
			return err
		}
		raw = b
	}
	resp, err := c.Execute(ctx, id, protocol.ExecuteRequest{Input: raw})
	if err != nil {
		return err
	}
	if resp.Error != nil {
		return resp.Error
	}
	if out != nil && len(resp.Output) > 0 {
		return json.Unmarshal(resp.Output, out)
	}
	return nil
}

// Tasks calls GET /v1/tasks.
func (c *Client) Tasks(ctx context.Context, status, cursor string, limit int) (protocol.TaskList, error) {
	q := url.Values{}
	if status != "" {
		q.Set("status", status)
	}
	if cursor != "" {
		q.Set("cursor", cursor)
	}
	if limit > 0 {
		q.Set("limit", strconv.Itoa(limit))
	}
	var v protocol.TaskList
	return v, c.get(ctx, "/v1/tasks?"+q.Encode(), &v)
}

// Task calls GET /v1/tasks/{id}.
func (c *Client) Task(ctx context.Context, id string) (protocol.Task, error) {
	var v protocol.Task
	return v, c.get(ctx, "/v1/tasks/"+url.PathEscape(id), &v)
}

// CancelTask calls POST /v1/tasks/{id}/cancel.
func (c *Client) CancelTask(ctx context.Context, id string) (protocol.Task, error) {
	var v protocol.Task
	_, err := c.do(ctx, c.http, http.MethodPost, "/v1/tasks/"+url.PathEscape(id)+"/cancel", nil, &v)
	return v, err
}

// Approvals calls GET /v1/approvals.
func (c *Client) Approvals(ctx context.Context, pendingOnly bool) (protocol.ApprovalList, error) {
	path := "/v1/approvals"
	if pendingOnly {
		path += "?status=pending"
	}
	var v protocol.ApprovalList
	return v, c.get(ctx, path, &v)
}

// Approval calls GET /v1/approvals/{id}.
func (c *Client) Approval(ctx context.Context, id string) (protocol.Approval, error) {
	var v protocol.Approval
	return v, c.get(ctx, "/v1/approvals/"+url.PathEscape(id), &v)
}

// ResolveApproval approves or rejects.
func (c *Client) ResolveApproval(ctx context.Context, id string, approve bool) (protocol.Approval, error) {
	verb := "reject"
	if approve {
		verb = "approve"
	}
	var v protocol.Approval
	_, err := c.do(ctx, c.http, http.MethodPost, "/v1/approvals/"+url.PathEscape(id)+"/"+verb, nil, &v)
	return v, err
}

// AuditQuery filters audit entries.
type AuditQuery struct {
	Action, Client, Status, Cursor string
	Limit                          int
}

// Audit calls GET /v1/audit.
func (c *Client) Audit(ctx context.Context, q AuditQuery) (protocol.AuditList, error) {
	v := url.Values{}
	for k, s := range map[string]string{"action": q.Action, "client": q.Client, "status": q.Status, "cursor": q.Cursor} {
		if s != "" {
			v.Set(k, s)
		}
	}
	if q.Limit > 0 {
		v.Set("limit", strconv.Itoa(q.Limit))
	}
	var out protocol.AuditList
	return out, c.get(ctx, "/v1/audit?"+v.Encode(), &out)
}

// Permissions calls GET /v1/permissions.
func (c *Client) Permissions(ctx context.Context) (protocol.PermissionList, error) {
	var v protocol.PermissionList
	return v, c.get(ctx, "/v1/permissions", &v)
}

// SetGrant grants or revokes a permission.
func (c *Client) SetGrant(ctx context.Context, subject, perm string, grant bool) error {
	path := "/v1/permissions/revocations"
	if grant {
		path = "/v1/permissions/grants"
	}
	_, err := c.do(ctx, c.http, http.MethodPost, path, protocol.GrantRequest{Subject: subject, Permission: perm}, nil)
	return err
}

// Metrics calls GET /v1/metrics.
func (c *Client) Metrics(ctx context.Context) (map[string]any, error) {
	var v map[string]any
	return v, c.get(ctx, "/v1/metrics", &v)
}

// Events streams events until ctx is cancelled. fn returning an error stops
// the stream.
func (c *Client) Events(ctx context.Context, types []string, fn func(protocol.Event) error) error {
	path := "/v1/events"
	if len(types) > 0 {
		path += "?types=" + url.QueryEscape(strings.Join(types, ","))
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://pc"+path, nil)
	if err != nil {
		return err
	}
	maps.Copy(req.Header, c.Header)
	req.Header.Set(protocol.HeaderProtocol, strconv.Itoa(protocol.Version))
	resp, err := c.stream.Do(req)
	if err != nil {
		if isConnErr(err) {
			return &UnavailableError{Socket: c.Socket, Err: unwrapSyscall(err)}
		}
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		var eb protocol.ErrorBody
		if json.NewDecoder(resp.Body).Decode(&eb) == nil && eb.Error != nil {
			return eb.Error
		}
		return fmt.Errorf("events: HTTP %d", resp.StatusCode)
	}
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		line := sc.Text()
		data, ok := strings.CutPrefix(line, "data: ")
		if !ok {
			continue
		}
		var ev protocol.Event
		if err := json.Unmarshal([]byte(data), &ev); err != nil {
			continue
		}
		if err := fn(ev); err != nil {
			return err
		}
	}
	if ctx.Err() != nil {
		return nil
	}
	return sc.Err()
}
