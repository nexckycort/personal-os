// Package system implements the "system" capability: host information,
// uptime, load, memory and CPU summaries read from /proc and /sys.
package system

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/nexckycort/personal-os/internal/actions"
	"github.com/nexckycort/personal-os/internal/capabilities"
	"github.com/nexckycort/personal-os/internal/discovery"
	"github.com/nexckycort/personal-os/internal/platform/linux"
	"github.com/nexckycort/personal-os/internal/protocol"
)

// Info is the output of system.info.
type Info struct {
	Hostname     string    `json:"hostname"`
	Distribution string    `json:"distribution"`
	Kernel       string    `json:"kernel"`
	Architecture string    `json:"architecture"`
	SessionType  string    `json:"session_type"`
	Desktop      string    `json:"desktop,omitempty"`
	Compositor   string    `json:"compositor,omitempty"`
	CPUModel     string    `json:"cpu_model"`
	CPUCores     int       `json:"cpu_cores"`
	MemoryTotal  uint64    `json:"memory_total_bytes"`
	BootTime     time.Time `json:"boot_time"`
}

// Uptime is the output of system.uptime.
type Uptime struct {
	Seconds  float64   `json:"seconds"`
	BootTime time.Time `json:"boot_time"`
	Human    string    `json:"human"`
}

// Memory is a /proc/meminfo summary in bytes.
type Memory struct {
	Total       uint64  `json:"total_bytes"`
	Available   uint64  `json:"available_bytes"`
	Used        uint64  `json:"used_bytes"`
	Free        uint64  `json:"free_bytes"`
	Buffers     uint64  `json:"buffers_bytes"`
	Cached      uint64  `json:"cached_bytes"`
	UsedPercent float64 `json:"used_percent"`
	SwapTotal   uint64  `json:"swap_total_bytes"`
	SwapFree    uint64  `json:"swap_free_bytes"`
	SwapUsed    uint64  `json:"swap_used_bytes"`
}

// Load is /proc/loadavg.
type Load struct {
	Load1  float64 `json:"load1"`
	Load5  float64 `json:"load5"`
	Load15 float64 `json:"load15"`
}

// Status is the output of system.status (the `pc status` vertical slice).
type Status struct {
	Hostname     string `json:"hostname"`
	Distribution string `json:"distribution"`
	Kernel       string `json:"kernel"`
	SessionType  string `json:"session_type"`
	Desktop      string `json:"desktop,omitempty"`
	Uptime       Uptime `json:"uptime"`
	Load         Load   `json:"load"`
	Memory       Memory `json:"memory"`
	CPUCores     int    `json:"cpu_cores"`
}

// Reader reads system data from a (possibly fixture) filesystem.
type Reader struct {
	FS  linux.FS
	Env *discovery.Cache
	Now func() time.Time
}

// ReadMemory parses /proc/meminfo.
func (r Reader) ReadMemory() (Memory, error) {
	b, err := r.FS.ReadProc("meminfo")
	if err != nil {
		return Memory{}, err
	}
	return ParseMeminfo(b)
}

// ParseMeminfo parses the content of /proc/meminfo.
func ParseMeminfo(b []byte) (Memory, error) {
	vals := map[string]uint64{}
	sc := bufio.NewScanner(bytes.NewReader(b))
	for sc.Scan() {
		k, rest, ok := strings.Cut(sc.Text(), ":")
		if !ok {
			continue
		}
		f := strings.Fields(rest)
		if len(f) == 0 {
			continue
		}
		v, err := strconv.ParseUint(f[0], 10, 64)
		if err != nil {
			continue
		}
		if len(f) > 1 && f[1] == "kB" {
			v *= 1024
		}
		vals[k] = v
	}
	if vals["MemTotal"] == 0 {
		return Memory{}, errors.New("meminfo: MemTotal missing")
	}
	m := Memory{
		Total: vals["MemTotal"], Available: vals["MemAvailable"], Free: vals["MemFree"],
		Buffers: vals["Buffers"], Cached: vals["Cached"] + vals["SReclaimable"],
		SwapTotal: vals["SwapTotal"], SwapFree: vals["SwapFree"],
	}
	if m.Available == 0 { // very old kernels
		m.Available = m.Free + m.Buffers + m.Cached
	}
	m.Used = m.Total - min(m.Available, m.Total)
	m.UsedPercent = round2(float64(m.Used) / float64(m.Total) * 100)
	m.SwapUsed = m.SwapTotal - min(m.SwapFree, m.SwapTotal)
	return m, nil
}

// ReadUptime parses /proc/uptime.
func (r Reader) ReadUptime() (Uptime, error) {
	b, err := r.FS.ReadProc("uptime")
	if err != nil {
		return Uptime{}, err
	}
	f := strings.Fields(string(b))
	if len(f) < 1 {
		return Uptime{}, errors.New("uptime: unexpected format")
	}
	s, err := strconv.ParseFloat(f[0], 64)
	if err != nil {
		return Uptime{}, err
	}
	now := time.Now
	if r.Now != nil {
		now = r.Now
	}
	return Uptime{
		Seconds:  s,
		BootTime: now().Add(-time.Duration(s * float64(time.Second))).UTC().Truncate(time.Second),
		Human:    HumanDuration(time.Duration(s) * time.Second),
	}, nil
}

// ReadLoad parses /proc/loadavg.
func (r Reader) ReadLoad() (Load, error) {
	b, err := r.FS.ReadProc("loadavg")
	if err != nil {
		return Load{}, err
	}
	f := strings.Fields(string(b))
	if len(f) < 3 {
		return Load{}, errors.New("loadavg: unexpected format")
	}
	var l Load
	l.Load1, _ = strconv.ParseFloat(f[0], 64)
	l.Load5, _ = strconv.ParseFloat(f[1], 64)
	l.Load15, _ = strconv.ParseFloat(f[2], 64)
	return l, nil
}

// ReadCPUInfo returns the CPU model and logical core count.
func (r Reader) ReadCPUInfo() (model string, cores int) {
	b, err := r.FS.ReadProc("cpuinfo")
	if err != nil {
		return "", 0
	}
	sc := bufio.NewScanner(bytes.NewReader(b))
	for sc.Scan() {
		k, v, ok := strings.Cut(sc.Text(), ":")
		if !ok {
			continue
		}
		switch strings.TrimSpace(k) {
		case "processor":
			cores++
		case "model name":
			if model == "" {
				model = strings.TrimSpace(v)
			}
		}
	}
	return model, cores
}

// HumanDuration renders "3d 4h 12m".
func HumanDuration(d time.Duration) string {
	days := int(d.Hours()) / 24
	h := int(d.Hours()) % 24
	m := int(d.Minutes()) % 60
	switch {
	case days > 0:
		return fmt.Sprintf("%dd %dh %dm", days, h, m)
	case h > 0:
		return fmt.Sprintf("%dh %dm", h, m)
	default:
		return fmt.Sprintf("%dm", m)
	}
}

func round2(f float64) float64 { return float64(int64(f*100+0.5)) / 100 }

// Register adds the system capability and its actions.
func Register(reg *actions.Registry, d capabilities.Deps) {
	r := Reader{FS: d.FS, Env: d.Env}
	reg.AddCapability(actions.Capability{
		ID:          "system",
		Description: "Host information, uptime, load, CPU and memory from /proc and /sys",
		Check: func(context.Context) protocol.Availability {
			if _, err := d.FS.ReadProc("meminfo"); err != nil {
				return protocol.Availability{Status: protocol.Unavailable, Reason: "/proc is not readable"}
			}
			return protocol.Availability{Status: protocol.Available}
		},
	})

	base := actions.Definition{Category: "system", Capability: "system", Risk: protocol.RiskRead, Permissions: []string{"system.read"}, Idempotent: true, Timeout: 5 * time.Second}

	def := base
	def.ID, def.Name, def.Description = "system.status", "System status", "Summary of host, uptime, load and memory"
	actions.Register(reg, def, func(ctx context.Context, _ actions.Empty, _ *actions.Exec) (Status, error) {
		env := d.Env.Get(ctx)
		up, err := r.ReadUptime()
		if err != nil {
			return Status{}, err
		}
		load, _ := r.ReadLoad()
		mem, err := r.ReadMemory()
		if err != nil {
			return Status{}, err
		}
		_, cores := r.ReadCPUInfo()
		return Status{
			Hostname: env.Hostname, Distribution: env.Distribution, Kernel: env.Kernel,
			SessionType: env.SessionType, Desktop: env.Desktop, Uptime: up, Load: load, Memory: mem, CPUCores: cores,
		}, nil
	})

	def = base
	def.ID, def.Name, def.Description = "system.info", "System information", "Operating system, kernel, hardware and session information"
	actions.Register(reg, def, func(ctx context.Context, _ actions.Empty, _ *actions.Exec) (Info, error) {
		env := d.Env.Get(ctx)
		model, cores := r.ReadCPUInfo()
		mem, _ := r.ReadMemory()
		up, _ := r.ReadUptime()
		return Info{
			Hostname: env.Hostname, Distribution: env.Distribution, Kernel: env.Kernel, Architecture: env.Architecture,
			SessionType: env.SessionType, Desktop: env.Desktop, Compositor: env.Compositor,
			CPUModel: model, CPUCores: cores, MemoryTotal: mem.Total, BootTime: up.BootTime,
		}, nil
	})

	def = base
	def.ID, def.Name, def.Description = "system.uptime", "Uptime", "Time since boot"
	actions.Register(reg, def, func(ctx context.Context, _ actions.Empty, _ *actions.Exec) (Uptime, error) {
		return r.ReadUptime()
	})

	def = base
	def.ID, def.Name, def.Description = "system.memory", "Memory", "RAM and swap usage from /proc/meminfo"
	actions.Register(reg, def, func(ctx context.Context, _ actions.Empty, _ *actions.Exec) (Memory, error) {
		return r.ReadMemory()
	})

	registerExtra(reg, d, r)
}
