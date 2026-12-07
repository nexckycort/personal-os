package capabilities

import (
	"context"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/nexckycort/personal-os/internal/platform/linux"
)

type lookRunner struct{ have bool }

func (lookRunner) Run(context.Context, linux.Command) (linux.Result, error) {
	return linux.Result{}, nil
}
func (l lookRunner) LookPath(name string) (string, error) {
	if l.have && name == "systemd-run" {
		return "/usr/bin/systemd-run", nil
	}
	return "", exec.ErrNotFound
}

func TestSpawnCommand(t *testing.T) {
	got := ScopeSpawner{Runner: lookRunner{have: true}}.SpawnCommand("xdg open", []string{"xdg-open", "/tmp/a b"})
	line := strings.Join(got, " ")
	if !strings.HasPrefix(line, "systemd-run --user --scope --collect --quiet --unit=app-personalos-xdg_open-") ||
		!strings.HasSuffix(line, ".scope -- xdg-open /tmp/a b") {
		t.Fatalf("scope argv: %q", line)
	}
	if got := (ScopeSpawner{Runner: lookRunner{}}).SpawnCommand("x", []string{"xdg-open", "/p"}); strings.Join(got, " ") != "xdg-open /p" {
		t.Fatalf("fallback argv: %v", got)
	}
}

// Spawn runs harmless real programs without systemd-run.
func TestSpawnEarlyExitAndDetach(t *testing.T) {
	old := SpawnGrace
	SpawnGrace = 300 * time.Millisecond
	t.Cleanup(func() { SpawnGrace = old })
	sp := ScopeSpawner{Runner: lookRunner{}}
	ctx := context.Background()
	if err := sp.Spawn(ctx, "t", "true"); err != nil {
		t.Fatalf("true: %v", err)
	}
	if err := sp.Spawn(ctx, "t", "false"); err == nil {
		t.Fatal("early non-zero exit not reported")
	}
	start := time.Now()
	if err := sp.Spawn(ctx, "t", "sleep", "2"); err != nil || time.Since(start) > time.Second {
		t.Fatalf("long-running program blocked or failed: %v after %s", err, time.Since(start))
	}
	if err := sp.Spawn(ctx, "t", "pc-no-such-binary-xyz"); err == nil {
		t.Fatal("missing binary accepted")
	}
}
