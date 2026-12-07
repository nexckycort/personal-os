package windows

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/nexckycort/personal-os/internal/actions"
	"github.com/nexckycort/personal-os/internal/capabilities"
	"github.com/nexckycort/personal-os/internal/protocol"
)

// ForEnvironment returns the compositor adapter for the detected session,
// or nil with a reason when none is implemented.
func ForEnvironment(ctx context.Context, d capabilities.Deps) (Compositor, string) {
	comp := ""
	if d.Env != nil {
		comp = d.Env.Get(ctx).Compositor
	}
	switch comp {
	case "kwin":
		dir := d.Paths.CacheDir
		if dir == "" || os.MkdirAll(dir, 0o700) != nil {
			dir = ""
		}
		return &KWin{TmpDir: dir}, ""
	case "":
		return nil, "no compositor detected (no graphical session visible to the daemon)"
	default:
		return nil, fmt.Sprintf("unsupported compositor %q: only KWin (KDE Plasma) is implemented", comp)
	}
}

// Availability combines compositor detection and its own check.
func Availability(ctx context.Context, c Compositor, reason string) protocol.Availability {
	if c == nil {
		return protocol.Availability{Status: protocol.Unavailable, Reason: reason}
	}
	return c.Available(ctx)
}

// Resolve selects windows matching a query: exact id, app/desktop-file id
// (case-insensitive), or a case-insensitive title substring.
func Resolve(ws []Window, q string) []Window {
	if q == "" {
		return nil
	}
	for _, w := range ws {
		if w.ID == q {
			return []Window{w}
		}
	}
	var byApp, byTitle []Window
	lq := strings.ToLower(q)
	for _, w := range ws {
		if strings.EqualFold(w.App, q) || strings.EqualFold(w.DesktopFile, q) || strings.EqualFold(lastDot(w.DesktopFile), q) {
			byApp = append(byApp, w)
		} else if strings.Contains(strings.ToLower(w.Title), lq) {
			byTitle = append(byTitle, w)
		}
	}
	if len(byApp) > 0 {
		return byApp
	}
	return byTitle
}

func lastDot(s string) string {
	if _, after, ok := strings.CutLast(s, "."); ok {
		return after
	}
	return s
}

// Ambiguous builds an AMBIGUOUS_TARGET error listing candidates.
func Ambiguous(q string, ws []Window) error {
	c := make([]string, 0, len(ws))
	for _, w := range ws {
		c = append(c, fmt.Sprintf("%s  %s — %s", w.ID, w.App, w.Title))
	}
	return protocol.Errorf(protocol.CodeAmbiguous, "%q matches %d windows; pass a window id", q, len(ws)).WithDetail("candidates", c)
}

// List is the output of windows.list.
type List struct {
	Compositor string   `json:"compositor"`
	Windows    []Window `json:"windows"`
}

// Target is the input of single-window operations.
type Target struct {
	Window string `json:"window" jsonschema:"window id, app id (e.g. firefox) or title substring"`
}

// Validate implements actions.Validator.
func (t *Target) Validate() error {
	if strings.TrimSpace(t.Window) == "" {
		return errors.New("window is required")
	}
	return nil
}

// Move is the input of windows.move.
type Move struct {
	Window  string `json:"window" jsonschema:"window id, app id or title substring"`
	Desktop int    `json:"desktop" jsonschema:"1-based virtual desktop number"`
}

// Validate implements actions.Validator.
func (m *Move) Validate() error {
	if strings.TrimSpace(m.Window) == "" {
		return errors.New("window is required")
	}
	if m.Desktop < 1 || m.Desktop > 64 {
		return errors.New("desktop must be between 1 and 64")
	}
	return nil
}

// Result is returned by window operations.
type Result struct {
	Operation string `json:"operation"`
	Window    Window `json:"window"`
}

// Register adds the windows capability.
func Register(reg *actions.Registry, d capabilities.Deps) {
	RegisterWith(reg, d, nil)
}

// RegisterWith allows tests to inject a compositor.
func RegisterWith(reg *actions.Registry, d capabilities.Deps, fixed Compositor) {
	comp := func(ctx context.Context) (Compositor, string) {
		if fixed != nil {
			return fixed, ""
		}
		return ForEnvironment(ctx, d)
	}
	reg.AddCapability(actions.Capability{
		ID:          "windows",
		Description: "List, focus, close, minimize, maximize and move application windows (KWin)",
		Check: func(ctx context.Context) protocol.Availability {
			c, why := comp(ctx)
			return Availability(ctx, c, why)
		},
	})
	read := actions.Definition{Category: "desktop", Capability: "windows", Risk: protocol.RiskRead,
		Permissions: []string{"desktop.windows.read"}, Idempotent: true, Timeout: 8 * time.Second, Dependencies: []string{"kwin"}}
	write := actions.Definition{Category: "desktop", Capability: "windows", Risk: protocol.RiskWrite,
		Permissions: []string{"desktop.windows.write"}, Timeout: 8 * time.Second, Dependencies: []string{"kwin"}}

	def := read
	def.ID, def.Name, def.Description = "windows.list", "List windows", "Normal application windows with title, app id, pid, desktops and geometry"
	actions.Register(reg, def, func(ctx context.Context, _ actions.Empty, _ *actions.Exec) (List, error) {
		c, why := comp(ctx)
		if c == nil {
			return List{}, protocol.ErrUnavailable("window management is unavailable", why)
		}
		ws, err := c.List(ctx)
		if ws == nil {
			ws = []Window{}
		}
		return List{Compositor: c.Name(), Windows: ws}, err
	})

	op := func(name string, pickFirstSameApp bool) func(ctx context.Context, q string, desktop int) (Result, error) {
		return func(ctx context.Context, q string, desktop int) (Result, error) {
			c, why := comp(ctx)
			if c == nil {
				return Result{}, protocol.ErrUnavailable("window management is unavailable", why)
			}
			ws, err := c.List(ctx)
			if err != nil {
				return Result{}, err
			}
			m := Resolve(ws, q)
			if len(m) == 0 {
				return Result{}, protocol.Errorf(protocol.CodeNotFound, "no window matches %q", q)
			}
			if len(m) > 1 && (!pickFirstSameApp || !sameApp(m)) {
				return Result{}, Ambiguous(q, m)
			}
			if err := c.Do(ctx, m[0].ID, name, desktop); err != nil {
				return Result{}, err
			}
			return Result{Operation: name, Window: m[0]}, nil
		}
	}
	summarize := func(verb string) func(json.RawMessage) string {
		return func(raw json.RawMessage) string {
			var t Target
			if json.Unmarshal(raw, &t) != nil {
				return verb + " a window"
			}
			return fmt.Sprintf("%s window %q", verb, t.Window)
		}
	}
	simple := []struct {
		id, name, desc string
		confirm, first bool
	}{
		{"windows.focus", "Focus window", "Activate (and unminimize) a window; with several windows of the same app the first is used", false, true},
		{"windows.close", "Close window", "Ask a window to close gracefully (the app may prompt to save)", true, false},
		{"windows.minimize", "Minimize window", "Minimize a window", false, false},
		{"windows.maximize", "Maximize window", "Maximize a window", false, false},
	}
	for _, s := range simple {
		def := write
		def.ID, def.Name, def.Description = s.id, s.name, s.desc
		def.RequiresConfirmation = s.confirm
		def.Idempotent = s.id != "windows.close"
		def.Summarize = summarize(strings.TrimPrefix(s.id, "windows."))
		run := op(strings.TrimPrefix(s.id, "windows."), s.first)
		actions.Register(reg, def, func(ctx context.Context, in Target, _ *actions.Exec) (Result, error) {
			return run(ctx, in.Window, 0)
		})
	}
	def = write
	def.ID, def.Name, def.Description = "windows.move", "Move window to desktop", "Move a window to a virtual desktop (1-based)"
	def.Idempotent = true
	runMove := op("move", false)
	actions.Register(reg, def, func(ctx context.Context, in Move, _ *actions.Exec) (Result, error) {
		return runMove(ctx, in.Window, in.Desktop)
	})
}

func sameApp(ws []Window) bool {
	for _, w := range ws[1:] {
		if w.App != ws[0].App {
			return false
		}
	}
	return true
}
