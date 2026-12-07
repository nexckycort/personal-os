package network

import (
	"bufio"
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
)

// SplitTerse splits one line of `nmcli -t` output, honouring "\:" and "\\" escapes.
func SplitTerse(line string) []string {
	var out []string
	var cur strings.Builder
	for i := 0; i < len(line); i++ {
		c := line[i]
		switch {
		case c == '\\' && i+1 < len(line):
			cur.WriteByte(line[i+1])
			i++
		case c == ':':
			out = append(out, cur.String())
			cur.Reset()
		default:
			cur.WriteByte(c)
		}
	}
	return append(out, cur.String())
}

func terseLines(b []byte) [][]string {
	var out [][]string
	sc := bufio.NewScanner(bytes.NewReader(b))
	for sc.Scan() {
		if strings.TrimSpace(sc.Text()) == "" {
			continue
		}
		out = append(out, SplitTerse(sc.Text()))
	}
	return out
}

// Address is one IP address of an interface.
type Address struct {
	Family    string `json:"family"`
	Address   string `json:"address"`
	PrefixLen int    `json:"prefix_len"`
	Scope     string `json:"scope,omitempty"`
}

// Interface is one network interface.
type Interface struct {
	Name      string    `json:"name"`
	Index     int       `json:"index"`
	State     string    `json:"state"`
	MAC       string    `json:"mac,omitempty"`
	MTU       int       `json:"mtu"`
	LinkType  string    `json:"link_type"`
	Kind      string    `json:"kind"` // ethernet|wifi|loopback|bridge|veth|tun|virtual
	Flags     []string  `json:"flags"`
	Addresses []Address `json:"addresses"`
	RxBytes   uint64    `json:"rx_bytes"`
	TxBytes   uint64    `json:"tx_bytes"`
}

type ipAddr struct {
	Ifindex   int      `json:"ifindex"`
	Ifname    string   `json:"ifname"`
	Flags     []string `json:"flags"`
	MTU       int      `json:"mtu"`
	Operstate string   `json:"operstate"`
	LinkType  string   `json:"link_type"`
	Address   string   `json:"address"`
	AddrInfo  []struct {
		Family    string `json:"family"`
		Local     string `json:"local"`
		Prefixlen int    `json:"prefixlen"`
		Scope     string `json:"scope"`
	} `json:"addr_info"`
}

// ParseIPAddr parses `ip -j addr`.
func ParseIPAddr(b []byte) ([]Interface, error) {
	var rows []ipAddr
	if err := json.Unmarshal(b, &rows); err != nil {
		return nil, fmt.Errorf("parse ip -j addr: %w", err)
	}
	out := make([]Interface, 0, len(rows))
	for _, r := range rows {
		it := Interface{Name: r.Ifname, Index: r.Ifindex, State: strings.ToLower(r.Operstate), MAC: r.Address, MTU: r.MTU, LinkType: r.LinkType, Flags: r.Flags, Addresses: []Address{}}
		if it.Flags == nil {
			it.Flags = []string{}
		}
		if r.LinkType == "loopback" {
			it.MAC = ""
		}
		for _, a := range r.AddrInfo {
			it.Addresses = append(it.Addresses, Address{Family: a.Family, Address: a.Local, PrefixLen: a.Prefixlen, Scope: a.Scope})
		}
		out = append(out, it)
	}
	return out, nil
}

// Route is one routing table entry.
type Route struct {
	Family   string   `json:"family"`
	Dst      string   `json:"dst"`
	Gateway  string   `json:"gateway,omitempty"`
	Dev      string   `json:"dev,omitempty"`
	Protocol string   `json:"protocol,omitempty"`
	PrefSrc  string   `json:"prefsrc,omitempty"`
	Metric   int      `json:"metric,omitempty"`
	Scope    string   `json:"scope,omitempty"`
	Flags    []string `json:"flags,omitempty"`
}

// ParseIPRoute parses `ip -j route`.
func ParseIPRoute(family string, b []byte) ([]Route, error) {
	var rows []Route
	if len(bytes.TrimSpace(b)) == 0 {
		return []Route{}, nil
	}
	if err := json.Unmarshal(b, &rows); err != nil {
		return nil, fmt.Errorf("parse ip -j route: %w", err)
	}
	for i := range rows {
		rows[i].Family = family
	}
	return rows, nil
}

// Socket is one entry of /proc/net/{tcp,udp}{,6}.
type Socket struct {
	Proto      string `json:"proto"`
	LocalAddr  string `json:"local_address"`
	LocalPort  int    `json:"local_port"`
	RemoteAddr string `json:"remote_address"`
	RemotePort int    `json:"remote_port"`
	State      string `json:"state"`
	UID        int    `json:"uid"`
	Inode      uint64 `json:"inode"`
	PID        int    `json:"pid,omitempty"`
	Process    string `json:"process,omitempty"`
}

var tcpStates = map[string]string{
	"01": "established", "02": "syn_sent", "03": "syn_recv", "04": "fin_wait1", "05": "fin_wait2", "06": "time_wait",
	"07": "close", "08": "close_wait", "09": "last_ack", "0A": "listen", "0B": "closing", "0C": "new_syn_recv",
}

func parseHexAddr(s string) (string, int, error) {
	host, port, ok := strings.Cut(s, ":")
	if !ok {
		return "", 0, fmt.Errorf("bad address %q", s)
	}
	p, err := strconv.ParseUint(port, 16, 16)
	if err != nil {
		return "", 0, err
	}
	raw, err := hex.DecodeString(host)
	if err != nil {
		return "", 0, err
	}
	// The kernel prints each 32-bit word in host (little-endian) order.
	for i := 0; i+4 <= len(raw); i += 4 {
		raw[i], raw[i+1], raw[i+2], raw[i+3] = raw[i+3], raw[i+2], raw[i+1], raw[i]
	}
	if len(raw) != 4 && len(raw) != 16 {
		return "", 0, errors.New("bad address length")
	}
	return net.IP(raw).String(), int(p), nil
}

// ParseProcNet parses /proc/net/tcp-style tables.
func ParseProcNet(proto string, b []byte) []Socket {
	var out []Socket
	sc := bufio.NewScanner(bytes.NewReader(b))
	first := true
	for sc.Scan() {
		if first {
			first = false
			continue
		}
		f := strings.Fields(sc.Text())
		if len(f) < 10 {
			continue
		}
		la, lp, err1 := parseHexAddr(f[1])
		ra, rp, err2 := parseHexAddr(f[2])
		if err1 != nil || err2 != nil {
			continue
		}
		s := Socket{Proto: proto, LocalAddr: la, LocalPort: lp, RemoteAddr: ra, RemotePort: rp}
		if strings.HasPrefix(proto, "udp") {
			s.State = "unconn"
			if f[3] == "01" {
				s.State = "established"
			}
		} else {
			s.State = tcpStates[strings.ToUpper(f[3])]
		}
		s.UID, _ = strconv.Atoi(f[7])
		s.Inode, _ = strconv.ParseUint(f[9], 10, 64)
		out = append(out, s)
	}
	return out
}

// WifiNetwork is one scanned access point.
type WifiNetwork struct {
	InUse    bool   `json:"in_use"`
	SSID     string `json:"ssid"`
	BSSID    string `json:"bssid"`
	Signal   int    `json:"signal"`
	Security string `json:"security"`
	Channel  int    `json:"channel"`
	Freq     string `json:"frequency"`
}

// WifiListFields are the nmcli fields used by ParseWifiList.
const WifiListFields = "IN-USE,SSID,BSSID,SIGNAL,SECURITY,CHAN,FREQ"

// ParseWifiList parses `nmcli -t -f IN-USE,SSID,BSSID,SIGNAL,SECURITY,CHAN,FREQ device wifi list`.
func ParseWifiList(b []byte) []WifiNetwork {
	out := []WifiNetwork{}
	for _, f := range terseLines(b) {
		if len(f) < 7 {
			continue
		}
		n := WifiNetwork{InUse: f[0] == "*", SSID: f[1], BSSID: f[2], Security: f[4], Freq: f[6]}
		n.Signal, _ = strconv.Atoi(f[3])
		n.Channel, _ = strconv.Atoi(f[5])
		out = append(out, n)
	}
	return out
}
