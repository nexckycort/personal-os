// Package windows implements window management. The only adapter so far is
// KWin (KDE Plasma 6, Wayland and X11): KWin exposes no D-Bus API to list or
// manipulate windows, so we load a short generated KWin script through
// org.kde.KWin /Scripting and receive its JSON result through a D-Bus call
// back to a private connection of the daemon.
//
// Scripts are generated from fixed templates; every external value (window
// IDs, desktop numbers) is embedded as a JSON literal, so no input can inject
// script code.
package windows

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"sync"
	"time"

	"github.com/godbus/dbus/v5"

	"github.com/nexckycort/personal-os/internal/protocol"
)

// Rect is a window frame geometry in logical pixels.
type Rect struct {
	X int `json:"x"`
	Y int `json:"y"`
	W int `json:"width"`
	H int `json:"height"`
}

// Window is a top-level application window.
type Window struct {
	ID          string `json:"id" jsonschema:"compositor window id (KWin internalId)"`
	Title       string `json:"title"`
	App         string `json:"app" jsonschema:"window class / app id"`
	DesktopFile string `json:"desktop_file,omitempty" jsonschema:"XDG desktop entry id without .desktop"`
	PID         int    `json:"pid"`
	Active      bool   `json:"active"`
	Minimized   bool   `json:"minimized"`
	FullScreen  bool   `json:"full_screen"`
	Desktops    []int  `json:"desktops" jsonschema:"1-based virtual desktop numbers; empty means all desktops"`
	Output      string `json:"output,omitempty"`
	Geometry    Rect   `json:"geometry"`
}

// Compositor is the window-management backend.
type Compositor interface {
	Name() string
	Available(ctx context.Context) protocol.Availability
	List(ctx context.Context) ([]Window, error)
	// Do applies an operation (focus, close, minimize, maximize, move) to a window id.
	Do(ctx context.Context, id, op string, desktop int) error
}

// KWin talks to KWin over the session bus.
type KWin struct {
	// TmpDir receives the transient script files (default os.TempDir()).
	TmpDir string
	mu     sync.Mutex
}

// Name implements Compositor.
func (k *KWin) Name() string { return "kwin" }

// Available implements Compositor.
func (k *KWin) Available(ctx context.Context) protocol.Availability {
	conn, err := dbus.SessionBus()
	if err != nil {
		return protocol.Availability{Status: protocol.Unavailable, Reason: "session D-Bus unreachable (is DBUS_SESSION_BUS_ADDRESS set for the daemon?)"}
	}
	var has bool
	if err := conn.BusObject().CallWithContext(ctx, "org.freedesktop.DBus.NameHasOwner", 0, "org.kde.KWin").Store(&has); err != nil || !has {
		return protocol.Availability{Status: protocol.Unavailable, Reason: "org.kde.KWin is not on the session bus"}
	}
	return protocol.Availability{Status: protocol.Available}
}

type bridge struct {
	token string
	ch    chan string
}

func (b *bridge) Result(token, payload string) *dbus.Error {
	if token == b.token {
		select {
		case b.ch <- payload:
		default:
		}
	}
	return nil
}

const bridgePath = "/org/personalos/KWinBridge"
const bridgeIface = "org.personalos.KWinBridge"

// scriptPrelude defines helpers shared by all generated scripts (ES5).
const scriptPrelude = `
function pcAll() { return workspace.windowList ? workspace.windowList() : workspace.clientList(); }
function pcDesktops() { return workspace.desktops || []; }
function pcFind(id) { var ws = pcAll(); for (var i = 0; i < ws.length; i++) { if (String(ws[i].internalId) === id) return ws[i]; } return null; }
function pcActive() { return workspace.activeWindow !== undefined ? workspace.activeWindow : workspace.activeClient; }
function pcDesktopNumbers(w) {
  var out = [], all = pcDesktops(), ds = w.desktops || [];
  for (var i = 0; i < ds.length; i++) for (var j = 0; j < all.length; j++) if (all[j].id === ds[i].id) out.push(j + 1);
  return out;
}
`

// BuildScript wraps a script body (which must `return` a JSON-able value)
// with the callback to service/token. Exported for tests.
func BuildScript(service, token, body string) string {
	svc, _ := json.Marshal(service)
	tok, _ := json.Marshal(token)
	return scriptPrelude + fmt.Sprintf(`
(function () {
  var r;
  try { r = (function () { %s })(); } catch (e) { r = { error: String(e) }; }
  callDBus(%s, %q, %q, "Result", %s, JSON.stringify(r === undefined ? null : r));
})();
`, body, svc, bridgePath, bridgeIface, tok)
}

// Run executes a script body inside KWin and returns its JSON result.
func (k *KWin) Run(ctx context.Context, body string) (json.RawMessage, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	conn, err := dbus.ConnectSessionBus()
	if err != nil {
		return nil, protocol.ErrUnavailable("session D-Bus unreachable", err.Error())
	}
	defer conn.Close()
	var rb [8]byte
	rand.Read(rb[:])
	token := hex.EncodeToString(rb[:])
	b := &bridge{token: token, ch: make(chan string, 1)}
	if err := conn.Export(b, bridgePath, bridgeIface); err != nil {
		return nil, err
	}
	f, err := os.CreateTemp(k.TmpDir, "pc-kwin-*.js")
	if err != nil {
		return nil, err
	}
	defer os.Remove(f.Name())
	if _, err := f.WriteString(BuildScript(conn.Names()[0], token, body)); err != nil {
		_ = f.Close()
		return nil, err
	}
	if err := f.Close(); err != nil {
		return nil, err
	}

	plugin := "personal-os-" + token
	scripting := conn.Object("org.kde.KWin", "/Scripting")
	var id int32
	if err := scripting.CallWithContext(ctx, "org.kde.kwin.Scripting.loadScript", 0, f.Name(), plugin).Store(&id); err != nil {
		return nil, protocol.ErrUnavailable("KWin scripting is unavailable", err.Error())
	}
	defer scripting.Call("org.kde.kwin.Scripting.unloadScript", 0, plugin)
	if id < 0 {
		return nil, protocol.Errorf(protocol.CodeExternalFailure, "KWin refused to load the script")
	}
	script := conn.Object("org.kde.KWin", dbus.ObjectPath(fmt.Sprintf("/Scripting/Script%d", id)))
	if c := script.CallWithContext(ctx, "org.kde.kwin.Script.run", 0); c.Err != nil {
		return nil, protocol.Errorf(protocol.CodeExternalFailure, "run KWin script: %v", c.Err)
	}
	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()
	select {
	case p := <-b.ch:
		var e struct {
			Error string `json:"error"`
		}
		if json.Unmarshal([]byte(p), &e) == nil && e.Error != "" {
			return nil, protocol.Errorf(protocol.CodeExternalFailure, "KWin script: %s", e.Error)
		}
		return json.RawMessage(p), nil
	case <-timer.C:
		return nil, protocol.Errorf(protocol.CodeTimeout, "KWin script did not answer in time")
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

const listBody = `
var out = [], ws = pcAll(), act = pcActive();
for (var i = 0; i < ws.length; i++) {
  var w = ws[i];
  if (!w.normalWindow || w.skipTaskbar) continue;
  var g = w.frameGeometry;
  out.push({ id: String(w.internalId), title: w.caption, app: String(w.resourceClass), desktop_file: w.desktopFileName || "",
    pid: w.pid, active: w === act, minimized: w.minimized, full_screen: w.fullScreen,
    desktops: pcDesktopNumbers(w), output: w.output ? w.output.name : "",
    geometry: { x: Math.round(g.x), y: Math.round(g.y), width: Math.round(g.width), height: Math.round(g.height) } });
}
return out;`

// List implements Compositor.
func (k *KWin) List(ctx context.Context) ([]Window, error) {
	raw, err := k.Run(ctx, listBody)
	if err != nil {
		return nil, err
	}
	return ParseWindows(raw)
}

// ParseWindows decodes the list script output.
func ParseWindows(raw []byte) ([]Window, error) {
	var ws []Window
	if err := json.Unmarshal(raw, &ws); err != nil {
		return nil, fmt.Errorf("decode KWin window list: %w", err)
	}
	for i := range ws {
		if ws[i].Desktops == nil {
			ws[i].Desktops = []int{}
		}
	}
	return ws, nil
}

// OpBody returns the script body for an operation. Exported for tests.
func OpBody(id, op string, desktop int) (string, error) {
	idJS, _ := json.Marshal(id)
	var action string
	switch op {
	case "focus":
		action = `w.minimized = false; if (workspace.activeWindow !== undefined) { workspace.activeWindow = w; } else { workspace.activeClient = w; }`
	case "close":
		action = `w.closeWindow();`
	case "minimize":
		action = `w.minimized = true;`
	case "maximize":
		action = `w.minimized = false; w.setMaximize(true, true);`
	case "move":
		action = fmt.Sprintf(`var ds = pcDesktops(); var n = %d; if (n < 1 || n > ds.length) return { error: "no virtual desktop " + n + " (have " + ds.length + ")" }; w.desktops = [ds[n - 1]];`, desktop)
	default:
		return "", fmt.Errorf("unknown window operation %q", op)
	}
	return fmt.Sprintf(`var w = pcFind(%s); if (!w) return { error: "window not found" }; %s return { ok: true };`, idJS, action), nil
}

// Do implements Compositor.
func (k *KWin) Do(ctx context.Context, id, op string, desktop int) error {
	body, err := OpBody(id, op, desktop)
	if err != nil {
		return err
	}
	_, err = k.Run(ctx, body)
	return err
}
