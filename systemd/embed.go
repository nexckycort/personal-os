// Package systemd embeds the systemd user units installed by `pc install`.
package systemd

import _ "embed"

//go:embed pc-daemon.service
var DaemonUnit []byte

//go:embed pc-dashboard.service
var DashboardUnit []byte

// Units maps unit file names to their contents.
func Units() map[string][]byte {
	return map[string][]byte{
		"pc-daemon.service":    DaemonUnit,
		"pc-dashboard.service": DashboardUnit,
	}
}
