package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/nexckycort/personal-os/internal/actions"
	"github.com/nexckycort/personal-os/internal/approvals"
	"github.com/nexckycort/personal-os/internal/audit"
	"github.com/nexckycort/personal-os/internal/buildinfo"
	"github.com/nexckycort/personal-os/internal/events"
	"github.com/nexckycort/personal-os/internal/permissions"
	"github.com/nexckycort/personal-os/internal/protocol"
	"github.com/nexckycort/personal-os/internal/security"
	"github.com/nexckycort/personal-os/internal/tasks"
)

// API serves the internal HTTP API over the Unix socket.
type API struct {
	Dispatcher  *Dispatcher
	Registry    *actions.Registry
	Permissions *permissions.Engine
	Approvals   *approvals.Store
	Audit       *audit.Log
	Tasks       *tasks.Manager
	Bus         *events.Bus
	Log         *slog.Logger
	Environment func(ctx context.Context) map[string]any
	InfoBase    protocol.Info
	StartedAt   time.Time
	MaxInFlight int

	inFlight atomic.Int64
	requests atomic.Uint64
}

type ctxRequestID struct{}

func requestID(ctx context.Context) string {
	s, _ := ctx.Value(ctxRequestID{}).(string)
	return s
}

// Handler returns the root handler with middleware applied.
func (a *API) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/health", a.health)
	mux.HandleFunc("GET /v1/info", a.info)
	mux.HandleFunc("GET /v1/capabilities", a.capabilities)
	mux.HandleFunc("GET /v1/actions", a.listActions)
	mux.HandleFunc("GET /v1/actions/{id}", a.getAction)
	mux.HandleFunc("POST /v1/actions/{id}/execute", a.execute)
	mux.HandleFunc("GET /v1/tasks", a.listTasks)
	mux.HandleFunc("GET /v1/tasks/{id}", a.getTask)
	mux.HandleFunc("POST /v1/tasks/{id}/cancel", a.cancelTask)
	mux.HandleFunc("GET /v1/events", a.events)
	mux.HandleFunc("GET /v1/metrics", a.metrics)
	mux.HandleFunc("GET /v1/approvals", a.listApprovals)
	mux.HandleFunc("GET /v1/approvals/{id}", a.getApproval)
	mux.HandleFunc("POST /v1/approvals/{id}/approve", a.resolveApproval(true))
	mux.HandleFunc("POST /v1/approvals/{id}/reject", a.resolveApproval(false))
	mux.HandleFunc("GET /v1/audit", a.listAudit)
	mux.HandleFunc("GET /v1/permissions", a.listPermissions)
	mux.HandleFunc("POST /v1/permissions/grants", a.grant(true))
	mux.HandleFunc("POST /v1/permissions/revocations", a.grant(false))
	return a.middleware(mux)
}

func (a *API) middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a.requests.Add(1)
		rid := approvals.NewID("req")
		ctx := context.WithValue(r.Context(), ctxRequestID{}, rid)
		w.Header().Set(protocol.HeaderRequestID, rid)
		w.Header().Set(protocol.HeaderProtocol, strconv.Itoa(protocol.Version))

		if _, ok := security.FromContext(ctx); !ok {
			writeErr(w, rid, protocol.Errorf(protocol.CodeUnauthenticated, "peer credentials unavailable"))
			return
		}
		if v := r.Header.Get(protocol.HeaderProtocol); v != "" && v != strconv.Itoa(protocol.Version) {
			writeErr(w, rid, protocol.Errorf(protocol.CodeProtocolMismatch, "client speaks protocol %s, daemon speaks %d; upgrade pc", v, protocol.Version))
			return
		}
		if n := a.inFlight.Add(1); a.MaxInFlight > 0 && n > int64(a.MaxInFlight) && r.URL.Path != "/v1/health" {
			a.inFlight.Add(-1)
			writeErr(w, rid, protocol.Errorf(protocol.CodeBusy, "too many concurrent requests"))
			return
		}
		defer a.inFlight.Add(-1)
		r.Body = http.MaxBytesReader(w, r.Body, protocol.MaxRequestBytes)
		defer func() {
			if p := recover(); p != nil {
				if err, ok := p.(error); ok && errors.Is(err, http.ErrAbortHandler) {
					panic(p)
				}
				a.Log.Error("handler panic", "request_id", rid, "panic", fmt.Sprint(p))
				writeErr(w, rid, protocol.Errorf(protocol.CodeInternal, "internal error"))
			}
		}()
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	// The status line is already sent; an encode error means the client went
	// away, which there is nothing left to report to.
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, rid string, err error) {
	pe := protocol.AsError(err)
	writeJSON(w, protocol.HTTPStatus(pe.Code), protocol.ErrorBody{Error: pe, RequestID: rid})
}

func identity(r *http.Request) security.Identity {
	id, _ := security.FromContext(r.Context())
	return id
}

func (a *API) require(w http.ResponseWriter, r *http.Request, perms ...string) bool {
	if err := a.Permissions.Check(r.Context(), identity(r), perms); err != nil {
		writeErr(w, requestID(r.Context()), err)
		return false
	}
	return true
}

func (a *API) health(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, protocol.Health{
		Status: "ok", Version: buildinfo.Version, Protocol: protocol.Version,
		PID: a.InfoBase.Client.PID, StartedAt: a.StartedAt, UptimeSec: int64(time.Since(a.StartedAt).Seconds()),
	})
}

func (a *API) info(w http.ResponseWriter, r *http.Request) {
	id := identity(r)
	info := a.InfoBase
	info.Actions = len(a.Registry.List())
	info.StartedAt = a.StartedAt
	info.Client = protocol.ClientInfo{ID: id.ID, Kind: id.Kind, PID: id.PID, UID: id.UID, Interactive: id.Interactive}
	writeJSON(w, http.StatusOK, info)
}

func (a *API) capabilities(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	byCap := map[string][]string{}
	for _, act := range a.Registry.List() {
		byCap[act.Def.Capability] = append(byCap[act.Def.Capability], act.Def.ID)
	}
	out := protocol.Capabilities{Capabilities: []protocol.Capability{}}
	if a.Environment != nil {
		out.Environment = a.Environment(ctx)
	}
	for _, c := range a.Registry.Capabilities() {
		acts := byCap[c.ID]
		if acts == nil {
			acts = []string{}
		}
		out.Capabilities = append(out.Capabilities, protocol.Capability{
			ID: c.ID, Description: c.Description, Availability: actions.CheckCapability(ctx, c), Actions: acts,
		})
	}
	writeJSON(w, http.StatusOK, out)
}

func (a *API) describe(ctx context.Context, act *actions.Action, eff map[string]bool) protocol.Action {
	d := a.Registry.Describe(ctx, act)
	d.Allowed = true
	for _, p := range act.Def.Permissions {
		if !eff[p] {
			d.Allowed = false
		}
	}
	return d
}

func (a *API) listActions(w http.ResponseWriter, r *http.Request) {
	eff, err := a.Permissions.Effective(r.Context(), identity(r))
	if err != nil {
		writeErr(w, requestID(r.Context()), err)
		return
	}
	cat := r.URL.Query().Get("category")
	onlyAllowed := r.URL.Query().Get("allowed") == "true"
	out := protocol.ActionList{Actions: []protocol.Action{}}
	for _, act := range a.Registry.List() {
		if cat != "" && act.Def.Category != cat {
			continue
		}
		d := a.describe(r.Context(), act, eff)
		if onlyAllowed && !d.Allowed {
			continue
		}
		out.Actions = append(out.Actions, d)
	}
	writeJSON(w, http.StatusOK, out)
}

func (a *API) getAction(w http.ResponseWriter, r *http.Request) {
	act, ok := a.Registry.Get(r.PathValue("id"))
	if !ok {
		writeErr(w, requestID(r.Context()), protocol.Errorf(protocol.CodeActionNotFound, "unknown action %q", r.PathValue("id")))
		return
	}
	eff, err := a.Permissions.Effective(r.Context(), identity(r))
	if err != nil {
		writeErr(w, requestID(r.Context()), err)
		return
	}
	writeJSON(w, http.StatusOK, a.describe(r.Context(), act, eff))
}

func (a *API) execute(w http.ResponseWriter, r *http.Request) {
	rid := requestID(r.Context())
	var req protocol.ExecuteRequest
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		if _, ok := errors.AsType[*http.MaxBytesError](err); ok {
			writeErr(w, rid, protocol.Errorf(protocol.CodeTooLarge, "request body exceeds %d bytes", protocol.MaxRequestBytes))
			return
		}
		writeErr(w, rid, protocol.Errorf(protocol.CodeInvalidRequest, "invalid request body: %v", err))
		return
	}
	resp := a.Dispatcher.Execute(r.Context(), identity(r), rid, r.PathValue("id"), req)
	status := http.StatusOK
	switch resp.Status {
	case protocol.ExecAccepted:
		status = http.StatusAccepted
	case protocol.ExecApprovalRequired:
		status = http.StatusAccepted
	case protocol.ExecFailed:
		status = protocol.HTTPStatus(resp.Error.Code)
	}
	writeJSON(w, status, resp)
}

func (a *API) listTasks(w http.ResponseWriter, r *http.Request) {
	if !a.require(w, r, "tasks.read") {
		return
	}
	q := r.URL.Query()
	limit, _ := strconv.Atoi(q.Get("limit"))
	out, err := a.Tasks.List(r.Context(), q.Get("status"), q.Get("cursor"), limit)
	if err != nil {
		writeErr(w, requestID(r.Context()), err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (a *API) getTask(w http.ResponseWriter, r *http.Request) {
	if !a.require(w, r, "tasks.read") {
		return
	}
	t, err := a.Tasks.Get(r.Context(), r.PathValue("id"))
	if err != nil {
		writeErr(w, requestID(r.Context()), err)
		return
	}
	writeJSON(w, http.StatusOK, t)
}

func (a *API) cancelTask(w http.ResponseWriter, r *http.Request) {
	if !a.require(w, r, "tasks.cancel") {
		return
	}
	if err := a.Tasks.Cancel(r.Context(), r.PathValue("id")); err != nil {
		writeErr(w, requestID(r.Context()), err)
		return
	}
	t, _ := a.Tasks.Get(r.Context(), r.PathValue("id"))
	writeJSON(w, http.StatusAccepted, t)
}

// eventPermissions maps event type prefixes to the permission required to
// observe them.
var eventPermissions = map[string]string{
	"system.":     "system.read",
	"action.":     "audit.read",
	"task.":       "tasks.read",
	"approval.":   "approvals.read",
	"workspace.":  "workspace.read",
	"automation.": "automation.read",
	"network.":    "network.read",
	"audio.":      "audio.read",
}

func eventAllowed(t string, eff map[string]bool) bool {
	for prefix, perm := range eventPermissions {
		if strings.HasPrefix(t, prefix) {
			return eff[perm]
		}
	}
	// Unmapped events require "<domain>.read" (e.g. media.* → media.read).
	// Domains without a read permission are not streamed (default deny).
	domain, _, _ := strings.Cut(t, ".")
	return eff[domain+".read"]
}

func (a *API) events(w http.ResponseWriter, r *http.Request) {
	rid := requestID(r.Context())
	fl, ok := w.(http.Flusher)
	if !ok {
		writeErr(w, rid, protocol.Errorf(protocol.CodeInternal, "streaming unsupported"))
		return
	}
	eff, err := a.Permissions.Effective(r.Context(), identity(r))
	if err != nil {
		writeErr(w, rid, err)
		return
	}
	var filters []string
	if t := r.URL.Query().Get("types"); t != "" {
		filters = strings.Split(t, ",")
	}
	sub := a.Bus.Subscribe(256, filters...)
	defer sub.Close()
	// Streams are long-lived; release the concurrency slot.
	a.inFlight.Add(-1)
	defer a.inFlight.Add(1)

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.WriteHeader(http.StatusOK)
	fmt.Fprintf(w, ": connected\n\n")
	fl.Flush()
	keepalive := time.NewTicker(15 * time.Second)
	defer keepalive.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-keepalive.C:
			if _, err := fmt.Fprintf(w, ": keepalive dropped=%d\n\n", sub.Dropped()); err != nil { //nolint:gosec // G705: SSE comment with an integer, not HTML
				return
			}
			fl.Flush()
		case ev, ok := <-sub.C:
			if !ok {
				return
			}
			if !eventAllowed(ev.Type, eff) {
				continue
			}
			b, _ := json.Marshal(ev)
			if _, err := fmt.Fprintf(w, "id: %s\nevent: %s\ndata: %s\n\n", ev.ID, ev.Type, b); err != nil {
				return
			}
			fl.Flush()
		}
	}
}

// DaemonMetrics is returned by GET /v1/metrics.
type DaemonMetrics struct {
	UptimeSec   int64  `json:"uptime_seconds"`
	Goroutines  int    `json:"goroutines"`
	HeapAlloc   uint64 `json:"heap_alloc_bytes"`
	Sys         uint64 `json:"sys_bytes"`
	NumGC       uint32 `json:"num_gc"`
	Requests    uint64 `json:"requests_total"`
	InFlight    int64  `json:"requests_in_flight"`
	Actions     int    `json:"actions_registered"`
	Subscribers int    `json:"event_subscribers"`
}

func (a *API) metrics(w http.ResponseWriter, r *http.Request) {
	if !a.require(w, r, "system.read") {
		return
	}
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	writeJSON(w, http.StatusOK, DaemonMetrics{
		UptimeSec: int64(time.Since(a.StartedAt).Seconds()), Goroutines: runtime.NumGoroutine(),
		HeapAlloc: ms.HeapAlloc, Sys: ms.Sys, NumGC: ms.NumGC, Requests: a.requests.Load(),
		InFlight: a.inFlight.Load(), Actions: len(a.Registry.List()), Subscribers: a.Bus.Subscribers("*"),
	})
}

func (a *API) listApprovals(w http.ResponseWriter, r *http.Request) {
	if !a.require(w, r, "approvals.read") {
		return
	}
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit <= 0 || limit > 500 {
		limit = 50
	}
	list, err := a.Approvals.List(r.Context(), r.URL.Query().Get("status") == "pending", limit)
	if err != nil {
		writeErr(w, requestID(r.Context()), err)
		return
	}
	writeJSON(w, http.StatusOK, protocol.ApprovalList{Approvals: list})
}

func (a *API) getApproval(w http.ResponseWriter, r *http.Request) {
	if !a.require(w, r, "approvals.read") {
		return
	}
	ap, err := a.Approvals.Get(r.Context(), r.PathValue("id"))
	if err != nil {
		writeErr(w, requestID(r.Context()), err)
		return
	}
	writeJSON(w, http.StatusOK, ap)
}

func (a *API) resolveApproval(approve bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		rid := requestID(r.Context())
		id := identity(r)
		ap, err := a.Approvals.Get(r.Context(), r.PathValue("id"))
		if err != nil {
			writeErr(w, rid, err)
			return
		}
		if err := a.Permissions.CanApprove(r.Context(), id, ap.RequestedBy); err != nil {
			writeErr(w, rid, err)
			return
		}
		res, err := a.Approvals.Resolve(r.Context(), ap.ID, id.ID, approve)
		if err != nil {
			writeErr(w, rid, err)
			return
		}
		a.Bus.Publish("approval.resolved", res)
		a.Log.Info("approval resolved", "request_id", rid, "approval_id", res.ID, "status", res.Status, "approver", id.ID)
		writeJSON(w, http.StatusOK, res)
	}
}

func (a *API) listAudit(w http.ResponseWriter, r *http.Request) {
	if !a.require(w, r, "audit.read") {
		return
	}
	q := r.URL.Query()
	limit, _ := strconv.Atoi(q.Get("limit"))
	out, err := a.Audit.List(r.Context(), audit.Query{ActionID: q.Get("action"), ClientID: q.Get("client"), Status: q.Get("status"), Cursor: q.Get("cursor"), Limit: limit})
	if err != nil {
		writeErr(w, requestID(r.Context()), err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (a *API) listPermissions(w http.ResponseWriter, r *http.Request) {
	if !a.require(w, r, "permissions.read") {
		return
	}
	out, err := a.Permissions.List(r.Context())
	if err != nil {
		writeErr(w, requestID(r.Context()), err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (a *API) grant(grant bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		rid := requestID(r.Context())
		id := identity(r)
		if !a.require(w, r, "permissions.write") {
			return
		}
		// Changing permissions is a human decision made at a terminal.
		if id.Kind != security.KindCLI || !id.Interactive {
			writeErr(w, rid, protocol.Errorf(protocol.CodePermissionDenied, "permission changes require the CLI at an interactive terminal"))
			return
		}
		var req protocol.GrantRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeErr(w, rid, protocol.Errorf(protocol.CodeInvalidRequest, "invalid body: %v", err))
			return
		}
		var err error
		if grant {
			err = a.Permissions.Grant(r.Context(), req.Subject, req.Permission)
		} else {
			err = a.Permissions.Revoke(r.Context(), req.Subject, req.Permission)
		}
		if err != nil {
			writeErr(w, rid, err)
			return
		}
		a.Log.Info("permission changed", "request_id", rid, "grant", grant, "subject", req.Subject, "permission", req.Permission, "by", id.ID)
		writeJSON(w, http.StatusOK, req)
	}
}

// ConnContext attaches the authenticated identity to every connection. When
// the peer is the dashboard server, X-PC-On-Behalf-Of / X-PC-Remote headers
// refine the identity per request (see dashboardIdentity).
func ConnContext(cls *security.Classifier, uid int, log *slog.Logger) func(ctx context.Context, c net.Conn) context.Context {
	return func(ctx context.Context, c net.Conn) context.Context {
		cred, err := security.ReadPeerCred(c)
		if err != nil {
			log.Warn("peer credentials unavailable", "err", err)
			return ctx
		}
		if cred.UID != uid {
			log.Warn("rejecting peer with foreign uid", "uid", cred.UID, "pid", cred.PID)
			return ctx
		}
		return security.WithIdentity(ctx, cls.Classify(cred))
	}
}

// dashboardIdentity rewrites the identity for requests relayed by the
// dashboard server. Only a peer classified as the dashboard may do so.
func dashboardIdentity(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id, ok := security.FromContext(r.Context())
		if ok && id.Kind == security.KindDashboard {
			if subj := r.Header.Get(protocol.HeaderOnBehalfOf); subj != "" && len(subj) <= 128 {
				id.Subject = subj
				id.ID = "dashboard:" + subj
				id.Interactive = false
			}
			if r.Header.Get(protocol.HeaderRemote) == "1" {
				id.Kind = security.KindDashboardRemote
				id.ID = strings.Replace(id.ID, "dashboard:", "dashboard_remote:", 1)
			}
			r = r.WithContext(security.WithIdentity(r.Context(), id))
		}
		next.ServeHTTP(w, r)
	})
}
