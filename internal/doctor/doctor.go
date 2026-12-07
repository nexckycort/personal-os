// Package doctor diagnoses a Personal OS installation. It only reads: it
// never repairs or modifies the system, and it works with the daemon stopped.
package doctor

import (
	"bytes"
	"context"
	"database/sql"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"

	"github.com/nexckycort/personal-os/internal/buildinfo"
	"github.com/nexckycort/personal-os/internal/client"
	"github.com/nexckycort/personal-os/internal/config"
)

// Check statuses.
const (
	OK   = "ok"
	Warn = "warn"
	Fail = "fail"
)

// Check is one diagnostic result.
type Check struct {
	Group   string `json:"group"`
	Name    string `json:"name"`
	Status  string `json:"status"`
	Message string `json:"message"`
	Hint    string `json:"hint,omitempty"`
}

// Report is the --json output of `pc doctor`.
type Report struct {
	Version string  `json:"version"`
	Checks  []Check `json:"checks"`
	OK      int     `json:"ok"`
	Warn    int     `json:"warn"`
	Fail    int     `json:"fail"`
}

// Hooks let optional subsystems contribute checks without import cycles.
// Packages set them from init(); nil hooks are reported as skipped.
var (
	// DashboardAssets reports whether built dashboard assets are embedded.
	DashboardAssets func() (embedded bool, detail string)
	// SkillsStatus reports installed agent skills.
	SkillsStatus func() (installed int, detail string, err error)
)

// Env abstracts host access for tests.
type Env struct {
	Paths config.Paths
	// BinPath is where `pc install` puts the binary.
	BinPath string
	// UnitDir is ~/.config/systemd/user.
	UnitDir string
	// Systemctl runs `systemctl --user <args>`; nil disables systemd checks.
	Systemctl func(ctx context.Context, args ...string) (string, error)
	LookPath  func(string) (string, error)
	Getuid    func() int
}

// DefaultEnv returns the live environment.
func DefaultEnv(p config.Paths) Env {
	home, _ := os.UserHomeDir()
	cfgHome := os.Getenv("XDG_CONFIG_HOME")
	if cfgHome == "" {
		cfgHome = filepath.Join(home, ".config")
	}
	return Env{
		Paths:     p,
		BinPath:   filepath.Join(home, ".local", "bin", "pc"),
		UnitDir:   filepath.Join(cfgHome, "systemd", "user"),
		Systemctl: SystemctlRunner(),
		LookPath:  exec.LookPath,
		Getuid:    os.Getuid,
	}
}

// SystemctlRunner returns a runner for `systemctl --user`. PC_SYSTEMCTL
// overrides the executable (used by tests with a fake).
func SystemctlRunner() func(ctx context.Context, args ...string) (string, error) {
	bin := os.Getenv("PC_SYSTEMCTL")
	if bin == "" {
		bin = "systemctl"
	}
	return func(ctx context.Context, args ...string) (string, error) {
		// PC_SYSTEMCTL is a test hook set by the same user that runs pc.
		out, err := exec.CommandContext(ctx, bin, append([]string{"--user"}, args...)...).CombinedOutput() //nolint:gosec // G702: binary comes from the invoking user's own env
		return strings.TrimSpace(string(out)), err
	}
}

// Run executes all checks.
func Run(ctx context.Context, e Env) Report {
	r := Report{Version: buildinfo.Version}
	add := func(group, name, status, msg, hint string) {
		r.Checks = append(r.Checks, Check{Group: group, Name: name, Status: status, Message: msg, Hint: hint})
	}

	// Process
	if e.Getuid() == 0 {
		add("runtime", "user", Fail, "running as root", "run pc as your regular user")
	} else {
		add("runtime", "user", OK, fmt.Sprintf("running as uid %d", e.Getuid()), "")
	}

	// Installation
	if st, err := os.Stat(e.BinPath); err != nil {
		add("install", "binary", Warn, e.BinPath+" not found", "run `./dist/pc install`")
	} else {
		self, _ := os.Executable()
		self, _ = filepath.EvalSymlinks(self)
		sst, serr := os.Stat(self)
		if serr == nil && os.SameFile(st, sst) {
			add("install", "binary", OK, "running the installed binary "+e.BinPath, "")
		} else {
			add("install", "binary", Warn, "this binary is not "+e.BinPath, "run `pc upgrade --local` from the new build to replace the installed binary")
		}
		if p, err := e.LookPath("pc"); err != nil || p != e.BinPath {
			add("install", "path", Warn, filepath.Dir(e.BinPath)+" is not first in PATH for `pc`", "add ~/.local/bin to PATH")
		} else {
			add("install", "path", OK, "pc resolves to "+p, "")
		}
	}

	// Configuration
	if _, err := os.Stat(e.Paths.ConfigFile); err != nil {
		add("config", "file", OK, "no config file; using defaults", "")
	} else if _, err := config.Load(e.Paths.ConfigFile); err != nil {
		add("config", "file", Fail, err.Error(), "fix "+e.Paths.ConfigFile)
	} else {
		add("config", "file", OK, e.Paths.ConfigFile+" is valid", "")
	}

	// Directories
	for name, dir := range map[string]string{"config": e.Paths.ConfigDir, "data": e.Paths.DataDir, "state": e.Paths.StateDir, "runtime": e.Paths.RuntimeDir} {
		st, err := os.Stat(dir)
		switch {
		case err != nil:
			add("dirs", name, Warn, dir+" does not exist", "created by `pc install` or on daemon start")
		case st.Mode().Perm()&0o077 != 0:
			add("dirs", name, Warn, fmt.Sprintf("%s has permissions %o", dir, st.Mode().Perm()), "chmod 700 "+dir)
		default:
			add("dirs", name, OK, dir, "")
		}
	}

	// systemd
	if e.Systemctl != nil {
		for _, unit := range []string{"pc-daemon.service", "pc-dashboard.service"} {
			if _, err := os.Stat(filepath.Join(e.UnitDir, unit)); err != nil {
				add("systemd", unit, Warn, "unit not installed", "run `pc install`")
				continue
			}
			active, _ := e.Systemctl(ctx, "is-active", unit)
			enabled, _ := e.Systemctl(ctx, "is-enabled", unit)
			st := OK
			hint := ""
			if unit == "pc-daemon.service" && active != "active" {
				st, hint = Warn, "pc daemon start"
			}
			add("systemd", unit, st, fmt.Sprintf("installed, %s, %s", active, enabled), hint)
		}
		envOut, err := e.Systemctl(ctx, "show-environment")
		if err != nil {
			add("session", "user-manager", Warn, "cannot read user manager environment", "")
		} else {
			var missing []string
			for _, k := range []string{"WAYLAND_DISPLAY", "DISPLAY", "XDG_CURRENT_DESKTOP", "DBUS_SESSION_BUS_ADDRESS"} {
				if !strings.Contains("\n"+envOut, "\n"+k+"=") {
					missing = append(missing, k)
				}
			}
			if len(missing) == 0 {
				add("session", "graphical-env", OK, "user manager has the graphical session environment", "")
			} else {
				add("session", "graphical-env", Warn, "user manager lacks "+strings.Join(missing, ", "),
					"have your session run `dbus-update-activation-environment --systemd WAYLAND_DISPLAY DISPLAY XDG_CURRENT_DESKTOP`")
			}
		}
	}
	if os.Getenv("DBUS_SESSION_BUS_ADDRESS") == "" {
		add("session", "dbus", Warn, "DBUS_SESSION_BUS_ADDRESS is not set", "desktop capabilities need the session bus")
	} else {
		add("session", "dbus", OK, "session bus address set", "")
	}

	// Socket and daemon
	if st, err := os.Lstat(e.Paths.Socket); err != nil {
		add("daemon", "socket", Warn, e.Paths.Socket+" not present (daemon stopped?)", "pc daemon start")
	} else {
		switch {
		case st.Mode()&os.ModeSocket == 0:
			add("daemon", "socket", Fail, e.Paths.Socket+" is not a socket", "stop the daemon and remove the file")
		case st.Mode().Perm() != 0o600:
			add("daemon", "socket", Fail, fmt.Sprintf("socket permissions %o, expected 600", st.Mode().Perm()), "restart the daemon")
		default:
			add("daemon", "socket", OK, e.Paths.Socket+" (0600)", "")
		}
		cctx, cancel := context.WithTimeout(ctx, 3*time.Second)
		h, err := client.New(e.Paths.Socket, 3*time.Second).Health(cctx)
		cancel()
		switch {
		case err != nil:
			add("daemon", "health", Fail, "daemon not reachable: "+firstLine(err.Error()), "pc daemon restart; pc daemon logs")
		case h.Version != buildinfo.Version:
			add("daemon", "health", Warn, fmt.Sprintf("daemon version %s differs from CLI %s", h.Version, buildinfo.Version), "pc daemon restart")
		default:
			add("daemon", "health", OK, fmt.Sprintf("daemon %s healthy (pid %d)", h.Version, h.PID), "")
		}
	}

	// Database
	if _, err := os.Stat(e.Paths.Database); err != nil {
		add("database", "sqlite", Warn, "database not created yet", "created on first daemon start")
	} else if v, err := schemaVersion(ctx, e.Paths.Database); err != nil {
		add("database", "sqlite", Fail, "cannot read database: "+err.Error(), "")
	} else {
		add("database", "sqlite", OK, fmt.Sprintf("%s (schema v%d)", e.Paths.Database, v), "")
	}

	// Dashboard assets
	if DashboardAssets == nil {
		add("dashboard", "assets", Warn, "dashboard assets check unavailable", "")
	} else if ok, detail := DashboardAssets(); ok {
		add("dashboard", "assets", OK, detail, "")
	} else {
		add("dashboard", "assets", Warn, detail, "build with `make build` to embed the dashboard")
	}

	// Tools (warnings only — capabilities report themselves as unavailable)
	for _, t := range []string{"systemctl", "journalctl", "wpctl", "nmcli", "bluetoothctl", "pacman", "notify-send", "wl-copy", "xdg-open"} {
		if _, err := e.LookPath(t); err != nil {
			add("tools", t, Warn, t+" not found", "related capabilities will be unavailable")
		} else {
			add("tools", t, OK, "found", "")
		}
	}

	// MCP integration (Codex), read-only
	home, _ := os.UserHomeDir()
	codexCfg := filepath.Join(home, ".codex", "config.toml")
	if b, err := os.ReadFile(codexCfg); err != nil {
		add("mcp", "codex", Warn, "no Codex config found", "pc mcp install codex")
	} else if bytes.Contains(b, []byte("personal-os")) {
		add("mcp", "codex", OK, "Codex config registers personal-os", "")
	} else {
		add("mcp", "codex", Warn, "Codex config does not register personal-os", "pc mcp install codex")
	}

	// Skills
	if SkillsStatus == nil {
		add("skills", "installed", Warn, "skills check unavailable", "")
	} else if n, detail, err := SkillsStatus(); err != nil {
		add("skills", "installed", Warn, err.Error(), "")
	} else if n == 0 {
		add("skills", "installed", Warn, "no skills installed", "pc skill install")
	} else {
		add("skills", "installed", OK, detail, "")
	}

	for _, c := range r.Checks {
		switch c.Status {
		case OK:
			r.OK++
		case Warn:
			r.Warn++
		case Fail:
			r.Fail++
		}
	}
	return r
}

func firstLine(s string) string {
	l, _, _ := strings.Cut(s, "\n")
	return l
}

func schemaVersion(ctx context.Context, path string) (int, error) {
	db, err := sql.Open("sqlite", "file:"+path+"?mode=ro&_pragma=busy_timeout(1000)")
	if err != nil {
		return 0, err
	}
	defer db.Close()
	var v int
	err = db.QueryRowContext(ctx, `SELECT COALESCE(MAX(version),0) FROM schema_migrations`).Scan(&v)
	return v, err
}
