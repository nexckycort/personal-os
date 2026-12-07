package power

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/nexckycort/personal-os/internal/actions"
	"github.com/nexckycort/personal-os/internal/platform/linux"
	"github.com/nexckycort/personal-os/internal/protocol"
)

// ChargeLimit is a battery's charge thresholds (percent). Charging stops at
// End and resumes below Start.
type ChargeLimit struct {
	Battery        string `json:"battery"`
	End            int    `json:"end"`
	Start          *int   `json:"start,omitempty"`
	StartSupported bool   `json:"start_supported"`
}

// ChargeLimitOutput is the output of the charge_limit actions.
type ChargeLimitOutput struct {
	Batteries []ChargeLimit `json:"batteries"`
}

// ChargeLimitInput is the input of power.battery.charge_limit.set.
type ChargeLimitInput struct {
	End     int    `json:"end" jsonschema:"stop charging at this percent (20-100); 80 is common to extend battery life, 100 removes the limit"`
	Start   *int   `json:"start,omitempty" jsonschema:"resume charging below this percent (0-99, lower than end); only on batteries that support it"`
	Battery string `json:"battery,omitempty" jsonschema:"battery name (BAT0); the only supported battery when empty"`
}

var batteryName = regexp.MustCompile(`^[A-Za-z0-9_.:-]{1,32}$`)

// Validate implements actions.Validator.
func (in *ChargeLimitInput) Validate() error {
	return validLimit(in.Battery, in.Start, in.End, true)
}

func validLimit(battery string, start *int, end int, allowEmpty bool) error {
	if (!allowEmpty || battery != "") && !batteryName.MatchString(battery) {
		return fmt.Errorf("invalid battery name %q", battery)
	}
	if end < 20 || end > 100 {
		return fmt.Errorf("end must be between 20 and 100 (got %d)", end)
	}
	if start != nil && (*start < 0 || *start >= end) {
		return fmt.Errorf("start must be between 0 and end-1 (got %d)", *start)
	}
	return nil
}

const (
	endFile   = "charge_control_end_threshold"
	startFile = "charge_control_start_threshold"
)

func readInt(path string) (int, error) {
	s, err := linux.ReadTrim(path)
	if err != nil {
		return 0, err
	}
	return strconv.Atoi(s)
}

// ReadChargeLimits lists batteries under sysRoot that expose an end threshold.
func ReadChargeLimits(sysRoot string) []ChargeLimit {
	files, _ := filepath.Glob(filepath.Join(sysRoot, "class/power_supply/*", endFile))
	out := []ChargeLimit{}
	for _, f := range files {
		dir := filepath.Dir(f)
		if t, _ := linux.ReadTrim(filepath.Join(dir, "type")); t != "Battery" {
			continue
		}
		end, err := readInt(f)
		if err != nil {
			continue
		}
		cl := ChargeLimit{Battery: filepath.Base(dir), End: end}
		if s, err := readInt(filepath.Join(dir, startFile)); err == nil {
			cl.Start, cl.StartSupported = &s, true
		}
		out = append(out, cl)
	}
	return out
}

// WriteChargeLimit writes the thresholds of battery below sysRoot. It runs
// as root (from `pc helper charge-limit` under pkexec), so it re-validates
// everything and only ever writes the two threshold files. Writes are
// ordered so the kernel never sees start >= end.
func WriteChargeLimit(sysRoot, battery string, start *int, end int) error {
	if err := validLimit(battery, start, end, false); err != nil {
		return err
	}
	dir := filepath.Join(sysRoot, "class/power_supply", battery)
	if t, _ := linux.ReadTrim(filepath.Join(dir, "type")); t != "Battery" {
		return fmt.Errorf("%s is not a battery", battery)
	}
	if _, err := os.Stat(filepath.Join(dir, endFile)); err != nil {
		return fmt.Errorf("%s does not support a charge limit", battery)
	}
	write := func(name string, v int) error {
		f, err := os.OpenFile(filepath.Join(dir, name), os.O_WRONLY, 0)
		if err != nil {
			return err
		}
		if _, err := f.WriteString(strconv.Itoa(v) + "\n"); err != nil {
			_ = f.Close()
			return fmt.Errorf("%s rejected %s=%d: %w", battery, name, v, err)
		}
		return f.Close()
	}
	if start == nil {
		return write(endFile, end)
	}
	if _, err := os.Stat(filepath.Join(dir, startFile)); err != nil {
		return fmt.Errorf("%s does not support a start threshold", battery)
	}
	// Lowering end below the current start: move start down first.
	if curStart, err := readInt(filepath.Join(dir, startFile)); err == nil && end <= curStart {
		if err := write(startFile, *start); err != nil {
			return err
		}
		return write(endFile, end)
	}
	if err := write(endFile, end); err != nil {
		return err
	}
	return write(startFile, *start)
}

// HelperArgs is the argv after the pc binary for `pc helper charge-limit`.
func HelperArgs(battery string, start *int, end int) []string {
	args := []string{"helper", "charge-limit", "--battery", battery, "--end", strconv.Itoa(end)}
	if start != nil {
		args = append(args, "--start", strconv.Itoa(*start))
	}
	return args
}

// BatteryDeps are the host hooks of the charge-limit actions.
type BatteryDeps struct {
	Sys    string // sysfs root ("/sys")
	Runner linux.Runner
	// Self returns the absolute path of the pc binary run under pkexec.
	Self func() (string, error)
}

func selfExe() (string, error) {
	p, err := os.Executable()
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(p)
}

func registerBattery(reg *actions.Registry, bd BatteryDeps) {
	reg.AddCapability(actions.Capability{
		ID:          "battery_charge",
		Description: "Battery charge thresholds (charge_control_*_threshold in sysfs)",
		Check: func(context.Context) protocol.Availability {
			if len(ReadChargeLimits(bd.Sys)) == 0 {
				return protocol.Availability{Status: protocol.Unavailable, Reason: "no battery exposes charge_control_end_threshold"}
			}
			return protocol.Availability{Status: protocol.Available}
		},
	})
	base := actions.Definition{Category: "power", Capability: "battery_charge", Timeout: 10 * time.Second}

	def := base
	def.ID, def.Name, def.Description = "power.battery.charge_limit.get", "Battery charge limit", "Charge thresholds of each battery that supports them"
	def.Risk, def.Permissions, def.Idempotent = protocol.RiskRead, []string{"system.read"}, true
	actions.Register(reg, def, func(context.Context, actions.Empty, *actions.Exec) (ChargeLimitOutput, error) {
		return ChargeLimitOutput{Batteries: ReadChargeLimits(bd.Sys)}, nil
	})

	def = base
	def.ID, def.Name = "power.battery.charge_limit.set", "Set battery charge limit"
	def.Description = "Stop charging at a percentage to extend battery life (root via pkexec/polkit; some firmware resets it on reboot)"
	def.Risk, def.Permissions, def.Idempotent = protocol.RiskWrite, []string{"power.battery"}, true
	def.Privileged, def.RequiresConfirmation, def.Timeout = true, true, 3*time.Minute
	def.Dependencies = []string{"pkexec"}
	def.Summarize = func(raw json.RawMessage) string {
		var in ChargeLimitInput
		_ = json.Unmarshal(raw, &in)
		s := fmt.Sprintf("limit battery charging to %d%%", in.End)
		if in.Start != nil {
			s += fmt.Sprintf(" (resume below %d%%)", *in.Start)
		}
		return s + " as root (pkexec)"
	}
	actions.Register(reg, def, func(ctx context.Context, in ChargeLimitInput, _ *actions.Exec) (ChargeLimitOutput, error) {
		cl, err := pickBattery(ReadChargeLimits(bd.Sys), in.Battery)
		if err != nil {
			return ChargeLimitOutput{}, err
		}
		if in.Start != nil && !cl.StartSupported {
			return ChargeLimitOutput{}, protocol.Errorf(protocol.CodeInvalidInput, "%s does not support a start threshold; set only end", cl.Battery)
		}
		if !linux.Has(bd.Runner, "pkexec") {
			return ChargeLimitOutput{}, protocol.ErrUnavailable("pkexec (polkit) is required to change the charge limit", "missing dependency")
		}
		self, err := bd.Self()
		if err != nil {
			return ChargeLimitOutput{}, protocol.AsError(err)
		}
		res, err := bd.Runner.Run(ctx, linux.Command{Name: "pkexec", Args: append([]string{self}, HelperArgs(cl.Battery, in.Start, in.End)...), Timeout: 170 * time.Second})
		if err != nil {
			// pkexec: 126 = authentication dismissed or failed, 127 = not authorized.
			if res.ExitCode == 126 || res.ExitCode == 127 {
				return ChargeLimitOutput{}, protocol.Errorf(protocol.CodePrivilegeRequired, "polkit did not authorize the change (pkexec exit %d)", res.ExitCode)
			}
			return ChargeLimitOutput{}, protocol.Errorf(protocol.CodeExternalFailure, "set charge limit: %s", strings.TrimSpace(string(res.Stderr)))
		}
		return ChargeLimitOutput{Batteries: ReadChargeLimits(bd.Sys)}, nil
	})
}

func pickBattery(all []ChargeLimit, name string) (ChargeLimit, error) {
	if name != "" {
		for _, b := range all {
			if b.Battery == name {
				return b, nil
			}
		}
		return ChargeLimit{}, protocol.Errorf(protocol.CodeNotFound, "battery %s has no charge limit support", name)
	}
	switch len(all) {
	case 0:
		return ChargeLimit{}, protocol.ErrUnavailable("no battery supports a charge limit", "no charge_control_end_threshold")
	case 1:
		return all[0], nil
	}
	return ChargeLimit{}, protocol.Errorf(protocol.CodeAmbiguous, "several batteries support a charge limit; pass battery")
}
