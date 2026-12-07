// Package network implements the "network" capability: NetworkManager
// status, interfaces, routes, sockets, and Wi-Fi control.
//
// Wi-Fi passwords never appear in process arguments: connecting to a new
// secured network uses NetworkManager's D-Bus AddAndActivateConnection.
package network

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/nexckycort/personal-os/internal/actions"
	"github.com/nexckycort/personal-os/internal/capabilities"
	"github.com/nexckycort/personal-os/internal/platform/linux"
	"github.com/nexckycort/personal-os/internal/protocol"
)

// Status is the output of network.status.
type Status struct {
	Running      bool         `json:"networkmanager_running"`
	State        string       `json:"state"`
	Connectivity string       `json:"connectivity"`
	Networking   bool         `json:"networking_enabled"`
	Wifi         bool         `json:"wifi_enabled"`
	Active       []Connection `json:"active_connections"`
	DefaultRoute *Route       `json:"default_route,omitempty"`
}

// Connection is an active NetworkManager connection.
type Connection struct {
	Name   string `json:"name"`
	UUID   string `json:"uuid"`
	Type   string `json:"type"`
	Device string `json:"device"`
}

// InterfacesInput configures network.interfaces.
type InterfacesInput struct {
	All bool `json:"all,omitempty" jsonschema:"include loopback, bridges and veth interfaces"`
}

// InterfacesOutput is the output of network.interfaces.
type InterfacesOutput struct {
	Interfaces []Interface `json:"interfaces"`
}

// RoutesOutput is the output of network.routes.
type RoutesOutput struct {
	Routes []Route `json:"routes"`
}

// ConnectionsInput configures network.connections.
type ConnectionsInput struct {
	State string `json:"state,omitempty" jsonschema:"listen, established or all (default all)"`
	Proto string `json:"proto,omitempty" jsonschema:"tcp, udp or all (default all)"`
}

// Validate implements actions.Validator.
func (c *ConnectionsInput) Validate() error {
	switch c.State {
	case "", "all", "listen", "established":
	default:
		return errors.New("state must be listen, established or all")
	}
	switch c.Proto {
	case "", "all", "tcp", "udp":
	default:
		return errors.New("proto must be tcp, udp or all")
	}
	return nil
}

// ConnectionsOutput is the output of network.connections.
type ConnectionsOutput struct {
	Sockets []Socket `json:"sockets"`
}

// classify fills Kind using /sys/class/net.
func classify(sys string, it *Interface) {
	base := filepath.Join(sys, "class/net", it.Name)
	exists := func(p string) bool { _, err := os.Stat(filepath.Join(base, p)); return err == nil }
	switch {
	case it.LinkType == "loopback":
		it.Kind = "loopback"
	case exists("wireless") || exists("phy80211"):
		it.Kind = "wifi"
	case exists("bridge"):
		it.Kind = "bridge"
	case strings.HasPrefix(it.Name, "veth"):
		it.Kind = "veth"
	case it.LinkType == "none" || exists("tun_flags"):
		it.Kind = "tun"
	case exists("device"):
		it.Kind = "ethernet"
	default:
		it.Kind = "virtual"
	}
}

func readCounter(sys, iface, name string) uint64 {
	s, err := linux.ReadTrim(filepath.Join(sys, "class/net", iface, "statistics", name))
	if err != nil {
		return 0
	}
	n, _ := strconv.ParseUint(s, 10, 64)
	return n
}

// Register adds the network capability.
func Register(reg *actions.Registry, d capabilities.Deps) {
	reg.AddCapability(actions.Capability{
		ID: "network", Description: "Interfaces, routes and sockets (iproute2, /proc) and NetworkManager status",
		Check: capabilities.RequireTools(d.Runner, "ip"),
	})
	reg.AddCapability(actions.Capability{
		ID: "wifi", Description: "Wi-Fi status, scanning and connections via NetworkManager",
		Check: cached(10*time.Second, func(ctx context.Context) protocol.Availability {
			if !linux.Has(d.Runner, "nmcli") {
				return protocol.Availability{Status: protocol.Unavailable, Reason: "NetworkManager (nmcli) is not installed"}
			}
			if wifiDevice(ctx, d) == "" {
				return protocol.Availability{Status: protocol.Unavailable, Reason: "no Wi-Fi device managed by NetworkManager"}
			}
			return protocol.Availability{Status: protocol.Available}
		}),
	})
	nm := func(ctx context.Context, args ...string) (linux.Result, error) {
		return d.Runner.Run(ctx, linux.Command{Name: "nmcli", Args: args, Timeout: 30 * time.Second})
	}
	ip := func(ctx context.Context, args ...string) (linux.Result, error) {
		return d.Runner.Run(ctx, linux.Command{Name: "ip", Args: args, Timeout: 5 * time.Second})
	}
	routes := func(ctx context.Context) ([]Route, error) {
		r4, err := ip(ctx, "-j", "-4", "route", "show")
		if err != nil {
			return nil, err
		}
		out, err := ParseIPRoute("inet", r4.Stdout)
		if err != nil {
			return nil, err
		}
		if r6, err := ip(ctx, "-j", "-6", "route", "show"); err == nil {
			if rs, err := ParseIPRoute("inet6", r6.Stdout); err == nil {
				out = append(out, rs...)
			}
		}
		return out, nil
	}
	base := actions.Definition{Category: "network", Capability: "network", Risk: protocol.RiskRead, Permissions: []string{"network.read"}, Idempotent: true, Timeout: 15 * time.Second}

	def := base
	def.ID, def.Name, def.Description, def.Dependencies = "network.status", "Network status", "NetworkManager state, connectivity, active connections and default route", []string{"nmcli", "ip"}
	actions.Register(reg, def, func(ctx context.Context, _ actions.Empty, _ *actions.Exec) (Status, error) {
		st := Status{Active: []Connection{}}
		if rs, err := routes(ctx); err == nil {
			for i := range rs {
				if rs[i].Dst == "default" {
					r := rs[i]
					st.DefaultRoute = &r
					break
				}
			}
		}
		if !linux.Has(d.Runner, "nmcli") {
			st.State = "unknown"
			return st, nil
		}
		res, err := nm(ctx, "-t", "-f", "RUNNING,STATE,CONNECTIVITY,NETWORKING,WIFI", "general")
		if err != nil {
			return st, err
		}
		if ls := terseLines(res.Stdout); len(ls) > 0 && len(ls[0]) >= 5 {
			f := ls[0]
			st.Running, st.State, st.Connectivity, st.Networking, st.Wifi = f[0] == "running", f[1], f[2], f[3] == "enabled", f[4] == "enabled"
		}
		if res, err := nm(ctx, "-t", "-f", "NAME,UUID,TYPE,DEVICE", "connection", "show", "--active"); err == nil {
			for _, f := range terseLines(res.Stdout) {
				if len(f) >= 4 {
					st.Active = append(st.Active, Connection{Name: f[0], UUID: f[1], Type: f[2], Device: f[3]})
				}
			}
		}
		return st, nil
	})

	def = base
	def.ID, def.Name, def.Description, def.Dependencies = "network.interfaces", "Interfaces", "Network interfaces with addresses, state and traffic counters", []string{"ip"}
	actions.Register(reg, def, func(ctx context.Context, in InterfacesInput, _ *actions.Exec) (InterfacesOutput, error) {
		res, err := ip(ctx, "-j", "addr", "show")
		if err != nil {
			return InterfacesOutput{}, err
		}
		its, err := ParseIPAddr(res.Stdout)
		if err != nil {
			return InterfacesOutput{}, err
		}
		out := InterfacesOutput{Interfaces: []Interface{}}
		for _, it := range its {
			classify(d.FS.Sys, &it)
			if !in.All && (it.Kind == "loopback" || it.Kind == "bridge" || it.Kind == "veth") {
				continue
			}
			it.RxBytes = readCounter(d.FS.Sys, it.Name, "rx_bytes")
			it.TxBytes = readCounter(d.FS.Sys, it.Name, "tx_bytes")
			out.Interfaces = append(out.Interfaces, it)
		}
		return out, nil
	})

	def = base
	def.ID, def.Name, def.Description, def.Dependencies = "network.routes", "Routes", "IPv4 and IPv6 routing tables", []string{"ip"}
	actions.Register(reg, def, func(ctx context.Context, _ actions.Empty, _ *actions.Exec) (RoutesOutput, error) {
		rs, err := routes(ctx)
		return RoutesOutput{Routes: rs}, err
	})

	def = base
	def.ID, def.Name, def.Description = "network.connections", "Sockets", "TCP/UDP sockets from /proc/net with owning process (for processes of the current user)"
	actions.Register(reg, def, func(ctx context.Context, in ConnectionsInput, _ *actions.Exec) (ConnectionsOutput, error) {
		out := ConnectionsOutput{Sockets: []Socket{}}
		for _, p := range []string{"tcp", "tcp6", "udp", "udp6"} {
			if in.Proto != "" && in.Proto != "all" && !strings.HasPrefix(p, in.Proto) {
				continue
			}
			b, err := d.FS.ReadProc("net/" + p)
			if err != nil {
				continue
			}
			for _, s := range ParseProcNet(p, b) {
				switch in.State {
				case "listen":
					if s.State != "listen" && (!strings.HasPrefix(p, "udp") || s.State != "unconn") {
						continue
					}
				case "established":
					if s.State != "established" {
						continue
					}
				}
				out.Sockets = append(out.Sockets, s)
			}
		}
		owners := socketOwners(d.FS)
		for i := range out.Sockets {
			if o, ok := owners[out.Sockets[i].Inode]; ok {
				out.Sockets[i].PID, out.Sockets[i].Process = o.pid, o.name
			}
		}
		sort.SliceStable(out.Sockets, func(i, j int) bool {
			a, b := out.Sockets[i], out.Sockets[j]
			if a.Proto != b.Proto {
				return a.Proto < b.Proto
			}
			return a.LocalPort < b.LocalPort
		})
		return out, nil
	})

	registerWifi(reg, d, nm)
}

// cached memoizes an availability check for ttl.
func cached(ttl time.Duration, f func(context.Context) protocol.Availability) func(context.Context) protocol.Availability {
	var mu sync.Mutex
	var last protocol.Availability
	var at time.Time
	return func(ctx context.Context) protocol.Availability {
		mu.Lock()
		defer mu.Unlock()
		if at.IsZero() || time.Since(at) > ttl {
			last, at = f(ctx), time.Now()
		}
		return last
	}
}

type owner struct {
	pid  int
	name string
}

// socketOwners maps socket inodes to processes (readable fds only, i.e. the
// current user's processes).
func socketOwners(fs linux.FS) map[uint64]owner {
	out := map[uint64]owner{}
	entries, err := os.ReadDir(fs.Proc)
	if err != nil {
		return out
	}
	for _, e := range entries {
		pid, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		fdDir := filepath.Join(fs.Proc, e.Name(), "fd")
		fds, err := os.ReadDir(fdDir)
		if err != nil {
			continue
		}
		var name string
		for _, fd := range fds {
			l, err := os.Readlink(filepath.Join(fdDir, fd.Name()))
			if err != nil || !strings.HasPrefix(l, "socket:[") {
				continue
			}
			ino, err := strconv.ParseUint(strings.TrimSuffix(strings.TrimPrefix(l, "socket:["), "]"), 10, 64)
			if err != nil {
				continue
			}
			if name == "" {
				c, _ := fs.ReadProc(e.Name() + "/comm")
				name = strings.TrimSpace(string(c))
			}
			out[ino] = owner{pid: pid, name: name}
		}
	}
	return out
}

func wifiDevice(ctx context.Context, d capabilities.Deps) string {
	res, err := d.Runner.Run(ctx, linux.Command{Name: "nmcli", Args: []string{"-t", "-f", "DEVICE,TYPE,STATE", "device"}, Timeout: 5 * time.Second})
	if err != nil {
		return ""
	}
	for _, f := range terseLines(res.Stdout) {
		if len(f) >= 3 && f[1] == "wifi" && f[2] != "unavailable" {
			return f[0]
		}
	}
	return ""
}
