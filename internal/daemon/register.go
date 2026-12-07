package daemon

import (
	"github.com/nexckycort/personal-os/internal/actions"
	"github.com/nexckycort/personal-os/internal/capabilities"
	"github.com/nexckycort/personal-os/internal/capabilities/applications"
	"github.com/nexckycort/personal-os/internal/capabilities/audio"
	"github.com/nexckycort/personal-os/internal/capabilities/bluetooth"
	"github.com/nexckycort/personal-os/internal/capabilities/clipboard"
	"github.com/nexckycort/personal-os/internal/capabilities/containers"
	"github.com/nexckycort/personal-os/internal/capabilities/desktop"
	"github.com/nexckycort/personal-os/internal/capabilities/display"
	"github.com/nexckycort/personal-os/internal/capabilities/files"
	"github.com/nexckycort/personal-os/internal/capabilities/media"
	"github.com/nexckycort/personal-os/internal/capabilities/network"
	"github.com/nexckycort/personal-os/internal/capabilities/notifications"
	"github.com/nexckycort/personal-os/internal/capabilities/packages"
	"github.com/nexckycort/personal-os/internal/capabilities/power"
	"github.com/nexckycort/personal-os/internal/capabilities/processes"
	"github.com/nexckycort/personal-os/internal/capabilities/services"
	"github.com/nexckycort/personal-os/internal/capabilities/settings"
	"github.com/nexckycort/personal-os/internal/capabilities/storage"
	"github.com/nexckycort/personal-os/internal/capabilities/system"
	"github.com/nexckycort/personal-os/internal/capabilities/windows"
	"github.com/nexckycort/personal-os/internal/telemetry"
	"github.com/nexckycort/personal-os/internal/workspace"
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
	settings.Register(r, d)
	containers.Register(r, d)
	workspace.Register(r, d)
}
