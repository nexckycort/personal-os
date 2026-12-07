package dashboard

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/nexckycort/personal-os/internal/client"
	"github.com/nexckycort/personal-os/internal/protocol"
)

// MaxBodyBytes bounds web request bodies.
const MaxBodyBytes = protocol.MaxRequestBytes

type ctxSession struct{}

func (s *Server) cookieName() string {
	if s.opts.TLSCert != "" {
		return "__Host-pc_session"
	}
	return "pc_session"
}

// Handler returns the web handler with all middleware.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /login", s.login)
	mux.HandleFunc("GET /pair", s.pairPage)
	mux.HandleFunc("POST /pair", s.pairSubmit)

	api := http.NewServeMux()
	api.HandleFunc("GET /api/session", s.session)
	api.HandleFunc("POST /api/logout", s.logout)
	api.HandleFunc("GET /api/health", s.relay(func(ctx context.Context, c *client.Client, r *http.Request) (any, error) { return c.Health(ctx) }))
	api.HandleFunc("GET /api/info", s.relay(func(ctx context.Context, c *client.Client, r *http.Request) (any, error) { return c.Info(ctx) }))
	api.HandleFunc("GET /api/capabilities", s.relay(func(ctx context.Context, c *client.Client, r *http.Request) (any, error) { return c.Capabilities(ctx) }))
	api.HandleFunc("GET /api/actions", s.relay(func(ctx context.Context, c *client.Client, r *http.Request) (any, error) {
		return c.Actions(ctx, r.URL.Query().Get("category"), r.URL.Query().Get("allowed") == "true")
	}))
	api.HandleFunc("GET /api/actions/{id}", s.relay(func(ctx context.Context, c *client.Client, r *http.Request) (any, error) {
		return c.Action(ctx, r.PathValue("id"))
	}))
	api.HandleFunc("POST /api/actions/{id}/execute", s.execute)
	api.HandleFunc("GET /api/tasks", s.relay(func(ctx context.Context, c *client.Client, r *http.Request) (any, error) {
		q := r.URL.Query()
		limit, _ := strconv.Atoi(q.Get("limit"))
		return c.Tasks(ctx, q.Get("status"), q.Get("cursor"), limit)
	}))
	api.HandleFunc("GET /api/tasks/{id}", s.relay(func(ctx context.Context, c *client.Client, r *http.Request) (any, error) {
		return c.Task(ctx, r.PathValue("id"))
	}))
	api.HandleFunc("POST /api/tasks/{id}/cancel", s.relay(func(ctx context.Context, c *client.Client, r *http.Request) (any, error) {
		return c.CancelTask(ctx, r.PathValue("id"))
	}))
	api.HandleFunc("GET /api/approvals", s.relay(func(ctx context.Context, c *client.Client, r *http.Request) (any, error) {
		return c.Approvals(ctx, r.URL.Query().Get("status") == "pending")
	}))
	api.HandleFunc("POST /api/approvals/{id}/approve", s.relay(func(ctx context.Context, c *client.Client, r *http.Request) (any, error) {
		return c.ResolveApproval(ctx, r.PathValue("id"), true)
	}))
	api.HandleFunc("POST /api/approvals/{id}/reject", s.relay(func(ctx context.Context, c *client.Client, r *http.Request) (any, error) {
		return c.ResolveApproval(ctx, r.PathValue("id"), false)
	}))
	api.HandleFunc("GET /api/audit", s.relay(func(ctx context.Context, c *client.Client, r *http.Request) (any, error) {
		q := r.URL.Query()
		limit, _ := strconv.Atoi(q.Get("limit"))
		return c.Audit(ctx, client.AuditQuery{Action: q.Get("action"), Client: q.Get("client"), Status: q.Get("status"), Cursor: q.Get("cursor"), Limit: limit})
	}))
	api.HandleFunc("GET /api/metrics", s.relay(func(ctx context.Context, c *client.Client, r *http.Request) (any, error) { return c.Metrics(ctx) }))
	api.HandleFunc("GET /api/permissions", s.relay(func(ctx context.Context, c *client.Client, r *http.Request) (any, error) { return c.Permissions(ctx) }))
	api.HandleFunc("GET /api/events", s.events)
	api.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, protocol.Errorf(protocol.CodeNotFound, "no such endpoint"))
	})
	mux.Handle("/api/", s.requireSession(api))
	mux.Handle("/", s.static())
	return s.guard(mux)
}

// guard applies Host/Origin validation, security headers and body limits.
func (s *Server) guard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Cross-Origin-Opener-Policy", "same-origin")
		h.Set("Cross-Origin-Resource-Policy", "same-origin")
		h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
		h.Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; connect-src 'self'; manifest-src 'self'; worker-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'; object-src 'none'")
		if s.opts.TLSCert != "" {
			h.Set("Strict-Transport-Security", "max-age=31536000")
		}
		// DNS-rebinding protection: only known Host values.
		if !s.hosts[r.Host] {
			http.Error(w, "invalid host", http.StatusMisdirectedRequest)
			return
		}
		origin := r.Header.Get("Origin")
		unsafe := r.Method != http.MethodGet && r.Method != http.MethodHead && r.Method != http.MethodOptions
		if origin != "" || unsafe {
			if origin != s.opts.scheme()+"://"+r.Host {
				writeErr(w, protocol.Errorf(protocol.CodePermissionDenied, "cross-origin request rejected"))
				return
			}
		}
		if r.ContentLength > MaxBodyBytes {
			writeErr(w, protocol.Errorf(protocol.CodeTooLarge, "request body exceeds %d bytes", MaxBodyBytes))
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, MaxBodyBytes)
		next.ServeHTTP(w, r)
	})
}

func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func isLoopback(r *http.Request) bool {
	ip := net.ParseIP(clientIP(r))
	return ip != nil && ip.IsLoopback()
}

func (s *Server) setCookie(w http.ResponseWriter, value string, maxAge int) {
	// Secure is set whenever the dashboard serves TLS (always for remote
	// mode). Local mode serves plain HTTP on loopback only, where browsers
	// would drop a Secure cookie; HttpOnly + SameSite=Strict still apply.
	http.SetCookie(w, &http.Cookie{ //nolint:gosec // G124: Secure is conditional on TLS, see above
		Name: s.cookieName(), Value: value, Path: "/", MaxAge: maxAge,
		HttpOnly: true, Secure: s.opts.TLSCert != "", SameSite: http.SameSiteStrictMode,
	})
}

// login exchanges a one-time token for a session cookie.
func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	if !s.loginRL.allow(clientIP(r)) {
		http.Error(w, "too many attempts", http.StatusTooManyRequests)
		return
	}
	cookie, sess, err := s.auth.ConsumeLoginToken(r.URL.Query().Get("token"), !isLoopback(r), clientIP(r), r.UserAgent())
	if err != nil {
		s.log.Warn("dashboard login rejected", "ip", clientIP(r))
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusUnauthorized)
		fmt.Fprint(w, `<!doctype html><meta charset="utf-8"><title>Personal OS</title><body style="background:#0b0d10;color:#d6dae0;font:14px system-ui;padding:2rem"><h1>Login link expired</h1><p>Login links are single-use and valid for 60 seconds. Run <code>pc dash open</code> again.</p>`)
		return
	}
	s.setCookie(w, cookie, int(SessionTTL.Seconds()))
	s.log.Info("dashboard session created", "session", sess.ID, "remote", sess.Remote, "ip", sess.RemoteIP)
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

var pairTmpl = template.Must(template.New("pair").Parse(`<!doctype html><html lang="en"><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>Pair device · Personal OS</title>
<body style="background:#0b0d10;color:#d6dae0;font:15px system-ui;display:grid;place-items:center;min-height:100vh;margin:0">
<form method="post" action="/pair" style="display:grid;gap:.75rem;width:min(320px,90vw)">
<h1 style="font-size:1.1rem;margin:0">Pair this device</h1>
<p style="margin:0;color:#8b93a1">Run <code>pc dash pair</code> on the computer and enter the code.</p>
{{if .Error}}<p role="alert" style="color:#f87171;margin:0">{{.Error}}</p>{{end}}
<label>Code <input name="code" autocomplete="one-time-code" required maxlength="9" style="width:100%;padding:.5rem;background:#14171c;color:inherit;border:1px solid #2a2f37;border-radius:6px"></label>
<label>Device name <input name="name" maxlength="64" placeholder="phone" style="width:100%;padding:.5rem;background:#14171c;color:inherit;border:1px solid #2a2f37;border-radius:6px"></label>
<button style="padding:.55rem;background:#2563eb;color:white;border:0;border-radius:6px">Pair</button></form>`))

func (s *Server) pairPage(w http.ResponseWriter, r *http.Request) {
	if !s.opts.Remote {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := pairTmpl.Execute(w, map[string]string{}); err != nil {
		s.log.Warn("render pairing page", "err", err)
	}
}

func (s *Server) pairSubmit(w http.ResponseWriter, r *http.Request) {
	if !s.opts.Remote {
		http.NotFound(w, r)
		return
	}
	if !s.pairRL.allow(clientIP(r)) {
		http.Error(w, "too many attempts", http.StatusTooManyRequests)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	cookie, sess, dev, err := s.auth.Pair(r.PostFormValue("code"), r.PostFormValue("name"), clientIP(r), r.UserAgent())
	if err != nil {
		s.log.Warn("pairing rejected", "ip", clientIP(r))
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusUnauthorized)
		if err := pairTmpl.Execute(w, map[string]string{"Error": "Invalid or expired code."}); err != nil {
			s.log.Warn("render pairing page", "err", err)
		}
		return
	}
	s.setCookie(w, cookie, int(RemoteSessionTTL.Seconds()))
	s.log.Info("device paired", "device", dev.ID, "name", dev.Name, "session", sess.ID, "ip", clientIP(r))
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

// requireSession authenticates /api requests and enforces CSRF on unsafe
// methods.
func (s *Server) requireSession(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, _ := r.Cookie(s.cookieName())
		var val string
		if c != nil {
			val = c.Value
		}
		sess, err := s.auth.Lookup(val)
		if err != nil {
			writeErr(w, protocol.Errorf(protocol.CodeUnauthenticated, "sign in with `pc dash open` on the computer"))
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead && !CheckCSRF(sess, r.Header.Get("X-CSRF-Token")) {
			writeErr(w, protocol.Errorf(protocol.CodePermissionDenied, "missing or invalid CSRF token"))
			return
		}
		if sess.Remote && !s.apiRL.allow(sess.ID) {
			writeErr(w, protocol.Errorf(protocol.CodeBusy, "rate limit exceeded"))
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), ctxSession{}, sess)))
	})
}

func sessionFrom(r *http.Request) *Session {
	s, _ := r.Context().Value(ctxSession{}).(*Session)
	return s
}

// daemonFor returns a daemon client carrying the session identity.
func (s *Server) daemonFor(sess *Session) *client.Client {
	subject := "web:" + sess.ID
	if sess.DeviceID != "" {
		subject = "device:" + sess.DeviceID
	}
	c := s.daemon.WithHeader(protocol.HeaderOnBehalfOf, subject)
	if sess.Remote {
		c = c.WithHeader(protocol.HeaderRemote, "1")
	}
	return c
}

func (s *Server) session(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r)
	kind := "local"
	if sess.Remote {
		kind = "remote"
	}
	writeJSON(w, http.StatusOK, SessionInfo{ID: sess.ID, Kind: kind, DeviceID: sess.DeviceID, CSRFToken: sess.CSRF, CreatedAt: sess.CreatedAt, ExpiresAt: sess.ExpiresAt})
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(s.cookieName()); err == nil {
		s.auth.Logout(c.Value)
	}
	s.setCookie(w, "", -1)
	w.WriteHeader(http.StatusNoContent)
}

type relayFn func(ctx context.Context, c *client.Client, r *http.Request) (any, error)

func (s *Server) relay(fn relayFn) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
		defer cancel()
		v, err := fn(ctx, s.daemonFor(sessionFrom(r)), r)
		if err != nil {
			writeErr(w, err)
			return
		}
		status := http.StatusOK
		if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/cancel") {
			status = http.StatusAccepted
		}
		writeJSON(w, status, v)
	}
}

func (s *Server) execute(w http.ResponseWriter, r *http.Request) {
	var req protocol.ExecuteRequest
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		if _, ok := errors.AsType[*http.MaxBytesError](err); ok {
			writeErr(w, protocol.Errorf(protocol.CodeTooLarge, "request body exceeds %d bytes", MaxBodyBytes))
			return
		}
		writeErr(w, protocol.Errorf(protocol.CodeInvalidRequest, "invalid request body: %v", err))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
	defer cancel()
	resp, err := s.daemonFor(sessionFrom(r)).Execute(ctx, r.PathValue("id"), req)
	if err != nil {
		writeErr(w, err)
		return
	}
	status := http.StatusOK
	switch resp.Status {
	case protocol.ExecAccepted, protocol.ExecApprovalRequired:
		status = http.StatusAccepted
	case protocol.ExecFailed:
		if resp.Error != nil {
			status = protocol.HTTPStatus(resp.Error.Code)
		}
	}
	writeJSON(w, status, resp)
}

// events relays the daemon SSE stream. The daemon filters events by the
// session's permissions.
func (s *Server) events(w http.ResponseWriter, r *http.Request) {
	fl, ok := w.(http.Flusher)
	if !ok {
		writeErr(w, protocol.Errorf(protocol.CodeInternal, "streaming unsupported"))
		return
	}
	var types []string
	if t := r.URL.Query().Get("types"); t != "" {
		types = strings.Split(t, ",")
		if len(types) > 32 {
			writeErr(w, protocol.Errorf(protocol.CodeInvalidRequest, "too many event types"))
			return
		}
	}
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	go func() {
		select {
		case <-s.streams.Done():
			cancel()
		case <-ctx.Done():
		}
	}()
	// mu serialises writes to w between the relay and the keepalive writer.
	var mu sync.Mutex
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	if _, err := fmt.Fprint(w, "retry: 3000\n: connected\n\n"); err != nil {
		return
	}
	fl.Flush()

	// The keepalive goroutine must have exited before the handler returns:
	// writing to a ResponseWriter after ServeHTTP returns is invalid.
	var wg sync.WaitGroup
	wg.Go(func() {
		t := time.NewTicker(15 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				mu.Lock()
				_, err := fmt.Fprint(w, ": keepalive\n\n")
				if err == nil {
					fl.Flush()
				}
				mu.Unlock()
				if err != nil {
					cancel()
					return
				}
			}
		}
	})
	defer wg.Wait()
	defer cancel() // runs before wg.Wait (LIFO), stopping the keepalive writer
	err := s.daemonFor(sessionFrom(r)).Events(ctx, types, func(ev protocol.Event) error {
		b, err := json.Marshal(ev)
		if err != nil {
			return nil // skip an unencodable event instead of ending the stream
		}
		mu.Lock()
		defer mu.Unlock()
		if _, err := fmt.Fprintf(w, "id: %s\nevent: %s\ndata: %s\n\n", ev.ID, ev.Type, b); err != nil {
			return err
		}
		fl.Flush()
		return nil
	})
	if err != nil && ctx.Err() == nil {
		// Tell the browser the upstream ended; it reconnects automatically.
		mu.Lock()
		b, _ := json.Marshal(protocol.AsError(err))
		fmt.Fprintf(w, "event: error\ndata: %s\n\n", b)
		fl.Flush()
		mu.Unlock()
	}
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	var buf bytes.Buffer
	if err := json.NewEncoder(&buf).Encode(v); err != nil {
		http.Error(w, "encoding error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	w.Write(buf.Bytes())
}

func writeErr(w http.ResponseWriter, err error) {
	if errors.Is(err, client.ErrDaemonUnavailable) {
		writeJSON(w, http.StatusServiceUnavailable, protocol.ErrorBody{Error: &protocol.Error{Code: "DAEMON_UNAVAILABLE", Message: "Personal OS daemon is not running"}})
		return
	}
	pe := protocol.AsError(err)
	if pe.Code == protocol.CodeInternal {
		// Do not leak internal error text to browsers.
		pe = &protocol.Error{Code: protocol.CodeInternal, Message: "internal error"}
	}
	writeJSON(w, protocol.HTTPStatus(pe.Code), protocol.ErrorBody{Error: pe})
}
