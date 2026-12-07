package system

import (
	"context"
	"time"

	"github.com/nexckycort/personal-os/internal/actions"
	"github.com/nexckycort/personal-os/internal/capabilities"
	"github.com/nexckycort/personal-os/internal/protocol"
)

// CPUInput configures system.cpu.
type CPUInput struct {
	SampleMS int `json:"sample_ms,omitempty" jsonschema:"sampling window in milliseconds (50-5000, default 250)"`
}

// Validate implements actions.Validator.
func (c *CPUInput) Validate() error {
	if c.SampleMS != 0 && (c.SampleMS < 50 || c.SampleMS > 5000) {
		return protocol.Errorf(protocol.CodeInvalidInput, "sample_ms must be between 50 and 5000")
	}
	return nil
}

// SharedSampler is used by system.metrics so consecutive calls compute rates
// against the previous call instead of sleeping every time.
var sharedSampler *Sampler

func registerExtra(reg *actions.Registry, d capabilities.Deps, r Reader) {
	sharedSampler = &Sampler{R: r}
	base := actions.Definition{Category: "system", Capability: "system", Risk: protocol.RiskRead, Permissions: []string{"system.read"}, Idempotent: true, Timeout: 10 * time.Second}

	def := base
	def.ID, def.Name, def.Description = "system.cpu", "CPU", "CPU model, utilization (total and per core, from /proc/stat deltas), frequencies and load"
	actions.Register(reg, def, func(ctx context.Context, in CPUInput, _ *actions.Exec) (CPU, error) {
		window := 250 * time.Millisecond
		if in.SampleMS > 0 {
			window = time.Duration(in.SampleMS) * time.Millisecond
		}
		a, err := r.ReadProcStat()
		if err != nil {
			return CPU{}, err
		}
		select {
		case <-ctx.Done():
			return CPU{}, ctx.Err()
		case <-time.After(window):
		}
		b, err := r.ReadProcStat()
		if err != nil {
			return CPU{}, err
		}
		model, cores := r.ReadCPUInfo()
		out := CPU{Model: model, Cores: cores, SampleMS: window.Milliseconds()}
		out.UsagePercent, out.PerCore = CPUFromSamples(a, b)
		out.Load, _ = r.ReadLoad()
		out.FreqMHz = r.ReadFrequencies()
		if n := len(out.FreqMHz); n > 0 {
			sum := 0.0
			for _, f := range out.FreqMHz {
				sum += f
				out.FreqMaxMHz = max(out.FreqMaxMHz, f)
			}
			out.FreqAvgMHz = round2(sum / float64(n))
		}
		return out, nil
	})

	def = base
	def.ID, def.Name, def.Description = "system.temperatures", "Temperatures", "Temperature sensors from /sys/class/hwmon (thermal zones as fallback)"
	actions.Register(reg, def, func(ctx context.Context, _ actions.Empty, _ *actions.Exec) (Temperatures, error) {
		return r.ReadTemperatures(), nil
	})

	def = base
	def.ID, def.Name, def.Description = "system.battery", "Battery", "Batteries and AC adapter from /sys/class/power_supply"
	actions.Register(reg, def, func(ctx context.Context, _ actions.Empty, _ *actions.Exec) (Power, error) {
		return r.ReadPower(), nil
	})

	def = base
	def.ID, def.Name, def.Description = "system.metrics", "Metrics", "Telemetry snapshot: CPU, memory, swap, disk I/O, network I/O, temperatures, battery"
	actions.Register(reg, def, func(ctx context.Context, _ actions.Empty, _ *actions.Exec) (Metrics, error) {
		return sharedSampler.Sample(300*time.Millisecond, 30*time.Second)
	})

	def = base
	def.ID, def.Name, def.Description = "system.health", "Health", "Health checks with ok/warn/fail: memory, load, temperatures, disk space, failed systemd units, battery"
	def.Timeout = 20 * time.Second
	actions.Register(reg, def, func(ctx context.Context, _ actions.Empty, _ *actions.Exec) (HealthReport, error) {
		return BuildHealth(ctx, r, d.Runner), nil
	})
}
