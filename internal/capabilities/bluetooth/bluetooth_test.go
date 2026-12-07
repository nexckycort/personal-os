package bluetooth

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/godbus/dbus/v5"

	"github.com/nexckycort/personal-os/internal/actions"
	"github.com/nexckycort/personal-os/internal/capabilities"
	"github.com/nexckycort/personal-os/internal/protocol"
)

type fake struct {
	objs  Objects
	calls []string
}

func (f *fake) Objects(context.Context) (Objects, error) { return f.objs, nil }
func (f *fake) Call(_ context.Context, p dbus.ObjectPath, m string) error {
	f.calls = append(f.calls, string(p)+" "+m)
	return nil
}
func (f *fake) SetPowered(_ context.Context, p dbus.ObjectPath, on bool) error {
	f.objs[p][adapterIfc]["Powered"] = dbus.MakeVariant(on)
	return nil
}

func v(x any) dbus.Variant { return dbus.MakeVariant(x) }

func fixture() *fake {
	return &fake{objs: Objects{
		"/org/bluez/hci0": {adapterIfc: {"Address": v("2C:EA:FC:8F:97:D2"), "Alias": v("thinkpad"), "Powered": v(true)}},
		"/org/bluez/hci0/dev_AA": {deviceIfc: {"Address": v("AA:AA:AA:AA:AA:AA"), "Alias": v("WH-1000XM4"), "Paired": v(true), "Connected": v(true), "Adapter": v(dbus.ObjectPath("/org/bluez/hci0"))},
			batteryIfc: {"Percentage": v(byte(80))}},
		"/org/bluez/hci0/dev_BB": {deviceIfc: {"Address": v("BB:BB:BB:BB:BB:BB"), "Alias": v("Keyboard K380"), "RSSI": v(int16(-60))}},
		"/org/bluez/hci0/dev_CC": {deviceIfc: {"Address": v("CC:CC:CC:CC:CC:CC"), "Alias": v("Keyboard MX")}},
	}}
}

func TestParse(t *testing.T) {
	as, ds := Parse(fixture().objs)
	if len(as) != 1 || !as[0].Powered || len(ds) != 3 {
		t.Fatal(as, ds)
	}
	if ds[0].Name != "WH-1000XM4" || *ds[0].Battery != 80 {
		t.Errorf("connected first: %+v", ds[0])
	}
	if _, err := ResolveDevice(ds, "keyboard"); protocol.AsError(err).Code != protocol.CodeAmbiguous {
		t.Error("expected ambiguity")
	}
	if d, err := ResolveDevice(ds, "bb:bb:bb:bb:bb:bb"); err != nil || d.Name != "Keyboard K380" {
		t.Error(d, err)
	}
}

func TestActions(t *testing.T) {
	f := fixture()
	reg := actions.NewRegistry()
	RegisterWith(reg, capabilities.Deps{}, f)
	run := func(id, in string) (any, error) {
		a, _ := reg.Get(id)
		if err := a.Validate(json.RawMessage(in)); err != nil {
			return nil, err
		}
		return a.Run(context.Background(), json.RawMessage(in), &actions.Exec{})
	}
	if _, err := run("bluetooth.connect", `{"device":"K380"}`); err != nil || f.calls[0] != "/org/bluez/hci0/dev_BB Device1.Connect" {
		t.Fatal(err, f.calls)
	}
	out, err := run("bluetooth.power.off", `{}`)
	if err != nil || out.(Status).Adapters[0].Powered {
		t.Fatal(out, err)
	}
	if _, err := run("bluetooth.scan", `{"seconds":1}`); protocol.AsError(err).Code != protocol.CodeConflict {
		t.Errorf("scan while off: %v", err)
	}
	if _, err := run("bluetooth.scan", `{"seconds":99}`); err == nil {
		t.Error("99s accepted")
	}
	p, _ := reg.Get("bluetooth.pair")
	if !p.Def.RequiresConfirmation {
		t.Error("pair must require confirmation")
	}
}
