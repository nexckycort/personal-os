package system

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// CPUTimes are cumulative jiffies from one /proc/stat cpu line.
type CPUTimes struct {
	User, Nice, System, Idle, IOWait, IRQ, SoftIRQ, Steal uint64
}

// Total returns all accounted jiffies (guest time is already in user/nice).
func (t CPUTimes) Total() uint64 {
	return t.User + t.Nice + t.System + t.Idle + t.IOWait + t.IRQ + t.SoftIRQ + t.Steal
}

// IdleAll returns idle + iowait.
func (t CPUTimes) IdleAll() uint64 { return t.Idle + t.IOWait }

// Utilization returns busy percent between two samples (0 if no progress).
func Utilization(prev, cur CPUTimes) float64 {
	dt := float64(cur.Total()) - float64(prev.Total())
	if dt <= 0 {
		return 0
	}
	di := float64(cur.IdleAll()) - float64(prev.IdleAll())
	u := (dt - di) / dt * 100
	if u < 0 {
		u = 0
	} else if u > 100 {
		u = 100
	}
	return round2(u)
}

// ProcStat is the parsed subset of /proc/stat.
type ProcStat struct {
	Total    CPUTimes
	PerCore  []CPUTimes
	BootTime int64 // unix seconds (btime)
}

// ParseProcStat parses /proc/stat.
func ParseProcStat(b []byte) (ProcStat, error) {
	var ps ProcStat
	found := false
	sc := bufio.NewScanner(bytes.NewReader(b))
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) == 0 {
			continue
		}
		switch {
		case f[0] == "cpu":
			t, err := parseCPULine(f)
			if err != nil {
				return ps, err
			}
			ps.Total, found = t, true
		case strings.HasPrefix(f[0], "cpu"):
			t, err := parseCPULine(f)
			if err != nil {
				return ps, err
			}
			ps.PerCore = append(ps.PerCore, t)
		case f[0] == "btime" && len(f) > 1:
			ps.BootTime, _ = strconv.ParseInt(f[1], 10, 64)
		}
	}
	if !found {
		return ps, errors.New("/proc/stat: aggregate cpu line missing")
	}
	return ps, nil
}

func parseCPULine(f []string) (CPUTimes, error) {
	if len(f) < 5 {
		return CPUTimes{}, errors.New("/proc/stat: short cpu line")
	}
	v := make([]uint64, 8)
	for i := 0; i < 8 && i+1 < len(f); i++ {
		n, err := strconv.ParseUint(f[i+1], 10, 64)
		if err != nil {
			return CPUTimes{}, fmt.Errorf("/proc/stat: %w", err)
		}
		v[i] = n
	}
	return CPUTimes{User: v[0], Nice: v[1], System: v[2], Idle: v[3], IOWait: v[4], IRQ: v[5], SoftIRQ: v[6], Steal: v[7]}, nil
}

// ReadProcStat reads /proc/stat.
func (r Reader) ReadProcStat() (ProcStat, error) {
	b, err := r.FS.ReadProc("stat")
	if err != nil {
		return ProcStat{}, err
	}
	return ParseProcStat(b)
}

// CPU is the output of system.cpu.
type CPU struct {
	Model        string    `json:"model"`
	Cores        int       `json:"cores"`
	UsagePercent float64   `json:"usage_percent"`
	PerCore      []float64 `json:"per_core_percent"`
	FreqMHz      []float64 `json:"freq_mhz,omitempty"`
	FreqAvgMHz   float64   `json:"freq_avg_mhz,omitempty"`
	FreqMaxMHz   float64   `json:"freq_max_mhz,omitempty"`
	Load         Load      `json:"load"`
	SampleMS     int64     `json:"sample_ms"`
}

// CPUFromSamples computes utilization between two /proc/stat samples.
func CPUFromSamples(prev, cur ProcStat) (total float64, perCore []float64) {
	total = Utilization(prev.Total, cur.Total)
	perCore = make([]float64, 0, len(cur.PerCore))
	for i := range cur.PerCore {
		if i < len(prev.PerCore) {
			perCore = append(perCore, Utilization(prev.PerCore[i], cur.PerCore[i]))
		}
	}
	return total, perCore
}

// ReadFrequencies returns current per-cpu frequencies in MHz from cpufreq.
func (r Reader) ReadFrequencies() []float64 {
	matches, _ := filepath.Glob(filepath.Join(r.FS.Sys, "devices/system/cpu/cpu[0-9]*/cpufreq/scaling_cur_freq"))
	type kv struct {
		idx int
		mhz float64
	}
	var vals []kv
	for _, m := range matches {
		s, err := readTrim(m)
		if err != nil {
			continue
		}
		khz, err := strconv.ParseFloat(s, 64)
		if err != nil {
			continue
		}
		cpu := filepath.Base(filepath.Dir(filepath.Dir(m)))
		idx, _ := strconv.Atoi(strings.TrimPrefix(cpu, "cpu"))
		vals = append(vals, kv{idx, round2(khz / 1000)})
	}
	sort.Slice(vals, func(i, j int) bool { return vals[i].idx < vals[j].idx })
	out := make([]float64, len(vals))
	for i, v := range vals {
		out[i] = v.mhz
	}
	return out
}
