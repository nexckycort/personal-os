package applications

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/nexckycort/personal-os/internal/actions"
	"github.com/nexckycort/personal-os/internal/capabilities"
	"github.com/nexckycort/personal-os/internal/capabilities/windows"
	"github.com/nexckycort/personal-os/internal/platform/linux"
	"github.com/nexckycort/personal-os/internal/protocol"
)

// Launcher starts applications detached from the daemon.
type Launcher interface {
	Launch(ctx context.Context, e Entry) (string, error)
}

// ScopeLauncher runs `gio launch <file>` inside a transient systemd user
// scope so the application is not part of pc-daemon.service's cgroup and
// survives daemon restarts. Falls back to plain gio/gtk-launch.
type ScopeLauncher struct{ Runner linux.Runner }

var unitUnsafe = regexp.MustCompile(`[^A-Za-z0-9_.-]`)

// Command returns the argv used to launch e. Exported for tests.
func (l ScopeLauncher) Command(e Entry) (string, []string, error) {
	var b [4]byte
	rand.Read(b[:])
	unit := "app-personalos-" + unitUnsafe.ReplaceAllString(strings.TrimSuffix(e.ID, ".desktop"), "_") + "-" + hex.EncodeToString(b[:]) + ".scope"
	has := func(t string) bool { return l.Runner != nil && linux.Has(l.Runner, t) }
	switch {
	case has("systemd-run") && has("gio"):
		return "systemd-run", []string{"--user", "--scope", "--collect", "--quiet", "--unit=" + unit, "--", "gio", "launch", e.Path}, nil
	case has("gio"):
		return "gio", []string{"launch", e.Path}, nil
	case has("gtk-launch"):
		return "gtk-launch", []string{strings.TrimSuffix(e.ID, ".desktop")}, nil
	}
	return "", nil, protocol.ErrUnavailable("no application launcher found", "install glib2 (gio) or gtk3 (gtk-launch)")
}

// Launch implements Launcher. The process runs with the daemon's session
// environment and stdio on /dev/null (launched apps keep running after gio
// exits; capturing their output would block).
func (l ScopeLauncher) Launch(ctx context.Context, e Entry) (string, error) {
	name, args, err := l.Command(e)
	if err != nil {
		return "", err
	}
	path, err := exec.LookPath(name)
	if err != nil {
		return "", protocol.ErrUnavailable(name+" not found", "missing dependency")
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Run(); err != nil {
		return "", protocol.Errorf(protocol.CodeExternalFailure, "launch %s: %v", e.ID, err)
	}
	return name, nil
}

// Running is an application with live processes or windows.
type Running struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	PIDs    []int  `json:"pids"`
	Windows int    `json:"windows"`
	Source  string `json:"source" jsonschema:"compositor (windows) or proc (process scan)"`
}

// procInfo identifies a process instance (pid + start time prevent acting
// on a reused PID).
type procInfo struct {
	PID   int
	Start uint64
	Comm  string
	Exe   string
}

// ProcStart returns the start time (clock ticks since boot) of a pid.
func ProcStart(procRoot string, pid int) (uint64, error) {
	b, err := os.ReadFile(filepath.Join(procRoot, strconv.Itoa(pid), "stat"))
	if err != nil {
		return 0, err
	}
	s := string(b)
	_, after, ok := strings.CutLast(s, ")")
	if !ok {
		return 0, errors.New("bad stat")
	}
	f := strings.Fields(after)
	if len(f) < 20 {
		return 0, errors.New("bad stat")
	}
	return strconv.ParseUint(f[19], 10, 64)
}

func scanProcs(procRoot string, uid int) []procInfo {
	ents, _ := os.ReadDir(procRoot)
	var out []procInfo
	for _, e := range ents {
		pid, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		dir := filepath.Join(procRoot, e.Name())
		st, err := os.Stat(dir)
		if err != nil {
			continue
		}
		if s, ok := st.Sys().(*syscall.Stat_t); ok && int(s.Uid) != uid {
			continue
		}
		start, err := ProcStart(procRoot, pid)
		if err != nil {
			continue
		}
		comm, _ := linux.ReadTrim(filepath.Join(dir, "comm"))
		exe, _ := os.Readlink(filepath.Join(dir, "exe"))
		out = append(out, procInfo{PID: pid, Start: start, Comm: comm, Exe: filepath.Base(strings.TrimSuffix(exe, " (deleted)"))})
	}
	return out
}

// MatchProcesses maps entries to running processes by executable name.
func MatchProcesses(entries []Entry, procs []procInfo) map[string][]procInfo {
	byProg := map[string][]Entry{}
	for _, e := range entries {
		if p := e.Program(); p != "" {
			byProg[p] = append(byProg[p], e)
		}
	}
	out := map[string][]procInfo{}
	for _, p := range procs {
		names := []string{p.Exe}
		if p.Comm != p.Exe {
			names = append(names, p.Comm)
		}
		for _, n := range names {
			if es, ok := byProg[n]; ok && len(es) == 1 {
				out[es[0].ID] = append(out[es[0].ID], p)
				break
			}
		}
	}
	return out
}

// TargetInput selects an application.
type TargetInput struct {
	App string `json:"app" jsonschema:"desktop id (org.kde.konsole), name (Konsole) or unique search term"`
}

// Validate implements actions.Validator.
func (t *TargetInput) Validate() error {
	if strings.TrimSpace(t.App) == "" {
		return errors.New("app is required")
	}
	return nil
}

// CloseInput is the input of applications.close.
type CloseInput struct {
	App   string `json:"app" jsonschema:"desktop id, name or running app id"`
	Force bool   `json:"force,omitempty" jsonschema:"send SIGTERM to the app processes instead of closing its windows"`
}

// Validate implements actions.Validator.
func (c *CloseInput) Validate() error {
	if strings.TrimSpace(c.App) == "" {
		return errors.New("app is required")
	}
	return nil
}

// SearchInput is the input of applications.search.
type SearchInput struct {
	Query string `json:"query"`
	Limit int    `json:"limit,omitempty" jsonschema:"max results (default 20)"`
}

// Validate implements actions.Validator.
func (s *SearchInput) Validate() error {
	if strings.TrimSpace(s.Query) == "" {
		return errors.New("query is required")
	}
	if s.Limit < 0 || s.Limit > 500 {
		return errors.New("limit must be between 0 and 500")
	}
	return nil
}

// ListInput is the input of applications.list.
type ListInput struct {
	IncludeHidden bool `json:"include_hidden,omitempty" jsonschema:"include NoDisplay entries (helpers, handlers)"`
}

// EntryList wraps entries.
type EntryList struct {
	Applications []Entry `json:"applications"`
}

// RunningList wraps running apps.
type RunningList struct {
	Applications []Running `json:"applications"`
}

// Launched is the output of applications.launch.
type Launched struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Launcher string `json:"launcher"`
}

// Closed is the output of applications.close.
type Closed struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	WindowsClosed int    `json:"windows_closed"`
	SignalledPIDs []int  `json:"signalled_pids"`
	Method        string `json:"method" jsonschema:"windows (graceful close request) or sigterm"`
}

// Deps of the application capability (injectable for tests).
type Deps struct {
	Entries    func(ctx context.Context) []Entry
	Compositor func(ctx context.Context) windows.Compositor
	Launcher   Launcher
	ProcRoot   string
	UID        int
	Signal     func(pid int, sig syscall.Signal) error
}

func ambiguous(target string, es []Entry) error {
	c := make([]string, 0, len(es))
	for i, e := range es {
		if i == 10 {
			break
		}
		c = append(c, e.ID+" ("+e.Name+")")
	}
	return protocol.Errorf(protocol.CodeAmbiguous, "%q matches %d applications; use a desktop id", target, len(es)).WithDetail("candidates", c)
}

// Register adds the applications capability.
func Register(reg *actions.Registry, d capabilities.Deps) {
	procRoot := d.FS.Proc
	if procRoot == "" {
		procRoot = "/proc"
	}
	RegisterWith(reg, Deps{
		Entries: func(ctx context.Context) []Entry {
			var desktops []string
			if d.Env != nil {
				desktops = strings.Split(d.Env.Get(ctx).Desktop, ":")
			}
			lang := os.Getenv("LC_ALL")
			if lang == "" {
				lang = os.Getenv("LC_MESSAGES")
			}
			if lang == "" {
				lang = os.Getenv("LANG")
			}
			return Index(DataDirs(), Locales(lang), desktops, exec.LookPath)
		},
		Compositor: func(ctx context.Context) windows.Compositor {
			c, _ := windows.ForEnvironment(ctx, d)
			if c != nil && c.Available(ctx).Status != protocol.Available {
				return nil
			}
			return c
		},
		Launcher: ScopeLauncher{Runner: d.Runner},
		ProcRoot: procRoot,
		UID:      os.Getuid(),
		Signal:   syscall.Kill,
	})
}

// RunningApps computes running applications.
func (ad Deps) RunningApps(ctx context.Context, entries []Entry) ([]Running, map[string][]procInfo) {
	byID := map[string]*Running{}
	names := map[string]string{}
	for _, e := range entries {
		names[strings.TrimSuffix(e.ID, ".desktop")] = e.Name
	}
	procs := MatchProcesses(entries, scanProcs(ad.ProcRoot, ad.UID))
	if ad.Compositor != nil {
		if c := ad.Compositor(ctx); c != nil {
			if ws, err := c.List(ctx); err == nil {
				for _, w := range ws {
					id := w.DesktopFile
					if id == "" {
						id = w.App
					}
					r, ok := byID[id]
					if !ok {
						name := names[id]
						if name == "" {
							name = w.App
						}
						r = &Running{ID: id, Name: name, Source: "compositor"}
						byID[id] = r
					}
					r.Windows++
					if w.PID > 0 && !containsInt(r.PIDs, w.PID) {
						r.PIDs = append(r.PIDs, w.PID)
					}
				}
			}
		}
	}
	for full, ps := range procs {
		id := strings.TrimSuffix(full, ".desktop")
		r, ok := byID[id]
		if !ok {
			r = &Running{ID: id, Name: names[id], Source: "proc"}
			byID[id] = r
		}
		for _, p := range ps {
			if !containsInt(r.PIDs, p.PID) {
				r.PIDs = append(r.PIDs, p.PID)
			}
		}
	}
	out := make([]Running, 0, len(byID))
	for _, r := range byID {
		sort.Ints(r.PIDs)
		if r.PIDs == nil {
			r.PIDs = []int{}
		}
		out = append(out, *r)
	}
	sort.Slice(out, func(i, j int) bool { return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name) })
	return out, procs
}

func containsInt(s []int, v int) bool {
	return slices.Contains(s, v)
}

// RegisterWith registers actions with explicit dependencies.
func RegisterWith(reg *actions.Registry, ad Deps) {
	reg.AddCapability(actions.Capability{
		ID:          "applications",
		Description: "Installed applications (XDG desktop entries), launching and running apps",
		Check: func(ctx context.Context) protocol.Availability {
			if len(ad.Entries(ctx)) == 0 {
				return protocol.Availability{Status: protocol.Unavailable, Reason: "no XDG desktop entries found in XDG_DATA_DIRS"}
			}
			if ad.Compositor == nil || ad.Compositor(ctx) == nil {
				return protocol.Availability{Status: protocol.Degraded, Reason: "no window-management adapter: running apps are matched by process name and close uses SIGTERM"}
			}
			return protocol.Availability{Status: protocol.Available}
		},
	})
	read := actions.Definition{Category: "applications", Capability: "applications", Risk: protocol.RiskRead,
		Permissions: []string{"applications.read"}, Idempotent: true, Timeout: 10 * time.Second}

	def := read
	def.ID, def.Name, def.Description = "applications.list", "List applications", "Installed applications from XDG desktop entries"
	actions.Register(reg, def, func(ctx context.Context, in ListInput, _ *actions.Exec) (EntryList, error) {
		out := []Entry{}
		for _, e := range ad.Entries(ctx) {
			if e.NoDisplay && !in.IncludeHidden {
				continue
			}
			out = append(out, e)
		}
		return EntryList{Applications: out}, nil
	})

	def = read
	def.ID, def.Name, def.Description = "applications.search", "Search applications", "Search installed applications by name, id, generic name, keywords and comment"
	actions.Register(reg, def, func(ctx context.Context, in SearchInput, _ *actions.Exec) (EntryList, error) {
		res := Search(ad.Entries(ctx), in.Query)
		limit := in.Limit
		if limit == 0 {
			limit = 20
		}
		if len(res) > limit {
			res = res[:limit]
		}
		if res == nil {
			res = []Entry{}
		}
		return EntryList{Applications: res}, nil
	})

	def = read
	def.ID, def.Name, def.Description = "applications.running", "Running applications", "Applications with open windows (compositor) or matching processes"
	actions.Register(reg, def, func(ctx context.Context, _ actions.Empty, _ *actions.Exec) (RunningList, error) {
		rs, _ := ad.RunningApps(ctx, ad.Entries(ctx))
		return RunningList{Applications: rs}, nil
	})

	actions.Register(reg, actions.Definition{
		ID: "applications.launch", Name: "Launch application", Category: "applications", Capability: "applications",
		Description: "Launch an installed application in its own systemd user scope",
		Risk:        protocol.RiskWrite, Permissions: []string{"applications.launch"}, Timeout: 20 * time.Second,
		Dependencies: []string{"gio", "systemd-run"},
		Summarize: func(raw json.RawMessage) string {
			var in TargetInput
			if json.Unmarshal(raw, &in) != nil {
				return "launch an application"
			}
			return "launch " + in.App
		},
	}, func(ctx context.Context, in TargetInput, _ *actions.Exec) (Launched, error) {
		e, cands := Resolve(ad.Entries(ctx), in.App)
		if e.ID == "" {
			if len(cands) == 0 {
				return Launched{}, protocol.Errorf(protocol.CodeNotFound, "no installed application matches %q", in.App)
			}
			return Launched{}, ambiguous(in.App, cands)
		}
		l, err := ad.Launcher.Launch(ctx, e)
		if err != nil {
			return Launched{}, err
		}
		return Launched{ID: e.ID, Name: e.Name, Launcher: l}, nil
	})

	actions.Register(reg, actions.Definition{
		ID: "applications.close", Name: "Close application", Category: "applications", Capability: "applications",
		Description: "Close a running application: request its windows to close (the app may ask to save), or SIGTERM its processes with force",
		Risk:        protocol.RiskWrite, Permissions: []string{"applications.close"}, Timeout: 15 * time.Second,
		RequiresConfirmation: true,
		Summarize: func(raw json.RawMessage) string {
			var in CloseInput
			if json.Unmarshal(raw, &in) != nil {
				return "close an application"
			}
			if in.Force {
				return "terminate (SIGTERM) application " + in.App
			}
			return "close application " + in.App
		},
	}, func(ctx context.Context, in CloseInput, _ *actions.Exec) (Closed, error) {
		entries := ad.Entries(ctx)
		running, procs := ad.RunningApps(ctx, entries)
		var match []Running
		q := strings.TrimSuffix(strings.TrimSpace(in.App), ".desktop")
		for _, r := range running {
			if strings.EqualFold(r.ID, q) || strings.EqualFold(r.Name, q) || strings.EqualFold(lastSeg(r.ID), q) {
				match = append(match, r)
			}
		}
		if len(match) == 0 {
			return Closed{}, protocol.Errorf(protocol.CodeNotFound, "no running application matches %q", in.App)
		}
		if len(match) > 1 {
			c := make([]string, 0, len(match))
			for _, m := range match {
				c = append(c, m.ID+" ("+m.Name+")")
			}
			return Closed{}, protocol.Errorf(protocol.CodeAmbiguous, "%q matches %d running applications", in.App, len(match)).WithDetail("candidates", c)
		}
		r := match[0]
		out := Closed{ID: r.ID, Name: r.Name, SignalledPIDs: []int{}}
		var comp windows.Compositor
		if ad.Compositor != nil {
			comp = ad.Compositor(ctx)
		}
		if !in.Force && comp != nil && r.Windows > 0 {
			ws, err := comp.List(ctx)
			if err != nil {
				return out, err
			}
			for _, w := range ws {
				id := w.DesktopFile
				if id == "" {
					id = w.App
				}
				if id == r.ID {
					if err := comp.Do(ctx, w.ID, "close", 0); err != nil {
						return out, err
					}
					out.WindowsClosed++
				}
			}
			out.Method = "windows"
			return out, nil
		}
		// SIGTERM, re-verifying each process identity (start time) first.
		starts := map[int]uint64{}
		for _, p := range procs[r.ID+".desktop"] {
			starts[p.PID] = p.Start
		}
		for _, pid := range r.PIDs {
			want, ok := starts[pid]
			if !ok {
				if s, err := ProcStart(ad.ProcRoot, pid); err == nil {
					want = s
				} else {
					continue
				}
			}
			if cur, err := ProcStart(ad.ProcRoot, pid); err != nil || cur != want {
				continue // exited or PID reused
			}
			if err := ad.Signal(pid, syscall.SIGTERM); err == nil {
				out.SignalledPIDs = append(out.SignalledPIDs, pid)
			}
		}
		if len(out.SignalledPIDs) == 0 {
			return out, protocol.Errorf(protocol.CodeConflict, "application %s has no processes left to signal", r.ID)
		}
		out.Method = "sigterm"
		return out, nil
	})
}

func lastSeg(id string) string {
	if _, after, ok := strings.CutLast(id, "."); ok {
		return after
	}
	return id
}
