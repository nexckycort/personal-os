// Package workspace implements reproducible development environments
// ("workspaces", not compositor workspaces): a root directory plus
// processes, containers, URLs and applications started together.
//
// Processes run as systemd transient user units named
// pc-ws-<workspace>-<process>.service, created with `systemd-run --user`.
// That gives each process its own cgroup (children are tracked and killed
// together), journald logging, and state that survives daemon restarts. The
// daemon only ever stops units whose names it derives from stored workspace
// definitions, so it never terminates external processes.
//
// Commands are executed directly (argv), never through a shell. Creating or
// modifying a workspace is equivalent to running code as the user and needs
// the separate workspace.configure permission.
package workspace

import (
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/nexckycort/personal-os/internal/config"
)

// Definition is the declarative workspace format (JSON or TOML).
type Definition struct {
	Name         string            `json:"name" toml:"name" jsonschema:"workspace name: lowercase letters, digits and dashes"`
	Description  string            `json:"description,omitempty" toml:"description"`
	Root         string            `json:"root" toml:"root" jsonschema:"project root directory (absolute or ~/...)"`
	Repositories []string          `json:"repositories,omitempty" toml:"repositories" jsonschema:"informational list of repository paths or URLs"`
	Env          map[string]string `json:"env,omitempty" toml:"env" jsonschema:"environment variables for every process"`
	Processes    []Process         `json:"processes,omitempty" toml:"processes"`
	Containers   []string          `json:"containers,omitempty" toml:"containers" jsonschema:"existing Docker/Podman containers started with the workspace"`
	URLs         []string          `json:"urls,omitempty" toml:"urls"`
	Applications []Application     `json:"applications,omitempty" toml:"applications"`
}

// Process is a long-running command of a workspace.
type Process struct {
	Name      string            `json:"name" toml:"name"`
	Command   string            `json:"command" toml:"command" jsonschema:"executable name or absolute path (no shell)"`
	Args      []string          `json:"args,omitempty" toml:"args" jsonschema:"arguments passed verbatim, never shell-expanded"`
	Cwd       string            `json:"cwd,omitempty" toml:"cwd" jsonschema:"working directory, relative to root"`
	Env       map[string]string `json:"env,omitempty" toml:"env"`
	Port      int               `json:"port,omitempty" toml:"port" jsonschema:"TCP port the process listens on (conflict detection)"`
	Health    *HealthCheck      `json:"health,omitempty" toml:"health"`
	DependsOn []string          `json:"depends_on,omitempty" toml:"depends_on"`
}

// HealthCheck verifies a process is ready.
type HealthCheck struct {
	Type    string `json:"type" toml:"type" jsonschema:"http or tcp"`
	URL     string `json:"url,omitempty" toml:"url" jsonschema:"for http: URL on localhost"`
	Port    int    `json:"port,omitempty" toml:"port" jsonschema:"for tcp: port on localhost (defaults to the process port)"`
	Timeout string `json:"timeout,omitempty" toml:"timeout" jsonschema:"how long to wait for readiness, e.g. 30s (default 30s)"`
}

// Application is opened when the workspace starts with open=true.
type Application struct {
	ID  string `json:"id" toml:"id" jsonschema:"application id (informational, e.g. firefox)"`
	URL string `json:"url,omitempty" toml:"url" jsonschema:"URL opened with the desktop default handler"`
}

var (
	nameRe   = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,31}$`)
	envKeyRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
)

// RootDir returns the expanded root.
func (d Definition) RootDir() string { return filepath.Clean(config.ExpandHome(d.Root)) }

// Validate checks a definition.
func (d *Definition) Validate() error {
	if !nameRe.MatchString(d.Name) {
		return fmt.Errorf("name %q must match %s", d.Name, nameRe)
	}
	if d.Root == "" || !filepath.IsAbs(d.RootDir()) {
		return errors.New("root must be an absolute path or start with ~/")
	}
	if err := validEnv(d.Env); err != nil {
		return err
	}
	if len(d.Processes) > 32 {
		return errors.New("at most 32 processes")
	}
	seen := map[string]bool{}
	ports := map[int]string{}
	for _, p := range d.Processes {
		if !nameRe.MatchString(p.Name) {
			return fmt.Errorf("process name %q must match %s", p.Name, nameRe)
		}
		if seen[p.Name] {
			return fmt.Errorf("duplicate process %q", p.Name)
		}
		seen[p.Name] = true
		if p.Command == "" || strings.ContainsAny(p.Command, "\x00\n") {
			return fmt.Errorf("process %s: invalid command", p.Name)
		}
		if strings.Contains(p.Command, "/") && !filepath.IsAbs(p.Command) {
			return fmt.Errorf("process %s: command must be a name in PATH or an absolute path", p.Name)
		}
		for _, a := range p.Args {
			if strings.ContainsRune(a, 0) {
				return fmt.Errorf("process %s: argument contains NUL", p.Name)
			}
		}
		if p.Cwd != "" && (filepath.IsAbs(p.Cwd) || strings.HasPrefix(filepath.Clean(p.Cwd), "..")) {
			return fmt.Errorf("process %s: cwd must be relative to root and stay inside it", p.Name)
		}
		if err := validEnv(p.Env); err != nil {
			return fmt.Errorf("process %s: %w", p.Name, err)
		}
		if p.Port < 0 || p.Port > 65535 {
			return fmt.Errorf("process %s: invalid port", p.Name)
		}
		if p.Port > 0 {
			if other, dup := ports[p.Port]; dup {
				return fmt.Errorf("processes %s and %s both use port %d", other, p.Name, p.Port)
			}
			ports[p.Port] = p.Name
		}
		if h := p.Health; h != nil {
			switch h.Type {
			case "http":
				u, err := url.Parse(h.URL)
				if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
					return fmt.Errorf("process %s: health url must be http(s)", p.Name)
				}
				if host := u.Hostname(); host != "localhost" && host != "127.0.0.1" && host != "::1" {
					return fmt.Errorf("process %s: health checks may only target localhost", p.Name)
				}
			case "tcp":
				if h.Port == 0 && p.Port == 0 {
					return fmt.Errorf("process %s: tcp health check needs a port", p.Name)
				}
			default:
				return fmt.Errorf("process %s: health type must be http or tcp", p.Name)
			}
			if h.Timeout != "" {
				if dur, err := time.ParseDuration(h.Timeout); err != nil || dur <= 0 || dur > 10*time.Minute {
					return fmt.Errorf("process %s: health timeout must be a duration up to 10m", p.Name)
				}
			}
		}
	}
	for _, p := range d.Processes {
		for _, dep := range p.DependsOn {
			if !seen[dep] {
				return fmt.Errorf("process %s depends on unknown process %q", p.Name, dep)
			}
		}
	}
	if _, err := d.Order(); err != nil {
		return err
	}
	for _, c := range d.Containers {
		if c == "" || len(c) > 128 || strings.ContainsAny(c, "/ \x00") {
			return fmt.Errorf("invalid container name %q", c)
		}
	}
	for _, a := range d.Applications {
		if a.URL != "" {
			u, err := url.Parse(a.URL)
			if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
				return fmt.Errorf("application %s: url must be http(s)", a.ID)
			}
		}
	}
	for _, s := range d.URLs {
		u, err := url.Parse(s)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
			return fmt.Errorf("url %q must be http(s)", s)
		}
	}
	return nil
}

func validEnv(env map[string]string) error {
	for k, v := range env {
		if !envKeyRe.MatchString(k) {
			return fmt.Errorf("invalid environment variable name %q", k)
		}
		if strings.ContainsAny(v, "\x00\n") {
			return fmt.Errorf("environment variable %s contains NUL or newline", k)
		}
	}
	return nil
}

// Order returns processes in dependency order (Kahn's algorithm, ties by
// declaration order). It fails on cycles.
func (d Definition) Order() ([]Process, error) {
	idx := map[string]int{}
	for i, p := range d.Processes {
		idx[p.Name] = i
	}
	indeg := make([]int, len(d.Processes))
	children := make([][]int, len(d.Processes))
	for i, p := range d.Processes {
		for _, dep := range p.DependsOn {
			j, ok := idx[dep]
			if !ok {
				continue
			}
			indeg[i]++
			children[j] = append(children[j], i)
		}
	}
	var ready []int
	for i := range d.Processes {
		if indeg[i] == 0 {
			ready = append(ready, i)
		}
	}
	var out []Process
	for len(ready) > 0 {
		sort.Ints(ready)
		i := ready[0]
		ready = ready[1:]
		out = append(out, d.Processes[i])
		for _, c := range children[i] {
			indeg[c]--
			if indeg[c] == 0 {
				ready = append(ready, c)
			}
		}
	}
	if len(out) != len(d.Processes) {
		var cyc []string
		for i, n := range indeg {
			if n > 0 {
				cyc = append(cyc, d.Processes[i].Name)
			}
		}
		return nil, fmt.Errorf("dependency cycle between processes: %s", strings.Join(cyc, ", "))
	}
	return out, nil
}

// UnitName returns the transient unit name of a process.
func UnitName(ws, proc string) string { return "pc-ws-" + ws + "-" + proc + ".service" }
