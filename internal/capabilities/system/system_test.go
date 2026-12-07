package system

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/nexckycort/personal-os/internal/platform/linux"
)

func write(t *testing.T, root, rel, content string) {
	t.Helper()
	p := filepath.Join(root, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

const statA = `cpu  100 0 100 800 0 0 0 0 0 0
cpu0 50 0 50 400 0 0 0 0 0 0
cpu1 50 0 50 400 0 0 0 0 0 0
intr 1
btime 1700000000
`
const statB = `cpu  200 0 200 1000 0 0 0 0 0 0
cpu0 150 0 50 400 0 0 0 0 0 0
cpu1 50 0 150 600 0 0 0 0 0 0
btime 1700000000
`

func TestCPUUtilization(t *testing.T) {
	a, err := ParseProcStat([]byte(statA))
	if err != nil {
		t.Fatal(err)
	}
	b, _ := ParseProcStat([]byte(statB))
	total, per := CPUFromSamples(a, b)
	// total: dt=400, didle=200 → 50%
	if total != 50 {
		t.Fatalf("total=%v", total)
	}
	if len(per) != 2 || per[0] != 100 || per[1] != 33.33 {
		t.Fatalf("per=%v", per)
	}
	if a.BootTime != 1700000000 {
		t.Fatalf("btime=%d", a.BootTime)
	}
	if Utilization(b.Total, a.Total) != 0 {
		t.Fatal("counter going backwards must yield 0")
	}
	if _, err := ParseProcStat([]byte("intr 1\n")); err == nil {
		t.Fatal("expected error without cpu line")
	}
}

func TestParseMeminfo(t *testing.T) {
	m, err := ParseMeminfo([]byte("MemTotal: 1000 kB\nMemFree: 100 kB\nMemAvailable: 400 kB\nBuffers: 10 kB\nCached: 200 kB\nSwapTotal: 500 kB\nSwapFree: 100 kB\n"))
	if err != nil {
		t.Fatal(err)
	}
	if m.Total != 1024000 || m.Used != 600*1024 || m.UsedPercent != 60 || m.SwapUsed != 400*1024 {
		t.Fatalf("%+v", m)
	}
	if _, err := ParseMeminfo([]byte("garbage")); err == nil {
		t.Fatal("expected error")
	}
}

func TestTemperaturesAndBattery(t *testing.T) {
	root := t.TempDir()
	write(t, root, "class/hwmon/hwmon0/name", "coretemp\n")
	write(t, root, "class/hwmon/hwmon0/temp1_input", "65000\n")
	write(t, root, "class/hwmon/hwmon0/temp1_label", "Package id 0\n")
	write(t, root, "class/hwmon/hwmon0/temp1_crit", "105000\n")
	write(t, root, "class/hwmon/hwmon1/name", "nvme\n")
	write(t, root, "class/hwmon/hwmon1/temp1_input", "47850\n")
	write(t, root, "class/hwmon/hwmon2/name", "bogus\n")
	write(t, root, "class/hwmon/hwmon2/temp1_input", "-273000\n")
	write(t, root, "class/power_supply/AC/type", "Mains\n")
	write(t, root, "class/power_supply/AC/online", "0\n")
	write(t, root, "class/power_supply/BAT0/type", "Battery\n")
	write(t, root, "class/power_supply/BAT0/status", "Discharging\n")
	write(t, root, "class/power_supply/BAT0/capacity", "50\n")
	write(t, root, "class/power_supply/BAT0/energy_now", "25000000\n")
	write(t, root, "class/power_supply/BAT0/energy_full", "50000000\n")
	write(t, root, "class/power_supply/BAT0/energy_full_design", "60000000\n")
	write(t, root, "class/power_supply/BAT0/power_now", "10000000\n")
	write(t, root, "class/power_supply/hidpp_battery_0/type", "Battery\n")
	write(t, root, "class/power_supply/hidpp_battery_0/scope", "Device\n")
	r := Reader{FS: linux.FS{Sys: root}}

	temps := r.ReadTemperatures()
	if len(temps.Sensors) != 2 {
		t.Fatalf("sensors=%+v", temps.Sensors)
	}
	if temps.CPUCelsius == nil || *temps.CPUCelsius != 65 || temps.Sensors[0].Critical == nil || *temps.Sensors[0].Critical != 105 {
		t.Fatalf("%+v", temps)
	}
	if c := CheckTemps(temps); c.Status != CheckOK {
		t.Fatalf("check=%+v", c)
	}

	p := r.ReadPower()
	if !p.Present || len(p.Batteries) != 1 || p.ACOnline == nil || *p.ACOnline {
		t.Fatalf("%+v", p)
	}
	b := p.Batteries[0]
	if *b.HealthPct != 83.33 || *b.TimeRemainingMin != 150 || *b.PowerW != 10 {
		t.Fatalf("%+v", b)
	}
}

func TestIOParsers(t *testing.T) {
	ds := ParseDiskstats([]byte(" 259 0 nvme0n1 10 0 2000 0 5 0 4000 0 0 0 0\n 7 0 loop0 1 0 8 0 0 0 0 0 0 0 0\n 259 1 nvme0n1p1 1 0 8 0 0 0 0 0 0 0 0\n"),
		func(n string) bool { return n == "nvme0n1" })
	if len(ds) != 1 || ds[0].ReadBytes != 2000*512 || ds[0].WrittenBytes != 4000*512 {
		t.Fatalf("%+v", ds)
	}
	nd := ParseNetDev([]byte("Inter-|\n face |bytes\n  wlan0: 100 1 0 0 0 0 0 0 200 2 0 0 0 0 0 0\n"))
	if len(nd) != 1 || nd[0].Interface != "wlan0" || nd[0].RxBytes != 100 || nd[0].TxBytes != 200 {
		t.Fatalf("%+v", nd)
	}
}

func TestHealthChecks(t *testing.T) {
	if CheckMemory(Memory{UsedPercent: 98}).Status != CheckFail || CheckMemory(Memory{UsedPercent: 91}).Status != CheckWarn {
		t.Fatal("memory thresholds")
	}
	if CheckLoad(Load{Load5: 20}, 4).Status != CheckFail || CheckLoad(Load{Load5: 1}, 4).Status != CheckOK {
		t.Fatal("load thresholds")
	}
	if worst(CheckWarn, CheckOK) != CheckWarn || worst(CheckOK, CheckFail) != CheckFail {
		t.Fatal("worst")
	}
}

func TestSamplerRates(t *testing.T) {
	root := t.TempDir()
	write(t, root, "proc/stat", statA)
	write(t, root, "proc/meminfo", "MemTotal: 1000 kB\nMemAvailable: 500 kB\n")
	write(t, root, "proc/loadavg", "0.5 0.4 0.3 1/100 42\n")
	write(t, root, "proc/uptime", "100.0 50.0\n")
	write(t, root, "proc/net/dev", "h\nh\n wlan0: 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0\n")
	s := &Sampler{R: Reader{FS: linux.FS{Proc: filepath.Join(root, "proc"), Sys: filepath.Join(root, "sys")}}}
	if _, err := s.Sample(0, 1e9); err != nil {
		t.Fatal(err)
	}
	time.Sleep(60 * time.Millisecond) // samples closer than 50ms re-baseline
	write(t, root, "proc/stat", statB)
	write(t, root, "proc/net/dev", "h\nh\n wlan0: 1000 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0\n")
	m, err := s.Sample(0, 1e12)
	if err != nil {
		t.Fatal(err)
	}
	if m.CPU.UsagePercent != 50 || len(m.Network) != 1 || m.Network[0].RxBps <= 0 {
		t.Fatalf("%+v", m)
	}
}
