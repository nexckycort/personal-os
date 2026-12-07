package display

import (
	"context"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/godbus/dbus/v5"

	"github.com/nexckycort/personal-os/internal/capabilities"
	"github.com/nexckycort/personal-os/internal/platform/linux"
	"github.com/nexckycort/personal-os/internal/protocol"
)

// Panel is a brightness-controllable display.
type Panel struct {
	ID       string `json:"id"`
	Label    string `json:"label"`
	Internal bool   `json:"internal"`
	Value    int    `json:"value" jsonschema:"raw brightness value"`
	Max      int    `json:"max"`
	Percent  int    `json:"percent"`
	Backend  string `json:"backend"`
}

func percent(v, m int) int {
	if m <= 0 {
		return 0
	}
	return (v*100 + m/2) / m
}

// Brightness is a brightness backend.
type Brightness interface {
	Name() string
	List(ctx context.Context) ([]Panel, error)
	Set(ctx context.Context, p Panel, value int) error
}

// KDE uses org.kde.ScreenBrightness (PowerDevil, Plasma 6).
type KDE struct{}

const kdeName = "org.kde.ScreenBrightness"

// Name implements Brightness.
func (KDE) Name() string { return "kde" }

// KDEAvailable reports whether the service is on the session bus.
func KDEAvailable(ctx context.Context) bool {
	conn, err := dbus.SessionBus()
	if err != nil {
		return false
	}
	var has bool
	return conn.BusObject().CallWithContext(ctx, "org.freedesktop.DBus.NameHasOwner", 0, kdeName).Store(&has) == nil && has
}

// List implements Brightness.
func (KDE) List(ctx context.Context) ([]Panel, error) {
	conn, err := dbus.SessionBus()
	if err != nil {
		return nil, err
	}
	var names dbus.Variant
	if err := conn.Object(kdeName, "/org/kde/ScreenBrightness").CallWithContext(ctx, "org.freedesktop.DBus.Properties.Get", 0, kdeName, "DisplaysDBusNames").Store(&names); err != nil {
		return nil, protocol.Errorf(protocol.CodeExternalFailure, "ScreenBrightness: %v", err)
	}
	ids, _ := names.Value().([]string)
	var out []Panel
	for _, id := range ids {
		var props map[string]dbus.Variant
		if err := conn.Object(kdeName, dbus.ObjectPath("/org/kde/ScreenBrightness/"+id)).CallWithContext(ctx, "org.freedesktop.DBus.Properties.GetAll", 0, kdeName+".Display").Store(&props); err != nil {
			continue
		}
		p := Panel{ID: id, Backend: "kde"}
		p.Label, _ = props["Label"].Value().(string)
		p.Internal, _ = props["IsInternal"].Value().(bool)
		if v, ok := props["Brightness"].Value().(int32); ok {
			p.Value = int(v)
		}
		if v, ok := props["MaxBrightness"].Value().(int32); ok {
			p.Max = int(v)
		}
		p.Percent = percent(p.Value, p.Max)
		out = append(out, p)
	}
	return out, nil
}

// Set implements Brightness.
func (KDE) Set(ctx context.Context, p Panel, value int) error {
	conn, err := dbus.SessionBus()
	if err != nil {
		return err
	}
	// flags 0: show the on-screen indicator like a brightness key would.
	return conn.Object(kdeName, dbus.ObjectPath("/org/kde/ScreenBrightness/"+p.ID)).CallWithContext(ctx, kdeName+".Display.SetBrightness", 0, int32(min(max(value, 0), math.MaxInt32)), uint32(0)).Err
}

// Sysfs reads /sys/class/backlight and writes through logind, which allows
// the active session user to set backlight brightness without root.
type Sysfs struct{ Root string }

// Name implements Brightness.
func (Sysfs) Name() string { return "sysfs" }

// List implements Brightness.
func (s Sysfs) List(context.Context) ([]Panel, error) {
	dirs, _ := filepath.Glob(filepath.Join(s.Root, "class/backlight/*"))
	var out []Panel
	for _, dir := range dirs {
		cur, err1 := linux.ReadTrim(filepath.Join(dir, "brightness"))
		max, err2 := linux.ReadTrim(filepath.Join(dir, "max_brightness"))
		if err1 != nil || err2 != nil {
			continue
		}
		v, _ := strconv.Atoi(cur)
		m, _ := strconv.Atoi(max)
		name := filepath.Base(dir)
		out = append(out, Panel{ID: name, Label: name, Internal: true, Value: v, Max: m, Percent: percent(v, m), Backend: "sysfs"})
	}
	return out, nil
}

// Set implements Brightness.
func (Sysfs) Set(ctx context.Context, p Panel, value int) error {
	conn, err := dbus.SystemBus()
	if err != nil {
		return protocol.ErrUnavailable("system D-Bus unreachable", err.Error())
	}
	err = conn.Object("org.freedesktop.login1", "/org/freedesktop/login1/session/auto").
		CallWithContext(ctx, "org.freedesktop.login1.Session.SetBrightness", 0, "backlight", p.ID, uint32(min(max(value, 0), math.MaxInt32))).Err
	if err != nil {
		return protocol.Errorf(protocol.CodePermissionDenied, "logind refused to set brightness: %v", err).
			WithDetail("hint", "the daemon must run inside the active graphical session")
	}
	return nil
}

// DDC uses ddcutil (VCP feature 0x10) for external monitors. It needs
// read/write access to /dev/i2c-* (i2c group or udev rule).
type DDC struct{ Runner linux.Runner }

// Name implements Brightness.
func (DDC) Name() string { return "ddcutil" }

var ddcDisplayRe = regexp.MustCompile(`(?m)^Display (\d+)\s*$`)
var ddcMonitorRe = regexp.MustCompile(`(?m)^\s+Monitor:\s+(.*)$`)

// ParseDetect parses `ddcutil detect --brief`, returning display number → model.
func ParseDetect(out string) map[string]string {
	res := map[string]string{}
	blocks := ddcDisplayRe.FindAllStringSubmatchIndex(out, -1)
	for i, b := range blocks {
		end := len(out)
		if i+1 < len(blocks) {
			end = blocks[i+1][0]
		}
		num := out[b[2]:b[3]]
		label := "Display " + num
		if m := ddcMonitorRe.FindStringSubmatch(out[b[1]:end]); m != nil {
			parts := strings.Split(strings.TrimSpace(m[1]), ":")
			if len(parts) >= 2 && parts[1] != "" {
				label = parts[1]
			}
		}
		res[num] = label
	}
	return res
}

// ParseGetVCP parses `ddcutil getvcp 10 --brief` ("VCP 10 C 50 100").
func ParseGetVCP(out string) (cur, max int, err error) {
	f := strings.Fields(strings.TrimSpace(out))
	if len(f) < 5 || f[0] != "VCP" || f[2] != "C" {
		return 0, 0, fmt.Errorf("unexpected ddcutil output %q", strings.TrimSpace(out))
	}
	cur, err1 := strconv.Atoi(f[3])
	max, err2 := strconv.Atoi(f[4])
	if err1 != nil || err2 != nil {
		return 0, 0, fmt.Errorf("unexpected ddcutil values %q", out)
	}
	return cur, max, nil
}

// List implements Brightness.
func (d DDC) List(ctx context.Context) ([]Panel, error) {
	res, err := d.Runner.Run(ctx, linux.Command{Name: "ddcutil", Args: []string{"detect", "--brief"}, Timeout: 20 * time.Second})
	if err != nil {
		return nil, err
	}
	var out []Panel
	for num, label := range ParseDetect(string(res.Stdout)) {
		r, err := d.Runner.Run(ctx, linux.Command{Name: "ddcutil", Args: []string{"--display", num, "getvcp", "10", "--brief"}, Timeout: 10 * time.Second})
		if err != nil {
			continue
		}
		cur, max, err := ParseGetVCP(string(r.Stdout))
		if err != nil {
			continue
		}
		out = append(out, Panel{ID: "ddc-" + num, Label: label, Value: cur, Max: max, Percent: percent(cur, max), Backend: "ddcutil"})
	}
	return out, nil
}

// Set implements Brightness.
func (d DDC) Set(ctx context.Context, p Panel, value int) error {
	num := strings.TrimPrefix(p.ID, "ddc-")
	_, err := d.Runner.Run(ctx, linux.Command{Name: "ddcutil", Args: []string{"--display", num, "setvcp", "10", strconv.Itoa(value)}, Timeout: 10 * time.Second})
	return err
}

// Multi combines backends; panels are routed back to their backend.
type Multi []Brightness

// Name implements Brightness.
func (m Multi) Name() string {
	n := make([]string, 0, len(m))
	for _, b := range m {
		n = append(n, b.Name())
	}
	return strings.Join(n, "+")
}

// List implements Brightness.
func (m Multi) List(ctx context.Context) ([]Panel, error) {
	var out []Panel
	var lastErr error
	for _, b := range m {
		ps, err := b.List(ctx)
		if err != nil {
			lastErr = err
			continue
		}
		out = append(out, ps...)
	}
	if len(out) == 0 && lastErr != nil {
		return nil, lastErr
	}
	return out, nil
}

// Set implements Brightness.
func (m Multi) Set(ctx context.Context, p Panel, v int) error {
	for _, b := range m {
		if b.Name() == p.Backend {
			return b.Set(ctx, p, v)
		}
	}
	return fmt.Errorf("no backend %q", p.Backend)
}

// SelectBrightness picks the best backend(s) for this machine.
func SelectBrightness(ctx context.Context, d capabilities.Deps, sysRoot string) Brightness {
	if KDEAvailable(ctx) {
		return KDE{}
	}
	var m Multi
	if dirs, _ := filepath.Glob(filepath.Join(sysRoot, "class/backlight/*")); len(dirs) > 0 {
		m = append(m, Sysfs{Root: sysRoot})
	}
	if d.Runner != nil && linux.Has(d.Runner, "ddcutil") {
		if _, err := os.Stat("/dev/i2c-0"); err == nil {
			m = append(m, DDC{Runner: d.Runner})
		}
	}
	switch len(m) {
	case 0:
		return nil
	case 1:
		return m[0]
	}
	return m
}
