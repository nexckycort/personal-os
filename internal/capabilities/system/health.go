package system

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/nexckycort/personal-os/internal/capabilities/storage"
	"github.com/nexckycort/personal-os/internal/platform/linux"
)

// Check statuses.
const (
	CheckOK   = "ok"
	CheckWarn = "warn"
	CheckFail = "fail"
	CheckSkip = "skip"
)

// HealthCheck is one diagnostic.
type HealthCheck struct {
	ID      string         `json:"id"`
	Status  string         `json:"status"`
	Message string         `json:"message"`
	Details map[string]any `json:"details,omitempty"`
}

// HealthReport is the output of system.health.
type HealthReport struct {
	Status string        `json:"status"` // worst check status
	Checks []HealthCheck `json:"checks"`
	Time   time.Time     `json:"time"`
}

func worst(a, b string) string {
	rank := map[string]int{CheckSkip: 0, CheckOK: 1, CheckWarn: 2, CheckFail: 3}
	if rank[b] > rank[a] {
		return b
	}
	return a
}

// Thresholds used by system.health (documented in docs/capabilities/system.md).
const (
	memWarnPct, memFailPct   = 90.0, 97.0
	diskWarnPct, diskFailPct = 90.0, 97.0
	tempWarnC, tempFailC     = 85.0, 95.0
	loadWarnPerCore          = 1.5
	loadFailPerCore          = 3.0
)

// CheckMemory evaluates memory pressure.
func CheckMemory(m Memory) HealthCheck {
	c := HealthCheck{ID: "memory", Status: CheckOK, Details: map[string]any{"used_percent": m.UsedPercent}}
	switch {
	case m.UsedPercent >= memFailPct:
		c.Status = CheckFail
	case m.UsedPercent >= memWarnPct:
		c.Status = CheckWarn
	}
	c.Message = fmt.Sprintf("memory %.1f%% used", m.UsedPercent)
	return c
}

// CheckLoad evaluates the 5-minute load average per core.
func CheckLoad(l Load, cores int) HealthCheck {
	if cores <= 0 {
		cores = 1
	}
	per := l.Load5 / float64(cores)
	c := HealthCheck{ID: "load", Status: CheckOK, Message: fmt.Sprintf("load5 %.2f on %d cores", l.Load5, cores), Details: map[string]any{"load5_per_core": round2(per)}}
	switch {
	case per >= loadFailPerCore:
		c.Status = CheckFail
	case per >= loadWarnPerCore:
		c.Status = CheckWarn
	}
	return c
}

// CheckTemps evaluates the hottest sensor (against its critical value when known).
func CheckTemps(t Temperatures) HealthCheck {
	c := HealthCheck{ID: "temperatures", Status: CheckOK}
	if len(t.Sensors) == 0 {
		c.Status, c.Message = CheckSkip, "no temperature sensors found"
		return c
	}
	var hot TempSensor
	for _, s := range t.Sensors {
		st := CheckOK
		fail, warn := tempFailC, tempWarnC
		if s.Critical != nil {
			fail = *s.Critical
			warn = *s.Critical - 10
		}
		switch {
		case s.Celsius >= fail:
			st = CheckFail
		case s.Celsius >= warn:
			st = CheckWarn
		}
		c.Status = worst(c.Status, st)
		if s.Celsius > hot.Celsius {
			hot = s
		}
	}
	c.Message = fmt.Sprintf("hottest %s/%s at %.1f°C", hot.Chip, hot.Label, hot.Celsius)
	return c
}

// CheckDisks evaluates filesystem usage.
func CheckDisks(us []storage.Usage) HealthCheck {
	c := HealthCheck{ID: "disks", Status: CheckOK, Message: "filesystems have free space"}
	var full []string
	for _, u := range us {
		st := CheckOK
		switch {
		case u.UsedPercent >= diskFailPct:
			st = CheckFail
		case u.UsedPercent >= diskWarnPct:
			st = CheckWarn
		}
		if st != CheckOK {
			full = append(full, fmt.Sprintf("%s %.1f%%", u.MountPoint, u.UsedPercent))
		}
		c.Status = worst(c.Status, st)
	}
	if len(full) > 0 {
		c.Message = fmt.Sprintf("filesystems nearly full: %v", full)
	}
	return c
}

type unitRow struct {
	Unit   string `json:"unit"`
	Active string `json:"active"`
}

// FailedUnits lists failed systemd units for a scope ("user" or "system").
func FailedUnits(ctx context.Context, r linux.Runner, scope string) ([]string, error) {
	args := []string{"list-units", "--state=failed", "--no-pager", "-o", "json"}
	if scope == "user" {
		args = append([]string{"--user"}, args...)
	}
	res, err := r.Run(ctx, linux.Command{Name: "systemctl", Args: args, Timeout: 5 * time.Second})
	if err != nil {
		return nil, err
	}
	var rows []unitRow
	if err := json.Unmarshal(res.Stdout, &rows); err != nil {
		return nil, err
	}
	out := []string{}
	for _, u := range rows {
		out = append(out, u.Unit)
	}
	return out, nil
}

// CheckUnits evaluates failed systemd units.
func CheckUnits(ctx context.Context, r linux.Runner) HealthCheck {
	c := HealthCheck{ID: "systemd_units", Status: CheckOK, Details: map[string]any{}}
	if !linux.Has(r, "systemctl") {
		c.Status, c.Message = CheckSkip, "systemctl not available"
		return c
	}
	total := 0
	for _, scope := range []string{"system", "user"} {
		units, err := FailedUnits(ctx, r, scope)
		if err != nil {
			c.Details[scope+"_error"] = err.Error()
			continue
		}
		c.Details[scope] = units
		total += len(units)
	}
	if total > 0 {
		c.Status = CheckWarn
	}
	c.Message = fmt.Sprintf("%d failed units", total)
	return c
}

// BuildHealth runs every check.
func BuildHealth(ctx context.Context, r Reader, runner linux.Runner) HealthReport {
	rep := HealthReport{Status: CheckOK, Time: time.Now().UTC()}
	if m, err := r.ReadMemory(); err == nil {
		rep.Checks = append(rep.Checks, CheckMemory(m))
	}
	if l, err := r.ReadLoad(); err == nil {
		_, cores := r.ReadCPUInfo()
		rep.Checks = append(rep.Checks, CheckLoad(l, cores))
	}
	rep.Checks = append(rep.Checks, CheckTemps(r.ReadTemperatures()))
	if ms, err := storage.ReadMounts(r.FS); err == nil {
		rep.Checks = append(rep.Checks, CheckDisks(storage.FSUsage(ms)))
	}
	rep.Checks = append(rep.Checks, CheckUnits(ctx, runner))
	if p := r.ReadPower(); p.Present && len(p.Batteries) > 0 && p.Batteries[0].HealthPct != nil {
		h := *p.Batteries[0].HealthPct
		c := HealthCheck{ID: "battery", Status: CheckOK, Message: fmt.Sprintf("battery health %.0f%% of design capacity", h)}
		if h < 60 {
			c.Status = CheckWarn
		}
		rep.Checks = append(rep.Checks, c)
	}
	for _, c := range rep.Checks {
		rep.Status = worst(rep.Status, c.Status)
	}
	return rep
}
