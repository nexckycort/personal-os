// Package power implements the power capabilities:
//
//   - "power": lock the graphical session, suspend, reboot and power off
//     through systemd-logind on the system D-Bus. Policy decisions (who may
//     reboot) remain with polkit/logind.
//   - "power_profiles": power-saver/balanced/performance via
//     power-profiles-daemon (powerprofilesctl).
//   - "battery_charge": battery charge thresholds in sysfs, written as root
//     through pkexec and the `pc helper charge-limit` command.
package power

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"sync"
	"time"

	"github.com/godbus/dbus/v5"

	"github.com/nexckycort/personal-os/internal/actions"
	"github.com/nexckycort/personal-os/internal/capabilities"
	"github.com/nexckycort/personal-os/internal/platform/linux"
	"github.com/nexckycort/personal-os/internal/protocol"
)

const (
	logindDest   = "org.freedesktop.login1"
	logindPath   = "/org/freedesktop/login1"
	managerIface = "org.freedesktop.login1.Manager"
	sessionIface = "org.freedesktop.login1.Session"
)

// Logind is the subset of logind used here; tests provide a fake.
type Logind interface {
	Can(ctx context.Context, what string) (string, error) // CanSuspend, CanReboot...
	Call(ctx context.Context, method string) error        // Suspend, Reboot, PowerOff (interactive=false)
	LockSession(ctx context.Context, uid uint32) (string, error)
}

// DBusLogind talks to the real logind.
type DBusLogind struct{}

func sysbus() (*dbus.Conn, error) {
	c, err := dbus.ConnectSystemBus()
	if err != nil {
		return nil, protocol.ErrUnavailable("system D-Bus is not reachable", err.Error())
	}
	return c, nil
}

// Can calls Manager.Can<What>.
func (DBusLogind) Can(ctx context.Context, what string) (string, error) {
	c, err := sysbus()
	if err != nil {
		return "", err
	}
	defer c.Close()
	var s string
	err = c.Object(logindDest, logindPath).CallWithContext(ctx, managerIface+".Can"+what, 0).Store(&s)
	return s, err
}

// Call invokes a power method without interactive authorization.
func (DBusLogind) Call(ctx context.Context, method string) error {
	c, err := sysbus()
	if err != nil {
		return err
	}
	defer c.Close()
	return c.Object(logindDest, logindPath).CallWithContext(ctx, managerIface+"."+method, 0, false).Err
}

// LockSession locks the active graphical session of uid.
func (DBusLogind) LockSession(ctx context.Context, uid uint32) (string, error) {
	c, err := sysbus()
	if err != nil {
		return "", err
	}
	defer c.Close()
	type sess struct {
		ID   string
		UID  uint32
		User string
		Seat string
		Path dbus.ObjectPath
	}
	var list []sess
	if err := c.Object(logindDest, logindPath).CallWithContext(ctx, managerIface+".ListSessions", 0).Store(&list); err != nil {
		return "", err
	}
	var fallback string
	for _, s := range list {
		if s.UID != uid {
			continue
		}
		obj := c.Object(logindDest, s.Path)
		typ, _ := obj.GetProperty(sessionIface + ".Type")
		active, _ := obj.GetProperty(sessionIface + ".Active")
		t, _ := typ.Value().(string)
		if t != "wayland" && t != "x11" {
			continue
		}
		if a, _ := active.Value().(bool); a {
			return s.ID, obj.CallWithContext(ctx, sessionIface+".Lock", 0).Err
		}
		if fallback == "" {
			fallback = string(s.Path)
		}
	}
	if fallback != "" {
		return "", protocol.Errorf(protocol.CodeConflict, "graphical session is not active")
	}
	return "", protocol.ErrUnavailable("no graphical session found for this user", "no session")
}

// Capabilities is the output of power.status.
type Capabilities struct {
	CanSuspend   string `json:"can_suspend"`
	CanHibernate string `json:"can_hibernate"`
	CanReboot    string `json:"can_reboot"`
	CanPowerOff  string `json:"can_power_off"`
}

// Result is the output of power actions.
type Result struct {
	Action  string `json:"action"`
	Session string `json:"session,omitempty"`
	Done    bool   `json:"done"`
}

func mapErr(err error, what string) error {
	if err == nil {
		return nil
	}
	if de, ok := errors.AsType[dbus.Error](err); ok {
		switch de.Name {
		case "org.freedesktop.DBus.Error.AccessDenied", "org.freedesktop.DBus.Error.InteractiveAuthorizationRequired":
			return protocol.Errorf(protocol.CodePrivilegeRequired, "%s was not authorized by polkit: %s", what, de.Error())
		}
	}
	return protocol.AsError(err)
}

// Register adds the power capability.
func Register(reg *actions.Registry, d capabilities.Deps) {
	RegisterWith(reg, d, DBusLogind{})
	registerProfiles(reg, d.Runner)
	sys := d.FS.Sys
	if sys == "" {
		sys = linux.HostFS.Sys
	}
	registerBattery(reg, BatteryDeps{Sys: sys, Runner: d.Runner, Self: selfExe})
}

// RegisterWith registers with a specific logind implementation.
func RegisterWith(reg *actions.Registry, _ capabilities.Deps, ld Logind) {
	var mu sync.Mutex
	var last protocol.Availability
	var checkedAt time.Time
	reg.AddCapability(actions.Capability{
		ID: "power", Description: "Session lock, suspend, reboot and power off via systemd-logind (D-Bus)",
		Check: func(ctx context.Context) protocol.Availability {
			mu.Lock()
			defer mu.Unlock()
			if time.Since(checkedAt) < 30*time.Second {
				return last
			}
			last, checkedAt = protocol.Availability{Status: protocol.Available}, time.Now()
			if _, err := ld.Can(ctx, "PowerOff"); err != nil {
				last = protocol.Availability{Status: protocol.Unavailable, Reason: "systemd-logind unavailable: " + err.Error()}
			}
			return last
		},
	})
	base := actions.Definition{Category: "power", Capability: "power", Timeout: 10 * time.Second, Dependencies: []string{"systemd-logind"}}

	def := base
	def.ID, def.Name, def.Description = "power.status", "Power capabilities", "Whether suspend, hibernate, reboot and power off are permitted (yes|no|challenge|na)"
	def.Risk, def.Permissions, def.Idempotent = protocol.RiskRead, []string{"system.read"}, true
	actions.Register(reg, def, func(ctx context.Context, _ actions.Empty, _ *actions.Exec) (Capabilities, error) {
		var c Capabilities
		var err error
		for what, dst := range map[string]*string{"Suspend": &c.CanSuspend, "Hibernate": &c.CanHibernate, "Reboot": &c.CanReboot, "PowerOff": &c.CanPowerOff} {
			if *dst, err = ld.Can(ctx, what); err != nil {
				return c, mapErr(err, "query")
			}
		}
		return c, nil
	})

	def = base
	def.ID, def.Name, def.Description = "power.lock", "Lock session", "Lock the active graphical session of the current user"
	def.Risk, def.Permissions, def.Idempotent = protocol.RiskWrite, []string{"power.lock"}, true
	actions.Register(reg, def, func(ctx context.Context, _ actions.Empty, _ *actions.Exec) (Result, error) {
		id, err := ld.LockSession(ctx, uint32(os.Getuid())) //nolint:gosec // G115: Linux uids are uint32 (uid_t)
		if err != nil {
			return Result{}, mapErr(err, "lock")
		}
		return Result{Action: "lock", Session: id, Done: true}, nil
	})

	type op struct {
		id, method, perm, desc, risk string
		confirm                      bool
	}
	for _, o := range []op{
		{"power.suspend", "Suspend", "power.suspend", "Suspend the computer to RAM", protocol.RiskWrite, true},
		{"power.reboot", "Reboot", "power.reboot", "Reboot the computer", protocol.RiskDangerous, true},
		{"power.shutdown", "PowerOff", "power.shutdown", "Power off the computer", protocol.RiskDangerous, true},
	} {
		def = base
		def.ID, def.Name, def.Description, def.Risk, def.Permissions = o.id, o.method, o.desc+" (systemd-logind; polkit decides authorization)", o.risk, []string{o.perm}
		def.RequiresConfirmation = o.confirm

		def.Summarize = func(json.RawMessage) string {
			return map[string]string{"Suspend": "suspend", "Reboot": "reboot", "PowerOff": "power off"}[o.method] + " the computer now"
		}
		actions.Register(reg, def, func(ctx context.Context, _ actions.Empty, _ *actions.Exec) (Result, error) {
			can, err := ld.Can(ctx, o.method)
			if err != nil {
				return Result{}, mapErr(err, o.method)
			}
			switch can {
			case "na":
				return Result{}, protocol.ErrUnavailable(o.method+" is not supported on this system", "logind reports na")
			case "no":
				return Result{}, protocol.Errorf(protocol.CodePrivilegeRequired, "logind does not allow %s for this user", o.method)
			}
			if err := ld.Call(ctx, o.method); err != nil {
				return Result{}, mapErr(err, o.method)
			}
			return Result{Action: o.method, Done: true}, nil
		})
	}
}
