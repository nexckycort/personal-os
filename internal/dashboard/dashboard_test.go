package dashboard

import (
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nexckycort/personal-os/internal/protocol"
)

// fakeDaemon records requests and answers a few endpoints.
type fakeDaemon struct {
	mu   sync.Mutex
	reqs []*http.Request
}

func (f *fakeDaemon) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	f.reqs = append(f.reqs, r.Clone(r.Context()))
	f.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	switch {
	case r.URL.Path == "/v1/health":
		json.NewEncoder(w).Encode(protocol.Health{Status: "ok", Protocol: 1})
	case strings.HasPrefix(r.URL.Path, "/v1/approvals/"):
		json.NewEncoder(w).Encode(protocol.Approval{ID: "apr_1", Status: protocol.ApprovalApproved})
	case strings.HasSuffix(r.URL.Path, "/execute"):
		json.NewEncoder(w).Encode(protocol.ExecuteResponse{ExecutionID: "exec_1", Status: protocol.ExecCompleted, Output: json.RawMessage(`{"ok":true}`)})
	default:
		w.WriteHeader(http.StatusNotFound)
		json.NewEncoder(w).Encode(protocol.ErrorBody{Error: &protocol.Error{Code: protocol.CodeNotFound, Message: "nope"}})
	}
}

func (f *fakeDaemon) paths() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, r := range f.reqs {
		out = append(out, r.Method+" "+r.URL.Path)
	}
	return out
}

func (f *fakeDaemon) last() *http.Request {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.reqs) == 0 {
		return nil
	}
	return f.reqs[len(f.reqs)-1]
}

type env struct {
	t      *testing.T
	srv    *Server
	web    *httptest.Server
	daemon *fakeDaemon
	base   string
	http   *http.Client
}

func newEnv(t *testing.T) *env {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "pcdash")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	sock := filepath.Join(dir, "d.sock")
	ul, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	fd := &fakeDaemon{}
	ds := &http.Server{Handler: fd}
	go ds.Serve(ul)
	t.Cleanup(func() { ds.Close() })

	tl, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := tl.Addr().(*net.TCPAddr).Port
	s, err := New(Options{Host: "127.0.0.1", Port: port, DaemonSocket: sock, Log: slog.New(slog.DiscardHandler)})
	if err != nil {
		t.Fatal(err)
	}
	web := httptest.NewUnstartedServer(s.Handler())
	web.Listener.Close()
	web.Listener = tl
	web.Start()
	t.Cleanup(web.Close)
	jar, _ := cookiejar.New(nil)
	return &env{t: t, srv: s, web: web, daemon: fd, base: "http://127.0.0.1:" + strconv.Itoa(port),
		http: &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}

func (e *env) do(method, path string, body io.Reader, hdr map[string]string) *http.Response {
	e.t.Helper()
	req, _ := http.NewRequest(method, e.base+path, body)
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := e.http.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	return resp
}

func (e *env) login() SessionInfo {
	e.t.Helper()
	tok := e.srv.Auth().NewLoginToken()
	resp := e.do("GET", "/login?token="+tok, nil, nil)
	resp.Body.Close()
	if resp.StatusCode != http.StatusSeeOther {
		e.t.Fatalf("login status %d", resp.StatusCode)
	}
	resp = e.do("GET", "/api/session", nil, nil)
	defer resp.Body.Close()
	var si SessionInfo
	json.NewDecoder(resp.Body).Decode(&si)
	if si.CSRFToken == "" {
		e.t.Fatal("no csrf token")
	}
	return si
}

func TestUnauthenticatedAPI(t *testing.T) {
	e := newEnv(t)
	resp := e.do("GET", "/api/health", nil, nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("got %d", resp.StatusCode)
	}
	if len(e.daemon.paths()) != 0 {
		t.Fatal("daemon must not be contacted without a session")
	}
}

func TestLoginTokenSingleUse(t *testing.T) {
	e := newEnv(t)
	tok := e.srv.Auth().NewLoginToken()
	r1 := e.do("GET", "/login?token="+tok, nil, nil)
	if r1.StatusCode != http.StatusSeeOther {
		t.Fatalf("first use: %d", r1.StatusCode)
	}
	var cookie *http.Cookie
	for _, c := range r1.Cookies() {
		if c.Name == "pc_session" {
			cookie = c
		}
	}
	if cookie == nil || !cookie.HttpOnly || cookie.SameSite != http.SameSiteStrictMode {
		t.Fatalf("bad cookie %+v", cookie)
	}
	if r2 := e.do("GET", "/login?token="+tok, nil, nil); r2.StatusCode != http.StatusUnauthorized {
		t.Fatalf("replayed token accepted: %d", r2.StatusCode)
	}
	if r := e.do("GET", "/api/health", nil, nil); r.StatusCode != http.StatusOK {
		t.Fatalf("session not usable: %d", r.StatusCode)
	}
}

func TestExpiredLoginToken(t *testing.T) {
	e := newEnv(t)
	a := e.srv.Auth()
	tok := a.NewLoginToken()
	a.now = func() time.Time { return time.Now().Add(2 * LoginTokenTTL) }
	if r := e.do("GET", "/login?token="+tok, nil, nil); r.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expired token accepted: %d", r.StatusCode)
	}
}

func TestCSRFRequired(t *testing.T) {
	e := newEnv(t)
	si := e.login()
	origin := map[string]string{"Origin": e.base}
	if r := e.do("POST", "/api/approvals/apr_1/approve", nil, origin); r.StatusCode != http.StatusForbidden {
		t.Fatalf("missing csrf: %d", r.StatusCode)
	}
	if r := e.do("POST", "/api/approvals/apr_1/approve", nil, map[string]string{"Origin": e.base, "X-CSRF-Token": "wrong"}); r.StatusCode != http.StatusForbidden {
		t.Fatalf("wrong csrf: %d", r.StatusCode)
	}
	r := e.do("POST", "/api/approvals/apr_1/approve", nil, map[string]string{"Origin": e.base, "X-CSRF-Token": si.CSRFToken})
	if r.StatusCode != http.StatusOK {
		t.Fatalf("valid csrf: %d", r.StatusCode)
	}
	last := e.daemon.last()
	if last.URL.Path != "/v1/approvals/apr_1/approve" || last.Header.Get(protocol.HeaderOnBehalfOf) != "web:"+si.ID {
		t.Fatalf("bad relay: %s %q", last.URL.Path, last.Header.Get(protocol.HeaderOnBehalfOf))
	}
	if last.Header.Get(protocol.HeaderRemote) != "" {
		t.Fatal("local session flagged remote")
	}
}

func TestOriginAndHostValidation(t *testing.T) {
	e := newEnv(t)
	si := e.login()
	r := e.do("POST", "/api/actions/system.uptime/execute", strings.NewReader(`{}`), map[string]string{"Origin": "http://evil.example", "X-CSRF-Token": si.CSRFToken})
	if r.StatusCode != http.StatusForbidden {
		t.Fatalf("cross-origin accepted: %d", r.StatusCode)
	}
	r = e.do("POST", "/api/actions/system.uptime/execute", strings.NewReader(`{}`), map[string]string{"X-CSRF-Token": si.CSRFToken})
	if r.StatusCode != http.StatusForbidden {
		t.Fatalf("missing origin accepted: %d", r.StatusCode)
	}
	req, _ := http.NewRequest(http.MethodGet, e.base+"/api/health", nil)
	req.Host = "rebind.example:1234"
	resp, _ := e.http.Do(req)
	if resp.StatusCode != http.StatusMisdirectedRequest {
		t.Fatalf("bad host accepted: %d", resp.StatusCode)
	}
	r = e.do("POST", "/api/actions/system.uptime/execute", strings.NewReader(`{}`), map[string]string{"Origin": e.base, "X-CSRF-Token": si.CSRFToken})
	if r.StatusCode != http.StatusOK {
		t.Fatalf("valid execute: %d", r.StatusCode)
	}
}

func TestOversizedBody(t *testing.T) {
	e := newEnv(t)
	si := e.login()
	big := `{"input":{"x":"` + strings.Repeat("a", MaxBodyBytes+10) + `"}}`
	r := e.do("POST", "/api/actions/system.uptime/execute", strings.NewReader(big), map[string]string{"Origin": e.base, "X-CSRF-Token": si.CSRFToken})
	if r.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("got %d", r.StatusCode)
	}
}

func TestOnlyAllowlistedEndpoints(t *testing.T) {
	e := newEnv(t)
	si := e.login()
	h := map[string]string{"Origin": e.base, "X-CSRF-Token": si.CSRFToken}
	for _, c := range []struct{ method, path string }{
		{"POST", "/api/permissions/grants"},
		{"POST", "/api/permissions/revocations"},
		{"GET", "/api/v1/health"},
		{"GET", "/api/approvals/apr_1"},
		{"DELETE", "/api/tasks/x"},
	} {
		before := len(e.daemon.paths())
		r := e.do(c.method, c.path, strings.NewReader(`{}`), h)
		if r.StatusCode != http.StatusNotFound && r.StatusCode != http.StatusMethodNotAllowed {
			t.Errorf("%s %s: got %d", c.method, c.path, r.StatusCode)
		}
		if len(e.daemon.paths()) != before {
			t.Errorf("%s %s reached the daemon", c.method, c.path)
		}
	}
}

func TestLogout(t *testing.T) {
	e := newEnv(t)
	si := e.login()
	if r := e.do("POST", "/api/logout", nil, map[string]string{"Origin": e.base, "X-CSRF-Token": si.CSRFToken}); r.StatusCode != http.StatusNoContent {
		t.Fatalf("logout %d", r.StatusCode)
	}
	if len(e.srv.Auth().Sessions()) != 0 {
		t.Fatal("session survived logout")
	}
}

func TestOptionsValidate(t *testing.T) {
	cases := []struct {
		o  Options
		ok bool
	}{
		{Options{Host: "127.0.0.1", Port: 8080}, true},
		{Options{Host: "0.0.0.0", Port: 8080}, false},
		{Options{Host: "192.168.1.5", Port: 8080}, false},
		{Options{Host: "100.64.0.1", Port: 8080, Remote: true}, false},
		{Options{Host: "100.64.0.1", Port: 8080, Remote: true, TLSCert: "c", TLSKey: "k"}, true},
		{Options{Host: "127.0.0.1", Port: 0}, false},
	}
	for _, c := range cases {
		if err := c.o.Validate(); (err == nil) != c.ok {
			t.Errorf("%+v: err=%v", c.o, err)
		}
	}
}

func TestPairing(t *testing.T) {
	a := NewAuth(filepath.Join(t.TempDir(), "devices.json"))
	code := a.NewPairingCode()
	if _, _, _, err := a.Pair("WRONG-CODE", "x", "1.2.3.4", ""); err == nil {
		t.Fatal("wrong code accepted")
	}
	cookie, s, d, err := a.Pair(strings.ToLower(code), "phone", "1.2.3.4", "")
	if err != nil || !s.Remote || d.Name != "phone" {
		t.Fatalf("pair failed: %v", err)
	}
	if _, _, _, err := a.Pair(code, "again", "1.2.3.4", ""); err == nil {
		t.Fatal("pairing code reused")
	}
	if _, err := a.Lookup(cookie); err != nil {
		t.Fatal(err)
	}
	if !a.Revoke(d.ID) {
		t.Fatal("revoke failed")
	}
	if _, err := a.Lookup(cookie); err == nil {
		t.Fatal("revoked device session still valid")
	}
	// Revocation persists.
	b := NewAuth(a.devicesFile)
	if devs := b.Devices(); len(devs) != 1 || !devs[0].Revoked {
		t.Fatalf("devices not persisted: %+v", devs)
	}
}

func TestPairingBruteForceInvalidatesCodes(t *testing.T) {
	a := NewAuth("")
	code := a.NewPairingCode()
	for range maxPairingAttempt {
		a.Pair("AAAA-AAAA", "x", "", "")
	}
	if _, _, _, err := a.Pair(code, "x", "", ""); err == nil {
		t.Fatal("code survived brute force")
	}
}

func TestSPAFallback(t *testing.T) {
	e := newEnv(t)
	r := e.do("GET", "/processes", nil, nil)
	if r.StatusCode != http.StatusOK || !strings.Contains(r.Header.Get("Content-Security-Policy"), "frame-ancestors 'none'") {
		t.Fatalf("status %d csp %q", r.StatusCode, r.Header.Get("Content-Security-Policy"))
	}
}
