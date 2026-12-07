//go:build integration

// Package integration exercises the real `pc` binary end to end: daemon
// lifecycle on a temporary socket and XDG directories, CLI exit codes and
// API limits. Run with `make test-integration`.
package integration

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/nexckycort/personal-os/internal/protocol"
	"github.com/nexckycort/personal-os/internal/transport"
)

var pcBin string

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "pc-it-")
	if err != nil {
		panic(err)
	}
	pcBin = filepath.Join(dir, "pc")
	build := exec.Command("go", "build", "-o", pcBin, "github.com/nexckycort/personal-os/cmd/pc")
	build.Stdout, build.Stderr = os.Stdout, os.Stderr
	if err := build.Run(); err != nil {
		panic("build pc: " + err.Error())
	}
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

type env struct {
	t      *testing.T
	dir    string
	socket string
	vars   []string
}

func newEnv(t *testing.T) *env {
	t.Helper()
	// Short base dir: Unix socket paths are limited to 107 bytes.
	dir, err := os.MkdirTemp("/tmp", "pcit")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	e := &env{t: t, dir: dir, socket: filepath.Join(dir, "d.sock")}
	e.vars = append(os.Environ(),
		"XDG_CONFIG_HOME="+filepath.Join(dir, "cfg"),
		"XDG_DATA_HOME="+filepath.Join(dir, "data"),
		"XDG_STATE_HOME="+filepath.Join(dir, "state"),
		"XDG_CACHE_HOME="+filepath.Join(dir, "cache"),
		"XDG_RUNTIME_DIR="+filepath.Join(dir, "run"),
	)
	return e
}

func (e *env) startDaemon() *exec.Cmd {
	e.t.Helper()
	cmd := exec.Command(pcBin, "daemon", "serve", "--socket", e.socket)
	cmd.Env = e.vars
	var logs bytes.Buffer
	cmd.Stderr = &logs
	if err := cmd.Start(); err != nil {
		e.t.Fatal(err)
	}
	e.t.Cleanup(func() {
		if cmd.ProcessState == nil {
			cmd.Process.Signal(syscall.SIGTERM)
			cmd.Wait()
		}
	})
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if _, code := e.pc("health"); code == 0 {
			return cmd
		}
		time.Sleep(50 * time.Millisecond)
	}
	e.t.Fatalf("daemon did not become healthy; logs:\n%s", logs.String())
	return nil
}

// pc runs the CLI and returns stdout+stderr and the exit code.
func (e *env) pc(args ...string) (string, int) {
	cmd := exec.Command(pcBin, append([]string{"--socket", e.socket}, args...)...)
	cmd.Env = e.vars
	out, err := cmd.CombinedOutput()
	if ee, ok := errors.AsType[*exec.ExitError](err); ok {
		return string(out), ee.ExitCode()
	}
	if err != nil {
		e.t.Fatalf("run pc: %v", err)
	}
	return string(out), 0
}

func (e *env) stdout(args ...string) ([]byte, int) {
	cmd := exec.Command(pcBin, append([]string{"--socket", e.socket}, args...)...)
	cmd.Env = e.vars
	out, err := cmd.Output()
	if ee, ok := errors.AsType[*exec.ExitError](err); ok {
		return out, ee.ExitCode()
	}
	return out, 0
}

func (e *env) http() *http.Client {
	return &http.Client{Transport: &http.Transport{DialContext: transport.Dialer(e.socket)}, Timeout: 10 * time.Second}
}

func TestStatusAndCapabilitiesJSON(t *testing.T) {
	e := newEnv(t)
	e.startDaemon()

	out, code := e.stdout("status", "--json")
	if code != 0 {
		t.Fatalf("status exit %d: %s", code, out)
	}
	var st struct {
		Daemon protocol.Health `json:"daemon"`
		System struct {
			Hostname string `json:"hostname"`
			Kernel   string `json:"kernel"`
			Memory   struct {
				Total uint64 `json:"total_bytes"`
			} `json:"memory"`
		} `json:"system"`
	}
	if err := json.Unmarshal(out, &st); err != nil {
		t.Fatalf("status --json is not JSON: %v\n%s", err, out)
	}
	if st.Daemon.Status != "ok" || st.Daemon.Protocol != protocol.Version || st.System.Kernel == "" || st.System.Memory.Total == 0 {
		t.Fatalf("unexpected status: %+v", st)
	}

	out, code = e.stdout("capabilities", "--json")
	if code != 0 {
		t.Fatalf("capabilities exit %d", code)
	}
	var caps protocol.Capabilities
	if err := json.Unmarshal(out, &caps); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, c := range caps.Capabilities {
		if c.ID == "system" && c.Availability.Status == protocol.Available {
			found = true
		}
	}
	if !found || caps.Environment["kernel"] == nil {
		t.Fatalf("system capability missing: %s", out)
	}
}

func TestExitCodes(t *testing.T) {
	e := newEnv(t)
	e.startDaemon()
	cases := []struct {
		name string
		args []string
		code int
	}{
		{"unknown action", []string{"action", "run", "nope.missing"}, 7},
		{"invalid input", []string{"action", "run", "system.memory", "--input", `{"x":1}`}, 8},
		{"dry-run unsupported", []string{"--dry-run", "action", "run", "system.memory"}, 8},
		{"bad usage", []string{"action", "run"}, 2},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			out, code := e.pc(c.args...)
			if code != c.code {
				t.Fatalf("exit %d, want %d: %s", code, c.code, out)
			}
		})
	}
	// JSON errors go to stdout with a stable shape.
	out, code := e.stdout("--json", "action", "run", "nope.missing")
	if code != 7 || !strings.Contains(string(out), `"ACTION_NOT_FOUND"`) {
		t.Fatalf("json error: %d %s", code, out)
	}
}

func TestDaemonUnavailable(t *testing.T) {
	e := newEnv(t)
	out, code := e.pc("status")
	if code != 3 {
		t.Fatalf("exit %d, want 3: %s", code, out)
	}
	if !strings.Contains(out, "pc daemon start") {
		t.Fatalf("missing guidance: %s", out)
	}
}

func TestLifecycle(t *testing.T) {
	e := newEnv(t)
	d := e.startDaemon()

	// A second daemon on the same socket is refused.
	second := exec.Command(pcBin, "daemon", "serve", "--socket", e.socket)
	second.Env = e.vars
	out, err := second.CombinedOutput()
	if err == nil || !strings.Contains(string(out), "already listening") {
		t.Fatalf("second daemon should be refused: %v %s", err, out)
	}

	// Graceful shutdown removes the socket.
	d.Process.Signal(syscall.SIGTERM)
	waitExit(t, d)
	if _, err := os.Stat(e.socket); !os.IsNotExist(err) {
		t.Fatalf("socket not removed after SIGTERM: %v", err)
	}

	// Crash leaves a stale socket; the next daemon detects and replaces it.
	d = e.startDaemon()
	d.Process.Kill()
	waitExit(t, d)
	if _, err := os.Stat(e.socket); err != nil {
		t.Fatalf("expected stale socket after SIGKILL: %v", err)
	}
	e.startDaemon()
	if out, code := e.pc("health"); code != 0 {
		t.Fatalf("restart after stale socket failed: %s", out)
	}
}

func waitExit(t *testing.T, c *exec.Cmd) {
	t.Helper()
	done := make(chan struct{})
	go func() { c.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(15 * time.Second):
		t.Fatal("daemon did not exit")
	}
}

func TestAPILimits(t *testing.T) {
	e := newEnv(t)
	e.startDaemon()
	hc := e.http()
	ctx := context.Background()

	big := bytes.Repeat([]byte("a"), protocol.MaxRequestBytes+10)
	body := []byte(`{"input":{"pad":"` + string(big) + `"}}`)
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, "http://pc/v1/actions/system.memory/execute", bytes.NewReader(body))
	resp, err := hc.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var eb protocol.ErrorBody
	json.NewDecoder(resp.Body).Decode(&eb)
	resp.Body.Close()
	if resp.StatusCode != http.StatusRequestEntityTooLarge || eb.Error == nil || eb.Error.Code != protocol.CodeTooLarge {
		t.Fatalf("oversized: HTTP %d %+v", resp.StatusCode, eb.Error)
	}

	req, _ = http.NewRequestWithContext(ctx, http.MethodGet, "http://pc/v1/info", nil)
	req.Header.Set(protocol.HeaderProtocol, "999")
	resp, err = hc.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	eb = protocol.ErrorBody{}
	json.NewDecoder(resp.Body).Decode(&eb)
	resp.Body.Close()
	if eb.Error == nil || eb.Error.Code != protocol.CodeProtocolMismatch {
		t.Fatalf("protocol mismatch: HTTP %d %+v", resp.StatusCode, eb.Error)
	}

	// Socket must be private.
	st, err := os.Stat(e.socket)
	if err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("socket perms: %v %v", st.Mode(), err)
	}
}
