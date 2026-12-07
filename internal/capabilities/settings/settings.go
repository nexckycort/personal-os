// Package settings implements the "settings" capability: list the desktop's
// settings panels and open System Settings, optionally on one panel.
//
// Supported desktop: KDE Plasma 6 (systemsettings + kcmshell6 for the panel
// catalogue). Other desktops report the capability as unavailable.
package settings

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/nexckycort/personal-os/internal/actions"
	"github.com/nexckycort/personal-os/internal/capabilities"
	"github.com/nexckycort/personal-os/internal/platform/linux"
	"github.com/nexckycort/personal-os/internal/protocol"
)

// Panel is one settings module (KCM).
type Panel struct {
	ID          string `json:"id" jsonschema:"module id, e.g. kcm_bluetooth"`
	Description string `json:"description" jsonschema:"description in the session language"`
	// DescriptionEN is the untranslated description when it differs.
	DescriptionEN string `json:"description_en,omitempty"`
}

// matches reports whether the lower-cased term lq is in the id or either description.
func (p Panel) matches(lq string) bool {
	for _, f := range []string{p.ID, p.Description, p.DescriptionEN} {
		if f != "" && strings.Contains(strings.ToLower(f), lq) {
			return true
		}
	}
	return false
}

// MergeLocalized combines the untranslated list (LC_ALL=C) with the
// session-language one, keeping both descriptions so searches work in either.
func MergeLocalized(en, local []Panel) []Panel {
	loc := make(map[string]string, len(local))
	for _, p := range local {
		loc[p.ID] = p.Description
	}
	out := make([]Panel, 0, len(en))
	for _, p := range en {
		if d, ok := loc[p.ID]; ok && d != "" && d != p.Description {
			p.Description, p.DescriptionEN = d, p.Description
		}
		out = append(out, p)
	}
	return out
}

// PanelsInput filters settings.panels.
type PanelsInput struct {
	Query string `json:"query,omitempty" jsonschema:"case-insensitive filter on id or description (English or session language)"`
}

// PanelsOutput is the output of settings.panels.
type PanelsOutput struct {
	Panels []Panel `json:"panels"`
}

// OpenInput is the input of settings.open.
type OpenInput struct {
	Panel string `json:"panel,omitempty" jsonschema:"panel id (kcm_bluetooth or bluetooth) or a unique search term; empty opens the overview"`
}

// Validate implements actions.Validator.
func (in *OpenInput) Validate() error {
	if len(in.Panel) > 100 || strings.ContainsAny(in.Panel, "\x00\n") || strings.HasPrefix(in.Panel, "-") {
		return fmt.Errorf("invalid panel %q", in.Panel)
	}
	return nil
}

// Opened is the output of settings.open.
type Opened struct {
	Panel string `json:"panel,omitempty"`
}

var panelLine = regexp.MustCompile(`^([A-Za-z0-9_.-]+)\s+-\s+(.*)$`)

// ParsePanels parses `kcmshell6 --list`.
func ParsePanels(out []byte) []Panel {
	var ps []Panel
	sc := bufio.NewScanner(bytes.NewReader(out))
	for sc.Scan() {
		if m := panelLine.FindStringSubmatch(strings.TrimSpace(sc.Text())); m != nil {
			ps = append(ps, Panel{ID: m[1], Description: strings.TrimSpace(m[2])})
		}
	}
	return ps
}

// Match resolves q to exactly one panel: exact id, id without the kcm_
// prefix, exact description, or a unique case-insensitive substring of the
// id or a description (English or session language).
func Match(ps []Panel, q string) (Panel, error) {
	q = strings.TrimSpace(q)
	for _, p := range ps {
		if p.ID == q || p.ID == "kcm_"+q {
			return p, nil
		}
	}
	// An exact description (either language) wins over substring matches:
	// "Power Management" is one panel even if others mention it.
	var exact []Panel
	for _, p := range ps {
		if strings.EqualFold(p.Description, q) || strings.EqualFold(p.DescriptionEN, q) {
			exact = append(exact, p)
		}
	}
	if len(exact) == 1 {
		return exact[0], nil
	}
	lq := strings.ToLower(q)
	var hits []Panel
	for _, p := range ps {
		if p.matches(lq) {
			hits = append(hits, p)
		}
	}
	switch len(hits) {
	case 1:
		return hits[0], nil
	case 0:
		return Panel{}, protocol.Errorf(protocol.CodeNotFound, "no settings panel matches %q (see settings.panels)", q)
	}
	ids := make([]string, 0, len(hits))
	for _, h := range hits[:min(len(hits), 10)] {
		ids = append(ids, h.ID)
	}
	return Panel{}, protocol.Errorf(protocol.CodeAmbiguous, "%q matches %d panels: %s", q, len(hits), strings.Join(ids, ", "))
}

func filter(ps []Panel, q string) []Panel {
	lq := strings.ToLower(strings.TrimSpace(q))
	return slices.DeleteFunc(ps, func(p Panel) bool {
		return lq != "" && !p.matches(lq)
	})
}

// Register adds the settings capability.
func Register(reg *actions.Registry, d capabilities.Deps) {
	RegisterWith(reg, d.Runner, capabilities.ScopeSpawner{Runner: d.Runner})
}

// RegisterWith registers with explicit runner and spawner (tests).
func RegisterWith(reg *actions.Registry, r linux.Runner, sp capabilities.Spawner) {
	registerWith(reg, r, sp, os.Getenv("LANG"))
}

func registerWith(reg *actions.Registry, r linux.Runner, sp capabilities.Spawner, lang string) {
	reg.AddCapability(actions.Capability{
		ID:          "settings",
		Description: "Desktop settings panels (KDE Plasma System Settings)",
		Check:       capabilities.RequireTools(r, "systemsettings", "kcmshell6"),
	})
	list := func(ctx context.Context, env []string) ([]Panel, error) {
		res, err := r.Run(ctx, linux.Command{Name: "kcmshell6", Args: []string{"--list"}, Env: env, Timeout: 10 * time.Second, MaxOutput: 1 << 20})
		if err != nil {
			return nil, protocol.AsError(fmt.Errorf("kcmshell6 --list: %w", err))
		}
		return ParsePanels(res.Stdout), nil
	}
	// The runner forces LC_ALL=C; the session language comes from LANG.
	localized := lang != "" && lang != "C" && lang != "POSIX" && !strings.HasPrefix(lang, "C.")
	panels := func(ctx context.Context) ([]Panel, error) {
		en, err := list(ctx, nil)
		if err != nil || !localized {
			return en, err
		}
		local, err := list(ctx, []string{"LC_ALL=" + lang})
		if err != nil {
			return en, nil //nolint:nilerr // the untranslated list is enough
		}
		return MergeLocalized(en, local), nil
	}

	def := actions.Definition{
		ID: "settings.panels", Name: "Settings panels", Category: "settings", Capability: "settings",
		Description: "List the System Settings panels (ids and localized descriptions)",
		Risk:        protocol.RiskRead, Permissions: []string{"applications.read"}, Idempotent: true,
		Timeout: 15 * time.Second, Dependencies: []string{"kcmshell6"},
	}
	actions.Register(reg, def, func(ctx context.Context, in PanelsInput, _ *actions.Exec) (PanelsOutput, error) {
		ps, err := panels(ctx)
		if err != nil {
			return PanelsOutput{}, err
		}
		out := filter(ps, in.Query)
		if out == nil {
			out = []Panel{}
		}
		return PanelsOutput{Panels: out}, nil
	})

	def = actions.Definition{
		ID: "settings.open", Name: "Open settings", Category: "settings", Capability: "settings",
		Description: "Open System Settings, optionally on a panel (e.g. bluetooth, powerdevilprofilesconfig, a search term)",
		Risk:        protocol.RiskWrite, Permissions: []string{"applications.launch"}, Idempotent: true,
		Timeout: 20 * time.Second, Dependencies: []string{"systemsettings", "kcmshell6", "systemd-run"},
		Summarize: func(raw json.RawMessage) string {
			var in OpenInput
			if json.Unmarshal(raw, &in) != nil || in.Panel == "" {
				return "open System Settings"
			}
			return "open System Settings on " + in.Panel
		},
	}
	actions.Register(reg, def, func(ctx context.Context, in OpenInput, _ *actions.Exec) (Opened, error) {
		argv := []string{"systemsettings"}
		var out Opened
		if in.Panel != "" {
			ps, err := panels(ctx)
			if err != nil {
				return out, err
			}
			p, err := Match(ps, in.Panel)
			if err != nil {
				return out, err
			}
			argv, out.Panel = append(argv, p.ID), p.ID
		}
		if err := sp.Spawn(ctx, "systemsettings", argv...); err != nil {
			return out, protocol.AsError(err)
		}
		return out, nil
	})
}
