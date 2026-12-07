// Package desktop implements session-level desktop information, compositor
// virtual desktops ("workspaces" of the compositor — not Personal OS
// workspaces) and screenshots.
//
// Virtual desktops use KWin's org.kde.KWin.VirtualDesktopManager D-Bus API.
// Screenshots use Spectacle in background mode on KDE (KWin only grants its
// ScreenShot2 interface to authorized apps such as Spectacle) or grim on
// wlroots compositors.
package desktop

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"time"

	"github.com/godbus/dbus/v5"

	"github.com/nexckycort/personal-os/internal/actions"
	"github.com/nexckycort/personal-os/internal/capabilities"
	"github.com/nexckycort/personal-os/internal/config"
	"github.com/nexckycort/personal-os/internal/platform/linux"
	"github.com/nexckycort/personal-os/internal/protocol"
)

// VirtualDesktop is a compositor virtual desktop.
type VirtualDesktop struct {
	Number  int    `json:"number" jsonschema:"1-based position"`
	ID      string `json:"id"`
	Name    string `json:"name"`
	Current bool   `json:"current"`
}

// Desktops abstracts the virtual-desktop backend.
type Desktops interface {
	List(ctx context.Context) ([]VirtualDesktop, error)
	Switch(ctx context.Context, id string) error
}

// KWinDesktops uses org.kde.KWin /VirtualDesktopManager.
type KWinDesktops struct{}

const vdmIface = "org.kde.KWin.VirtualDesktopManager"

func vdm() (dbus.BusObject, error) {
	conn, err := dbus.SessionBus()
	if err != nil {
		return nil, protocol.ErrUnavailable("session D-Bus unreachable", err.Error())
	}
	return conn.Object("org.kde.KWin", "/VirtualDesktopManager"), nil
}

// List implements Desktops.
func (KWinDesktops) List(ctx context.Context) ([]VirtualDesktop, error) {
	o, err := vdm()
	if err != nil {
		return nil, err
	}
	var cur dbus.Variant
	if err := o.CallWithContext(ctx, "org.freedesktop.DBus.Properties.Get", 0, vdmIface, "current").Store(&cur); err != nil {
		return nil, protocol.ErrUnavailable("KWin virtual desktops unavailable", err.Error())
	}
	var ds dbus.Variant
	if err := o.CallWithContext(ctx, "org.freedesktop.DBus.Properties.Get", 0, vdmIface, "desktops").Store(&ds); err != nil {
		return nil, protocol.ErrUnavailable("KWin virtual desktops unavailable", err.Error())
	}
	curID, _ := cur.Value().(string)
	return ParseDesktops(ds.Value(), curID)
}

// ParseDesktops decodes the a(uss)/a(iss) "desktops" property value.
func ParseDesktops(v any, current string) ([]VirtualDesktop, error) {
	rows, ok := v.([][]any)
	if !ok {
		return nil, fmt.Errorf("unexpected desktops type %T", v)
	}
	out := make([]VirtualDesktop, 0, len(rows))
	for _, r := range rows {
		if len(r) != 3 {
			continue
		}
		var pos int
		switch n := r[0].(type) {
		case uint32:
			pos = int(n)
		case int32:
			pos = int(n)
		}
		id, _ := r[1].(string)
		name, _ := r[2].(string)
		out = append(out, VirtualDesktop{Number: pos + 1, ID: id, Name: name, Current: id == current})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Number < out[j].Number })
	return out, nil
}

// Switch implements Desktops.
func (KWinDesktops) Switch(ctx context.Context, id string) error {
	o, err := vdm()
	if err != nil {
		return err
	}
	return o.CallWithContext(ctx, "org.freedesktop.DBus.Properties.Set", 0, vdmIface, "current", dbus.MakeVariant(id)).Err
}

// Info is the output of desktop.info.
type Info struct {
	SessionType     string           `json:"session_type"`
	Desktop         string           `json:"desktop"`
	Compositor      string           `json:"compositor"`
	GraphicalEnv    map[string]bool  `json:"graphical_env" jsonschema:"which session variables the daemon sees"`
	VirtualDesktops []VirtualDesktop `json:"virtual_desktops,omitempty"`
	Warnings        []string         `json:"warnings,omitempty"`
}

// WorkspaceList is the output of desktop.workspaces.
type WorkspaceList struct {
	Workspaces []VirtualDesktop `json:"workspaces"`
}

// Switch is the input of desktop.workspace.switch.
type SwitchInput struct {
	Workspace string `json:"workspace" jsonschema:"1-based number, desktop id or exact name"`
}

// Validate implements actions.Validator.
func (s *SwitchInput) Validate() error {
	if s.Workspace == "" {
		return errors.New("workspace is required")
	}
	return nil
}

// ScreenshotInput is the input of desktop.screenshot.
type ScreenshotInput struct {
	Mode        string `json:"mode,omitempty" jsonschema:"fullscreen (default), monitor or active_window"`
	Destination string `json:"destination,omitempty" jsonschema:"cache (default, ~/.cache/personal-os/screenshots) or pictures (~/Pictures/Screenshots)"`
}

// Validate implements actions.Validator.
func (s *ScreenshotInput) Validate() error {
	switch s.Mode {
	case "", "fullscreen", "monitor", "active_window":
	default:
		return errors.New("mode must be fullscreen, monitor or active_window")
	}
	switch s.Destination {
	case "", "cache", "pictures":
	default:
		return errors.New("destination must be cache or pictures")
	}
	return nil
}

// Screenshot is the output of desktop.screenshot.
type Screenshot struct {
	Path  string `json:"path"`
	Bytes int64  `json:"bytes"`
	Mode  string `json:"mode"`
	Tool  string `json:"tool"`
}

func isKDE(ctx context.Context, d capabilities.Deps) bool {
	return d.Env != nil && d.Env.Get(ctx).Compositor == "kwin"
}

// Register adds the desktop capabilities.
func Register(reg *actions.Registry, d capabilities.Deps) {
	RegisterWith(reg, d, nil)
}

// RegisterWith allows tests to inject a virtual-desktop backend.
func RegisterWith(reg *actions.Registry, d capabilities.Deps, fixed Desktops) {
	backend := func(ctx context.Context) (Desktops, string) {
		if fixed != nil {
			return fixed, ""
		}
		if isKDE(ctx, d) {
			return KWinDesktops{}, ""
		}
		comp := ""
		if d.Env != nil {
			comp = d.Env.Get(ctx).Compositor
		}
		if comp == "" {
			return nil, "no compositor detected"
		}
		return nil, fmt.Sprintf("virtual desktops are only implemented for KWin (detected %q)", comp)
	}
	reg.AddCapability(actions.Capability{
		ID:          "desktop",
		Description: "Graphical session information and compositor virtual desktops",
		Check: func(ctx context.Context) protocol.Availability {
			if d.Env == nil {
				return protocol.Availability{Status: protocol.Available}
			}
			e := d.Env.Get(ctx)
			if !e.GraphicalEnv["WAYLAND_DISPLAY"] && !e.GraphicalEnv["DISPLAY"] {
				return protocol.Availability{Status: protocol.Degraded, Reason: "daemon environment has neither WAYLAND_DISPLAY nor DISPLAY; import the session environment (systemctl --user import-environment)"}
			}
			if _, why := backend(ctx); why != "" {
				return protocol.Availability{Status: protocol.Degraded, Reason: why}
			}
			return protocol.Availability{Status: protocol.Available}
		},
	})
	reg.AddCapability(actions.Capability{
		ID:          "screenshot",
		Description: "On-demand screenshots (Spectacle on KDE, grim on wlroots)",
		Check: func(ctx context.Context) protocol.Availability {
			if _, err := screenshotTool(ctx, d); err != nil {
				return protocol.Availability{Status: protocol.Unavailable, Reason: err.Error()}
			}
			return protocol.Availability{Status: protocol.Available}
		},
	})

	read := actions.Definition{Category: "desktop", Capability: "desktop", Risk: protocol.RiskRead,
		Permissions: []string{"desktop.windows.read"}, Idempotent: true, Timeout: 5 * time.Second}

	def := read
	def.ID, def.Name, def.Description = "desktop.info", "Desktop info", "Session type, desktop environment, compositor and virtual desktops"
	actions.Register(reg, def, func(ctx context.Context, _ actions.Empty, _ *actions.Exec) (Info, error) {
		info := Info{GraphicalEnv: map[string]bool{}}
		if d.Env != nil {
			e := d.Env.Get(ctx)
			info.SessionType, info.Desktop, info.Compositor, info.GraphicalEnv = e.SessionType, e.Desktop, e.Compositor, e.GraphicalEnv
			if !e.GraphicalEnv["DBUS_SESSION_BUS_ADDRESS"] {
				info.Warnings = append(info.Warnings, "DBUS_SESSION_BUS_ADDRESS is not set in the daemon environment")
			}
		}
		if b, why := backend(ctx); b != nil {
			ds, err := b.List(ctx)
			if err != nil {
				info.Warnings = append(info.Warnings, "virtual desktops: "+protocol.AsError(err).Message)
			}
			info.VirtualDesktops = ds
		} else {
			info.Warnings = append(info.Warnings, why)
		}
		return info, nil
	})

	def = read
	def.ID, def.Name, def.Description = "desktop.workspaces", "Virtual desktops", "Compositor virtual desktops and which one is current"
	actions.Register(reg, def, func(ctx context.Context, _ actions.Empty, _ *actions.Exec) (WorkspaceList, error) {
		b, why := backend(ctx)
		if b == nil {
			return WorkspaceList{}, protocol.ErrUnavailable("virtual desktops are unavailable", why)
		}
		ds, err := b.List(ctx)
		return WorkspaceList{Workspaces: ds}, err
	})

	def = read
	def.ID, def.Name, def.Description = "desktop.workspace.switch", "Switch virtual desktop", "Switch to a virtual desktop by number, id or name"
	def.Risk, def.Permissions = protocol.RiskWrite, []string{"desktop.windows.write"}
	actions.Register(reg, def, func(ctx context.Context, in SwitchInput, _ *actions.Exec) (VirtualDesktop, error) {
		b, why := backend(ctx)
		if b == nil {
			return VirtualDesktop{}, protocol.ErrUnavailable("virtual desktops are unavailable", why)
		}
		ds, err := b.List(ctx)
		if err != nil {
			return VirtualDesktop{}, err
		}
		target, ok := pick(ds, in.Workspace)
		if !ok {
			return VirtualDesktop{}, protocol.Errorf(protocol.CodeNotFound, "no virtual desktop %q (have %d)", in.Workspace, len(ds))
		}
		if err := b.Switch(ctx, target.ID); err != nil {
			return VirtualDesktop{}, protocol.Errorf(protocol.CodeExternalFailure, "switch desktop: %v", err)
		}
		target.Current = true
		return target, nil
	})

	def = actions.Definition{
		ID: "desktop.screenshot", Name: "Screenshot", Category: "desktop", Capability: "screenshot",
		Description: "Capture the screen, current monitor or active window to a PNG file and return its path",
		Risk:        protocol.RiskRead, Permissions: []string{"desktop.screenshot"}, Timeout: 20 * time.Second,
		Dependencies: []string{"spectacle|grim"},
	}
	actions.Register(reg, def, func(ctx context.Context, in ScreenshotInput, _ *actions.Exec) (Screenshot, error) {
		return takeScreenshot(ctx, d, in)
	})
}

func pick(ds []VirtualDesktop, sel string) (VirtualDesktop, bool) {
	var n int
	if _, err := fmt.Sscanf(sel, "%d", &n); err == nil && strconv.Itoa(n) == sel {
		for _, v := range ds {
			if v.Number == n {
				return v, true
			}
		}
		return VirtualDesktop{}, false
	}
	for _, v := range ds {
		if v.ID == sel || v.Name == sel {
			return v, true
		}
	}
	return VirtualDesktop{}, false
}

func screenshotTool(ctx context.Context, d capabilities.Deps) (string, error) {
	if d.Runner == nil {
		return "", errors.New("no command runner")
	}
	comp := ""
	if d.Env != nil {
		comp = d.Env.Get(ctx).Compositor
	}
	switch {
	case comp == "kwin" && linux.Has(d.Runner, "spectacle"):
		return "spectacle", nil
	case comp == "kwin":
		return "", errors.New("spectacle is not installed (KWin only allows authorized apps to capture the screen)")
	case comp != "kwin" && linux.Has(d.Runner, "grim") && os.Getenv("WAYLAND_DISPLAY") != "":
		return "grim", nil
	}
	return "", fmt.Errorf("no supported screenshot tool for compositor %q", comp)
}

func takeScreenshot(ctx context.Context, d capabilities.Deps, in ScreenshotInput) (Screenshot, error) {
	tool, err := screenshotTool(ctx, d)
	if err != nil {
		return Screenshot{}, protocol.ErrUnavailable("screenshots are unavailable", err.Error())
	}
	mode := in.Mode
	if mode == "" {
		mode = "fullscreen"
	}
	var dir string
	if in.Destination == "pictures" {
		dir = config.ExpandHome("~/Pictures/Screenshots")
	} else {
		base := d.Paths.CacheDir
		if base == "" {
			base = filepath.Join(os.TempDir(), "personal-os")
		}
		dir = filepath.Join(base, "screenshots")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return Screenshot{}, err
	}
	path := filepath.Join(dir, "pc-"+time.Now().Format("20060102-150405.000")+".png")
	var args []string
	switch tool {
	case "spectacle":
		flag := map[string]string{"fullscreen": "-f", "monitor": "-m", "active_window": "-a"}[mode]
		args = []string{"-b", "-n", flag, "-o", path}
	case "grim":
		if mode != "fullscreen" {
			return Screenshot{}, protocol.ErrUnavailable("only fullscreen captures are supported with grim", "mode "+mode)
		}
		args = []string{path}
	}
	if _, err := d.Runner.Run(ctx, linux.Command{Name: tool, Args: args, Timeout: 15 * time.Second}); err != nil {
		return Screenshot{}, err
	}
	st, err := os.Stat(path)
	if err != nil {
		return Screenshot{}, protocol.Errorf(protocol.CodeExternalFailure, "%s finished but produced no file", tool)
	}
	if err := os.Chmod(path, 0o600); err != nil {
		_ = os.Remove(path)
		return Screenshot{}, protocol.Errorf(protocol.CodeInternal, "restrict screenshot permissions: %v", err)
	}
	return Screenshot{Path: path, Bytes: st.Size(), Mode: mode, Tool: tool}, nil
}
