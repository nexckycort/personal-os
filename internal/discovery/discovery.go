// Package discovery detects the host environment: distribution, kernel,
// session type, desktop/compositor, and which integration tools exist.
package discovery

import (
	"bufio"
	"bytes"
	"context"
	"os"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"golang.org/x/sys/unix"

	"github.com/nexckycort/personal-os/internal/platform/linux"
)

// Environment is a snapshot of the detected host.
type Environment struct {
	Distribution   string          `json:"distribution"`
	DistributionID string          `json:"distribution_id"`
	IDLike         []string        `json:"id_like,omitempty"`
	ArchBased      bool            `json:"arch_based"`
	Kernel         string          `json:"kernel"`
	Architecture   string          `json:"architecture"`
	Hostname       string          `json:"hostname"`
	SessionType    string          `json:"session_type"` // wayland|x11|tty|unknown
	Desktop        string          `json:"desktop,omitempty"`
	Compositor     string          `json:"compositor,omitempty"` // kwin|hyprland|sway|gnome-shell|...
	GraphicalEnv   map[string]bool `json:"graphical_env"`
	Tools          map[string]bool `json:"tools"`
	DetectedAt     time.Time       `json:"detected_at"`
}

// Tools probed in PATH. Adapters must still check at call time.
var Tools = []string{
	"pacman", "checkupdates", "paru", "yay", "systemctl", "journalctl", "loginctl", "busctl",
	"wpctl", "pactl", "pw-cli", "nmcli", "ip", "bluetoothctl", "brightnessctl", "ddcutil",
	"kscreen-doctor", "wl-copy", "wl-paste", "xclip", "notify-send", "docker", "podman",
	"playerctl", "ffmpeg", "hyprctl", "swaymsg", "qdbus", "qdbus6", "spectacle", "grim",
	"lsblk", "df", "smartctl", "sensors", "upower", "xdg-open", "gio", "pkexec", "codex",
	"tailscale",
}

// Detect builds a fresh snapshot.
func Detect(fs linux.FS, r linux.Runner) Environment {
	env := Environment{
		Architecture: runtime.GOARCH,
		GraphicalEnv: map[string]bool{},
		Tools:        map[string]bool{},
		DetectedAt:   time.Now().UTC(),
	}
	if b, err := fs.ReadEtc("os-release"); err == nil {
		kv := ParseOSRelease(b)
		env.Distribution = kv["PRETTY_NAME"]
		env.DistributionID = kv["ID"]
		if like := kv["ID_LIKE"]; like != "" {
			env.IDLike = strings.Fields(like)
		}
		env.ArchBased = env.DistributionID == "arch" || slices.Contains(env.IDLike, "arch")
	}
	var uts unix.Utsname
	if unix.Uname(&uts) == nil {
		env.Kernel = unix.ByteSliceToString(uts.Release[:])
	}
	env.Hostname, _ = os.Hostname()
	for _, k := range []string{"WAYLAND_DISPLAY", "DISPLAY", "XDG_CURRENT_DESKTOP", "DBUS_SESSION_BUS_ADDRESS", "XDG_RUNTIME_DIR"} {
		env.GraphicalEnv[k] = os.Getenv(k) != ""
	}
	env.SessionType = sessionType()
	env.Desktop = os.Getenv("XDG_CURRENT_DESKTOP")
	for _, t := range Tools {
		env.Tools[t] = linux.Has(r, t)
	}
	env.Compositor = detectCompositor(fs, env.Desktop)
	return env
}

func sessionType() string {
	switch {
	case os.Getenv("WAYLAND_DISPLAY") != "":
		return "wayland"
	case os.Getenv("XDG_SESSION_TYPE") != "":
		return os.Getenv("XDG_SESSION_TYPE")
	case os.Getenv("DISPLAY") != "":
		return "x11"
	default:
		return "unknown"
	}
}

func detectCompositor(fs linux.FS, desktop string) string {
	d := strings.ToLower(desktop)
	switch {
	case os.Getenv("HYPRLAND_INSTANCE_SIGNATURE") != "" || strings.Contains(d, "hyprland"):
		return "hyprland"
	case os.Getenv("SWAYSOCK") != "" || strings.Contains(d, "sway"):
		return "sway"
	case strings.Contains(d, "kde"):
		return "kwin"
	case strings.Contains(d, "gnome"):
		return "gnome-shell"
	case strings.Contains(d, "i3"):
		return "i3"
	}
	// Fall back to scanning process names.
	entries, err := os.ReadDir(fs.Proc)
	if err != nil {
		return ""
	}
	known := []string{"kwin_wayland", "kwin_x11", "Hyprland", "sway", "gnome-shell", "i3"}
	for _, e := range entries {
		if e.Name()[0] < '0' || e.Name()[0] > '9' {
			continue
		}
		b, err := fs.ReadProc(e.Name() + "/comm")
		if err != nil {
			continue
		}
		c := strings.TrimSpace(string(b))
		if slices.Contains(known, c) {
			return strings.ToLower(strings.TrimSuffix(strings.TrimSuffix(c, "_wayland"), "_x11"))
		}
	}
	return ""
}

// ParseOSRelease parses /etc/os-release.
func ParseOSRelease(b []byte) map[string]string {
	out := map[string]string{}
	sc := bufio.NewScanner(bytes.NewReader(b))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || line[0] == '#' {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		out[k] = strings.Trim(v, `"'`)
	}
	return out
}

// Cache refreshes the environment snapshot at most once per TTL.
type Cache struct {
	mu   sync.Mutex
	env  Environment
	ttl  time.Duration
	fs   linux.FS
	r    linux.Runner
	when time.Time
}

// NewCache returns a cache with the given TTL.
func NewCache(fs linux.FS, r linux.Runner, ttl time.Duration) *Cache {
	return &Cache{fs: fs, r: r, ttl: ttl}
}

// Get returns a cached or fresh snapshot.
func (c *Cache) Get(_ context.Context) Environment {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.when.IsZero() || time.Since(c.when) > c.ttl {
		c.env = Detect(c.fs, c.r)
		c.when = time.Now()
	}
	return c.env
}

// HasTool reports whether a tool was detected.
func (c *Cache) HasTool(ctx context.Context, name string) bool {
	return c.Get(ctx).Tools[name]
}
