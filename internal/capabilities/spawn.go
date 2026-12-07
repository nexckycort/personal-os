package capabilities

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os/exec"
	"regexp"
	"syscall"
	"time"

	"github.com/nexckycort/personal-os/internal/platform/linux"
	"github.com/nexckycort/personal-os/internal/protocol"
)

// Spawner starts a desktop program (an opener such as xdg-open, or a GUI
// such as systemsettings) detached from the daemon.
type Spawner interface {
	Spawn(ctx context.Context, name string, argv ...string) error
}

// ScopeSpawner runs argv inside a transient systemd user scope, so the
// program leaves pc-daemon.service's cgroup and survives daemon restarts,
// in its own session with stdio on /dev/null. It falls back to running argv
// directly when systemd-run is missing.
//
// It waits SpawnGrace for an early exit: a non-zero status within that time
// (no handler, bad module) is an error; a program still running afterwards
// is left alone and reaped in the background.
type ScopeSpawner struct{ Runner linux.Runner }

// SpawnGrace is how long Spawn waits for an early failure.
var SpawnGrace = 3 * time.Second

var unitUnsafe = regexp.MustCompile(`[^A-Za-z0-9_.-]`)

// SpawnCommand returns the argv Spawn runs. name labels the scope unit.
func (s ScopeSpawner) SpawnCommand(name string, argv []string) []string {
	if s.Runner == nil || !linux.Has(s.Runner, "systemd-run") {
		return argv
	}
	var b [4]byte
	_, _ = rand.Read(b[:])
	unit := "app-personalos-" + unitUnsafe.ReplaceAllString(name, "_") + "-" + hex.EncodeToString(b[:]) + ".scope"
	return append([]string{"systemd-run", "--user", "--scope", "--collect", "--quiet", "--unit=" + unit, "--"}, argv...)
}

// Spawn implements Spawner.
func (s ScopeSpawner) Spawn(ctx context.Context, name string, argv ...string) error {
	if len(argv) == 0 {
		return errors.New("spawn: empty command")
	}
	full := s.SpawnCommand(name, argv)
	path, err := exec.LookPath(full[0])
	if err != nil {
		return protocol.ErrUnavailable(full[0]+" not found", "missing dependency")
	}
	// Not CommandContext: the program must outlive this request.
	cmd := exec.Command(path, full[1:]...) //nolint:noctx // detached GUI program; lifetime is not tied to the request
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return protocol.Errorf(protocol.CodeExternalFailure, "start %s: %v", argv[0], err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		if err != nil {
			return protocol.Errorf(protocol.CodeExternalFailure, "%s: %v", argv[0], err)
		}
		return nil
	case <-time.After(SpawnGrace):
		return nil // still running: a GUI that stays in the foreground
	case <-ctx.Done():
		return nil // the request ended; the program keeps running
	}
}

// FakeSpawner records spawned commands (tests).
type FakeSpawner struct {
	Calls [][]string
	Err   error
}

// Spawn implements Spawner.
func (f *FakeSpawner) Spawn(_ context.Context, name string, argv ...string) error {
	f.Calls = append(f.Calls, append([]string{name}, argv...))
	if f.Err != nil {
		return fmt.Errorf("fake: %w", f.Err)
	}
	return nil
}
