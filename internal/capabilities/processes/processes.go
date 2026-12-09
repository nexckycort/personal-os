// Package processes implements the "processes" capability: listing and
// inspecting processes from /proc and terminating them safely.
//
// Termination is race-free with respect to PID reuse: the daemon opens a
// pidfd, re-verifies the process start time through it, and signals the
// pidfd (pidfd_send_signal), never a bare PID.
package processes

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"os/user"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/sys/unix"

	"github.com/nexckycort/personal-os/internal/actions"
	"github.com/nexckycort/personal-os/internal/capabilities"
	"github.com/nexckycort/personal-os/internal/platform/linux"
	"github.com/nexckycort/personal-os/internal/protocol"
)

// clkTck is USER_HZ; it is 100 on every supported Linux architecture.
const clkTck = 100

// tick is one clock tick (10ms). Multiplying ticks by tick, rather than by
// time.Second before dividing, keeps time.Duration from overflowing for
// ~292 years of uptime instead of ~2.9 years.
const tick = time.Second / clkTck

// maxStartTicks is the largest tick count that fits in a time.Duration.
const maxStartTicks = uint64(math.MaxInt64 / tick)

// startTime converts a /proc start time (ticks since boot) to wall time. It
// returns the zero time when boot is unknown or ticks is out of range; the
// explicit bound guards the uint64 to int64 conversion.
func startTime(boot time.Time, ticks uint64) time.Time {
	if boot.IsZero() || ticks > maxStartTicks {
		return time.Time{}
	}
	return boot.Add(time.Duration(ticks) * tick)
}

// Stat is the parsed subset of /proc/<pid>/stat.
type Stat struct {
	PID        int
	Comm       string
	State      string
	PPID       int
	UTime      uint64
	STime      uint64
	Threads    int
	StartTicks uint64
	RSSPages   int64
}

// ParseStat parses /proc/<pid>/stat. comm may contain spaces and parentheses,
// so the last ')' delimits it.
func ParseStat(b []byte) (Stat, error) {
	s := string(b)
	open := strings.IndexByte(s, '(')
	end := strings.LastIndexByte(s, ')')
	if open < 0 || end < open {
		return Stat{}, errors.New("malformed stat")
	}
	var st Stat
	var err error
	if st.PID, err = strconv.Atoi(strings.TrimSpace(s[:open])); err != nil {
		return Stat{}, err
	}
	st.Comm = s[open+1 : end]
	f := strings.Fields(s[end+1:])
	// f[0] is field 3 (state).
	if len(f) < 22 {
		return Stat{}, errors.New("short stat")
	}
	st.State = f[0]
	st.PPID, _ = strconv.Atoi(f[1])
	st.UTime, _ = strconv.ParseUint(f[11], 10, 64)
	st.STime, _ = strconv.ParseUint(f[12], 10, 64)
	st.Threads, _ = strconv.Atoi(f[17])
	st.StartTicks, _ = strconv.ParseUint(f[19], 10, 64)
	st.RSSPages, _ = strconv.ParseInt(f[21], 10, 64)
	return st, nil
}

// Process is one process.
type Process struct {
	PID        int       `json:"pid"`
	PPID       int       `json:"ppid"`
	Name       string    `json:"name"`
	User       string    `json:"user"`
	UID        int       `json:"uid"`
	State      string    `json:"state"`
	CPUPercent float64   `json:"cpu_percent"`
	MemPercent float64   `json:"mem_percent"`
	RSSBytes   uint64    `json:"rss_bytes"`
	Threads    int       `json:"threads"`
	Command    string    `json:"command"`
	StartTime  time.Time `json:"start_time"`
	StartTicks uint64    `json:"start_ticks"`
}

// Reader reads processes from a proc root.
type Reader struct {
	FS       linux.FS
	pageSize uint64
	mu       sync.Mutex
	users    map[int]string
}

func (r *Reader) userName(uid int) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.users == nil {
		r.users = map[int]string{}
	}
	if n, ok := r.users[uid]; ok {
		return n
	}
	n := strconv.Itoa(uid)
	if u, err := user.LookupId(n); err == nil {
		n = u.Username
	}
	r.users[uid] = n
	return n
}

func (r *Reader) bootTime() time.Time {
	b, err := r.FS.ReadProc("stat")
	if err != nil {
		return time.Time{}
	}
	sc := bufio.NewScanner(bytes.NewReader(b))
	for sc.Scan() {
		if v, ok := strings.CutPrefix(sc.Text(), "btime "); ok {
			n, _ := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
			return time.Unix(n, 0).UTC()
		}
	}
	return time.Time{}
}

func (r *Reader) memTotal() uint64 {
	b, err := r.FS.ReadProc("meminfo")
	if err != nil {
		return 0
	}
	sc := bufio.NewScanner(bytes.NewReader(b))
	for sc.Scan() {
		if v, ok := strings.CutPrefix(sc.Text(), "MemTotal:"); ok {
			f := strings.Fields(v)
			if len(f) > 0 {
				n, _ := strconv.ParseUint(f[0], 10, 64)
				return n * 1024
			}
		}
	}
	return 0
}

// parseUID returns the real UID from /proc/<pid>/status.
func parseUID(b []byte) int {
	sc := bufio.NewScanner(bytes.NewReader(b))
	for sc.Scan() {
		if v, ok := strings.CutPrefix(sc.Text(), "Uid:"); ok {
			f := strings.Fields(v)
			if len(f) > 0 {
				n, _ := strconv.Atoi(f[0])
				return n
			}
		}
	}
	return -1
}

func (r *Reader) readOne(pid int, boot time.Time, memTotal uint64) (Process, Stat, error) {
	dir := strconv.Itoa(pid)
	sb, err := r.FS.ReadProc(dir + "/stat")
	if err != nil {
		return Process{}, Stat{}, err
	}
	st, err := ParseStat(sb)
	if err != nil {
		return Process{}, Stat{}, err
	}
	p := Process{PID: st.PID, PPID: st.PPID, Name: st.Comm, State: st.State, Threads: st.Threads, StartTicks: st.StartTicks, UID: -1}
	if stb, err := r.FS.ReadProc(dir + "/status"); err == nil {
		p.UID = parseUID(stb)
		p.User = r.userName(p.UID)
	}
	if cb, err := r.FS.ReadProc(dir + "/cmdline"); err == nil && len(cb) > 0 {
		p.Command = strings.TrimSpace(strings.ReplaceAll(string(bytes.TrimRight(cb, "\x00")), "\x00", " "))
	}
	if p.Command == "" {
		p.Command = "[" + st.Comm + "]"
	}
	if r.pageSize == 0 {
		r.pageSize = uint64(max(os.Getpagesize(), 0))
	}
	if st.RSSPages > 0 {
		p.RSSBytes = uint64(st.RSSPages) * r.pageSize
	}
	if memTotal > 0 {
		p.MemPercent = float64(int64(float64(p.RSSBytes)/float64(memTotal)*10000+0.5)) / 100
	}
	p.StartTime = startTime(boot, st.StartTicks)
	return p, st, nil
}

func (r *Reader) pids() []int {
	entries, err := os.ReadDir(r.FS.Proc)
	if err != nil {
		return nil
	}
	out := make([]int, 0, len(entries))
	for _, e := range entries {
		if n, err := strconv.Atoi(e.Name()); err == nil {
			out = append(out, n)
		}
	}
	return out
}

// Snapshot reads all processes and computes CPU% over window.
func (r *Reader) Snapshot(ctx context.Context, window time.Duration) ([]Process, error) {
	boot, mt := r.bootTime(), r.memTotal()
	first := map[int]uint64{}
	for _, pid := range r.pids() {
		if b, err := r.FS.ReadProc(strconv.Itoa(pid) + "/stat"); err == nil {
			if st, err := ParseStat(b); err == nil {
				first[pid] = st.UTime + st.STime
			}
		}
	}
	start := time.Now()
	if window > 0 {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(window):
		}
	}
	elapsed := time.Since(start).Seconds()
	var out []Process
	for _, pid := range r.pids() {
		p, st, err := r.readOne(pid, boot, mt)
		if err != nil {
			continue // exited
		}
		if prev, ok := first[pid]; ok && elapsed > 0 && window > 0 {
			cur := st.UTime + st.STime
			if cur >= prev {
				p.CPUPercent = float64(int64(float64(cur-prev)/clkTck/elapsed*10000+0.5)) / 100
			}
		}
		out = append(out, p)
	}
	return out, nil
}

// ListInput configures processes.list.
type ListInput struct {
	Sort     string `json:"sort,omitempty" jsonschema:"cpu (default), mem, pid, name or start"`
	Limit    int    `json:"limit,omitempty" jsonschema:"maximum processes (default 50, max 5000)"`
	Filter   string `json:"filter,omitempty" jsonschema:"case-insensitive substring of name or command"`
	User     string `json:"user,omitempty" jsonschema:"only processes of this user name"`
	SampleMS int    `json:"sample_ms,omitempty" jsonschema:"CPU sampling window in ms (0-5000, default 300)"`
}

// Validate implements actions.Validator.
func (l *ListInput) Validate() error {
	switch l.Sort {
	case "", "cpu", "mem", "pid", "name", "start":
	default:
		return errors.New("sort must be cpu, mem, pid, name or start")
	}
	if l.Limit < 0 || l.Limit > 5000 {
		return errors.New("limit must be between 0 and 5000")
	}
	if l.SampleMS < 0 || l.SampleMS > 5000 {
		return errors.New("sample_ms must be between 0 and 5000")
	}
	return nil
}

// List is the output of processes.list.
type List struct {
	Total     int       `json:"total"`
	Processes []Process `json:"processes"`
}

// Filter applies filters, sorting and limit.
func Filter(ps []Process, in ListInput) List {
	out := List{Processes: []Process{}}
	f := strings.ToLower(in.Filter)
	for _, p := range ps {
		if f != "" && !strings.Contains(strings.ToLower(p.Name), f) && !strings.Contains(strings.ToLower(p.Command), f) {
			continue
		}
		if in.User != "" && p.User != in.User {
			continue
		}
		out.Processes = append(out.Processes, p)
	}
	less := map[string]func(a, b Process) bool{
		"cpu": func(a, b Process) bool {
			return a.CPUPercent > b.CPUPercent || a.CPUPercent == b.CPUPercent && a.RSSBytes > b.RSSBytes
		},
		"mem":   func(a, b Process) bool { return a.RSSBytes > b.RSSBytes },
		"pid":   func(a, b Process) bool { return a.PID < b.PID },
		"name":  func(a, b Process) bool { return strings.ToLower(a.Name) < strings.ToLower(b.Name) },
		"start": func(a, b Process) bool { return a.StartTicks > b.StartTicks },
	}
	key := in.Sort
	if key == "" {
		key = "cpu"
	}
	sort.SliceStable(out.Processes, func(i, j int) bool { return less[key](out.Processes[i], out.Processes[j]) })
	out.Total = len(out.Processes)
	limit := in.Limit
	if limit == 0 {
		limit = 50
	}
	if len(out.Processes) > limit {
		out.Processes = out.Processes[:limit]
	}
	return out
}

// PIDInput targets one process.
type PIDInput struct {
	PID int `json:"pid" jsonschema:"process ID"`
}

// Validate implements actions.Validator.
func (p *PIDInput) Validate() error {
	if p.PID <= 0 {
		return errors.New("pid must be positive")
	}
	return nil
}

// Details is the output of processes.inspect.
type Details struct {
	Process
	Exe        string            `json:"exe,omitempty"`
	Cwd        string            `json:"cwd,omitempty"`
	OpenFiles  *int              `json:"open_files,omitempty"`
	Children   []int             `json:"children"`
	CgroupPath string            `json:"cgroup,omitempty"`
	Status     map[string]string `json:"status"`
}

// Inspect returns details of a process (exe/cwd/fds only for own-UID processes).
func (r *Reader) Inspect(pid int) (Details, error) {
	p, _, err := r.readOne(pid, r.bootTime(), r.memTotal())
	if err != nil {
		return Details{}, protocol.Errorf(protocol.CodeNotFound, "process %d not found", pid)
	}
	d := Details{Process: p, Children: []int{}, Status: map[string]string{}}
	dir := filepath.Join(r.FS.Proc, strconv.Itoa(pid))
	d.Exe, _ = os.Readlink(filepath.Join(dir, "exe"))
	d.Cwd, _ = os.Readlink(filepath.Join(dir, "cwd"))
	if fds, err := os.ReadDir(filepath.Join(dir, "fd")); err == nil {
		n := len(fds)
		d.OpenFiles = &n
	}
	if b, err := r.FS.ReadProc(strconv.Itoa(pid) + "/cgroup"); err == nil {
		line := strings.TrimSpace(string(b))
		if _, after, ok := strings.CutLast(line, "::"); ok {
			d.CgroupPath = after
		}
	}
	if b, err := r.FS.ReadProc(strconv.Itoa(pid) + "/status"); err == nil {
		keep := map[string]bool{"State": true, "VmPeak": true, "VmSize": true, "VmRSS": true, "VmSwap": true, "Threads": true, "voluntary_ctxt_switches": true, "nonvoluntary_ctxt_switches": true, "Cpus_allowed_list": true}
		sc := bufio.NewScanner(bytes.NewReader(b))
		for sc.Scan() {
			k, v, ok := strings.Cut(sc.Text(), ":")
			if ok && keep[k] {
				d.Status[k] = strings.TrimSpace(v)
			}
		}
	}
	for _, c := range r.pids() {
		if b, err := r.FS.ReadProc(strconv.Itoa(c) + "/stat"); err == nil {
			if st, err := ParseStat(b); err == nil && st.PPID == pid {
				d.Children = append(d.Children, c)
			}
		}
	}
	return d, nil
}

// TerminateInput configures processes.terminate.
type TerminateInput struct {
	PID        int    `json:"pid" jsonschema:"process ID"`
	StartTicks uint64 `json:"start_ticks,omitempty" jsonschema:"expected start time in clock ticks (from processes.list); guards against PID reuse"`
	Signal     string `json:"signal,omitempty" jsonschema:"TERM (default), INT, HUP or KILL"`
}

var signals = map[string]unix.Signal{"TERM": unix.SIGTERM, "INT": unix.SIGINT, "HUP": unix.SIGHUP, "KILL": unix.SIGKILL}

// Validate implements actions.Validator.
func (t *TerminateInput) Validate() error {
	if t.PID <= 1 {
		return errors.New("pid must be greater than 1")
	}
	if _, ok := signals[t.SignalName()]; !ok {
		return errors.New("signal must be TERM, INT, HUP or KILL")
	}
	return nil
}

// SignalName returns the normalized signal name.
func (t *TerminateInput) SignalName() string {
	s := strings.TrimPrefix(strings.ToUpper(t.Signal), "SIG")
	if s == "" {
		return "TERM"
	}
	return s
}

// TerminateResult is the output of processes.terminate.
type TerminateResult struct {
	PID    int    `json:"pid"`
	Name   string `json:"name"`
	Signal string `json:"signal"`
	Sent   bool   `json:"sent"`
}

// Terminator signals processes; tests use a fake proc root and real children.
type Terminator struct {
	R       *Reader
	SelfPID int
	UID     int
}

// Terminate validates ownership and identity, then signals via pidfd.
func (t Terminator) Terminate(in TerminateInput) (TerminateResult, error) {
	sig := in.SignalName()
	if in.PID == t.SelfPID {
		return TerminateResult{}, protocol.Errorf(protocol.CodePermissionDenied, "refusing to signal the Personal OS daemon; use `pc daemon stop`")
	}
	p, st, err := t.R.readOne(in.PID, time.Time{}, 0)
	if err != nil {
		return TerminateResult{}, protocol.Errorf(protocol.CodeNotFound, "process %d not found", in.PID)
	}
	if p.UID != t.UID {
		return TerminateResult{}, protocol.Errorf(protocol.CodePermissionDenied, "process %d belongs to uid %d; Personal OS only signals processes of its own user", in.PID, p.UID)
	}
	if in.StartTicks != 0 && in.StartTicks != st.StartTicks {
		return TerminateResult{}, protocol.Errorf(protocol.CodeConflict, "pid %d now refers to a different process (start time changed)", in.PID)
	}
	fd, err := unix.PidfdOpen(in.PID, 0)
	if err != nil {
		return TerminateResult{}, protocol.Errorf(protocol.CodeNotFound, "process %d: %v", in.PID, err)
	}
	defer unix.Close(fd)
	// Re-verify identity now that the pidfd pins the process.
	_, st2, err := t.R.readOne(in.PID, time.Time{}, 0)
	if err != nil || st2.StartTicks != st.StartTicks {
		return TerminateResult{}, protocol.Errorf(protocol.CodeConflict, "process %d changed while preparing to signal it", in.PID)
	}
	if err := unix.PidfdSendSignal(fd, signals[sig], nil, 0); err != nil {
		return TerminateResult{}, protocol.Errorf(protocol.CodeExternalFailure, "signal %s to %d: %v", sig, in.PID, err)
	}
	return TerminateResult{PID: in.PID, Name: p.Name, Signal: "SIG" + sig, Sent: true}, nil
}

// Register adds the processes capability.
func Register(reg *actions.Registry, d capabilities.Deps) {
	r := &Reader{FS: d.FS}
	reg.AddCapability(actions.Capability{
		ID: "processes", Description: "Process listing, inspection and safe termination (/proc, pidfd)",
		Check: func(context.Context) protocol.Availability {
			if _, err := d.FS.ReadProc("self/stat"); err != nil {
				return protocol.Availability{Status: protocol.Unavailable, Reason: "/proc is not readable"}
			}
			return protocol.Availability{Status: protocol.Available}
		},
	})
	base := actions.Definition{Category: "processes", Capability: "processes", Risk: protocol.RiskRead, Permissions: []string{"processes.read"}, Idempotent: true, Timeout: 15 * time.Second}

	def := base
	def.ID, def.Name, def.Description = "processes.list", "List processes", "Processes with CPU% (sampled), memory, user, state and command"
	actions.Register(reg, def, func(ctx context.Context, in ListInput, _ *actions.Exec) (List, error) {
		window := 300 * time.Millisecond
		if in.SampleMS > 0 {
			window = time.Duration(in.SampleMS) * time.Millisecond
		}
		ps, err := r.Snapshot(ctx, window)
		if err != nil {
			return List{}, err
		}
		return Filter(ps, in), nil
	})

	def = base
	def.ID, def.Name, def.Description = "processes.inspect", "Inspect process", "Details of one process: executable, cwd, open files, children, memory"
	actions.Register(reg, def, func(ctx context.Context, in PIDInput, _ *actions.Exec) (Details, error) {
		return r.Inspect(in.PID)
	})

	term := Terminator{R: r, SelfPID: os.Getpid(), UID: os.Getuid()}
	def = base
	def.ID, def.Name = "processes.terminate", "Terminate process"
	def.Description = "Send SIGTERM (default) or an explicit signal to a process of the current user, verifying its identity to avoid PID reuse"
	def.Risk, def.Permissions, def.Idempotent, def.Timeout = protocol.RiskDangerous, []string{"processes.terminate"}, false, 5*time.Second
	def.Summarize = func(raw json.RawMessage) string {
		var in TerminateInput
		if json.Unmarshal(raw, &in) != nil {
			return "terminate a process"
		}
		name := "?"
		if b, err := d.FS.ReadProc(strconv.Itoa(in.PID) + "/stat"); err == nil {
			if st, err := ParseStat(b); err == nil {
				name = st.Comm
			}
		}
		return fmt.Sprintf("send SIG%s to pid %d (%s)", in.SignalName(), in.PID, name)
	}
	actions.Register(reg, def, func(ctx context.Context, in TerminateInput, _ *actions.Exec) (TerminateResult, error) {
		return term.Terminate(in)
	})
}
