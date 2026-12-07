package network

import (
	"testing"
)

func TestSplitTerse(t *testing.T) {
	got := SplitTerse(`*:YO_5G:0C\:F0\:7B\:1E\:AE\:45:47:WPA2 WPA3:120:5600 MHz`)
	if len(got) != 7 || got[2] != "0C:F0:7B:1E:AE:45" || got[1] != "YO_5G" {
		t.Fatalf("%q", got)
	}
	if g := SplitTerse(`a\\:b`); len(g) != 2 || g[0] != `a\` {
		t.Fatalf("%q", g)
	}
	ws := ParseWifiList([]byte("*:YO_5G:0C\\:F0\\:7B\\:1E\\:AE\\:45:47:WPA2 WPA3:120:5600 MHz\n :JUNIOR:2C\\:EC:100:WPA2:8:2447 MHz\n"))
	if len(ws) != 2 || !ws[0].InUse || ws[0].Signal != 47 || ws[0].Channel != 120 || ws[1].InUse {
		t.Fatalf("%+v", ws)
	}
}

func TestParseIP(t *testing.T) {
	its, err := ParseIPAddr([]byte(`[{"ifindex":1,"ifname":"lo","flags":["LOOPBACK","UP"],"mtu":65536,"operstate":"UNKNOWN","link_type":"loopback","address":"00:00:00:00:00:00","addr_info":[{"family":"inet","local":"127.0.0.1","prefixlen":8,"scope":"host"}]},
{"ifindex":3,"ifname":"wlan0","flags":["UP"],"mtu":1500,"operstate":"UP","link_type":"ether","address":"aa:bb:cc:dd:ee:ff","addr_info":[{"family":"inet","local":"192.168.40.28","prefixlen":24,"scope":"global"}]}]`))
	if err != nil || len(its) != 2 || its[0].MAC != "" || its[1].State != "up" || its[1].Addresses[0].Address != "192.168.40.28" {
		t.Fatalf("%+v %v", its, err)
	}
	rs, err := ParseIPRoute("inet", []byte(`[{"dst":"default","gateway":"192.168.40.1","dev":"wlan0","protocol":"dhcp","prefsrc":"192.168.40.28","metric":600,"flags":[]}]`))
	if err != nil || rs[0].Gateway != "192.168.40.1" || rs[0].Metric != 600 || rs[0].Family != "inet" {
		t.Fatalf("%+v %v", rs, err)
	}
	if rs, err := ParseIPRoute("inet6", nil); err != nil || len(rs) != 0 {
		t.Fatal("empty route output")
	}
}

func TestParseProcNet(t *testing.T) {
	tcp := "  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode\n" +
		"   0: 0100007F:945F 00000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 197705234 2 0 100 0 0 10 0\n" +
		"   1: 1C28A8C0:D0A2 22E2D9AC:01BB 01 00000000:00000000 00:00000000 00000000  1000        0 555 2 0 100 0 0 10 0\n"
	ss := ParseProcNet("tcp", []byte(tcp))
	if len(ss) != 2 || ss[0].LocalAddr != "127.0.0.1" || ss[0].LocalPort != 0x945F || ss[0].State != "listen" || ss[0].UID != 1000 || ss[0].Inode != 197705234 {
		t.Fatalf("%+v", ss)
	}
	if ss[1].LocalAddr != "192.168.40.28" || ss[1].RemotePort != 443 || ss[1].State != "established" {
		t.Fatalf("%+v", ss[1])
	}
	tcp6 := "h\n   0: 00000000000000000000000001000000:0277 00000000000000000000000000000000:0000 0A 0:0 0:0 0 0 0 1 0\n"
	if s6 := ParseProcNet("tcp6", []byte(tcp6)); len(s6) != 1 || s6[0].LocalAddr != "::1" || s6[0].LocalPort != 631 {
		t.Fatalf("%+v", s6)
	}
}

func TestConnectSettingsAndValidation(t *testing.T) {
	s := ConnectionSettings(ConnectInput{SSID: "Home", Password: "supersecret"})
	if s["802-11-wireless-security"]["psk"].Value().(string) != "supersecret" || string(s["802-11-wireless"]["ssid"].Value().([]byte)) != "Home" {
		t.Fatalf("%+v", s)
	}
	if _, ok := ConnectionSettings(ConnectInput{SSID: "Open"})["802-11-wireless-security"]; ok {
		t.Fatal("open network must not set security")
	}
	for _, bad := range []ConnectInput{{SSID: ""}, {SSID: "-x"}, {SSID: "a", Password: "short"}, {SSID: "123456789012345678901234567890123"}} {
		if bad.Validate() == nil {
			t.Errorf("accepted %+v", bad)
		}
	}
}
