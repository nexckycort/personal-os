package system

import (
	"sync"
	"time"
)

// DiskIO is per-disk throughput.
type DiskIO struct {
	Device       string  `json:"device"`
	ReadBps      float64 `json:"read_bytes_per_sec"`
	WriteBps     float64 `json:"write_bytes_per_sec"`
	ReadBytes    uint64  `json:"read_bytes_total"`
	WrittenBytes uint64  `json:"written_bytes_total"`
}

// NetIO is per-interface throughput.
type NetIO struct {
	Interface string  `json:"interface"`
	RxBps     float64 `json:"rx_bytes_per_sec"`
	TxBps     float64 `json:"tx_bytes_per_sec"`
	RxBytes   uint64  `json:"rx_bytes_total"`
	TxBytes   uint64  `json:"tx_bytes_total"`
}

// CPUUsage is the CPU part of a metrics snapshot.
type CPUUsage struct {
	UsagePercent float64   `json:"usage_percent"`
	PerCore      []float64 `json:"per_core_percent"`
	Load         Load      `json:"load"`
}

// TempSummary is the temperature part of a metrics snapshot.
type TempSummary struct {
	CPUCelsius *float64 `json:"cpu_celsius,omitempty"`
	MaxCelsius *float64 `json:"max_celsius,omitempty"`
}

// BatterySummary is the battery part of a metrics snapshot.
type BatterySummary struct {
	Present  bool     `json:"present"`
	Percent  *float64 `json:"percent,omitempty"`
	Status   string   `json:"status,omitempty"`
	ACOnline *bool    `json:"ac_online,omitempty"`
	PowerW   *float64 `json:"power_w,omitempty"`
}

// Metrics is a full telemetry snapshot (system.metrics, system.metrics.updated).
type Metrics struct {
	Time         time.Time      `json:"time"`
	IntervalMS   int64          `json:"interval_ms"`
	UptimeSec    float64        `json:"uptime_seconds"`
	CPU          CPUUsage       `json:"cpu"`
	Memory       Memory         `json:"memory"`
	Disks        []DiskIO       `json:"disks"`
	Network      []NetIO        `json:"network"`
	Temperatures TempSummary    `json:"temperatures"`
	Battery      BatterySummary `json:"battery"`
}

type sample struct {
	at   time.Time
	stat ProcStat
	disk map[string]DiskCounters
	net  map[string]NetCounters
}

// Sampler computes rate metrics from successive samples. Safe for concurrent use.
type Sampler struct {
	R    Reader
	mu   sync.Mutex
	prev *sample
}

func (s *Sampler) take() (*sample, error) {
	st, err := s.R.ReadProcStat()
	if err != nil {
		return nil, err
	}
	smp := &sample{at: time.Now(), stat: st, disk: map[string]DiskCounters{}, net: map[string]NetCounters{}}
	for _, d := range s.R.ReadDiskCounters() {
		smp.disk[d.Device] = d
	}
	for _, n := range s.R.ReadNetCounters() {
		smp.net[n.Interface] = n
	}
	return smp, nil
}

// Sample returns a snapshot. Rates are computed against the previous sample;
// if there is none (or it is older than maxAge) a baseline is taken and the
// call waits warmup before sampling again.
func (s *Sampler) Sample(warmup, maxAge time.Duration) (Metrics, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.prev == nil || time.Since(s.prev.at) > maxAge || time.Since(s.prev.at) < 50*time.Millisecond {
		base, err := s.take()
		if err != nil {
			return Metrics{}, err
		}
		s.prev = base
		time.Sleep(warmup)
	}
	cur, err := s.take()
	if err != nil {
		return Metrics{}, err
	}
	prev := s.prev
	s.prev = cur
	return s.build(prev, cur), nil
}

// Reset drops the previous sample (used when sampling pauses).
func (s *Sampler) Reset() {
	s.mu.Lock()
	s.prev = nil
	s.mu.Unlock()
}

func rate(prev, cur uint64, secs float64) float64 {
	if cur < prev || secs <= 0 {
		return 0
	}
	return round2(float64(cur-prev) / secs)
}

func (s *Sampler) build(prev, cur *sample) Metrics {
	secs := cur.at.Sub(prev.at).Seconds()
	m := Metrics{Time: cur.at.UTC(), IntervalMS: cur.at.Sub(prev.at).Milliseconds(), Disks: []DiskIO{}, Network: []NetIO{}}
	m.CPU.UsagePercent, m.CPU.PerCore = CPUFromSamples(prev.stat, cur.stat)
	m.CPU.Load, _ = s.R.ReadLoad()
	m.Memory, _ = s.R.ReadMemory()
	if up, err := s.R.ReadUptime(); err == nil {
		m.UptimeSec = up.Seconds
	}
	for name, c := range cur.disk {
		p := prev.disk[name]
		m.Disks = append(m.Disks, DiskIO{Device: name, ReadBps: rate(p.ReadBytes, c.ReadBytes, secs), WriteBps: rate(p.WrittenBytes, c.WrittenBytes, secs), ReadBytes: c.ReadBytes, WrittenBytes: c.WrittenBytes})
	}
	for name, c := range cur.net {
		if name == "lo" {
			continue
		}
		p := prev.net[name]
		if (c.RxBytes == 0 && c.TxBytes == 0) || s.R.virtualIface(name) {
			continue
		}
		m.Network = append(m.Network, NetIO{Interface: name, RxBps: rate(p.RxBytes, c.RxBytes, secs), TxBps: rate(p.TxBytes, c.TxBytes, secs), RxBytes: c.RxBytes, TxBytes: c.TxBytes})
	}
	sortDisks(m.Disks)
	sortNet(m.Network)
	t := s.R.ReadTemperatures()
	m.Temperatures = TempSummary{CPUCelsius: t.CPUCelsius, MaxCelsius: t.MaxCelsius}
	p := s.R.ReadPower()
	m.Battery = BatterySummary{Present: p.Present, ACOnline: p.ACOnline}
	if len(p.Batteries) > 0 {
		b := p.Batteries[0]
		m.Battery.Percent, m.Battery.Status, m.Battery.PowerW = b.CapacityPct, b.Status, b.PowerW
	}
	return m
}
