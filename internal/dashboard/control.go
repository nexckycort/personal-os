package dashboard

import (
	"context"
	"encoding/json"
	"log/slog"
	"net"
	"net/http"
	"os"
	"time"

	"github.com/nexckycort/personal-os/internal/security"
)

// Control socket API (private, same-UID only). Used by `pc dash open`,
// `pc dash status`, `pc dash pair` and `pc auth ...`.

// ControlStatus is returned by GET /status on the control socket.
type ControlStatus struct {
	URL       string    `json:"url"`
	Host      string    `json:"host"`
	Port      int       `json:"port"`
	Remote    bool      `json:"remote"`
	TLS       bool      `json:"tls"`
	PID       int       `json:"pid"`
	Version   string    `json:"version"`
	StartedAt time.Time `json:"started_at"`
	Daemon    string    `json:"daemon"` // "ok" or "unavailable"
}

// LoginToken is returned by POST /login-token.
type LoginToken struct {
	URL       string    `json:"url"`
	ExpiresAt time.Time `json:"expires_at"`
}

// PairingCode is returned by POST /pairing-code.
type PairingCode struct {
	Code      string    `json:"code"`
	URL       string    `json:"url"`
	ExpiresAt time.Time `json:"expires_at"`
}

// AuthState is returned by GET /sessions.
type AuthState struct {
	Sessions []Session `json:"sessions"`
	Devices  []Device  `json:"devices"`
}

type ctlAuthorized struct{}

func controlConnContext(log *slog.Logger) func(context.Context, net.Conn) context.Context {
	uid := os.Getuid()
	return func(ctx context.Context, c net.Conn) context.Context {
		cred, err := security.ReadPeerCred(c)
		if err != nil || cred.UID != uid {
			log.Warn("control socket: rejecting peer", "err", err, "uid", cred.UID)
			return ctx
		}
		return context.WithValue(ctx, ctlAuthorized{}, true)
	}
}

func (s *Server) controlHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /status", func(w http.ResponseWriter, r *http.Request) {
		st := ControlStatus{URL: s.opts.BaseURL(), Host: s.opts.Host, Port: s.opts.Port, Remote: s.opts.Remote,
			TLS: s.opts.TLSCert != "", PID: os.Getpid(), Version: s.opts.Version, StartedAt: s.started, Daemon: "ok"}
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		if _, err := s.daemon.Health(ctx); err != nil {
			st.Daemon = "unavailable"
		}
		writeJSON(w, http.StatusOK, st)
	})
	mux.HandleFunc("POST /login-token", func(w http.ResponseWriter, r *http.Request) {
		t := s.auth.NewLoginToken()
		writeJSON(w, http.StatusOK, LoginToken{URL: s.opts.BaseURL() + "/login?token=" + t, ExpiresAt: time.Now().Add(LoginTokenTTL).UTC()})
	})
	mux.HandleFunc("POST /pairing-code", func(w http.ResponseWriter, r *http.Request) {
		if !s.opts.Remote {
			http.Error(w, `{"error":{"code":"CONFLICT","message":"remote access is not enabled; restart with pc dash restart --remote"}}`, http.StatusConflict)
			return
		}
		c := s.auth.NewPairingCode()
		writeJSON(w, http.StatusOK, PairingCode{Code: c, URL: s.opts.BaseURL() + "/pair", ExpiresAt: time.Now().Add(PairingCodeTTL).UTC()})
	})
	mux.HandleFunc("GET /sessions", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, AuthState{Sessions: s.auth.Sessions(), Devices: s.auth.Devices()})
	})
	mux.HandleFunc("POST /revoke", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID string `json:"id"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req); err != nil || req.ID == "" {
			http.Error(w, `{"error":{"code":"INVALID_REQUEST","message":"id required"}}`, http.StatusBadRequest)
			return
		}
		if !s.auth.Revoke(req.ID) {
			http.Error(w, `{"error":{"code":"NOT_FOUND","message":"no session or device with that id"}}`, http.StatusNotFound)
			return
		}
		s.log.Info("dashboard credential revoked", "id", req.ID)
		writeJSON(w, http.StatusOK, map[string]string{"revoked": req.ID})
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if ok, _ := r.Context().Value(ctlAuthorized{}).(bool); !ok {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		mux.ServeHTTP(w, r)
	})
}
