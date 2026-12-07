package workspace

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/nexckycort/personal-os/internal/platform/linux"
	"github.com/nexckycort/personal-os/internal/protocol"
)

// RunArgs builds the systemd-run argv for a process. exe must be absolute.
func RunArgs(ws Definition, p Process, exe string, pathEnv string) []string {
	dir := ws.RootDir()
	if p.Cwd != "" {
		dir = filepath.Join(dir, p.Cwd)
	}
	args := []string{
		"--user",
		"--unit=" + UnitName(ws.Name, p.Name),
		"--collect",
		"--quiet",
		"--expand-environment=no",
		"--description=Personal OS workspace " + ws.Name + " process " + p.Name,
		"--working-directory=" + dir,
		"--property=KillMode=control-group",
		"--property=TimeoutStopSec=10s",
		"--property=Restart=no",
		"--setenv=PC_WORKSPACE=" + ws.Name,
	}
	if pathEnv != "" {
		args = append(args, "--setenv=PATH="+pathEnv)
	}
	env := map[string]string{}
	maps.Copy(env, ws.Env)
	maps.Copy(env, p.Env)
	keys := make([]string, 0, len(env))
	for k := range env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		args = append(args, "--setenv="+k+"="+env[k])
	}
	args = append(args, "--", exe)
	return append(args, p.Args...)
}

// ResolveExecutable finds a process command using the workspace PATH (if
// set in env) or the daemon PATH. Relative names are not allowed.
func ResolveExecutable(p Process, wsEnv map[string]string) (string, string, error) {
	path := os.Getenv("PATH")
	if v, ok := p.Env["PATH"]; ok {
		path = v
	} else if v, ok := wsEnv["PATH"]; ok {
		path = v
	}
	if filepath.IsAbs(p.Command) {
		st, err := os.Stat(p.Command)
		if err != nil || st.IsDir() || st.Mode()&0o111 == 0 {
			return "", path, protocol.Errorf(protocol.CodeInvalidInput, "process %s: %s is not an executable file", p.Name, p.Command)
		}
		return p.Command, path, nil
	}
	for _, dir := range filepath.SplitList(path) {
		if dir == "" || !filepath.IsAbs(dir) {
			continue
		}
		cand := filepath.Join(dir, p.Command)
		// The command comes from a workspace definition (workspace.configure
		// permission) and runs with the user's own privileges by design.
		if st, err := os.Stat(cand); err == nil && !st.IsDir() && st.Mode()&0o111 != 0 { //nolint:gosec // G703: resolving an executable in PATH, not serving a file
			return cand, path, nil
		}
	}
	return "", path, protocol.Errorf(protocol.CodeInvalidInput, "process %s: command %q not found in PATH", p.Name, p.Command).WithDetail("path", path)
}

// UnitState is the runtime state of a transient unit.
type UnitState struct {
	Unit        string `json:"unit"`
	LoadState   string `json:"load_state"`
	ActiveState string `json:"active_state"`
	SubState    string `json:"sub_state"`
	MainPID     int    `json:"main_pid"`
	Result      string `json:"result"`
	Since       string `json:"since,omitempty"`
}

// Running reports whether the unit is active or starting.
func (u UnitState) Running() bool {
	return u.ActiveState == "active" || u.ActiveState == "activating" || u.ActiveState == "reloading"
}

// ParseShow parses `systemctl show -p ...` output for possibly many units
// (blocks separated by blank lines).
func ParseShow(out []byte, units []string) []UnitState {
	var res []UnitState
	cur := map[string]string{}
	flush := func() {
		if len(cur) == 0 {
			return
		}
		pid, _ := strconv.Atoi(cur["MainPID"])
		res = append(res, UnitState{
			LoadState: cur["LoadState"], ActiveState: cur["ActiveState"], SubState: cur["SubState"],
			MainPID: pid, Result: cur["Result"], Since: cur["ActiveEnterTimestamp"],
		})
		cur = map[string]string{}
	}
	sc := bufio.NewScanner(bytes.NewReader(out))
	for sc.Scan() {
		line := sc.Text()
		if strings.TrimSpace(line) == "" {
			flush()
			continue
		}
		k, v, _ := strings.Cut(line, "=")
		cur[k] = v
	}
	flush()
	for i := range res {
		if i < len(units) {
			res[i].Unit = units[i]
		}
	}
	return res
}

// Systemd manages transient units through a linux.Runner.
type Systemd struct {
	Runner linux.Runner
}

// Start launches a transient unit.
func (s Systemd) Start(ctx context.Context, args []string, unit string) error {
	// A failed, not yet collected unit with the same name blocks systemd-run.
	// Best effort: it fails harmlessly when no such unit exists.
	_, _ = s.Runner.Run(ctx, linux.Command{Name: "systemctl", Args: []string{"--user", "reset-failed", unit}, Timeout: 5 * time.Second})
	_, err := s.Runner.Run(ctx, linux.Command{Name: "systemd-run", Args: args, Timeout: 30 * time.Second})
	return err
}

// Stop stops a unit. Only names produced by UnitName are ever passed.
func (s Systemd) Stop(ctx context.Context, unit string) error {
	if !strings.HasPrefix(unit, "pc-ws-") {
		return protocol.Errorf(protocol.CodeInternal, "refusing to stop non-workspace unit %s", unit)
	}
	_, err := s.Runner.Run(ctx, linux.Command{Name: "systemctl", Args: []string{"--user", "stop", unit}, Timeout: 30 * time.Second})
	return err
}

// States queries units.
func (s Systemd) States(ctx context.Context, units []string) ([]UnitState, error) {
	if len(units) == 0 {
		return nil, nil
	}
	args := append([]string{"--user", "show", "-p", "LoadState,ActiveState,SubState,MainPID,Result,ActiveEnterTimestamp"}, units...)
	res, err := s.Runner.Run(ctx, linux.Command{Name: "systemctl", Args: args, Timeout: 10 * time.Second})
	if err != nil {
		return nil, err
	}
	st := ParseShow(res.Stdout, units)
	if len(st) != len(units) {
		return nil, protocol.Errorf(protocol.CodeExternalFailure, "unexpected systemctl show output")
	}
	return st, nil
}

// LogLine is one journald entry.
type LogLine struct {
	Time    time.Time `json:"time"`
	Unit    string    `json:"unit"`
	Message string    `json:"message"`
}

// Logs reads journald entries for units (newest last).
func (s Systemd) Logs(ctx context.Context, units []string, lines int, afterCursor string) ([]LogLine, string, error) {
	args := []string{"--user", "--no-pager", "-o", "json", "-n", strconv.Itoa(lines)}
	if afterCursor != "" {
		args = append(args, "--after-cursor="+afterCursor)
	}
	for _, u := range units {
		args = append(args, "-u", u)
	}
	res, err := s.Runner.Run(ctx, linux.Command{Name: "journalctl", Args: args, Timeout: 15 * time.Second, MaxOutput: 8 << 20})
	if err != nil {
		return nil, "", err
	}
	return ParseJournal(res.Stdout)
}

// ParseJournal parses `journalctl -o json` output.
func ParseJournal(b []byte) ([]LogLine, string, error) {
	out := []LogLine{}
	cursor := ""
	sc := bufio.NewScanner(bytes.NewReader(b))
	sc.Buffer(make([]byte, 64<<10), 4<<20)
	for sc.Scan() {
		var m map[string]json.RawMessage
		if json.Unmarshal(sc.Bytes(), &m) != nil {
			continue
		}
		var l LogLine
		// Journal fields are optional; a missing or non-string field yields "".
		field := func(k string) string {
			var v string
			if json.Unmarshal(m[k], &v) != nil {
				return ""
			}
			return v
		}
		ts, cur := field("__REALTIME_TIMESTAMP"), field("__CURSOR")
		// Manager messages ("Started ...") carry USER_UNIT; process output
		// carries _SYSTEMD_USER_UNIT.
		unit := field("USER_UNIT")
		if unit == "" {
			unit = field("_SYSTEMD_USER_UNIT")
		}
		if us, err := strconv.ParseInt(ts, 10, 64); err == nil {
			l.Time = time.UnixMicro(us).UTC()
		}
		l.Unit = unit
		// MESSAGE is a string, or an array of bytes for non-UTF-8 data.
		var msg string
		if json.Unmarshal(m["MESSAGE"], &msg) != nil {
			var bs []byte
			var arr []int
			if json.Unmarshal(m["MESSAGE"], &arr) == nil {
				for _, v := range arr {
					if v >= 0 && v <= 0xff {
						bs = append(bs, byte(v))
					}
				}
			}
			msg = string(bytes.ToValidUTF8(bs, []byte("�")))
		}
		l.Message = msg
		cursor = cur
		out = append(out, l)
	}
	return out, cursor, nil
}
