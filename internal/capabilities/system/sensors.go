package system

import (
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

func readTrim(path string) (string, error) {
	b, err := os.ReadFile(path)
	return strings.TrimSpace(string(b)), err
}

// TempSensor is one temperature reading.
type TempSensor struct {
	Source   string   `json:"source"` // hwmon|thermal_zone
	Chip     string   `json:"chip"`
	Label    string   `json:"label"`
	Celsius  float64  `json:"celsius"`
	Critical *float64 `json:"critical_celsius,omitempty"`
	High     *float64 `json:"high_celsius,omitempty"`
}

// Temperatures is the output of system.temperatures.
type Temperatures struct {
	Sensors []TempSensor `json:"sensors"`
	// CPUCelsius is the hottest CPU package/core sensor, when identifiable.
	CPUCelsius *float64 `json:"cpu_celsius,omitempty"`
	MaxCelsius *float64 `json:"max_celsius,omitempty"`
}

func milliC(path string) (float64, bool) {
	s, err := readTrim(path)
	if err != nil {
		return 0, false
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return 0, false
	}
	return round2(v / 1000), true
}

var cpuChips = map[string]bool{"coretemp": true, "k10temp": true, "zenpower": true, "cpu_thermal": true, "x86_pkg_temp": true}

// ReadTemperatures reads hwmon sensors, falling back to thermal zones.
func (r Reader) ReadTemperatures() Temperatures {
	out := Temperatures{Sensors: []TempSensor{}}
	hw, _ := filepath.Glob(filepath.Join(r.FS.Sys, "class/hwmon/hwmon*"))
	sort.Strings(hw)
	for _, dir := range hw {
		chip, _ := readTrim(filepath.Join(dir, "name"))
		inputs, _ := filepath.Glob(filepath.Join(dir, "temp*_input"))
		sort.Strings(inputs)
		for _, in := range inputs {
			v, ok := milliC(in)
			if !ok || v <= -40 || v >= 200 {
				continue
			}
			prefix := strings.TrimSuffix(in, "_input")
			label, _ := readTrim(prefix + "_label")
			if label == "" {
				label = filepath.Base(prefix)
			}
			s := TempSensor{Source: "hwmon", Chip: chip, Label: label, Celsius: v}
			if c, ok := milliC(prefix + "_crit"); ok && c > 0 && c < 250 {
				s.Critical = &c
			}
			if h, ok := milliC(prefix + "_max"); ok && h > 0 && h < 250 {
				s.High = &h
			}
			out.Sensors = append(out.Sensors, s)
			if cpuChips[chip] && (out.CPUCelsius == nil || v > *out.CPUCelsius) {
				vv := v
				out.CPUCelsius = &vv
			}
		}
	}
	if len(out.Sensors) == 0 {
		zones, _ := filepath.Glob(filepath.Join(r.FS.Sys, "class/thermal/thermal_zone*"))
		sort.Strings(zones)
		for _, z := range zones {
			v, ok := milliC(filepath.Join(z, "temp"))
			if !ok || v <= -40 || v >= 200 {
				continue
			}
			typ, _ := readTrim(filepath.Join(z, "type"))
			out.Sensors = append(out.Sensors, TempSensor{Source: "thermal_zone", Chip: filepath.Base(z), Label: typ, Celsius: v})
			if cpuChips[typ] && (out.CPUCelsius == nil || v > *out.CPUCelsius) {
				vv := v
				out.CPUCelsius = &vv
			}
		}
	}
	for _, s := range out.Sensors {
		if out.MaxCelsius == nil || s.Celsius > *out.MaxCelsius {
			v := s.Celsius
			out.MaxCelsius = &v
		}
	}
	return out
}

// Battery is one battery from /sys/class/power_supply.
type Battery struct {
	Name           string   `json:"name"`
	Status         string   `json:"status"`
	CapacityPct    *float64 `json:"capacity_percent,omitempty"`
	EnergyNowWh    *float64 `json:"energy_now_wh,omitempty"`
	EnergyFullWh   *float64 `json:"energy_full_wh,omitempty"`
	EnergyDesignWh *float64 `json:"energy_full_design_wh,omitempty"`
	HealthPct      *float64 `json:"health_percent,omitempty"`
	PowerW         *float64 `json:"power_w,omitempty"`
	CycleCount     *int     `json:"cycle_count,omitempty"`
	Technology     string   `json:"technology,omitempty"`
	Model          string   `json:"model,omitempty"`
	Manufacturer   string   `json:"manufacturer,omitempty"`
	// TimeRemainingMin estimates minutes to empty (discharging) or full (charging).
	TimeRemainingMin *float64 `json:"time_remaining_minutes,omitempty"`
}

// Power is the output of system.battery.
type Power struct {
	Present   bool      `json:"present"`
	ACOnline  *bool     `json:"ac_online,omitempty"`
	Batteries []Battery `json:"batteries"`
}

func readFloat(path string, scale float64) *float64 {
	s, err := readTrim(path)
	if err != nil || s == "" {
		return nil
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return nil
	}
	v = round2(v / scale)
	return &v
}

// ReadPower reads batteries and AC adapters.
func (r Reader) ReadPower() Power {
	out := Power{Batteries: []Battery{}}
	dirs, _ := filepath.Glob(filepath.Join(r.FS.Sys, "class/power_supply/*"))
	sort.Strings(dirs)
	for _, d := range dirs {
		typ, _ := readTrim(filepath.Join(d, "type"))
		switch typ {
		case "Mains":
			if s, err := readTrim(filepath.Join(d, "online")); err == nil {
				on := s == "1"
				if out.ACOnline == nil || on {
					out.ACOnline = &on
				}
			}
		case "Battery":
			if scope, _ := readTrim(filepath.Join(d, "scope")); scope == "Device" {
				continue // peripheral batteries (mice, headsets)
			}
			b := Battery{Name: filepath.Base(d)}
			b.Status, _ = readTrim(filepath.Join(d, "status"))
			b.Technology, _ = readTrim(filepath.Join(d, "technology"))
			b.Model, _ = readTrim(filepath.Join(d, "model_name"))
			b.Manufacturer, _ = readTrim(filepath.Join(d, "manufacturer"))
			b.CapacityPct = readFloat(filepath.Join(d, "capacity"), 1)
			// energy_* in µWh, power_now in µW; charge_* (µAh) * voltage (µV).
			b.EnergyNowWh = readFloat(filepath.Join(d, "energy_now"), 1e6)
			b.EnergyFullWh = readFloat(filepath.Join(d, "energy_full"), 1e6)
			b.EnergyDesignWh = readFloat(filepath.Join(d, "energy_full_design"), 1e6)
			b.PowerW = readFloat(filepath.Join(d, "power_now"), 1e6)
			if b.EnergyNowWh == nil {
				if volt := readFloat(filepath.Join(d, "voltage_now"), 1e6); volt != nil {
					mul := func(p *float64) *float64 {
						if p == nil {
							return nil
						}
						v := round2(*p * *volt)
						return &v
					}
					b.EnergyNowWh = mul(readFloat(filepath.Join(d, "charge_now"), 1e6))
					b.EnergyFullWh = mul(readFloat(filepath.Join(d, "charge_full"), 1e6))
					b.EnergyDesignWh = mul(readFloat(filepath.Join(d, "charge_full_design"), 1e6))
					b.PowerW = mul(readFloat(filepath.Join(d, "current_now"), 1e6))
				}
			}
			if s, err := readTrim(filepath.Join(d, "cycle_count")); err == nil {
				if n, err := strconv.Atoi(s); err == nil && n > 0 {
					b.CycleCount = &n
				}
			}
			if b.EnergyFullWh != nil && b.EnergyDesignWh != nil && *b.EnergyDesignWh > 0 {
				h := round2(*b.EnergyFullWh / *b.EnergyDesignWh * 100)
				b.HealthPct = &h
			}
			if b.PowerW != nil && *b.PowerW > 0 && b.EnergyNowWh != nil {
				var hours float64
				switch b.Status {
				case "Discharging":
					hours = *b.EnergyNowWh / *b.PowerW
				case "Charging":
					if b.EnergyFullWh != nil {
						hours = (*b.EnergyFullWh - *b.EnergyNowWh) / *b.PowerW
					}
				}
				if hours > 0 {
					m := round2(hours * 60)
					b.TimeRemainingMin = &m
				}
			}
			out.Batteries = append(out.Batteries, b)
		}
	}
	out.Present = len(out.Batteries) > 0
	return out
}
