// Package linux contains low-level helpers shared by Linux adapters: safe
// external command execution and /proc,/sys access with an overridable root
// for fixtures.
package linux

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"

	"github.com/nexckycort/personal-os/internal/protocol"
)

// DefaultMaxOutput bounds captured stdout/stderr per command.
const DefaultMaxOutput = 4 << 20

// Command describes an external program invocation. Arguments are passed
// directly to execve; no shell is ever involved.
type Command struct {
	Name      string
	Args      []string
	Stdin     []byte
	Timeout   time.Duration
	MaxOutput int
	// Env entries added on top of the controlled base environment.
	Env []string
}

// Result is the captured output of a command.
type Result struct {
	Stdout   []byte
	Stderr   []byte
	ExitCode int
}

// Runner executes commands. Tests substitute a fake implementation.
type Runner interface {
	Run(ctx context.Context, c Command) (Result, error)
	LookPath(name string) (string, error)
}

// ExecRunner is the real Runner.
type ExecRunner struct{}

// baseEnvKeys are inherited from the daemon environment; everything else is
// dropped so that external input cannot influence tools through env vars.
var baseEnvKeys = []string{
	"PATH", "HOME", "USER", "LOGNAME", "LANG", "XDG_RUNTIME_DIR", "XDG_CONFIG_HOME",
	"XDG_DATA_HOME", "XDG_STATE_HOME", "XDG_CACHE_HOME", "XDG_DATA_DIRS", "XDG_CURRENT_DESKTOP",
	"XDG_SESSION_TYPE", "WAYLAND_DISPLAY", "DISPLAY", "DBUS_SESSION_BUS_ADDRESS", "XAUTHORITY",
}

// BaseEnv returns the controlled environment for child processes.
func BaseEnv() []string {
	env := []string{"LC_ALL=C"}
	for _, k := range baseEnvKeys {
		if v, ok := os.LookupEnv(k); ok {
			env = append(env, k+"="+v)
		}
	}
	return env
}

type limitedBuffer struct {
	buf   bytes.Buffer
	limit int
	trunc bool
}

func (l *limitedBuffer) Write(p []byte) (int, error) {
	room := l.limit - l.buf.Len()
	if room <= 0 {
		l.trunc = true
		return len(p), nil
	}
	if len(p) > room {
		l.buf.Write(p[:room])
		l.trunc = true
		return len(p), nil
	}
	return l.buf.Write(p)
}

// LookPath resolves an executable in PATH.
func (ExecRunner) LookPath(name string) (string, error) { return exec.LookPath(name) }

// Run executes a command with a timeout, a process group (so children are
// killed too), bounded output and a controlled environment.
func (ExecRunner) Run(ctx context.Context, c Command) (Result, error) {
	if c.Name == "" || strings.ContainsAny(c.Name, "\x00") {
		return Result{}, protocol.Errorf(protocol.CodeInvalidInput, "invalid executable name")
	}
	for _, a := range c.Args {
		if strings.ContainsRune(a, 0) {
			return Result{}, protocol.Errorf(protocol.CodeInvalidInput, "argument contains NUL byte")
		}
	}
	path, err := exec.LookPath(c.Name)
	if err != nil {
		return Result{}, protocol.ErrUnavailable(fmt.Sprintf("required tool %q is not installed", c.Name), "missing dependency").WithDetail("dependency", c.Name)
	}
	if c.Timeout <= 0 {
		c.Timeout = 10 * time.Second
	}
	if c.MaxOutput <= 0 {
		c.MaxOutput = DefaultMaxOutput
	}
	ctx, cancel := context.WithTimeout(ctx, c.Timeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, path, c.Args...)
	cmd.Env = append(BaseEnv(), c.Env...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		// Kill the whole process group.
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
	cmd.WaitDelay = 2 * time.Second
	stdout := &limitedBuffer{limit: c.MaxOutput}
	stderr := &limitedBuffer{limit: 64 << 10}
	cmd.Stdout, cmd.Stderr = stdout, stderr
	if c.Stdin != nil {
		cmd.Stdin = bytes.NewReader(c.Stdin)
	}
	err = cmd.Run()
	res := Result{Stdout: stdout.buf.Bytes(), Stderr: stderr.buf.Bytes(), ExitCode: -1}
	if cmd.ProcessState != nil {
		res.ExitCode = cmd.ProcessState.ExitCode()
	}
	if ctx.Err() == context.DeadlineExceeded {
		return res, protocol.Errorf(protocol.CodeTimeout, "%s timed out after %s", c.Name, c.Timeout)
	}
	if err != nil {
		if _, ok := errors.AsType[*exec.ExitError](err); ok {
			msg := strings.TrimSpace(string(res.Stderr))
			if len(msg) > 512 {
				msg = msg[:512]
			}
			return res, protocol.Errorf(protocol.CodeExternalFailure, "%s exited with code %d", c.Name, res.ExitCode).
				WithDetail("stderr", msg).WithDetail("exit_code", res.ExitCode)
		}
		return res, protocol.Errorf(protocol.CodeExternalFailure, "%s: %v", c.Name, err)
	}
	return res, nil
}

// Has reports whether an executable is installed.
func Has(r Runner, name string) bool {
	_, err := r.LookPath(name)
	return err == nil
}
