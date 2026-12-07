package network

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"
	"unicode/utf8"

	"github.com/godbus/dbus/v5"

	"github.com/nexckycort/personal-os/internal/actions"
	"github.com/nexckycort/personal-os/internal/capabilities"
	"github.com/nexckycort/personal-os/internal/platform/linux"
	"github.com/nexckycort/personal-os/internal/protocol"
)

// WifiStatus is the output of network.wifi.status.
type WifiStatus struct {
	Enabled   bool         `json:"enabled"`
	Hardware  bool         `json:"hardware_enabled"`
	Device    string       `json:"device"`
	Connected *WifiNetwork `json:"connected,omitempty"`
}

// ScanInput configures network.wifi.scan.
type ScanInput struct {
	Rescan bool `json:"rescan,omitempty" jsonschema:"force a fresh scan (slower)"`
}

// ScanOutput is the output of network.wifi.scan.
type ScanOutput struct {
	Networks []WifiNetwork `json:"networks"`
}

// ConnectInput configures network.wifi.connect. The password is accepted only
// in the request body and never placed on a command line.
type ConnectInput struct {
	SSID     string `json:"ssid" jsonschema:"network name"`
	Password string `json:"password,omitempty" jsonschema:"WPA passphrase (omit for open networks or saved profiles)"`
	Hidden   bool   `json:"hidden,omitempty" jsonschema:"the network does not broadcast its SSID"`
}

// Validate implements actions.Validator.
func (c *ConnectInput) Validate() error {
	if c.SSID == "" || len(c.SSID) > 32 || !utf8.ValidString(c.SSID) {
		return errors.New("ssid must be 1-32 bytes")
	}
	if c.SSID[0] == '-' {
		return errors.New("ssid must not start with '-'")
	}
	if c.Password != "" && (len(c.Password) < 8 || len(c.Password) > 63) {
		return errors.New("WPA passphrase must be 8-63 characters")
	}
	return nil
}

// WifiResult is the output of Wi-Fi write actions.
type WifiResult struct {
	Action string `json:"action"`
	Device string `json:"device,omitempty"`
	SSID   string `json:"ssid,omitempty"`
	Done   bool   `json:"done"`
}

// ConnectionSettings builds the NetworkManager settings for a new Wi-Fi
// profile (used with AddAndActivateConnection).
func ConnectionSettings(in ConnectInput) map[string]map[string]dbus.Variant {
	s := map[string]map[string]dbus.Variant{
		"connection":      {"id": dbus.MakeVariant(in.SSID), "type": dbus.MakeVariant("802-11-wireless")},
		"802-11-wireless": {"ssid": dbus.MakeVariant([]byte(in.SSID)), "mode": dbus.MakeVariant("infrastructure")},
	}
	if in.Hidden {
		s["802-11-wireless"]["hidden"] = dbus.MakeVariant(true)
	}
	if in.Password != "" {
		s["802-11-wireless-security"] = map[string]dbus.Variant{"key-mgmt": dbus.MakeVariant("wpa-psk"), "psk": dbus.MakeVariant(in.Password)}
	}
	return s
}

// addAndActivate creates and activates a profile over the system D-Bus.
func addAndActivate(ctx context.Context, device string, in ConnectInput) error {
	c, err := dbus.ConnectSystemBus()
	if err != nil {
		return protocol.ErrUnavailable("system D-Bus is not reachable", err.Error())
	}
	defer c.Close()
	nm := c.Object("org.freedesktop.NetworkManager", "/org/freedesktop/NetworkManager")
	var devPath dbus.ObjectPath
	if err := nm.CallWithContext(ctx, "org.freedesktop.NetworkManager.GetDeviceByIpIface", 0, device).Store(&devPath); err != nil {
		return protocol.Errorf(protocol.CodeNotFound, "wifi device %s: %v", device, err)
	}
	var conn, active dbus.ObjectPath
	call := nm.CallWithContext(ctx, "org.freedesktop.NetworkManager.AddAndActivateConnection", 0, ConnectionSettings(in), devPath, dbus.ObjectPath("/"))
	if err := call.Store(&conn, &active); err != nil {
		return protocol.Errorf(protocol.CodeExternalFailure, "NetworkManager refused the connection: %v", err)
	}
	return nil
}

func registerWifi(reg *actions.Registry, d capabilities.Deps, nm func(context.Context, ...string) (linux.Result, error)) {
	base := actions.Definition{Category: "network", Capability: "wifi", Risk: protocol.RiskRead, Permissions: []string{"network.read"}, Idempotent: true, Timeout: 30 * time.Second, Dependencies: []string{"nmcli"}}
	device := func(ctx context.Context) (string, error) {
		if dev := wifiDevice(ctx, d); dev != "" {
			return dev, nil
		}
		return "", protocol.ErrUnavailable("no Wi-Fi device managed by NetworkManager", "no wifi device")
	}
	list := func(ctx context.Context, rescan string) ([]WifiNetwork, error) {
		res, err := nm(ctx, "-t", "-f", WifiListFields, "device", "wifi", "list", "--rescan", rescan)
		if err != nil {
			return nil, err
		}
		return ParseWifiList(res.Stdout), nil
	}

	def := base
	def.ID, def.Name, def.Description = "network.wifi.status", "Wi-Fi status", "Radio state, device and the network currently in use"
	actions.Register(reg, def, func(ctx context.Context, _ actions.Empty, _ *actions.Exec) (WifiStatus, error) {
		var st WifiStatus
		res, err := nm(ctx, "-t", "-f", "WIFI-HW,WIFI", "general")
		if err != nil {
			return st, err
		}
		if ls := terseLines(res.Stdout); len(ls) > 0 && len(ls[0]) >= 2 {
			st.Hardware, st.Enabled = ls[0][0] == "enabled", ls[0][1] == "enabled"
		}
		st.Device = wifiDevice(ctx, d)
		if st.Enabled && st.Device != "" {
			if ns, err := list(ctx, "no"); err == nil {
				for i := range ns {
					if ns[i].InUse {
						n := ns[i]
						st.Connected = &n
						break
					}
				}
			}
		}
		return st, nil
	})

	def = base
	def.ID, def.Name, def.Description = "network.wifi.scan", "Scan Wi-Fi", "Visible Wi-Fi networks with signal and security"
	actions.Register(reg, def, func(ctx context.Context, in ScanInput, _ *actions.Exec) (ScanOutput, error) {
		if _, err := device(ctx); err != nil {
			return ScanOutput{}, err
		}
		mode := "auto"
		if in.Rescan {
			mode = "yes"
		}
		ns, err := list(ctx, mode)
		return ScanOutput{Networks: ns}, err
	})

	write := base
	write.Risk, write.Permissions, write.Idempotent = protocol.RiskWrite, []string{"network.write"}, false

	def = write
	def.ID, def.Name = "network.wifi.connect", "Connect to Wi-Fi"
	def.Description = "Connect to a Wi-Fi network. Saved or open networks use nmcli; a new secured network is created through NetworkManager's D-Bus API so the passphrase never appears in process arguments."
	def.Timeout = 60 * time.Second
	def.Summarize = func(raw json.RawMessage) string {
		var in ConnectInput
		if json.Unmarshal(raw, &in) != nil {
			return "connect Wi-Fi"
		}
		return fmt.Sprintf("connect Wi-Fi to %q", in.SSID)
	}
	actions.Register(reg, def, func(ctx context.Context, in ConnectInput, _ *actions.Exec) (WifiResult, error) {
		dev, err := device(ctx)
		if err != nil {
			return WifiResult{}, err
		}
		if in.Password == "" {
			args := []string{"device", "wifi", "connect", in.SSID, "ifname", dev}
			if in.Hidden {
				args = append(args, "hidden", "yes")
			}
			if _, err := nm(ctx, args...); err != nil {
				return WifiResult{}, err
			}
		} else if err := addAndActivate(ctx, dev, in); err != nil {
			return WifiResult{}, err
		}
		return WifiResult{Action: "connect", Device: dev, SSID: in.SSID, Done: true}, nil
	})

	def = write
	def.ID, def.Name, def.Description = "network.wifi.disconnect", "Disconnect Wi-Fi", "Disconnect the Wi-Fi device (may cut remote access)"
	def.RequiresConfirmation = true
	def.Summarize = func(json.RawMessage) string { return "disconnect Wi-Fi" }
	actions.Register(reg, def, func(ctx context.Context, _ actions.Empty, _ *actions.Exec) (WifiResult, error) {
		dev, err := device(ctx)
		if err != nil {
			return WifiResult{}, err
		}
		if _, err := nm(ctx, "device", "disconnect", dev); err != nil {
			return WifiResult{}, err
		}
		return WifiResult{Action: "disconnect", Device: dev, Done: true}, nil
	})

	for _, on := range []bool{true, false} {
		def = write
		state := map[bool]string{true: "on", false: "off"}[on]
		def.ID, def.Name, def.Idempotent = "network.wifi."+state, "Wi-Fi "+state, true
		def.Description = "Turn the Wi-Fi radio " + state
		if !on {
			def.Description += " (may cut remote access)"
			def.RequiresConfirmation = true
			def.Summarize = func(json.RawMessage) string { return "turn the Wi-Fi radio off" }
		}
		actions.Register(reg, def, func(ctx context.Context, _ actions.Empty, _ *actions.Exec) (WifiResult, error) {
			if _, err := nm(ctx, "radio", "wifi", state); err != nil {
				return WifiResult{}, err
			}
			return WifiResult{Action: "wifi." + state, Done: true}, nil
		})
	}
}
