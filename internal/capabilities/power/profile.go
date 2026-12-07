package power

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/nexckycort/personal-os/internal/actions"
	"github.com/nexckycort/personal-os/internal/capabilities"
	"github.com/nexckycort/personal-os/internal/platform/linux"
	"github.com/nexckycort/personal-os/internal/protocol"
)

// Profile is one power profile from power-profiles-daemon.
type Profile struct {
	Name           string `json:"name" jsonschema:"power-saver, balanced or performance"`
	Active         bool   `json:"active"`
	CPUDriver      string `json:"cpu_driver,omitempty"`
	PlatformDriver string `json:"platform_driver,omitempty"`
	Degraded       string `json:"degraded,omitempty" jsonschema:"reason the profile runs degraded (e.g. lap-detected), empty or no when not"`
}

// ProfileStatus is the output of power.profile.get and power.profile.set.
type ProfileStatus struct {
	Active   string    `json:"active"`
	Profiles []Profile `json:"profiles"`
}

// ProfileInput is the input of power.profile.set.
type ProfileInput struct {
	Profile string `json:"profile" jsonschema:"power-saver, balanced or performance (see power.profile.get)"`
}

// Validate implements actions.Validator.
func (in *ProfileInput) Validate() error {
	switch in.Profile {
	case "power-saver", "balanced", "performance":
		return nil
	}
	return fmt.Errorf("profile must be power-saver, balanced or performance (got %q)", in.Profile)
}

// ParseProfiles parses `powerprofilesctl list`:
//
//	  performance:
//	    CpuDriver:	intel_pstate
//	    Degraded:   no
//	* balanced:
//	    CpuDriver:	intel_pstate
func ParseProfiles(out []byte) ProfileStatus {
	st := ProfileStatus{Profiles: []Profile{}}
	sc := bufio.NewScanner(bytes.NewReader(out))
	var cur *Profile
	for sc.Scan() {
		line := sc.Text()
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		if name, ok := strings.CutSuffix(trimmed, ":"); ok && !strings.HasPrefix(line, "    ") {
			active := strings.HasPrefix(name, "* ")
			name = strings.TrimSpace(strings.TrimPrefix(name, "* "))
			st.Profiles = append(st.Profiles, Profile{Name: name, Active: active})
			cur = &st.Profiles[len(st.Profiles)-1]
			if active {
				st.Active = name
			}
			continue
		}
		key, val, ok := strings.Cut(trimmed, ":")
		if !ok || cur == nil {
			continue
		}
		val = strings.TrimSpace(val)
		switch key {
		case "CpuDriver":
			cur.CPUDriver = val
		case "PlatformDriver":
			cur.PlatformDriver = val
		case "Degraded":
			cur.Degraded = val
		}
	}
	return st
}

func registerProfiles(reg *actions.Registry, r linux.Runner) {
	reg.AddCapability(actions.Capability{
		ID:          "power_profiles",
		Description: "Power profiles (power-saver, balanced, performance) via power-profiles-daemon",
		Check:       capabilities.RequireTools(r, "powerprofilesctl"),
	})
	list := func(ctx context.Context) (ProfileStatus, error) {
		res, err := r.Run(ctx, linux.Command{Name: "powerprofilesctl", Args: []string{"list"}, Timeout: 10 * time.Second})
		if err != nil {
			return ProfileStatus{}, protocol.ErrUnavailable("power-profiles-daemon is not responding", err.Error())
		}
		st := ParseProfiles(res.Stdout)
		if len(st.Profiles) == 0 {
			return st, protocol.ErrUnavailable("power-profiles-daemon reported no profiles", "empty list")
		}
		return st, nil
	}
	base := actions.Definition{Category: "power", Capability: "power_profiles", Timeout: 15 * time.Second, Dependencies: []string{"powerprofilesctl", "power-profiles-daemon"}}

	def := base
	def.ID, def.Name, def.Description = "power.profile.get", "Power profile", "Active power profile and the profiles this machine supports"
	def.Risk, def.Permissions, def.Idempotent = protocol.RiskRead, []string{"system.read"}, true
	actions.Register(reg, def, func(ctx context.Context, _ actions.Empty, _ *actions.Exec) (ProfileStatus, error) {
		return list(ctx)
	})

	def = base
	def.ID, def.Name = "power.profile.set", "Set power profile"
	def.Description = "Switch the power profile (power-saver saves battery, performance is fastest); polkit allows it for the active session"
	def.Risk, def.Permissions, def.Idempotent = protocol.RiskWrite, []string{"power.profile"}, true
	def.Summarize = func(raw json.RawMessage) string {
		var in ProfileInput
		_ = json.Unmarshal(raw, &in)
		return "switch the power profile to " + in.Profile
	}
	actions.Register(reg, def, func(ctx context.Context, in ProfileInput, _ *actions.Exec) (ProfileStatus, error) {
		st, err := list(ctx)
		if err != nil {
			return st, err
		}
		supported := false
		for _, p := range st.Profiles {
			supported = supported || p.Name == in.Profile
		}
		if !supported {
			return st, protocol.ErrUnavailable(in.Profile+" is not supported on this machine", "not in powerprofilesctl list")
		}
		if st.Active != in.Profile {
			res, err := r.Run(ctx, linux.Command{Name: "powerprofilesctl", Args: []string{"set", in.Profile}, Timeout: 10 * time.Second})
			if err != nil {
				msg := strings.TrimSpace(string(res.Stderr))
				if strings.Contains(msg, "AccessDenied") || strings.Contains(msg, "not authorized") {
					return st, protocol.Errorf(protocol.CodePrivilegeRequired, "polkit did not allow switching the profile: %s", msg)
				}
				return st, protocol.Errorf(protocol.CodeExternalFailure, "powerprofilesctl set %s: %v %s", in.Profile, err, msg)
			}
		}
		return list(ctx)
	})
}
