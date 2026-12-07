// Package dashboard implements `pc dash serve`: an HTTP server, independent
// from the daemon, that serves the embedded SPA and a restricted, authenticated
// web API which delegates to the daemon over its Unix socket.
//
// The dashboard never executes native actions, never opens the daemon's
// database and contains no business rules: it authenticates browsers,
// enforces web security (sessions, CSRF, Origin/Host, rate limits) and relays
// allowlisted calls. Authorization happens in the daemon, which sees this
// process as client kind "dashboard" (or "dashboard_remote" per request).
//
// Local login: the server also listens on a private control socket
// ($XDG_RUNTIME_DIR/personal-os/dashboard.sock, 0600, same-UID peers only).
// `pc dash open` asks it for a one-time login token (valid 60s) and opens
// http://HOST:PORT/login?token=…, which the server exchanges for an
// HttpOnly, SameSite=Strict session cookie. No token is ever stored in
// localStorage.
package dashboard

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"strconv"
	"time"

	"github.com/nexckycort/personal-os/internal/client"
	"github.com/nexckycort/personal-os/internal/transport"
)

// Options configure the dashboard server.
type Options struct {
	Host string
	Port int
	// Remote enables access from other devices (dashboard_remote kind,
	// pairing, HTTPS required).
	Remote bool
	// TLSCert/TLSKey enable HTTPS (mandatory when Remote).
	TLSCert, TLSKey string
	// PublicName is an extra allowed Host name (e.g. a Tailscale MagicDNS
	// name matching the certificate).
	PublicName string
	// DaemonSocket is the daemon's Unix socket.
	DaemonSocket string
	// ControlSocket is the private control socket used by `pc dash open`.
	ControlSocket string
	// DevicesFile persists paired remote devices ("" disables).
	DevicesFile string
	Log         *slog.Logger
	Version     string
}

// Validate enforces the network policy.
func (o Options) Validate() error {
	ip := net.ParseIP(o.Host)
	if o.Host != "localhost" && ip == nil {
		return fmt.Errorf("dashboard host %q must be an IP address or localhost", o.Host)
	}
	if ip != nil && ip.IsUnspecified() {
		return errors.New("refusing to bind 0.0.0.0/::; bind a specific address (e.g. your Tailscale IP) with --remote")
	}
	if o.Port < 1 || o.Port > 65535 {
		return fmt.Errorf("invalid port %d", o.Port)
	}
	if (o.TLSCert == "") != (o.TLSKey == "") {
		return errors.New("both TLS certificate and key are required")
	}
	if o.Remote {
		if o.TLSCert == "" {
			return errors.New("remote access requires HTTPS: provide --tls-cert and --tls-key (e.g. from `tailscale cert`)")
		}
	} else if ip != nil && !ip.IsLoopback() {
		return fmt.Errorf("host %s is not loopback; non-local access requires --remote", o.Host)
	}
	return nil
}

func (o Options) scheme() string {
	if o.TLSCert != "" {
		return "https"
	}
	return "http"
}

// BaseURL is the URL browsers should use.
func (o Options) BaseURL() string {
	host := o.Host
	if o.PublicName != "" {
		host = o.PublicName
	}
	return o.scheme() + "://" + net.JoinHostPort(host, strconv.Itoa(o.Port))
}

// Server is a running dashboard.
type Server struct {
	opts    Options
	daemon  *client.Client
	auth    *Auth
	log     *slog.Logger
	started time.Time
	loginRL *limiter
	pairRL  *limiter
	apiRL   *limiter
	hosts   map[string]bool
	// streams is cancelled at shutdown so SSE relays end promptly.
	streams       context.Context
	cancelStreams context.CancelFunc
}

// New builds a server (no listening yet).
func New(o Options) (*Server, error) {
	if err := o.Validate(); err != nil {
		return nil, err
	}
	if o.Log == nil {
		o.Log = slog.New(slog.NewTextHandler(os.Stderr, nil))
	}
	s := &Server{
		opts: o, daemon: client.New(o.DaemonSocket, 30*time.Second), auth: NewAuth(o.DevicesFile), log: o.Log,
		started: time.Now().UTC(), loginRL: newLimiter(10, time.Minute), pairRL: newLimiter(5, time.Minute),
		apiRL: newLimiter(300, 10*time.Second), hosts: map[string]bool{},
	}
	s.streams, s.cancelStreams = context.WithCancel(context.Background())
	port := strconv.Itoa(o.Port)
	for _, h := range []string{o.Host, o.PublicName} {
		if h != "" {
			s.hosts[net.JoinHostPort(h, port)] = true
		}
	}
	if ip := net.ParseIP(o.Host); o.Host == "localhost" || (ip != nil && ip.IsLoopback()) {
		for _, h := range []string{"127.0.0.1", "localhost", "::1"} {
			s.hosts[net.JoinHostPort(h, port)] = true
		}
	}
	return s, nil
}

// Auth exposes the session store (tests and control socket).
func (s *Server) Auth() *Auth { return s.auth }

// Serve listens on the web address and the control socket until ctx ends,
// then shuts down gracefully. It never stops the daemon or running tasks.
func (s *Server) Serve(ctx context.Context) error {
	addr := net.JoinHostPort(s.opts.Host, strconv.Itoa(s.opts.Port))
	var lc net.ListenConfig
	ln, err := lc.Listen(ctx, "tcp", addr)
	if err != nil {
		return fmt.Errorf("listen %s: %w", addr, err)
	}
	web := &http.Server{
		Handler:           s.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		IdleTimeout:       2 * time.Minute,
		MaxHeaderBytes:    32 << 10,
		ErrorLog:          slog.NewLogLogger(s.log.Handler(), slog.LevelWarn),
	}
	if s.opts.TLSCert != "" {
		cert, err := tls.LoadX509KeyPair(s.opts.TLSCert, s.opts.TLSKey)
		if err != nil {
			ln.Close()
			return fmt.Errorf("load TLS certificate: %w", err)
		}
		web.TLSConfig = &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{cert}}
		ln = tls.NewListener(ln, web.TLSConfig)
	}

	var ctl *http.Server
	if s.opts.ControlSocket != "" {
		cl, err := transport.ListenContext(ctx, s.opts.ControlSocket)
		if err != nil {
			ln.Close()
			return fmt.Errorf("control socket: %w", err)
		}
		ctl = &http.Server{Handler: s.controlHandler(), ConnContext: controlConnContext(s.log), ReadHeaderTimeout: 5 * time.Second}
		go func() {
			if err := ctl.Serve(cl); err != nil && !errors.Is(err, http.ErrServerClosed) {
				s.log.Error("control socket server stopped", "err", err)
			}
		}()
	}

	errc := make(chan error, 1)
	go func() { errc <- web.Serve(ln) }()
	s.log.Info("dashboard started", "url", s.opts.BaseURL(), "remote", s.opts.Remote, "daemon_socket", s.opts.DaemonSocket, "pid", os.Getpid())
	select {
	case <-ctx.Done():
	case err := <-errc:
		if !errors.Is(err, http.ErrServerClosed) {
			return err
		}
	}
	s.log.Info("dashboard shutting down")
	s.cancelStreams()
	// ctx is already cancelled here; keep its values but not its cancellation.
	sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if ctl != nil {
		if err := ctl.Shutdown(sctx); err != nil {
			s.log.Warn("control socket shutdown", "err", err)
		}
	}
	if err := web.Shutdown(sctx); err != nil {
		s.log.Warn("forcing dashboard close", "err", err)
		_ = web.Close()
	}
	s.log.Info("dashboard stopped")
	return nil
}
