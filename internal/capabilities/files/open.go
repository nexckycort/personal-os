package files

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/nexckycort/personal-os/internal/actions"
	"github.com/nexckycort/personal-os/internal/capabilities"
	"github.com/nexckycort/personal-os/internal/protocol"
)

// Opened is the output of files.open.
type Opened struct {
	Path string `json:"path"`
	Type string `json:"type" jsonschema:"file or dir"`
}

// launchSuffixes open as programs rather than documents.
var launchSuffixes = []string{".desktop", ".appimage", ".flatpakref", ".flatpakrepo"}

// checkOpenable refuses entries whose default handler would run code
// instead of showing it: executables, launchers, symlinks (their target may
// be outside the allowed roots) and special files.
func checkOpenable(e Entry) error {
	switch e.Type {
	case "dir":
		return nil
	case "symlink":
		return errDenied("%s is a symlink; open its target (%s) instead", e.Path, e.SymlinkTarget)
	case "file":
	default:
		return errDenied("%s is not a regular file or directory", e.Path)
	}
	lower := strings.ToLower(e.Name)
	for _, s := range launchSuffixes {
		if strings.HasSuffix(lower, s) {
			return errDenied("%s is a launcher (%s); use applications.launch", e.Path, s)
		}
	}
	// Mode is os.FileMode.String() of the permission bits, e.g. "-rwxr-xr-x".
	if strings.Contains(e.Mode, "x") {
		return errDenied("%s is executable; pc does not run files by opening them", e.Path)
	}
	return nil
}

func registerOpen(reg *actions.Registry, sb *Sandbox, sp capabilities.Spawner) {
	def := actions.Definition{
		ID: "files.open", Name: "Open file", Category: "files", Capability: "files",
		Description: "Open a file or folder inside the allowed roots with its default application (folders open in the file manager). Executables and launchers are refused.",
		Risk:        protocol.RiskWrite, Permissions: []string{"files.read", "applications.launch"},
		Timeout: 15 * time.Second, Dependencies: []string{"xdg-open", "systemd-run"},
		Summarize: func(raw json.RawMessage) string {
			var in PathInput
			if json.Unmarshal(raw, &in) != nil {
				return "open a file"
			}
			return "open " + in.Path
		},
	}
	actions.Register(reg, def, func(ctx context.Context, in PathInput, _ *actions.Exec) (Opened, error) {
		e, err := sb.Stat(in.Path)
		if err != nil {
			return Opened{}, err
		}
		if err := checkOpenable(e); err != nil {
			return Opened{}, err
		}
		if err := sp.Spawn(ctx, "xdg-open", "xdg-open", e.Path); err != nil {
			return Opened{}, protocol.AsError(fmt.Errorf("open %s: %w", e.Path, err))
		}
		return Opened{Path: e.Path, Type: e.Type}, nil
	})
}
