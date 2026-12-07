// Package bluetooth manages Bluetooth through BlueZ on the system D-Bus
// (org.bluez). No bluetoothctl parsing is involved.
package bluetooth

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"time"

	"github.com/godbus/dbus/v5"

	"github.com/nexckycort/personal-os/internal/actions"
	"github.com/nexckycort/personal-os/internal/capabilities"
	"github.com/nexckycort/personal-os/internal/protocol"
)

const (
	service    = "org.bluez"
	adapterIfc = "org.bluez.Adapter1"
	deviceIfc  = "org.bluez.Device1"
	batteryIfc = "org.bluez.Battery1"
)

// Objects is the result of ObjectManager.GetManagedObjects.
type Objects = map[dbus.ObjectPath]map[string]map[string]dbus.Variant

// BlueZ abstracts the D-Bus operations used here.
type BlueZ interface {
	Objects(ctx context.Context) (Objects, error)
	Call(ctx context.Context, path dbus.ObjectPath, method string) error
	SetPowered(ctx context.Context, adapter dbus.ObjectPath, on bool) error
}

// SystemBus is the real BlueZ client.
type SystemBus struct{}

func sys() (*dbus.Conn, error) {
	c, err := dbus.SystemBus()
	if err != nil {
		return nil, protocol.ErrUnavailable("system D-Bus unreachable", err.Error())
	}
	return c, nil
}

// Objects implements BlueZ.
func (SystemBus) Objects(ctx context.Context) (Objects, error) {
	c, err := sys()
	if err != nil {
		return nil, err
	}
	var o Objects
	if err := c.Object(service, "/").CallWithContext(ctx, "org.freedesktop.DBus.ObjectManager.GetManagedObjects", 0).Store(&o); err != nil {
		return nil, protocol.ErrUnavailable("BlueZ is not running", err.Error())
	}
	return o, nil
}

// Call implements BlueZ. method is "Interface.Method".
func (SystemBus) Call(ctx context.Context, path dbus.ObjectPath, method string) error {
	c, err := sys()
	if err != nil {
		return err
	}
	return c.Object(service, path).CallWithContext(ctx, "org.bluez."+method, 0).Err
}

// SetPowered implements BlueZ.
func (SystemBus) SetPowered(ctx context.Context, adapter dbus.ObjectPath, on bool) error {
	c, err := sys()
	if err != nil {
		return err
	}
	return c.Object(service, adapter).CallWithContext(ctx, "org.freedesktop.DBus.Properties.Set", 0, adapterIfc, "Powered", dbus.MakeVariant(on)).Err
}

// Adapter is a Bluetooth controller.
type Adapter struct {
	Path         string `json:"path"`
	Address      string `json:"address"`
	Name         string `json:"name"`
	Powered      bool   `json:"powered"`
	Discovering  bool   `json:"discovering"`
	Discoverable bool   `json:"discoverable"`
	Pairable     bool   `json:"pairable"`
}

// Device is a known or discovered Bluetooth device.
type Device struct {
	Path      string `json:"path"`
	Address   string `json:"address"`
	Name      string `json:"name"`
	Icon      string `json:"icon,omitempty"`
	Paired    bool   `json:"paired"`
	Trusted   bool   `json:"trusted"`
	Connected bool   `json:"connected"`
	RSSI      *int   `json:"rssi,omitempty"`
	Battery   *int   `json:"battery_percent,omitempty"`
	Adapter   string `json:"adapter"`
}

func s(m map[string]dbus.Variant, k string) string {
	v, _ := m[k].Value().(string)
	return v
}
func b(m map[string]dbus.Variant, k string) bool {
	v, _ := m[k].Value().(bool)
	return v
}

// Parse extracts adapters and devices from managed objects.
func Parse(o Objects) ([]Adapter, []Device) {
	var as []Adapter
	var ds []Device
	for path, ifs := range o {
		if p, ok := ifs[adapterIfc]; ok {
			name := s(p, "Alias")
			if name == "" {
				name = s(p, "Name")
			}
			as = append(as, Adapter{Path: string(path), Address: s(p, "Address"), Name: name, Powered: b(p, "Powered"),
				Discovering: b(p, "Discovering"), Discoverable: b(p, "Discoverable"), Pairable: b(p, "Pairable")})
		}
		if p, ok := ifs[deviceIfc]; ok {
			name := s(p, "Alias")
			if name == "" {
				name = s(p, "Name")
			}
			adapter, _ := p["Adapter"].Value().(dbus.ObjectPath)
			d := Device{Path: string(path), Address: s(p, "Address"), Name: name, Icon: s(p, "Icon"), Paired: b(p, "Paired"),
				Trusted: b(p, "Trusted"), Connected: b(p, "Connected"), Adapter: string(adapter)}
			if v, ok := p["RSSI"].Value().(int16); ok {
				r := int(v)
				d.RSSI = &r
			}
			if bat, ok := ifs[batteryIfc]; ok {
				if v, ok := bat["Percentage"].Value().(byte); ok {
					pc := int(v)
					d.Battery = &pc
				}
			}
			ds = append(ds, d)
		}
	}
	sort.Slice(as, func(i, j int) bool { return as[i].Path < as[j].Path })
	sort.Slice(ds, func(i, j int) bool {
		if ds[i].Connected != ds[j].Connected {
			return ds[i].Connected
		}
		if ds[i].Paired != ds[j].Paired {
			return ds[i].Paired
		}
		return ds[i].Name < ds[j].Name
	})
	return as, ds
}

// ResolveDevice finds a device by address or unique name substring.
func ResolveDevice(ds []Device, sel string) (Device, error) {
	var m []Device
	for _, d := range ds {
		if strings.EqualFold(d.Address, sel) || d.Path == sel {
			return d, nil
		}
		if strings.EqualFold(d.Name, sel) {
			m = append([]Device{d}, m...)
			continue
		}
		if strings.Contains(strings.ToLower(d.Name), strings.ToLower(sel)) {
			m = append(m, d)
		}
	}
	if len(m) > 0 && strings.EqualFold(m[0].Name, sel) {
		return m[0], nil
	}
	switch len(m) {
	case 0:
		return Device{}, protocol.Errorf(protocol.CodeNotFound, "no Bluetooth device matches %q (scan first?)", sel)
	case 1:
		return m[0], nil
	}
	c := make([]string, 0, len(m))
	for _, d := range m {
		c = append(c, d.Address+" ("+d.Name+")")
	}
	return Device{}, protocol.Errorf(protocol.CodeAmbiguous, "%q matches %d devices", sel, len(m)).WithDetail("candidates", c)
}

// Status is the output of bluetooth.status.
type Status struct {
	Adapters  []Adapter `json:"adapters"`
	Connected []Device  `json:"connected"`
}

// DeviceList is the output of bluetooth.devices / bluetooth.scan.
type DeviceList struct {
	Devices []Device `json:"devices"`
}

// ScanInput is the input of bluetooth.scan.
type ScanInput struct {
	Seconds int `json:"seconds,omitempty" jsonschema:"discovery duration, 1-30 (default 8)"`
}

// Validate implements actions.Validator.
func (s *ScanInput) Validate() error {
	if s.Seconds < 0 || s.Seconds > 30 {
		return errors.New("seconds must be between 1 and 30")
	}
	return nil
}

// DeviceInput selects a device.
type DeviceInput struct {
	Device string `json:"device" jsonschema:"MAC address or device name"`
}

// Validate implements actions.Validator.
func (d *DeviceInput) Validate() error {
	if strings.TrimSpace(d.Device) == "" {
		return errors.New("device is required")
	}
	return nil
}

// Register adds the bluetooth capability.
func Register(reg *actions.Registry, d capabilities.Deps) { RegisterWith(reg, d, SystemBus{}) }

// RegisterWith allows a fake BlueZ.
func RegisterWith(reg *actions.Registry, _ capabilities.Deps, bz BlueZ) {
	reg.AddCapability(actions.Capability{
		ID:          "bluetooth",
		Description: "Bluetooth adapters and devices through BlueZ",
		Check: func(ctx context.Context) protocol.Availability {
			o, err := bz.Objects(ctx)
			if err != nil {
				return protocol.Availability{Status: protocol.Unavailable, Reason: protocol.AsError(err).Message}
			}
			as, _ := Parse(o)
			if len(as) == 0 {
				return protocol.Availability{Status: protocol.Unavailable, Reason: "no Bluetooth adapter"}
			}
			for _, a := range as {
				if a.Powered {
					return protocol.Availability{Status: protocol.Available}
				}
			}
			return protocol.Availability{Status: protocol.Degraded, Reason: "Bluetooth adapter is powered off"}
		},
	})
	load := func(ctx context.Context) ([]Adapter, []Device, error) {
		o, err := bz.Objects(ctx)
		if err != nil {
			return nil, nil, err
		}
		as, ds := Parse(o)
		if ds == nil {
			ds = []Device{}
		}
		if as == nil {
			as = []Adapter{}
		}
		return as, ds, nil
	}
	poweredAdapter := func(as []Adapter) (Adapter, error) {
		for _, a := range as {
			if a.Powered {
				return a, nil
			}
		}
		if len(as) == 0 {
			return Adapter{}, protocol.ErrUnavailable("no Bluetooth adapter", "")
		}
		return Adapter{}, protocol.Errorf(protocol.CodeConflict, "Bluetooth is off; run `pc bt on`")
	}
	read := actions.Definition{Category: "bluetooth", Capability: "bluetooth", Risk: protocol.RiskRead,
		Permissions: []string{"bluetooth.read"}, Idempotent: true, Timeout: 5 * time.Second, Dependencies: []string{"bluez"}}
	write := actions.Definition{Category: "bluetooth", Capability: "bluetooth", Risk: protocol.RiskWrite,
		Permissions: []string{"bluetooth.write"}, Timeout: 30 * time.Second, Dependencies: []string{"bluez"}}

	def := read
	def.ID, def.Name, def.Description = "bluetooth.status", "Bluetooth status", "Adapters (power, discovery) and connected devices"
	actions.Register(reg, def, func(ctx context.Context, _ actions.Empty, _ *actions.Exec) (Status, error) {
		as, ds, err := load(ctx)
		st := Status{Adapters: as, Connected: []Device{}}
		for _, d := range ds {
			if d.Connected {
				st.Connected = append(st.Connected, d)
			}
		}
		return st, err
	})
	def = read
	def.ID, def.Name, def.Description = "bluetooth.devices", "Bluetooth devices", "Known (paired or discovered) devices"
	actions.Register(reg, def, func(ctx context.Context, _ actions.Empty, _ *actions.Exec) (DeviceList, error) {
		_, ds, err := load(ctx)
		return DeviceList{Devices: ds}, err
	})

	def = write
	def.ID, def.Name, def.Description = "bluetooth.scan", "Scan", "Discover nearby devices for a few seconds"
	def.Timeout, def.Idempotent = 40*time.Second, true
	actions.Register(reg, def, func(ctx context.Context, in ScanInput, _ *actions.Exec) (DeviceList, error) {
		as, _, err := load(ctx)
		if err != nil {
			return DeviceList{}, err
		}
		a, err := poweredAdapter(as)
		if err != nil {
			return DeviceList{}, err
		}
		secs := in.Seconds
		if secs == 0 {
			secs = 8
		}
		if err := bz.Call(ctx, dbus.ObjectPath(a.Path), "Adapter1.StartDiscovery"); err != nil {
			return DeviceList{}, protocol.Errorf(protocol.CodeExternalFailure, "start discovery: %v", err)
		}
		select {
		case <-time.After(time.Duration(secs) * time.Second):
		case <-ctx.Done():
		}
		// Best effort: discovery also stops on its own when the client disconnects.
		_ = bz.Call(context.WithoutCancel(ctx), dbus.ObjectPath(a.Path), "Adapter1.StopDiscovery")
		_, ds, err := load(context.WithoutCancel(ctx))
		return DeviceList{Devices: ds}, err
	})

	deviceOp := func(id, method, desc string, confirm bool) {
		def := write
		def.ID, def.Name, def.Description, def.RequiresConfirmation = id, method, desc, confirm
		def.Summarize = func(raw json.RawMessage) string {
			var in DeviceInput
			if json.Unmarshal(raw, &in) != nil {
				return strings.ToLower(method) + " a Bluetooth device"
			}
			return strings.ToLower(method) + " Bluetooth device " + in.Device
		}
		actions.Register(reg, def, func(ctx context.Context, in DeviceInput, _ *actions.Exec) (Device, error) {
			_, ds, err := load(ctx)
			if err != nil {
				return Device{}, err
			}
			dev, err := ResolveDevice(ds, in.Device)
			if err != nil {
				return Device{}, err
			}
			if err := bz.Call(ctx, dbus.ObjectPath(dev.Path), "Device1."+method); err != nil {
				return Device{}, protocol.Errorf(protocol.CodeExternalFailure, "%s %s: %v", strings.ToLower(method), dev.Address, err)
			}
			_, ds, _ = load(ctx)
			if nd, err := ResolveDevice(ds, dev.Address); err == nil {
				return nd, nil
			}
			return dev, nil
		})
	}
	deviceOp("bluetooth.connect", "Connect", "Connect a paired device", false)
	deviceOp("bluetooth.disconnect", "Disconnect", "Disconnect a device", false)
	deviceOp("bluetooth.pair", "Pair", "Pair with a discovered device (devices that need a PIN must be paired from the desktop)", true)

	power := func(on bool) {
		def := write
		verb := map[bool]string{true: "on", false: "off"}[on]
		def.ID, def.Name, def.Description, def.Idempotent = "bluetooth.power."+verb, "Bluetooth "+verb, "Turn the Bluetooth adapter "+verb, true
		actions.Register(reg, def, func(ctx context.Context, _ actions.Empty, _ *actions.Exec) (Status, error) {
			as, _, err := load(ctx)
			if err != nil {
				return Status{}, err
			}
			if len(as) == 0 {
				return Status{}, protocol.ErrUnavailable("no Bluetooth adapter", "")
			}
			for _, a := range as {
				if err := bz.SetPowered(ctx, dbus.ObjectPath(a.Path), on); err != nil {
					return Status{}, protocol.Errorf(protocol.CodeExternalFailure, "power %s %s: %v (rfkill block?)", verb, a.Address, err)
				}
			}
			as, ds, err := load(ctx)
			st := Status{Adapters: as, Connected: []Device{}}
			for _, d := range ds {
				if d.Connected {
					st.Connected = append(st.Connected, d)
				}
			}
			return st, err
		})
	}
	power(true)
	power(false)
}
