package daemon

import (
	"personal-os/internal/actions"
	"personal-os/internal/capabilities"
	"personal-os/internal/capabilities/applications"
	"personal-os/internal/capabilities/audio"
	"personal-os/internal/capabilities/bluetooth"
	"personal-os/internal/capabilities/clipboard"
	"personal-os/internal/capabilities/containers"
	"personal-os/internal/capabilities/desktop"
	"personal-os/internal/capabilities/display"
	"personal-os/internal/capabilities/files"
	"personal-os/internal/capabilities/media"
	"personal-os/internal/capabilities/network"
	"personal-os/internal/capabilities/notifications"
	"personal-os/internal/capabilities/packages"
	"personal-os/internal/capabilities/power"
	"personal-os/internal/capabilities/processes"
	"personal-os/internal/capabilities/services"
	"personal-os/internal/capabilities/storage"
	"personal-os/internal/capabilities/system"
	"personal-os/internal/capabilities/windows"
	"personal-os/internal/telemetry"
	"personal-os/internal/workspace"
)

// registerCapabilities wires every domain capability into the registry.
// Each capability package owns its actions; add one line per package.
func registerCapabilities(r *actions.Registry, d capabilities.Deps) {
	system.Register(r, d)
	processes.Register(r, d)
	storage.Register(r, d)
	services.Register(r, d)
	packages.Register(r, d)
	power.Register(r, d)
	network.Register(r, d)
	telemetry.Register(r, d)
	audio.Register(r, d)
	media.Register(r, d)
	notifications.Register(r, d)
	clipboard.Register(r, d)
	display.Register(r, d)
	applications.Register(r, d)
	windows.Register(r, d)
	desktop.Register(r, d)
	bluetooth.Register(r, d)
	files.Register(r, d)
	containers.Register(r, d)
	workspace.Register(r, d)
}
