// Package daemon is the core of Personal OS: it owns the Action Registry,
// the dispatcher, persistence, permissions, approvals, tasks and events, and
// serves the internal API on a Unix Domain Socket.
package daemon

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"time"

	"github.com/nexckycort/personal-os/internal/actions"
	"github.com/nexckycort/personal-os/internal/approvals"
	"github.com/nexckycort/personal-os/internal/audit"
	"github.com/nexckycort/personal-os/internal/buildinfo"
	"github.com/nexckycort/personal-os/internal/capabilities"
	"github.com/nexckycort/personal-os/internal/config"
	"github.com/nexckycort/personal-os/internal/database"
	"github.com/nexckycort/personal-os/internal/discovery"
	"github.com/nexckycort/personal-os/internal/events"
	"github.com/nexckycort/personal-os/internal/permissions"
	"github.com/nexckycort/personal-os/internal/platform/linux"
	"github.com/nexckycort/personal-os/internal/protocol"
	"github.com/nexckycort/personal-os/internal/security"
	"github.com/nexckycort/personal-os/internal/tasks"
	"github.com/nexckycort/personal-os/internal/transport"
)

// Options configure a daemon run.
type Options struct {
	Paths  config.Paths
	Config config.Config
	Log    *slog.Logger
	// Socket overrides Paths.Socket when set.
	Socket string
}

// Core is the assembled daemon, usable in-process by tests.
type Core struct {
	DB         *database.DB
	Registry   *actions.Registry
	Bus        *events.Bus
	Tasks      *tasks.Manager
	Dispatcher *Dispatcher
	API        *API
}

// Build assembles the daemon components without starting the listener.
func Build(ctx context.Context, o Options, deps capabilities.Deps) (*Core, error) {
	if err := o.Paths.EnsureDirs(); err != nil {
		return nil, fmt.Errorf("prepare directories: %w", err)
	}
	db, err := database.Open(ctx, o.Paths.Database)
	if err != nil {
		return nil, fmt.Errorf("open database: %w", err)
	}
	bus := events.New()
	reg := actions.NewRegistry()
	deps.Bus, deps.DB, deps.Config, deps.Paths, deps.Log, deps.BaseCtx = bus, db, o.Config, o.Paths, o.Log, ctx
	registerCapabilities(reg, deps)
	for _, a := range reg.List() {
		permissions.ValidateDefinitionPermissions(a.Def.ID, a.Def.Permissions)
	}

	perms := permissions.New(db.DB)
	aprs := approvals.New(db.DB, o.Config.Security.ApprovalTTL.Duration)
	aud := audit.New(db.DB)
	tm := tasks.New(ctx, db.DB, bus)
	tm.Log = o.Log
	if n, err := tm.Reconcile(ctx); err != nil {
		_ = db.Close()
		return nil, err
	} else if n > 0 {
		o.Log.Warn("marked interrupted tasks from previous run", "count", n)
	}
	disp := &Dispatcher{Registry: reg, Permissions: perms, Approvals: aprs, Audit: aud, Bus: bus, Tasks: tm, Log: o.Log,
		RequireApprovals: o.Config.Security.RequireDangerousActionApproval}
	socket := o.Socket
	if socket == "" {
		socket = o.Paths.Socket
	}
	api := &API{
		Dispatcher: disp, Registry: reg, Permissions: perms, Approvals: aprs, Audit: aud, Tasks: tm, Bus: bus, Log: o.Log,
		StartedAt: time.Now().UTC(), MaxInFlight: o.Config.Daemon.MaxConcurrent,
		Environment: func(ctx context.Context) map[string]any {
			e := deps.Env.Get(ctx)
			return map[string]any{
				"distribution": e.Distribution, "distribution_id": e.DistributionID, "arch_based": e.ArchBased,
				"kernel": e.Kernel, "architecture": e.Architecture, "hostname": e.Hostname,
				"session_type": e.SessionType, "desktop": e.Desktop, "compositor": e.Compositor,
				"graphical_env": e.GraphicalEnv, "tools": e.Tools,
			}
		},
		InfoBase: protocol.Info{
			Version: buildinfo.Version, Commit: buildinfo.Commit, Protocol: protocol.Version,
			Socket: socket, Database: o.Paths.Database, Config: o.Paths.ConfigFile,
			Client: protocol.ClientInfo{PID: os.Getpid()},
		},
	}
	// Automations and the scheduler need the dispatcher (they execute actions
	// through it), so they are wired after it exists.
	if err := wireProductivity(ctx, reg, deps, disp, perms, aprs, tm); err != nil {
		_ = db.Close()
		return nil, err
	}
	return &Core{DB: db, Registry: reg, Bus: bus, Tasks: tm, Dispatcher: disp, API: api}, nil
}

// DefaultDeps returns dependencies backed by the live host.
func DefaultDeps() capabilities.Deps {
	runner := linux.ExecRunner{}
	return capabilities.Deps{
		FS:     linux.HostFS,
		Runner: runner,
		Env:    discovery.NewCache(linux.HostFS, runner, time.Minute),
	}
}

// Serve runs the daemon until ctx is cancelled, then shuts down gracefully.
func Serve(ctx context.Context, o Options) error {
	if os.Geteuid() == 0 {
		return errors.New("refusing to run as root: Personal OS runs as a systemd user service")
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	core, err := Build(ctx, o, DefaultDeps())
	if err != nil {
		return err
	}
	defer core.DB.Close()

	socket := o.Socket
	if socket == "" {
		socket = o.Paths.Socket
	}
	ln, err := transport.ListenContext(ctx, socket)
	if err != nil {
		if errors.Is(err, transport.ErrDaemonRunning) {
			return fmt.Errorf("%w (%s)", err, socket)
		}
		return fmt.Errorf("listen %s: %w", socket, err)
	}
	cls, err := security.NewClassifier()
	if err != nil {
		_ = ln.Close()
		return err
	}
	srv := &http.Server{
		Handler:           dashboardIdentity(core.API.Handler()),
		ConnContext:       ConnContext(cls, os.Getuid(), o.Log),
		ReadHeaderTimeout: 5 * time.Second,
		IdleTimeout:       2 * time.Minute,
		BaseContext:       func(net.Listener) context.Context { return ctx },
		ErrorLog:          slog.NewLogLogger(o.Log.Handler(), slog.LevelWarn),
	}
	go core.maintenance(ctx, o)

	errc := make(chan error, 1)
	go func() { errc <- srv.Serve(ln) }()
	o.Log.Info("daemon started", "version", buildinfo.Version, "socket", socket, "pid", os.Getpid(),
		"actions", len(core.Registry.List()), "database", o.Paths.Database)

	select {
	case <-ctx.Done():
	case err := <-errc:
		if !errors.Is(err, http.ErrServerClosed) {
			return err
		}
	}
	o.Log.Info("daemon shutting down")
	// ctx is already cancelled here; shutdown gets its own bounded deadline
	// while keeping ctx's values.
	shutdownCtx, scancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer scancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		o.Log.Warn("http shutdown", "err", err)
		_ = srv.Close()
	}
	cancel() // interrupt tasks
	if !core.Tasks.Wait(5 * time.Second) {
		o.Log.Warn("tasks did not stop in time")
	}
	o.Log.Info("daemon stopped")
	return nil
}

// maintenance prunes old records periodically.
func (c *Core) maintenance(ctx context.Context, o Options) {
	t := time.NewTicker(time.Hour)
	defer t.Stop()
	for {
		if n, err := c.API.Audit.Prune(ctx, o.Config.Security.AuditRetention.Duration); err != nil {
			o.Log.Warn("audit prune failed", "err", err)
		} else if n > 0 {
			o.Log.Info("audit pruned", "rows", n)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}
