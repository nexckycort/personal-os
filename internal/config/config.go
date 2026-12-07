// Package config resolves XDG paths and loads the persistent TOML
// configuration (~/.config/personal-os/config.toml).
//
// Persistent configuration lives in the TOML file. Temporary overrides (for
// example `pc dash start --port 9090`) never rewrite this file; they are
// passed per process (see internal/dashboard runtime overrides).
package config

import (
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"time"

	"github.com/BurntSushi/toml"
)

const appDir = "personal-os"

// Paths are the XDG locations used by Personal OS.
type Paths struct {
	ConfigDir  string // ~/.config/personal-os
	ConfigFile string // ~/.config/personal-os/config.toml
	DataDir    string // ~/.local/share/personal-os
	Database   string // ~/.local/share/personal-os/personal-os.db
	StateDir   string // ~/.local/state/personal-os
	CacheDir   string // ~/.cache/personal-os
	RuntimeDir string // $XDG_RUNTIME_DIR/personal-os
	Socket     string // $XDG_RUNTIME_DIR/personal-os/daemon.sock
}

func xdg(env, fallback string) string {
	if v := os.Getenv(env); v != "" && filepath.IsAbs(v) {
		return v
	}
	home, err := os.UserHomeDir()
	if err != nil {
		home = "/tmp"
	}
	return filepath.Join(home, fallback)
}

// ResolvePaths computes all paths from the current environment.
func ResolvePaths() Paths {
	cfg := filepath.Join(xdg("XDG_CONFIG_HOME", ".config"), appDir)
	data := filepath.Join(xdg("XDG_DATA_HOME", ".local/share"), appDir)
	state := filepath.Join(xdg("XDG_STATE_HOME", ".local/state"), appDir)
	cache := filepath.Join(xdg("XDG_CACHE_HOME", ".cache"), appDir)
	rt := os.Getenv("XDG_RUNTIME_DIR")
	if rt == "" || !filepath.IsAbs(rt) {
		rt = filepath.Join(os.TempDir(), fmt.Sprintf("personal-os-%d", os.Getuid()))
	} else {
		rt = filepath.Join(rt, appDir)
	}
	return Paths{
		ConfigDir:  cfg,
		ConfigFile: filepath.Join(cfg, "config.toml"),
		DataDir:    data,
		Database:   filepath.Join(data, "personal-os.db"),
		StateDir:   state,
		CacheDir:   cache,
		RuntimeDir: rt,
		Socket:     filepath.Join(rt, "daemon.sock"),
	}
}

// EnsureDirs creates the private directories used by the daemon.
func (p Paths) EnsureDirs() error {
	for _, d := range []string{p.ConfigDir, p.DataDir, p.StateDir, p.CacheDir, p.RuntimeDir} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return err
		}
		// MkdirAll does not tighten existing directories.
		if err := os.Chmod(d, 0o700); err != nil { //nolint:gosec // G302: a directory needs the x bit; 0700 is owner-only
			return err
		}
	}
	return nil
}

// Duration is a TOML-friendly time.Duration ("2s", "7d" supported).
type Duration struct{ time.Duration }

// UnmarshalText implements encoding.TextUnmarshaler.
func (d *Duration) UnmarshalText(b []byte) error {
	v, err := ParseDuration(string(b))
	if err != nil {
		return err
	}
	d.Duration = v
	return nil
}

// MarshalText implements encoding.TextMarshaler.
func (d Duration) MarshalText() ([]byte, error) { return []byte(d.String()), nil }

// ParseDuration extends time.ParseDuration with a "d" (day) suffix.
func ParseDuration(s string) (time.Duration, error) {
	if n := len(s); n > 1 && s[n-1] == 'd' {
		var days int
		if _, err := fmt.Sscanf(s[:n-1], "%d", &days); err != nil || days < 0 {
			return 0, fmt.Errorf("invalid duration %q", s)
		}
		return time.Duration(days) * 24 * time.Hour, nil
	}
	return time.ParseDuration(s)
}

// Config is the persistent configuration schema.
type Config struct {
	Daemon    DaemonConfig    `toml:"daemon" json:"daemon"`
	Dashboard DashboardConfig `toml:"dashboard" json:"dashboard"`
	Remote    RemoteConfig    `toml:"remote" json:"remote"`
	MCP       MCPConfig       `toml:"mcp" json:"mcp"`
	Telemetry TelemetryConfig `toml:"telemetry" json:"telemetry"`
	Security  SecurityConfig  `toml:"security" json:"security"`
	Files     FilesConfig     `toml:"files" json:"files"`
}

type DaemonConfig struct {
	Autostart      bool     `toml:"autostart" json:"autostart"`
	MaxConcurrent  int      `toml:"max_concurrent" json:"max_concurrent"`
	RequestTimeout Duration `toml:"request_timeout" json:"request_timeout"`
	LogLevel       string   `toml:"log_level" json:"log_level"`
}

type DashboardConfig struct {
	Autostart bool   `toml:"autostart" json:"autostart"`
	Host      string `toml:"host" json:"host"`
	Port      int    `toml:"port" json:"port"`
}

type RemoteConfig struct {
	Enabled bool `toml:"enabled" json:"enabled"`
}

type MCPConfig struct {
	Enabled bool `toml:"enabled" json:"enabled"`
}

type TelemetryConfig struct {
	Enabled   bool     `toml:"enabled" json:"enabled"`
	Interval  Duration `toml:"interval" json:"interval"`
	Retention Duration `toml:"retention" json:"retention"`
	History   bool     `toml:"history" json:"history"`
}

type SecurityConfig struct {
	RequireDangerousActionApproval bool     `toml:"require_dangerous_action_approval" json:"require_dangerous_action_approval"`
	ApprovalTTL                    Duration `toml:"approval_ttl" json:"approval_ttl"`
	AuditRetention                 Duration `toml:"audit_retention" json:"audit_retention"`
}

type FilesConfig struct {
	// AllowedRoots restricts file operations. "~" expands to $HOME.
	AllowedRoots []string `toml:"allowed_roots" json:"allowed_roots"`
}

// Default returns the documented defaults.
func Default() Config {
	return Config{
		Daemon:    DaemonConfig{Autostart: true, MaxConcurrent: 64, RequestTimeout: Duration{30 * time.Second}, LogLevel: "info"},
		Dashboard: DashboardConfig{Autostart: false, Host: "127.0.0.1", Port: 8080},
		Remote:    RemoteConfig{Enabled: false},
		MCP:       MCPConfig{Enabled: true},
		Telemetry: TelemetryConfig{Enabled: true, Interval: Duration{2 * time.Second}, Retention: Duration{7 * 24 * time.Hour}, History: false},
		Security: SecurityConfig{
			RequireDangerousActionApproval: true,
			ApprovalTTL:                    Duration{5 * time.Minute},
			AuditRetention:                 Duration{90 * 24 * time.Hour},
		},
		Files: FilesConfig{AllowedRoots: []string{"~/Documents", "~/Downloads", "~/Pictures", "~/Music", "~/Videos", "~/Desktop"}},
	}
}

// Load reads the config file (if present) on top of the defaults and validates it.
func Load(path string) (Config, error) {
	cfg := Default()
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return cfg, cfg.Validate()
	}
	if err != nil {
		return cfg, err
	}
	md, err := toml.Decode(string(b), &cfg)
	if err != nil {
		return cfg, fmt.Errorf("parse %s: %w", path, err)
	}
	if und := md.Undecoded(); len(und) > 0 {
		return cfg, fmt.Errorf("parse %s: unknown key %q", path, und[0].String())
	}
	return cfg, cfg.Validate()
}

// Validate checks semantic constraints.
func (c Config) Validate() error {
	var errs []error
	if c.Daemon.MaxConcurrent < 1 || c.Daemon.MaxConcurrent > 4096 {
		errs = append(errs, errors.New("daemon.max_concurrent must be between 1 and 4096"))
	}
	if c.Daemon.RequestTimeout.Duration <= 0 {
		errs = append(errs, errors.New("daemon.request_timeout must be positive"))
	}
	if c.Dashboard.Port < 1 || c.Dashboard.Port > 65535 {
		errs = append(errs, errors.New("dashboard.port must be between 1 and 65535"))
	}
	if ip := net.ParseIP(c.Dashboard.Host); ip == nil && c.Dashboard.Host != "localhost" {
		errs = append(errs, errors.New("dashboard.host must be an IP address or localhost"))
	} else if ip != nil && ip.IsUnspecified() {
		errs = append(errs, errors.New("dashboard.host must not be 0.0.0.0/::; use remote access instead"))
	}
	if c.Telemetry.Interval.Duration < 500*time.Millisecond {
		errs = append(errs, errors.New("telemetry.interval must be >= 500ms"))
	}
	if c.Security.ApprovalTTL.Duration <= 0 || c.Security.ApprovalTTL.Duration > 24*time.Hour {
		errs = append(errs, errors.New("security.approval_ttl must be in (0, 24h]"))
	}
	switch c.Daemon.LogLevel {
	case "debug", "info", "warn", "error":
	default:
		errs = append(errs, errors.New("daemon.log_level must be debug|info|warn|error"))
	}
	return errors.Join(errs...)
}

// ExpandHome expands a leading "~/" to the user's home directory.
func ExpandHome(p string) string {
	if p == "~" || len(p) > 1 && p[:2] == "~/" {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, p[1:])
		}
	}
	return p
}
