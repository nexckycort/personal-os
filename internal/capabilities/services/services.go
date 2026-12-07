// Package services implements the "services" capability over systemd:
// listing, status, start/stop/restart and journald logs, for user and system
// scopes. System-scope changes go through polkit (systemctl asks the session's
// polkit agent); Personal OS never uses sudo.
package services

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/nexckycort/personal-os/internal/actions"
	"github.com/nexckycort/personal-os/internal/capabilities"
	"github.com/nexckycort/personal-os/internal/platform/linux"
	"github.com/nexckycort/personal-os/internal/protocol"
)

var unitPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9@._:\\-]{0,254}$`)

// SelfUnits cannot be controlled through the services capability.
var SelfUnits = map[string]bool{"pc-daemon.service": true}

// UnitName validates and normalizes a unit name (".service" appended if no
// known suffix).
func UnitName(name string) (string, error) {
	if !unitPattern.MatchString(name) {
		return "", fmt.Errorf("invalid unit name %q", name)
	}
	for _, suf := range []string{".service", ".socket", ".timer", ".target", ".path", ".mount", ".scope", ".slice"} {
		if strings.HasSuffix(name, suf) {
			return name, nil
		}
	}
	return name + ".service", nil
}

func scopeArgs(scope string, args ...string) []string {
	if scope == "system" {
		return args
	}
	return append([]string{"--user"}, args...)
}

func validScope(s string) error {
	if s != "" && s != "user" && s != "system" {
		return errors.New(`scope must be "user" or "system"`)
	}
	return nil
}

func normScope(s string) string {
	if s == "" {
		return "user"
	}
	return s
}

// Unit is one row of `systemctl list-units`.
type Unit struct {
	Unit        string `json:"unit"`
	Load        string `json:"load"`
	Active      string `json:"active"`
	Sub         string `json:"sub"`
	Description string `json:"description"`
}

// ListInput configures services.list.
type ListInput struct {
	Scope string `json:"scope,omitempty" jsonschema:"user (default) or system"`
	State string `json:"state,omitempty" jsonschema:"filter: active, inactive, failed, running; default all loaded"`
	Type  string `json:"type,omitempty" jsonschema:"unit type (default service)"`
}

// Validate implements actions.Validator.
func (l *ListInput) Validate() error {
	if err := validScope(l.Scope); err != nil {
		return err
	}
	switch l.State {
	case "", "active", "inactive", "failed", "running", "exited", "dead":
	default:
		return errors.New("invalid state filter")
	}
	switch l.Type {
	case "", "service", "socket", "timer", "target", "path", "mount":
	default:
		return errors.New("invalid unit type")
	}
	return nil
}

// ListOutput is the output of services.list.
type ListOutput struct {
	Scope string `json:"scope"`
	Units []Unit `json:"units"`
}

// ListArgs returns the systemctl arguments for services.list.
func ListArgs(in ListInput) []string {
	t := in.Type
	if t == "" {
		t = "service"
	}
	args := []string{"list-units", "--type=" + t, "--all", "--no-pager", "-o", "json"}
	if in.State != "" {
		args = append(args, "--state="+in.State)
	}
	return scopeArgs(normScope(in.Scope), args...)
}

// ParseList parses `systemctl list-units -o json`.
func ParseList(b []byte) ([]Unit, error) {
	var us []Unit
	if err := json.Unmarshal(b, &us); err != nil {
		return nil, fmt.Errorf("parse systemctl output: %w", err)
	}
	if us == nil {
		us = []Unit{}
	}
	return us, nil
}

// NameInput targets one unit.
type NameInput struct {
	Name  string `json:"name" jsonschema:"unit name, e.g. pipewire or nginx.service"`
	Scope string `json:"scope,omitempty" jsonschema:"user (default) or system"`
}

// Validate implements actions.Validator.
func (n *NameInput) Validate() error {
	if err := validScope(n.Scope); err != nil {
		return err
	}
	_, err := UnitName(n.Name)
	return err
}

// StatusProps are queried by services.status.
var StatusProps = []string{"Id", "Description", "LoadState", "ActiveState", "SubState", "UnitFileState", "MainPID",
	"ActiveEnterTimestamp", "InactiveEnterTimestamp", "ExecMainStatus", "MemoryCurrent", "NRestarts", "FragmentPath", "Result"}

// Status is the output of services.status.
type Status struct {
	Scope       string            `json:"scope"`
	Unit        string            `json:"unit"`
	Description string            `json:"description"`
	Load        string            `json:"load"`
	Active      string            `json:"active"`
	Sub         string            `json:"sub"`
	Enabled     string            `json:"enabled"`
	MainPID     int               `json:"main_pid"`
	MemoryBytes *uint64           `json:"memory_bytes,omitempty"`
	Restarts    int               `json:"restarts"`
	Result      string            `json:"result"`
	Since       string            `json:"since,omitempty"`
	Path        string            `json:"fragment_path,omitempty"`
	Raw         map[string]string `json:"properties"`
}

// ParseShow parses `systemctl show -p ...` key=value output.
func ParseShow(scope string, b []byte) Status {
	kv := map[string]string{}
	sc := bufio.NewScanner(bytes.NewReader(b))
	for sc.Scan() {
		k, v, ok := strings.Cut(sc.Text(), "=")
		if ok {
			kv[k] = v
		}
	}
	s := Status{Scope: scope, Unit: kv["Id"], Description: kv["Description"], Load: kv["LoadState"], Active: kv["ActiveState"],
		Sub: kv["SubState"], Enabled: kv["UnitFileState"], Result: kv["Result"], Path: kv["FragmentPath"], Raw: kv}
	s.MainPID, _ = strconv.Atoi(kv["MainPID"])
	s.Restarts, _ = strconv.Atoi(kv["NRestarts"])
	if m, err := strconv.ParseUint(kv["MemoryCurrent"], 10, 64); err == nil {
		s.MemoryBytes = &m
	}
	if s.Active == "active" {
		s.Since = kv["ActiveEnterTimestamp"]
	} else {
		s.Since = kv["InactiveEnterTimestamp"]
	}
	return s
}

// ChangeResult is the output of start/stop/restart.
type ChangeResult struct {
	Scope  string `json:"scope"`
	Unit   string `json:"unit"`
	Verb   string `json:"verb"`
	Active string `json:"active"`
}

// LogsInput configures services.logs.
type LogsInput struct {
	Name     string `json:"name" jsonschema:"unit name"`
	Scope    string `json:"scope,omitempty" jsonschema:"user (default) or system"`
	Lines    int    `json:"lines,omitempty" jsonschema:"number of lines (default 100, max 2000)"`
	Priority string `json:"priority,omitempty" jsonschema:"maximum priority: emerg..debug or 0-7"`
	Since    string `json:"since,omitempty" jsonschema:"journalctl --since value, e.g. '1 hour ago' or '2026-01-01 10:00'"`
}

var sinceOK = regexp.MustCompile(`^[A-Za-z0-9 :.+-]{1,40}$`)

// Validate implements actions.Validator.
func (l *LogsInput) Validate() error {
	if err := validScope(l.Scope); err != nil {
		return err
	}
	if _, err := UnitName(l.Name); err != nil {
		return err
	}
	if l.Lines < 0 || l.Lines > 2000 {
		return errors.New("lines must be between 0 and 2000")
	}
	switch l.Priority {
	case "", "emerg", "alert", "crit", "err", "warning", "notice", "info", "debug", "0", "1", "2", "3", "4", "5", "6", "7":
	default:
		return errors.New("invalid priority")
	}
	if l.Since != "" && (!sinceOK.MatchString(l.Since) || strings.HasPrefix(l.Since, "-")) {
		return errors.New("invalid since value")
	}
	return nil
}

// LogArgs builds journalctl arguments.
func LogArgs(in LogsInput, follow bool) []string {
	unit, _ := UnitName(in.Name)
	n := in.Lines
	if n == 0 {
		n = 100
	}
	args := []string{"-u", unit, "-n", strconv.Itoa(n), "--no-pager", "-o", "json"}
	if normScope(in.Scope) == "user" {
		args = append([]string{"--user"}, args...)
	}
	if in.Priority != "" {
		args = append(args, "-p", in.Priority)
	}
	if in.Since != "" {
		args = append(args, "--since", in.Since)
	}
	if follow {
		args = append(args, "-f")
	}
	return args
}

// LogEntry is one journal record.
type LogEntry struct {
	Time     time.Time `json:"time"`
	Priority int       `json:"priority"`
	PID      int       `json:"pid,omitempty"`
	Message  string    `json:"message"`
	Unit     string    `json:"unit,omitempty"`
}

// LogsOutput is the output of services.logs.
type LogsOutput struct {
	Unit    string     `json:"unit"`
	Entries []LogEntry `json:"entries"`
}

func jstr(v json.RawMessage) string {
	var s string
	if json.Unmarshal(v, &s) == nil {
		return s
	}
	var bs []byte // journald encodes non-UTF-8 messages as byte arrays
	var arr []int
	if json.Unmarshal(v, &arr) == nil {
		for _, c := range arr {
			if c < 0 || c > 255 {
				return string(v) // not a byte array after all
			}
			bs = append(bs, byte(c))
		}
		return string(bs)
	}
	return ""
}

// ParseJournal parses `journalctl -o json` lines.
func ParseJournal(b []byte) []LogEntry {
	out := []LogEntry{}
	sc := bufio.NewScanner(bytes.NewReader(b))
	sc.Buffer(make([]byte, 256<<10), 4<<20)
	for sc.Scan() {
		var rec map[string]json.RawMessage
		if json.Unmarshal(sc.Bytes(), &rec) != nil {
			continue
		}
		e := LogEntry{Message: jstr(rec["MESSAGE"]), Unit: jstr(rec["_SYSTEMD_UNIT"])}
		if e.Unit == "" {
			e.Unit = jstr(rec["_SYSTEMD_USER_UNIT"])
		}
		if us, err := strconv.ParseInt(jstr(rec["__REALTIME_TIMESTAMP"]), 10, 64); err == nil {
			e.Time = time.UnixMicro(us).UTC()
		}
		e.Priority, _ = strconv.Atoi(jstr(rec["PRIORITY"]))
		e.PID, _ = strconv.Atoi(jstr(rec["_PID"]))
		out = append(out, e)
	}
	return out
}

// Register adds the services capability.
func Register(reg *actions.Registry, d capabilities.Deps) {
	reg.AddCapability(actions.Capability{
		ID: "services", Description: "systemd services (user and system scope) and journald logs",
		Check: capabilities.RequireTools(d.Runner, "systemctl", "journalctl"),
	})
	base := actions.Definition{Category: "services", Capability: "services", Risk: protocol.RiskRead, Permissions: []string{"services.read"},
		Idempotent: true, Timeout: 15 * time.Second, Dependencies: []string{"systemctl"}}
	run := func(ctx context.Context, args []string, timeout time.Duration) (linux.Result, error) {
		return d.Runner.Run(ctx, linux.Command{Name: "systemctl", Args: args, Timeout: timeout, MaxOutput: 8 << 20})
	}

	def := base
	def.ID, def.Name, def.Description = "services.list", "List services", "systemd units of the user or system manager"
	actions.Register(reg, def, func(ctx context.Context, in ListInput, _ *actions.Exec) (ListOutput, error) {
		res, err := run(ctx, ListArgs(in), 10*time.Second)
		if err != nil {
			return ListOutput{}, err
		}
		us, err := ParseList(res.Stdout)
		return ListOutput{Scope: normScope(in.Scope), Units: us}, err
	})

	status := func(ctx context.Context, in NameInput) (Status, error) {
		unit, _ := UnitName(in.Name)
		res, err := run(ctx, scopeArgs(normScope(in.Scope), "show", "-p", strings.Join(StatusProps, ","), "--", unit), 10*time.Second)
		if err != nil {
			return Status{}, err
		}
		s := ParseShow(normScope(in.Scope), res.Stdout)
		if s.Load == "not-found" {
			return s, protocol.Errorf(protocol.CodeNotFound, "unit %s not found in %s scope", unit, normScope(in.Scope))
		}
		return s, nil
	}
	def = base
	def.ID, def.Name, def.Description = "services.status", "Service status", "State, enablement, main PID and memory of a unit"
	actions.Register(reg, def, func(ctx context.Context, in NameInput, _ *actions.Exec) (Status, error) { return status(ctx, in) })

	for _, verb := range []string{"start", "stop", "restart"} {
		def = base
		def.ID = "services." + verb
		def.Name = strings.ToUpper(verb[:1]) + verb[1:] + " service"
		def.Description = verb + " a systemd unit. User scope runs as the current user; system scope is authorized by polkit (an authentication dialog may appear)."
		def.Risk, def.Permissions, def.Privileged, def.Timeout = protocol.RiskWrite, []string{"services.write"}, true, 90*time.Second
		def.Idempotent = verb != "restart"
		v := verb
		def.Summarize = func(raw json.RawMessage) string {
			var in NameInput
			if json.Unmarshal(raw, &in) != nil {
				return v + " a service"
			}
			return fmt.Sprintf("%s %s (%s scope)", v, in.Name, normScope(in.Scope))
		}
		actions.Register(reg, def, func(ctx context.Context, in NameInput, _ *actions.Exec) (ChangeResult, error) {
			unit, _ := UnitName(in.Name)
			if SelfUnits[unit] {
				return ChangeResult{}, protocol.Errorf(protocol.CodePermissionDenied, "%s is managed with `pc daemon %s`", unit, v)
			}
			if _, err := status(ctx, in); err != nil {
				return ChangeResult{}, err
			}
			if _, err := run(ctx, scopeArgs(normScope(in.Scope), v, "--", unit), 80*time.Second); err != nil {
				return ChangeResult{}, err
			}
			st, _ := status(ctx, in)
			return ChangeResult{Scope: normScope(in.Scope), Unit: unit, Verb: v, Active: st.Active}, nil
		})
	}

	def = base
	def.ID, def.Name, def.Description, def.Dependencies = "services.logs", "Service logs", "Recent journald entries of a unit", []string{"journalctl"}
	actions.Register(reg, def, func(ctx context.Context, in LogsInput, _ *actions.Exec) (LogsOutput, error) {
		res, err := d.Runner.Run(ctx, linux.Command{Name: "journalctl", Args: LogArgs(in, false), Timeout: 10 * time.Second, MaxOutput: 16 << 20})
		if err != nil && len(res.Stdout) == 0 {
			return LogsOutput{}, err
		}
		unit, _ := UnitName(in.Name)
		return LogsOutput{Unit: unit, Entries: ParseJournal(res.Stdout)}, nil
	})
}
