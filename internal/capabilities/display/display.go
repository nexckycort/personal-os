// Package display lists monitors and controls brightness.
//
// Monitors come from `kscreen-doctor -j` on KDE, else from DRM connectors in
// /sys/class/drm. Brightness prefers KDE's org.kde.ScreenBrightness service
// (covers laptop panels and DDC/CI monitors without extra privileges), then
// the sysfs backlight written through logind's Session.SetBrightness (no
// root needed), then ddcutil for external monitors.
package display

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/nexckycort/personal-os/internal/actions"
	"github.com/nexckycort/personal-os/internal/capabilities"
	"github.com/nexckycort/personal-os/internal/platform/linux"
	"github.com/nexckycort/personal-os/internal/protocol"
)

// Display is a connected or known monitor output.
type Display struct {
	Name      string  `json:"name"`
	Connected bool    `json:"connected"`
	Enabled   bool    `json:"enabled"`
	Primary   bool    `json:"primary"`
	Internal  bool    `json:"internal"`
	Width     int     `json:"width,omitempty"`
	Height    int     `json:"height,omitempty"`
	RefreshHz float64 `json:"refresh_hz,omitempty"`
	Scale     float64 `json:"scale,omitempty"`
	Rotation  string  `json:"rotation,omitempty"`
	X         int     `json:"x"`
	Y         int     `json:"y"`
	WidthMM   int     `json:"width_mm,omitempty"`
	HeightMM  int     `json:"height_mm,omitempty"`
	Source    string  `json:"source" jsonschema:"kscreen or drm"`
}

type ksOutput struct {
	Name          string                      `json:"name"`
	Connected     bool                        `json:"connected"`
	Enabled       bool                        `json:"enabled"`
	Priority      int                         `json:"priority"`
	Type          int                         `json:"type"`
	Rotation      int                         `json:"rotation"`
	Scale         float64                     `json:"scale"`
	CurrentModeID string                      `json:"currentModeId"`
	Pos           struct{ X, Y int }          `json:"pos"`
	SizeMM        struct{ Width, Height int } `json:"sizeMM"`
	Modes         []struct {
		ID          string                      `json:"id"`
		RefreshRate float64                     `json:"refreshRate"`
		Size        struct{ Width, Height int } `json:"size"`
	} `json:"modes"`
}

var rotations = map[int]string{1: "normal", 2: "left", 4: "inverted", 8: "right"}

// ParseKScreen parses `kscreen-doctor -j`.
func ParseKScreen(b []byte) ([]Display, error) {
	var doc struct {
		Outputs []ksOutput `json:"outputs"`
	}
	if err := json.Unmarshal(b, &doc); err != nil {
		return nil, fmt.Errorf("parse kscreen-doctor: %w", err)
	}
	out := make([]Display, 0, len(doc.Outputs))
	for _, o := range doc.Outputs {
		d := Display{Name: o.Name, Connected: o.Connected, Enabled: o.Enabled, Primary: o.Enabled && o.Priority == 1,
			Internal: o.Type == 7 || strings.HasPrefix(o.Name, "eDP") || strings.HasPrefix(o.Name, "LVDS"),
			Scale:    o.Scale, Rotation: rotations[o.Rotation], X: o.Pos.X, Y: o.Pos.Y,
			WidthMM: o.SizeMM.Width, HeightMM: o.SizeMM.Height, Source: "kscreen"}
		for _, m := range o.Modes {
			if m.ID == o.CurrentModeID {
				d.Width, d.Height = m.Size.Width, m.Size.Height
				d.RefreshHz = float64(int(m.RefreshRate*100+0.5)) / 100
			}
		}
		out = append(out, d)
	}
	return out, nil
}

// ReadDRM lists connectors from /sys/class/drm (fallback without kscreen).
func ReadDRM(sysRoot string) ([]Display, error) {
	matches, err := filepath.Glob(filepath.Join(sysRoot, "class/drm/card*-*"))
	if err != nil {
		return nil, err
	}
	var out []Display
	for _, m := range matches {
		status, err := linux.ReadTrim(filepath.Join(m, "status"))
		if err != nil {
			continue
		}
		base := filepath.Base(m)
		name := base[strings.Index(base, "-")+1:]
		d := Display{Name: name, Connected: status == "connected", Source: "drm",
			Internal: strings.HasPrefix(name, "eDP") || strings.HasPrefix(name, "LVDS")}
		if en, err := linux.ReadTrim(filepath.Join(m, "enabled")); err == nil {
			d.Enabled = en == "enabled"
		}
		if modes, err := linux.ReadTrim(filepath.Join(m, "modes")); err == nil && modes != "" {
			first, _, _ := strings.Cut(modes, "\n")
			if w, h, ok := strings.Cut(first, "x"); ok {
				d.Width, _ = strconv.Atoi(w)
				d.Height, _ = strconv.Atoi(strings.TrimRightFunc(h, func(r rune) bool { return r < '0' || r > '9' }))
			}
		}
		out = append(out, d)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// List is the output of display.list.
type List struct {
	Displays []Display `json:"displays"`
}

// BrightnessList is the output of display.brightness.get.
type BrightnessList struct {
	Panels []Panel `json:"panels"`
}

// GetInput is the input of display.brightness.get.
type GetInput struct {
	Display string `json:"display,omitempty" jsonschema:"panel id or label; all panels when empty"`
}

// SetInput is the input of display.brightness.set.
type SetInput struct {
	Percent int    `json:"percent" jsonschema:"brightness percent, 1-100"`
	Display string `json:"display,omitempty" jsonschema:"panel id or label; the internal panel (or the only one) when empty"`
}

// Validate implements actions.Validator.
func (s *SetInput) Validate() error {
	if s.Percent < 1 || s.Percent > 100 {
		return errors.New("percent must be between 1 and 100 (0 could turn the panel off)")
	}
	return nil
}

func pickPanel(ps []Panel, sel string) (Panel, error) {
	if len(ps) == 0 {
		return Panel{}, protocol.ErrUnavailable("no brightness-controllable displays", "no backlight or DDC/CI display found")
	}
	if sel == "" {
		if len(ps) == 1 {
			return ps[0], nil
		}
		for _, p := range ps {
			if p.Internal {
				return p, nil
			}
		}
		return Panel{}, protocol.Errorf(protocol.CodeAmbiguous, "several displays; pass --display").WithDetail("candidates", labels(ps))
	}
	var m []Panel
	for _, p := range ps {
		if p.ID == sel || strings.EqualFold(p.Label, sel) {
			return p, nil
		}
		if strings.Contains(strings.ToLower(p.Label), strings.ToLower(sel)) {
			m = append(m, p)
		}
	}
	if len(m) == 1 {
		return m[0], nil
	}
	if len(m) == 0 {
		return Panel{}, protocol.Errorf(protocol.CodeNotFound, "no display matches %q", sel).WithDetail("candidates", labels(ps))
	}
	return Panel{}, protocol.Errorf(protocol.CodeAmbiguous, "%q matches %d displays", sel, len(m)).WithDetail("candidates", labels(m))
}

func labels(ps []Panel) []string {
	out := make([]string, 0, len(ps))
	for _, p := range ps {
		out = append(out, p.ID+" ("+p.Label+")")
	}
	return out
}

// Register adds the display capabilities.
func Register(reg *actions.Registry, d capabilities.Deps) {
	RegisterWith(reg, d, nil)
}

// RegisterWith allows a fixed brightness backend for tests.
func RegisterWith(reg *actions.Registry, d capabilities.Deps, fixed Brightness) {
	sysRoot := d.FS.Sys
	if sysRoot == "" {
		sysRoot = "/sys"
	}
	reg.AddCapability(actions.Capability{
		ID:          "display",
		Description: "Monitor layout (kscreen-doctor or DRM sysfs)",
		Check: func(ctx context.Context) protocol.Availability {
			if d.Runner != nil && linux.Has(d.Runner, "kscreen-doctor") {
				return protocol.Availability{Status: protocol.Available}
			}
			if _, err := os.Stat(filepath.Join(sysRoot, "class/drm")); err == nil {
				return protocol.Availability{Status: protocol.Degraded, Reason: "kscreen-doctor not installed; using DRM sysfs (no scale/position)"}
			}
			return protocol.Availability{Status: protocol.Unavailable, Reason: "no kscreen-doctor and no /sys/class/drm"}
		},
	})
	backend := func(ctx context.Context) Brightness {
		if fixed != nil {
			return fixed
		}
		return SelectBrightness(ctx, d, sysRoot)
	}
	reg.AddCapability(actions.Capability{
		ID:          "brightness",
		Description: "Display brightness (KDE ScreenBrightness, sysfs backlight via logind, or ddcutil)",
		Check: func(ctx context.Context) protocol.Availability {
			b := backend(ctx)
			if b == nil {
				return protocol.Availability{Status: protocol.Unavailable, Reason: "no backlight device, no org.kde.ScreenBrightness and no ddcutil"}
			}
			return protocol.Availability{Status: protocol.Available, Details: map[string]string{"backend": b.Name()}}
		},
	})

	actions.Register(reg, actions.Definition{
		ID: "display.list", Name: "List displays", Category: "display", Capability: "display",
		Description: "Connected outputs with resolution, refresh rate, scale, rotation and position",
		Risk:        protocol.RiskRead, Permissions: []string{"display.read"}, Idempotent: true, Timeout: 8 * time.Second,
		Dependencies: []string{"kscreen-doctor"},
	}, func(ctx context.Context, _ actions.Empty, _ *actions.Exec) (List, error) {
		if d.Runner != nil && linux.Has(d.Runner, "kscreen-doctor") {
			res, err := d.Runner.Run(ctx, linux.Command{Name: "kscreen-doctor", Args: []string{"-j"}, Timeout: 5 * time.Second})
			if err == nil {
				ds, perr := ParseKScreen(res.Stdout)
				if perr == nil {
					return List{Displays: ds}, nil
				}
			}
		}
		ds, err := ReadDRM(sysRoot)
		if ds == nil {
			ds = []Display{}
		}
		return List{Displays: ds}, err
	})

	actions.Register(reg, actions.Definition{
		ID: "display.brightness.get", Name: "Get brightness", Category: "display", Capability: "brightness",
		Description: "Brightness of each controllable display",
		Risk:        protocol.RiskRead, Permissions: []string{"display.read"}, Idempotent: true, Timeout: 15 * time.Second,
	}, func(ctx context.Context, in GetInput, _ *actions.Exec) (BrightnessList, error) {
		b := backend(ctx)
		if b == nil {
			return BrightnessList{}, protocol.ErrUnavailable("brightness control is unavailable", "no backend")
		}
		ps, err := b.List(ctx)
		if err != nil {
			return BrightnessList{}, err
		}
		if in.Display != "" {
			p, err := pickPanel(ps, in.Display)
			if err != nil {
				return BrightnessList{}, err
			}
			ps = []Panel{p}
		}
		if ps == nil {
			ps = []Panel{}
		}
		return BrightnessList{Panels: ps}, nil
	})

	actions.Register(reg, actions.Definition{
		ID: "display.brightness.set", Name: "Set brightness", Category: "display", Capability: "brightness",
		Description: "Set the brightness (1-100%) of the internal or selected display",
		Risk:        protocol.RiskWrite, Permissions: []string{"display.write"}, Idempotent: true, Timeout: 15 * time.Second, DryRun: true,
		Summarize: func(raw json.RawMessage) string {
			var in SetInput
			if json.Unmarshal(raw, &in) != nil {
				return "set brightness"
			}
			return fmt.Sprintf("set brightness to %d%%", in.Percent)
		},
	}, func(ctx context.Context, in SetInput, x *actions.Exec) (Panel, error) {
		b := backend(ctx)
		if b == nil {
			return Panel{}, protocol.ErrUnavailable("brightness control is unavailable", "no backend")
		}
		ps, err := b.List(ctx)
		if err != nil {
			return Panel{}, err
		}
		p, err := pickPanel(ps, in.Display)
		if err != nil {
			return Panel{}, err
		}
		raw := max((in.Percent*p.Max+50)/100, 1)
		if !x.DryRun {
			if err := b.Set(ctx, p, raw); err != nil {
				return Panel{}, err
			}
		}
		p.Value, p.Percent = raw, in.Percent
		return p, nil
	})
}
