package power

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	osexec "os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nexckycort/personal-os/internal/actions"
	"github.com/nexckycort/personal-os/internal/platform/linux"
	"github.com/nexckycort/personal-os/internal/protocol"
)

// fakeRunner serves powerprofilesctl from the fixture and records commands.
type fakeRunner struct {
	list   string
	calls  []string
	result linux.Result
	err    error
}

func (f *fakeRunner) Run(_ context.Context, c linux.Command) (linux.Result, error) {
	line := strings.Join(append([]string{c.Name}, c.Args...), " ")
	f.calls = append(f.calls, line)
	switch {
	case line == "powerprofilesctl list":
		return linux.Result{Stdout: []byte(f.list)}, nil
	case strings.HasPrefix(line, "powerprofilesctl set "):
		f.list = strings.Replace(f.list, "* balanced", "  balanced", 1)
		f.list = strings.Replace(f.list, "  "+c.Args[1]+":", "* "+c.Args[1]+":", 1)
		return linux.Result{}, nil
	}
	return f.result, f.err
}

func (*fakeRunner) LookPath(name string) (string, error) {
	if name == "powerprofilesctl" || name == "pkexec" {
		return "/usr/bin/" + name, nil
	}
	return "", osexec.ErrNotFound
}

func run(t *testing.T, reg *actions.Registry, id, in string) (any, error) {
	t.Helper()
	a, ok := reg.Get(id)
	if !ok {
		t.Fatalf("no action %s", id)
	}
	if err := a.Validate(json.RawMessage(in)); err != nil {
		return nil, err
	}
	return a.Run(context.Background(), json.RawMessage(in), &actions.Exec{})
}

func TestProfiles(t *testing.T) {
	b, err := os.ReadFile("testdata/powerprofilesctl-list.txt")
	if err != nil {
		t.Fatal(err)
	}
	st := ParseProfiles(b)
	if st.Active != "balanced" || len(st.Profiles) != 3 || st.Profiles[0].Name != "performance" ||
		st.Profiles[0].CPUDriver != "intel_pstate" || st.Profiles[0].Degraded != "no" || !st.Profiles[1].Active {
		t.Fatalf("parsed %+v", st)
	}

	r := &fakeRunner{list: string(b)}
	reg := actions.NewRegistry()
	registerProfiles(reg, r)
	out, err := run(t, reg, "power.profile.set", `{"profile":"power-saver"}`)
	if err != nil || out.(ProfileStatus).Active != "power-saver" {
		t.Fatalf("set: %+v %v", out, err)
	}
	if !strings.Contains(strings.Join(r.calls, ";"), "powerprofilesctl set power-saver") {
		t.Fatalf("calls %v", r.calls)
	}
	// Already active: no set call.
	r.calls = nil
	if _, err := run(t, reg, "power.profile.set", `{"profile":"power-saver"}`); err != nil || strings.Contains(strings.Join(r.calls, ";"), " set ") {
		t.Fatalf("idempotent set: %v %v", err, r.calls)
	}
	if _, err := run(t, reg, "power.profile.set", `{"profile":"turbo"}`); err == nil {
		t.Fatal("unknown profile accepted")
	}
	// A profile the machine lacks (no performance on this fixture variant).
	r.list = strings.Replace(r.list, "  performance:", "  other:", 1)
	if _, err := run(t, reg, "power.profile.set", `{"profile":"performance"}`); protocol.AsError(err).Code != protocol.CodeCapabilityUnavailable {
		t.Fatalf("unsupported profile: %v", err)
	}
}

func fakeSys(t *testing.T, start string) string {
	t.Helper()
	sys := t.TempDir()
	bat := filepath.Join(sys, "class/power_supply/BAT0")
	ac := filepath.Join(sys, "class/power_supply/AC")
	for dir, files := range map[string]map[string]string{
		bat: {"type": "Battery\n", endFile: "100\n"},
		ac:  {"type": "Mains\n", endFile: "100\n"}, // never listed: not a battery
	} {
		os.MkdirAll(dir, 0o755)
		for n, v := range files {
			os.WriteFile(filepath.Join(dir, n), []byte(v), 0o644)
		}
	}
	if start != "" {
		os.WriteFile(filepath.Join(bat, startFile), []byte(start), 0o644)
	}
	return sys
}

func TestChargeLimitReadWrite(t *testing.T) {
	sys := fakeSys(t, "0\n")
	got := ReadChargeLimits(sys)
	if len(got) != 1 || got[0].Battery != "BAT0" || got[0].End != 100 || got[0].Start == nil || *got[0].Start != 0 {
		t.Fatalf("read %+v", got)
	}
	s := 75
	if err := WriteChargeLimit(sys, "BAT0", &s, 80); err != nil {
		t.Fatal(err)
	}
	got = ReadChargeLimits(sys)
	if got[0].End != 80 || *got[0].Start != 75 {
		t.Fatalf("after write %+v", got[0])
	}
	// Lowering end below the current start writes start first; both land.
	s = 40
	if err := WriteChargeLimit(sys, "BAT0", &s, 60); err != nil {
		t.Fatal(err)
	}
	if got = ReadChargeLimits(sys); got[0].End != 60 || *got[0].Start != 40 {
		t.Fatalf("after lowering %+v", got[0])
	}
	for name, err := range map[string]error{
		"not a battery": WriteChargeLimit(sys, "AC", nil, 80),
		"traversal":     WriteChargeLimit(sys, "../../etc", nil, 80),
		"missing":       WriteChargeLimit(sys, "BAT9", nil, 80),
		"end too low":   WriteChargeLimit(sys, "BAT0", nil, 10),
		"start >= end":  WriteChargeLimit(sys, "BAT0", &s, 40),
	} {
		if err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	noStart := fakeSys(t, "")
	if err := WriteChargeLimit(noStart, "BAT0", &s, 80); err == nil {
		t.Error("start written on a battery without start threshold")
	}
}

func TestChargeLimitSetUsesPkexecHelper(t *testing.T) {
	sys := fakeSys(t, "")
	r := &fakeRunner{}
	reg := actions.NewRegistry()
	registerBattery(reg, BatteryDeps{Sys: sys, Runner: r, Self: func() (string, error) { return "/home/u/.local/bin/pc", nil }})

	a, _ := reg.Get("power.battery.charge_limit.set")
	if !a.Def.Privileged || !a.Def.RequiresConfirmation {
		t.Fatal("charge limit must be privileged and confirmed")
	}
	if _, err := run(t, reg, "power.battery.charge_limit.set", `{"end":80}`); err != nil {
		t.Fatal(err)
	}
	if want := "pkexec /home/u/.local/bin/pc helper charge-limit --battery BAT0 --end 80"; len(r.calls) != 1 || r.calls[0] != want {
		t.Fatalf("calls %v, want %s", r.calls, want)
	}
	if _, err := run(t, reg, "power.battery.charge_limit.set", `{"end":80,"start":70}`); err == nil || !strings.Contains(err.Error(), "start threshold") {
		t.Fatalf("start on unsupported battery: %v", err)
	}
	for _, bad := range []string{`{"end":5}`, `{"end":101}`, `{"end":80,"battery":"../x"}`, `{"end":80,"extra":1}`} {
		if _, err := run(t, reg, "power.battery.charge_limit.set", bad); err == nil {
			t.Errorf("%s accepted", bad)
		}
	}
	r.result, r.err = linux.Result{ExitCode: 126}, errors.New("exit 126")
	if _, err := run(t, reg, "power.battery.charge_limit.set", `{"end":80}`); protocol.AsError(err).Code != protocol.CodePrivilegeRequired {
		t.Fatalf("dismissed polkit: %v", err)
	}
}
