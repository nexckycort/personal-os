package power

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/godbus/dbus/v5"

	"github.com/nexckycort/personal-os/internal/actions"
	"github.com/nexckycort/personal-os/internal/capabilities"
	"github.com/nexckycort/personal-os/internal/protocol"
)

type fakeLogind struct {
	can    map[string]string
	called []string
	err    error
}

func (f *fakeLogind) Can(_ context.Context, what string) (string, error) { return f.can[what], nil }
func (f *fakeLogind) Call(_ context.Context, m string) error {
	f.called = append(f.called, m)
	return f.err
}
func (f *fakeLogind) LockSession(context.Context, uint32) (string, error) { return "3", nil }

func exec(t *testing.T, reg *actions.Registry, id string) (any, error) {
	a, _ := reg.Get(id)
	return a.Run(context.Background(), json.RawMessage(`{}`), &actions.Exec{})
}

func TestPowerActions(t *testing.T) {
	f := &fakeLogind{can: map[string]string{"Suspend": "yes", "Reboot": "no", "PowerOff": "na", "Hibernate": "challenge"}}
	reg := actions.NewRegistry()
	RegisterWith(reg, capabilities.Deps{}, f)

	if _, err := exec(t, reg, "power.suspend"); err != nil || len(f.called) != 1 || f.called[0] != "Suspend" {
		t.Fatalf("suspend: %v %v", err, f.called)
	}
	if _, err := exec(t, reg, "power.reboot"); protocol.AsError(err).Code != protocol.CodePrivilegeRequired {
		t.Fatalf("reboot no: %v", err)
	}
	if _, err := exec(t, reg, "power.shutdown"); protocol.AsError(err).Code != protocol.CodeCapabilityUnavailable {
		t.Fatalf("poweroff na: %v", err)
	}
	if len(f.called) != 1 {
		t.Fatalf("must not call logind when not permitted: %v", f.called)
	}
	f.err = dbus.Error{Name: "org.freedesktop.DBus.Error.AccessDenied", Body: []any{"denied"}}
	if _, err := exec(t, reg, "power.suspend"); protocol.AsError(err).Code != protocol.CodePrivilegeRequired {
		t.Fatalf("access denied mapping: %v", err)
	}
	out, err := exec(t, reg, "power.lock")
	if err != nil || out.(Result).Session != "3" {
		t.Fatalf("lock: %v %v", out, err)
	}
	for id, want := range map[string]string{"power.reboot": protocol.RiskDangerous, "power.shutdown": protocol.RiskDangerous, "power.lock": protocol.RiskWrite} {
		a, _ := reg.Get(id)
		if a.Def.Risk != want {
			t.Errorf("%s risk %s", id, a.Def.Risk)
		}
	}
}
