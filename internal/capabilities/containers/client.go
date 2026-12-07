// Package containers implements the "containers" capability on top of the
// Docker Engine API (also served by Podman's compatibility socket), spoken
// directly over the Unix socket with net/http — no Docker SDK.
//
// Security note: access to the Docker socket is equivalent to root on most
// systems. Personal OS never changes group membership or socket permissions;
// if the user cannot access the socket the capability reports
// "permission_required". Write actions require containers.write, which MCP
// clients do not hold by default.
package containers

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/nexckycort/personal-os/internal/protocol"
)

// Client talks to one engine socket.
type Client struct {
	Socket string
	Engine string // "docker" or "podman"
	hc     *http.Client
}

// NewClient returns a client for socket.
func NewClient(socket, engine string) *Client {
	tr := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", socket)
		},
		MaxIdleConns: 4, IdleConnTimeout: 30 * time.Second,
	}
	return &Client{Socket: socket, Engine: engine, hc: &http.Client{Transport: tr}}
}

// Candidate is a discovered engine socket.
type Candidate struct{ Socket, Engine string }

// Candidates lists sockets to probe, in priority order.
func Candidates() []Candidate {
	var out []Candidate
	if h := os.Getenv("DOCKER_HOST"); strings.HasPrefix(h, "unix://") {
		out = append(out, Candidate{strings.TrimPrefix(h, "unix://"), "docker"})
	}
	out = append(out, Candidate{"/var/run/docker.sock", "docker"}, Candidate{"/run/docker.sock", "docker"})
	if rt := os.Getenv("XDG_RUNTIME_DIR"); rt != "" {
		out = append(out, Candidate{filepath.Join(rt, "docker.sock"), "docker"}, Candidate{filepath.Join(rt, "podman", "podman.sock"), "podman"})
	}
	return out
}

// Detect returns the first existing socket.
func Detect(cands []Candidate) (Candidate, bool) {
	for _, c := range cands {
		if st, err := os.Stat(c.Socket); err == nil && st.Mode()&os.ModeSocket != 0 {
			return c, true
		}
	}
	return Candidate{}, false
}

const maxBody = 16 << 20

func (c *Client) do(ctx context.Context, method, path string, q url.Values, out any) (int, []byte, error) {
	u := "http://engine" + path
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, method, u, nil)
	if err != nil {
		return 0, nil, err
	}
	resp, err := c.hc.Do(req)
	if err != nil {
		return 0, nil, c.connErr(err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxBody))
	if err != nil {
		return resp.StatusCode, nil, err
	}
	if resp.StatusCode >= 400 {
		var m struct {
			Message string `json:"message"`
		}
		if err := json.Unmarshal(b, &m); err != nil || m.Message == "" {
			m.Message = strings.TrimSpace(string(b))
		}
		code := protocol.CodeExternalFailure
		switch resp.StatusCode {
		case http.StatusNotFound:
			code = protocol.CodeNotFound
		case http.StatusConflict:
			code = protocol.CodeConflict
		}
		return resp.StatusCode, b, protocol.Errorf(code, "%s: %s", c.Engine, m.Message)
	}
	if out != nil && len(b) > 0 {
		if err := json.Unmarshal(b, out); err != nil {
			return resp.StatusCode, b, fmt.Errorf("decode %s response: %w", path, err)
		}
	}
	return resp.StatusCode, b, nil
}

func (c *Client) connErr(err error) error {
	switch {
	case errors.Is(err, syscall.EACCES):
		return protocol.Errorf(protocol.CodePermissionDenied, "no permission to access %s (Personal OS will not change socket permissions or groups)", c.Socket)
	case errors.Is(err, syscall.ECONNREFUSED), errors.Is(err, syscall.ENOENT):
		return protocol.ErrUnavailable(c.Engine+" is not running", "engine socket not accepting connections")
	}
	return protocol.Errorf(protocol.CodeExternalFailure, "%s: %v", c.Engine, err)
}

// Ping checks the engine.
func (c *Client) Ping(ctx context.Context) error {
	_, _, err := c.do(ctx, http.MethodGet, "/_ping", nil, nil)
	return err
}

// Container is a summary row.
type Container struct {
	ID      string            `json:"id"`
	Name    string            `json:"name"`
	Image   string            `json:"image"`
	State   string            `json:"state"`
	Status  string            `json:"status"`
	Created time.Time         `json:"created"`
	Ports   []string          `json:"ports"`
	Labels  map[string]string `json:"labels,omitempty"`
}

type apiContainer struct {
	ID      string   `json:"Id"`
	Names   []string `json:"Names"`
	Image   string   `json:"Image"`
	State   string   `json:"State"`
	Status  string   `json:"Status"`
	Created int64    `json:"Created"`
	Ports   []struct {
		IP          string `json:"IP"`
		PrivatePort int    `json:"PrivatePort"`
		PublicPort  int    `json:"PublicPort"`
		Type        string `json:"Type"`
	} `json:"Ports"`
	Labels map[string]string `json:"Labels"`
}

// List returns containers.
func (c *Client) List(ctx context.Context, all bool) ([]Container, error) {
	q := url.Values{}
	if all {
		q.Set("all", "1")
	}
	var raw []apiContainer
	if _, _, err := c.do(ctx, http.MethodGet, "/containers/json", q, &raw); err != nil {
		return nil, err
	}
	out := make([]Container, 0, len(raw))
	for _, r := range raw {
		ct := Container{ID: shortID(r.ID), Image: r.Image, State: r.State, Status: r.Status, Created: time.Unix(r.Created, 0).UTC(), Ports: []string{}, Labels: r.Labels}
		if len(r.Names) > 0 {
			ct.Name = strings.TrimPrefix(r.Names[0], "/")
		}
		for _, p := range r.Ports {
			if p.PublicPort > 0 {
				ct.Ports = append(ct.Ports, fmt.Sprintf("%s:%d->%d/%s", p.IP, p.PublicPort, p.PrivatePort, p.Type))
			} else {
				ct.Ports = append(ct.Ports, fmt.Sprintf("%d/%s", p.PrivatePort, p.Type))
			}
		}
		out = append(out, ct)
	}
	return out, nil
}

func shortID(id string) string {
	if len(id) > 12 {
		return id[:12]
	}
	return id
}

// Resolve maps a name or ID prefix to exactly one container ID.
func (c *Client) Resolve(ctx context.Context, ref string) (Container, error) {
	if !validRef(ref) {
		return Container{}, protocol.Errorf(protocol.CodeInvalidInput, "invalid container reference %q", ref)
	}
	list, err := c.List(ctx, true)
	if err != nil {
		return Container{}, err
	}
	for _, ct := range list {
		if ct.Name == ref {
			return ct, nil
		}
	}
	var matches []Container
	if len(ref) >= 3 {
		for _, ct := range list {
			if strings.HasPrefix(ct.ID, ref) {
				matches = append(matches, ct)
			}
		}
	}
	switch len(matches) {
	case 0:
		return Container{}, protocol.Errorf(protocol.CodeNotFound, "no container named or with ID %q", ref)
	case 1:
		return matches[0], nil
	}
	names := make([]string, len(matches))
	for i, m := range matches {
		names[i] = m.Name
	}
	return Container{}, protocol.Errorf(protocol.CodeAmbiguous, "%q matches %d containers", ref, len(matches)).WithDetail("matches", names)
}

func validRef(s string) bool {
	if s == "" || len(s) > 128 {
		return false
	}
	for i, r := range s {
		ok := r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || (i > 0 && (r == '_' || r == '.' || r == '-'))
		if !ok {
			return false
		}
	}
	return true
}

// Inspect returns the raw inspect document (trimmed of environment values,
// which commonly hold secrets).
func (c *Client) Inspect(ctx context.Context, id string) (map[string]any, error) {
	var m map[string]any
	if _, _, err := c.do(ctx, http.MethodGet, "/containers/"+url.PathEscape(id)+"/json", nil, &m); err != nil {
		return nil, err
	}
	if cfg, ok := m["Config"].(map[string]any); ok {
		if env, ok := cfg["Env"].([]any); ok {
			keys := make([]any, 0, len(env))
			for _, e := range env {
				if s, ok := e.(string); ok {
					k, _, _ := strings.Cut(s, "=")
					keys = append(keys, k+"=<redacted>")
				}
			}
			cfg["Env"] = keys
		}
	}
	return m, nil
}

// Lifecycle performs start/stop/restart. It reports whether state changed.
func (c *Client) Lifecycle(ctx context.Context, id, verb string, timeoutSec int) (bool, error) {
	q := url.Values{}
	if verb != "start" && timeoutSec > 0 {
		q.Set("t", strconv.Itoa(timeoutSec))
	}
	status, _, err := c.do(ctx, http.MethodPost, "/containers/"+url.PathEscape(id)+"/"+verb, q, nil)
	if err != nil {
		return false, err
	}
	return status != http.StatusNotModified, nil
}

// Image is an image summary.
type Image struct {
	ID      string    `json:"id"`
	Tags    []string  `json:"tags"`
	Size    int64     `json:"size_bytes"`
	Created time.Time `json:"created"`
}

// Images lists images.
func (c *Client) Images(ctx context.Context) ([]Image, error) {
	var raw []struct {
		ID       string   `json:"Id"`
		RepoTags []string `json:"RepoTags"`
		Size     int64    `json:"Size"`
		Created  int64    `json:"Created"`
	}
	if _, _, err := c.do(ctx, http.MethodGet, "/images/json", nil, &raw); err != nil {
		return nil, err
	}
	out := make([]Image, 0, len(raw))
	for _, r := range raw {
		tags := r.RepoTags
		if tags == nil {
			tags = []string{}
		}
		out = append(out, Image{ID: shortID(strings.TrimPrefix(r.ID, "sha256:")), Tags: tags, Size: r.Size, Created: time.Unix(r.Created, 0).UTC()})
	}
	return out, nil
}

// Stats is a one-shot resource sample.
type Stats struct {
	ID          string  `json:"id"`
	Name        string  `json:"name"`
	CPUPercent  float64 `json:"cpu_percent"`
	MemoryUsage uint64  `json:"memory_usage_bytes"`
	MemoryLimit uint64  `json:"memory_limit_bytes"`
	NetRx       uint64  `json:"net_rx_bytes"`
	NetTx       uint64  `json:"net_tx_bytes"`
	PIDs        uint64  `json:"pids"`
}

type apiStats struct {
	CPUStats struct {
		CPUUsage struct {
			TotalUsage uint64 `json:"total_usage"`
		} `json:"cpu_usage"`
		SystemUsage uint64 `json:"system_cpu_usage"`
		OnlineCPUs  uint64 `json:"online_cpus"`
	} `json:"cpu_stats"`
	PreCPUStats struct {
		CPUUsage struct {
			TotalUsage uint64 `json:"total_usage"`
		} `json:"cpu_usage"`
		SystemUsage uint64 `json:"system_cpu_usage"`
	} `json:"precpu_stats"`
	MemoryStats struct {
		Usage uint64            `json:"usage"`
		Limit uint64            `json:"limit"`
		Stats map[string]uint64 `json:"stats"`
	} `json:"memory_stats"`
	Networks map[string]struct {
		RxBytes uint64 `json:"rx_bytes"`
		TxBytes uint64 `json:"tx_bytes"`
	} `json:"networks"`
	PidsStats struct {
		Current uint64 `json:"current"`
	} `json:"pids_stats"`
}

// ComputeStats converts the engine document into Stats.
func ComputeStats(s apiStats) Stats {
	var out Stats
	cpuDelta := float64(s.CPUStats.CPUUsage.TotalUsage) - float64(s.PreCPUStats.CPUUsage.TotalUsage)
	sysDelta := float64(s.CPUStats.SystemUsage) - float64(s.PreCPUStats.SystemUsage)
	if cpuDelta > 0 && sysDelta > 0 {
		cpus := float64(s.CPUStats.OnlineCPUs)
		if cpus == 0 {
			cpus = 1
		}
		out.CPUPercent = float64(int64(cpuDelta/sysDelta*cpus*10000+0.5)) / 100
	}
	out.MemoryUsage = s.MemoryStats.Usage
	if inactive, ok := s.MemoryStats.Stats["inactive_file"]; ok && inactive < out.MemoryUsage {
		out.MemoryUsage -= inactive // cgroup v2, matches `docker stats`
	}
	out.MemoryLimit = s.MemoryStats.Limit
	for _, n := range s.Networks {
		out.NetRx += n.RxBytes
		out.NetTx += n.TxBytes
	}
	out.PIDs = s.PidsStats.Current
	return out
}

// Stats samples one container.
func (c *Client) Stats(ctx context.Context, ct Container) (Stats, error) {
	var raw apiStats
	q := url.Values{"stream": {"false"}}
	if _, _, err := c.do(ctx, http.MethodGet, "/containers/"+url.PathEscape(ct.ID)+"/stats", q, &raw); err != nil {
		return Stats{}, err
	}
	s := ComputeStats(raw)
	s.ID, s.Name = ct.ID, ct.Name
	return s, nil
}

// StatsAll samples all running containers concurrently (bounded).
func (c *Client) StatsAll(ctx context.Context) ([]Stats, error) {
	list, err := c.List(ctx, false)
	if err != nil {
		return nil, err
	}
	out := make([]Stats, len(list))
	errs := make([]error, len(list))
	sem := make(chan struct{}, 4)
	var wg sync.WaitGroup
	for i, ct := range list {
		wg.Go(func() {
			sem <- struct{}{}
			defer func() { <-sem }()
			out[i], errs[i] = c.Stats(ctx, ct)
		})
	}
	wg.Wait()
	res := make([]Stats, 0, len(list))
	for i := range out {
		if errs[i] == nil {
			res = append(res, out[i])
		}
	}
	return res, nil
}

// Logs returns the last lines of a container's output.
func (c *Client) Logs(ctx context.Context, id string, tail int, since int64, tty bool) ([]LogLine, error) {
	q := url.Values{"stdout": {"1"}, "stderr": {"1"}, "tail": {strconv.Itoa(tail)}, "timestamps": {"1"}}
	if since > 0 {
		q.Set("since", strconv.FormatInt(since, 10))
	}
	_, b, err := c.do(ctx, http.MethodGet, "/containers/"+url.PathEscape(id)+"/logs", q, nil)
	if err != nil {
		return nil, err
	}
	return ParseLogs(b, tty), nil
}

// LogLine is one output line.
type LogLine struct {
	Stream string `json:"stream"`
	Time   string `json:"time,omitempty"`
	Text   string `json:"text"`
}

// ParseLogs splits a logs response; non-TTY containers use the multiplexed
// stream format (8-byte header: stream, 0,0,0, uint32 big-endian size).
func ParseLogs(b []byte, tty bool) []LogLine {
	var out []LogLine
	add := func(stream string, chunk []byte) {
		for l := range strings.SplitSeq(strings.TrimRight(string(chunk), "\n"), "\n") {
			if l == "" {
				continue
			}
			ll := LogLine{Stream: stream, Text: l}
			if ts, rest, ok := strings.Cut(l, " "); ok && len(ts) >= 20 && ts[4] == '-' && ts[10] == 'T' {
				ll.Time, ll.Text = ts, rest
			}
			out = append(out, ll)
		}
	}
	if tty {
		add("stdout", b)
		return out
	}
	for len(b) >= 8 {
		size := min(int(binary.BigEndian.Uint32(b[4:8])), len(b)-8)
		frame := b[8 : 8+size]
		switch b[0] {
		case 2:
			add("stderr", frame)
		default:
			add("stdout", frame)
		}
		b = b[8+size:]
	}
	if out == nil {
		out = []LogLine{}
	}
	return out
}
