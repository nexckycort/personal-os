package audio

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/nexckycort/personal-os/internal/actions"
	"github.com/nexckycort/personal-os/internal/capabilities"
	"github.com/nexckycort/personal-os/internal/platform/linux"
	"github.com/nexckycort/personal-os/internal/protocol"
)

// MaxVolume is the upper bound accepted for volumes (percent).
const MaxVolume = 150

// Backend reads and changes PipeWire state.
type Backend struct {
	Runner linux.Runner
}

// Snapshot reads the current graph.
func (b Backend) Snapshot(ctx context.Context) (Snapshot, error) {
	res, err := b.Runner.Run(ctx, linux.Command{Name: "pw-dump", Timeout: 5 * time.Second, MaxOutput: 16 << 20})
	if err != nil {
		return Snapshot{}, err
	}
	return ParsePWDump(res.Stdout)
}

func (b Backend) wpctl(ctx context.Context, args ...string) error {
	_, err := b.Runner.Run(ctx, linux.Command{Name: "wpctl", Args: args, Timeout: 5 * time.Second})
	return err
}

// SetVolume sets a node volume in percent.
func (b Backend) SetVolume(ctx context.Context, id, percent int) error {
	v := strconv.FormatFloat(float64(percent)/100, 'f', 2, 64)
	return b.wpctl(ctx, "set-volume", "-l", "1.5", strconv.Itoa(id), v)
}

// SetMute mutes or unmutes a node.
func (b Backend) SetMute(ctx context.Context, id int, mute bool) error {
	m := "0"
	if mute {
		m = "1"
	}
	return b.wpctl(ctx, "set-mute", strconv.Itoa(id), m)
}

// SetDefault makes a node the default sink/source.
func (b Backend) SetDefault(ctx context.Context, id int) error {
	return b.wpctl(ctx, "set-default", strconv.Itoa(id))
}

// Status is the output of audio.status.
type Status struct {
	Server string  `json:"server"`
	Output *Device `json:"output,omitempty" jsonschema:"default output device"`
	Input  *Device `json:"input,omitempty" jsonschema:"default input device"`
}

// DeviceList is the output of device listings.
type DeviceList struct {
	Outputs []Device `json:"outputs,omitempty"`
	Inputs  []Device `json:"inputs,omitempty"`
}

// Target selects a device; empty means the default output (or input).
type Target struct {
	Device string `json:"device,omitempty" jsonschema:"device id, node name or unique description substring; default device when empty"`
	Input  bool   `json:"input,omitempty" jsonschema:"target input devices (microphones) instead of outputs"`
}

func (t Target) kind() string {
	if t.Input {
		return "input"
	}
	return "output"
}

// VolumeSet is the input of audio.volume.set.
type VolumeSet struct {
	Volume int    `json:"volume" jsonschema:"volume percent, 0-150"`
	Device string `json:"device,omitempty" jsonschema:"device id, node name or unique description substring; default device when empty"`
	Input  bool   `json:"input,omitempty" jsonschema:"target an input device instead of an output"`
}

// Validate implements actions.Validator.
func (v *VolumeSet) Validate() error {
	if v.Volume < 0 || v.Volume > MaxVolume {
		return fmt.Errorf("volume must be between 0 and %d", MaxVolume)
	}
	return nil
}

// VolumeStep is the input of audio.volume.up/down.
type VolumeStep struct {
	Step   int    `json:"step" jsonschema:"percentage points, 1-100"`
	Device string `json:"device,omitempty" jsonschema:"device id, node name or unique description substring; default device when empty"`
	Input  bool   `json:"input,omitempty" jsonschema:"target an input device instead of an output"`
}

// Validate implements actions.Validator.
func (v *VolumeStep) Validate() error {
	if v.Step < 1 || v.Step > 100 {
		return errors.New("step must be between 1 and 100")
	}
	return nil
}

// VolumeState is returned by volume and mute actions.
type VolumeState struct {
	ID          int    `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Kind        string `json:"kind"`
	Volume      int    `json:"volume"`
	Mute        bool   `json:"mute"`
	Applied     bool   `json:"applied" jsonschema:"false for dry-run"`
	Previous    *int   `json:"previous_volume,omitempty"`
}

// SelectDevice is the input of audio.outputs.set / audio.inputs.set.
type SelectDevice struct {
	Device string `json:"device" jsonschema:"device id, node name or unique description substring"`
}

// Validate implements actions.Validator.
func (s *SelectDevice) Validate() error {
	if s.Device == "" {
		return errors.New("device is required")
	}
	return nil
}

func state(d Device, applied bool) VolumeState {
	return VolumeState{ID: d.ID, Name: d.Name, Description: d.Description, Kind: d.Kind, Volume: d.Volume, Mute: d.Mute, Applied: applied}
}

func resolveErr(err error, candidates []Device) error {
	if len(candidates) > 0 {
		c := make([]string, 0, len(candidates))
		for _, d := range candidates {
			c = append(c, fmt.Sprintf("%d: %s", d.ID, d.Description))
		}
		return protocol.Errorf(protocol.CodeAmbiguous, "%v", err).WithDetail("candidates", c)
	}
	return protocol.Errorf(protocol.CodeNotFound, "%v", err)
}

func clamp(v int) int { return max(0, min(MaxVolume, v)) }

// Register adds the audio capability and actions.
func Register(reg *actions.Registry, d capabilities.Deps) {
	b := Backend{Runner: d.Runner}
	tools := capabilities.RequireTools(d.Runner, "pw-dump", "wpctl")
	reg.AddCapability(actions.Capability{
		ID:          "audio",
		Description: "Volume, mute and device selection on PipeWire/WirePlumber",
		Check: func(ctx context.Context) protocol.Availability {
			if av := tools(ctx); av.Status != protocol.Available {
				return av
			}
			rt := os.Getenv("XDG_RUNTIME_DIR")
			if rt == "" {
				return protocol.Availability{Status: protocol.Unavailable, Reason: "XDG_RUNTIME_DIR is not set; PipeWire socket cannot be located"}
			}
			//nolint:gosec // G703: XDG_RUNTIME_DIR comes from the daemon's own session environment and is only stat-ed
			if _, err := os.Stat(filepath.Join(rt, "pipewire-0")); err != nil {
				return protocol.Availability{Status: protocol.Unavailable, Reason: "PipeWire is not running for this user (no pipewire-0 socket)"}
			}
			return protocol.Availability{Status: protocol.Available}
		},
	})
	publish := func(s VolumeState) {
		if d.Bus != nil {
			d.Bus.Publish("audio.volume.changed", s)
		}
	}
	read := actions.Definition{Category: "audio", Capability: "audio", Risk: protocol.RiskRead, Permissions: []string{"audio.read"},
		Idempotent: true, Timeout: 8 * time.Second, Dependencies: []string{"pipewire", "pw-dump"}}
	write := actions.Definition{Category: "audio", Capability: "audio", Risk: protocol.RiskWrite, Permissions: []string{"audio.write"},
		Timeout: 10 * time.Second, Dependencies: []string{"pipewire", "wpctl"}}

	def := read
	def.ID, def.Name, def.Description = "audio.status", "Audio status", "Audio server and the default output/input devices with volume and mute"
	actions.Register(reg, def, func(ctx context.Context, _ actions.Empty, _ *actions.Exec) (Status, error) {
		s, err := b.Snapshot(ctx)
		if err != nil {
			return Status{}, err
		}
		st := Status{Server: s.Server}
		if o, ok := s.Default("output"); ok {
			st.Output = &o
		}
		if i, ok := s.Default("input"); ok {
			st.Input = &i
		}
		return st, nil
	})

	def = read
	def.ID, def.Name, def.Description = "audio.devices", "Audio devices", "All audio outputs (sinks) and inputs (sources)"
	actions.Register(reg, def, func(ctx context.Context, _ actions.Empty, _ *actions.Exec) (DeviceList, error) {
		s, err := b.Snapshot(ctx)
		return DeviceList{Outputs: nonNil(s.Outputs), Inputs: nonNil(s.Inputs)}, err
	})

	def = read
	def.ID, def.Name, def.Description = "audio.outputs.list", "List outputs", "Audio output devices (sinks)"
	actions.Register(reg, def, func(ctx context.Context, _ actions.Empty, _ *actions.Exec) (DeviceList, error) {
		s, err := b.Snapshot(ctx)
		return DeviceList{Outputs: nonNil(s.Outputs)}, err
	})

	def = read
	def.ID, def.Name, def.Description = "audio.inputs.list", "List inputs", "Audio input devices (sources)"
	actions.Register(reg, def, func(ctx context.Context, _ actions.Empty, _ *actions.Exec) (DeviceList, error) {
		s, err := b.Snapshot(ctx)
		return DeviceList{Inputs: nonNil(s.Inputs)}, err
	})

	def = read
	def.ID, def.Name, def.Description = "audio.volume.get", "Get volume", "Volume and mute state of the default (or selected) device"
	actions.Register(reg, def, func(ctx context.Context, in Target, _ *actions.Exec) (VolumeState, error) {
		s, err := b.Snapshot(ctx)
		if err != nil {
			return VolumeState{}, err
		}
		dev, cands, err := s.Resolve(in.kind(), in.Device)
		if err != nil {
			return VolumeState{}, resolveErr(err, cands)
		}
		return state(dev, true), nil
	})

	// setTo applies an absolute volume, honouring dry-run.
	setTo := func(ctx context.Context, sel string, input bool, compute func(cur int) int, x *actions.Exec) (VolumeState, error) {
		t := Target{Device: sel, Input: input}
		s, err := b.Snapshot(ctx)
		if err != nil {
			return VolumeState{}, err
		}
		dev, cands, err := s.Resolve(t.kind(), t.Device)
		if err != nil {
			return VolumeState{}, resolveErr(err, cands)
		}
		prev := dev.Volume
		target := clamp(compute(prev))
		if x.DryRun {
			st := state(dev, false)
			st.Volume, st.Previous = target, &prev
			return st, nil
		}
		if err := b.SetVolume(ctx, dev.ID, target); err != nil {
			return VolumeState{}, err
		}
		after, err := b.Snapshot(ctx)
		if err == nil {
			if nd, _, rerr := after.Resolve(t.kind(), strconv.Itoa(dev.ID)); rerr == nil {
				dev = nd
			}
		}
		st := state(dev, true)
		st.Previous = &prev
		publish(st)
		return st, nil
	}

	def = write
	def.ID, def.Name, def.Description = "audio.volume.set", "Set volume", "Set the volume (0-150%) of the default or selected device"
	def.DryRun, def.Idempotent = true, true
	def.Summarize = func(raw json.RawMessage) string {
		var v VolumeSet
		if json.Unmarshal(raw, &v) != nil {
			return "set volume"
		}
		return fmt.Sprintf("set volume to %d%%", v.Volume)
	}
	actions.Register(reg, def, func(ctx context.Context, in VolumeSet, x *actions.Exec) (VolumeState, error) {
		return setTo(ctx, in.Device, in.Input, func(int) int { return in.Volume }, x)
	})

	def = write
	def.ID, def.Name, def.Description = "audio.volume.up", "Volume up", "Raise the volume by a step (clamped to 150%)"
	def.DryRun = true
	actions.Register(reg, def, func(ctx context.Context, in VolumeStep, x *actions.Exec) (VolumeState, error) {
		return setTo(ctx, in.Device, in.Input, func(c int) int { return c + in.Step }, x)
	})

	def = write
	def.ID, def.Name, def.Description = "audio.volume.down", "Volume down", "Lower the volume by a step (clamped to 0%)"
	def.DryRun = true
	actions.Register(reg, def, func(ctx context.Context, in VolumeStep, x *actions.Exec) (VolumeState, error) {
		return setTo(ctx, in.Device, in.Input, func(c int) int { return c - in.Step }, x)
	})

	mute := func(m bool) func(ctx context.Context, in Target, x *actions.Exec) (VolumeState, error) {
		return func(ctx context.Context, in Target, x *actions.Exec) (VolumeState, error) {
			s, err := b.Snapshot(ctx)
			if err != nil {
				return VolumeState{}, err
			}
			dev, cands, err := s.Resolve(in.kind(), in.Device)
			if err != nil {
				return VolumeState{}, resolveErr(err, cands)
			}
			if err := b.SetMute(ctx, dev.ID, m); err != nil {
				return VolumeState{}, err
			}
			dev.Mute = m
			st := state(dev, true)
			publish(st)
			return st, nil
		}
	}
	def = write
	def.ID, def.Name, def.Description = "audio.mute", "Mute", "Mute the default or selected device"
	def.Idempotent = true
	actions.Register(reg, def, mute(true))
	def = write
	def.ID, def.Name, def.Description = "audio.unmute", "Unmute", "Unmute the default or selected device"
	def.Idempotent = true
	actions.Register(reg, def, mute(false))

	setDefault := func(kind string) func(ctx context.Context, in SelectDevice, _ *actions.Exec) (Device, error) {
		return func(ctx context.Context, in SelectDevice, _ *actions.Exec) (Device, error) {
			s, err := b.Snapshot(ctx)
			if err != nil {
				return Device{}, err
			}
			dev, cands, err := s.Resolve(kind, in.Device)
			if err != nil {
				return Device{}, resolveErr(err, cands)
			}
			if err := b.SetDefault(ctx, dev.ID); err != nil {
				return Device{}, err
			}
			dev.Default = true
			if d.Bus != nil {
				d.Bus.Publish("audio.device.changed", dev)
			}
			return dev, nil
		}
	}
	def = write
	def.ID, def.Name, def.Description = "audio.outputs.set", "Set default output", "Make a device the default audio output"
	def.Idempotent = true
	actions.Register(reg, def, setDefault("output"))
	def = write
	def.ID, def.Name, def.Description = "audio.inputs.set", "Set default input", "Make a device the default audio input"
	def.Idempotent = true
	actions.Register(reg, def, setDefault("input"))
}

func nonNil(d []Device) []Device {
	if d == nil {
		return []Device{}
	}
	return d
}
