package containers

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/nexckycort/personal-os/internal/actions"
	"github.com/nexckycort/personal-os/internal/capabilities"
	"github.com/nexckycort/personal-os/internal/protocol"
)

// Provider lazily detects the engine and caches availability.
type Provider struct {
	Candidates func() []Candidate
	mu         sync.Mutex
	client     *Client
	av         protocol.Availability
	checked    time.Time
}

// NewProvider returns a provider probing the default socket locations.
func NewProvider() *Provider { return &Provider{Candidates: Candidates} }

// Availability probes the engine at most every 5 seconds.
func (p *Provider) Availability(ctx context.Context) protocol.Availability {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.checked.IsZero() && time.Since(p.checked) < 5*time.Second {
		return p.av
	}
	p.checked = time.Now()
	cand, ok := Detect(p.Candidates())
	if !ok {
		p.client = nil
		p.av = protocol.Availability{Status: protocol.Unavailable, Reason: "no Docker or Podman socket found"}
		return p.av
	}
	if p.client == nil || p.client.Socket != cand.Socket {
		p.client = NewClient(cand.Socket, cand.Engine)
	}
	pctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	details := map[string]string{"engine": cand.Engine, "socket": cand.Socket}
	err := p.client.Ping(pctx)
	var pe *protocol.Error
	switch {
	case err == nil:
		p.av = protocol.Availability{Status: protocol.Available, Details: details}
	case errors.As(err, &pe) && pe.Code == protocol.CodePermissionDenied:
		p.av = protocol.Availability{Status: protocol.PermissionRequired, Reason: "the current user cannot access " + cand.Socket, Details: details}
	default:
		p.av = protocol.Availability{Status: protocol.Unavailable, Reason: err.Error(), Details: details}
	}
	return p.av
}

// Client returns the engine client or a structured error.
func (p *Provider) Client(ctx context.Context) (*Client, error) {
	av := p.Availability(ctx)
	p.mu.Lock()
	c := p.client
	p.mu.Unlock()
	switch av.Status {
	case protocol.Available:
		return c, nil
	case protocol.PermissionRequired:
		return nil, protocol.Errorf(protocol.CodePermissionDenied, "%s", av.Reason)
	}
	return nil, protocol.ErrUnavailable("container engine is unavailable", av.Reason)
}

// ListInput is the input of containers.list.
type ListInput struct {
	All bool `json:"all,omitempty" jsonschema:"include stopped containers"`
}

// ListOutput is the output of containers.list.
type ListOutput struct {
	Engine     string      `json:"engine"`
	Containers []Container `json:"containers"`
}

// RefInput addresses a container by name or ID prefix.
type RefInput struct {
	Container string `json:"container" jsonschema:"container name or ID prefix (>= 3 chars)"`
}

// StopInput is the input of containers.stop/restart.
type StopInput struct {
	Container string `json:"container"`
	Timeout   int    `json:"timeout,omitempty" jsonschema:"seconds to wait before killing (default 10, max 300)"`
}

func (in *StopInput) Validate() error {
	if in.Timeout < 0 || in.Timeout > 300 {
		return errors.New("timeout must be 0..300")
	}
	return nil
}

// LifecycleOutput reports the result of start/stop/restart.
type LifecycleOutput struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Action  string `json:"action"`
	Changed bool   `json:"changed"`
}

// StatsInput is the input of containers.stats.
type StatsInput struct {
	Container string `json:"container,omitempty" jsonschema:"one container; empty means all running"`
}

// StatsOutput is the output of containers.stats.
type StatsOutput struct {
	Stats []Stats `json:"stats"`
}

// LogsInput is the input of containers.logs.
type LogsInput struct {
	Container string `json:"container"`
	Tail      int    `json:"tail,omitempty" jsonschema:"number of lines (default 200, max 2000)"`
	Since     int64  `json:"since,omitempty" jsonschema:"only lines after this unix timestamp"`
}

func (in *LogsInput) Validate() error {
	if in.Tail < 0 || in.Tail > 2000 {
		return errors.New("tail must be 0..2000")
	}
	return nil
}

// LogsOutput is the output of containers.logs.
type LogsOutput struct {
	Container string    `json:"container"`
	Lines     []LogLine `json:"lines"`
}

// ImagesOutput is the output of containers.images.
type ImagesOutput struct {
	Images []Image `json:"images"`
}

// Register adds the containers capability.
func Register(reg *actions.Registry, d capabilities.Deps) {
	RegisterWith(reg, NewProvider())
}

// RegisterWith registers actions using a specific provider (tests).
func RegisterWith(reg *actions.Registry, p *Provider) {
	reg.AddCapability(actions.Capability{
		ID:          "containers",
		Description: "Docker/Podman containers via the engine API socket (high-impact: socket access ≈ root)",
		Check:       p.Availability,
	})
	read := actions.Definition{Category: "containers", Capability: "containers", Risk: protocol.RiskRead, Permissions: []string{"containers.read"}, Idempotent: true, Timeout: 15 * time.Second, Dependencies: []string{"docker or podman socket"}}
	write := actions.Definition{Category: "containers", Capability: "containers", Risk: protocol.RiskWrite, Permissions: []string{"containers.write"}, Idempotent: true, Timeout: 60 * time.Second, Dependencies: []string{"docker or podman socket"}}

	def := read
	def.ID, def.Name, def.Description = "containers.list", "List containers", "List containers (running by default)"
	actions.Register(reg, def, func(ctx context.Context, in ListInput, _ *actions.Exec) (ListOutput, error) {
		c, err := p.Client(ctx)
		if err != nil {
			return ListOutput{}, err
		}
		l, err := c.List(ctx, in.All)
		return ListOutput{Engine: c.Engine, Containers: l}, err
	})

	def = read
	def.ID, def.Name, def.Description = "containers.inspect", "Inspect container", "Engine inspect document (environment values redacted)"
	actions.Register(reg, def, func(ctx context.Context, in RefInput, _ *actions.Exec) (map[string]any, error) {
		c, err := p.Client(ctx)
		if err != nil {
			return nil, err
		}
		ct, err := c.Resolve(ctx, in.Container)
		if err != nil {
			return nil, err
		}
		return c.Inspect(ctx, ct.ID)
	})

	def = read
	def.ID, def.Name, def.Description = "containers.stats", "Container stats", "One-shot CPU, memory, network and PID usage"
	actions.Register(reg, def, func(ctx context.Context, in StatsInput, _ *actions.Exec) (StatsOutput, error) {
		c, err := p.Client(ctx)
		if err != nil {
			return StatsOutput{}, err
		}
		if in.Container == "" {
			s, err := c.StatsAll(ctx)
			return StatsOutput{Stats: s}, err
		}
		ct, err := c.Resolve(ctx, in.Container)
		if err != nil {
			return StatsOutput{}, err
		}
		s, err := c.Stats(ctx, ct)
		return StatsOutput{Stats: []Stats{s}}, err
	})

	def = read
	def.ID, def.Name, def.Description = "containers.images", "List images", "List local images"
	actions.Register(reg, def, func(ctx context.Context, _ actions.Empty, _ *actions.Exec) (ImagesOutput, error) {
		c, err := p.Client(ctx)
		if err != nil {
			return ImagesOutput{}, err
		}
		im, err := c.Images(ctx)
		return ImagesOutput{Images: im}, err
	})

	def = read
	def.ID, def.Name, def.Description = "containers.logs", "Container logs", "Last lines of a container's stdout/stderr (bounded)"
	actions.Register(reg, def, func(ctx context.Context, in LogsInput, _ *actions.Exec) (LogsOutput, error) {
		c, err := p.Client(ctx)
		if err != nil {
			return LogsOutput{}, err
		}
		ct, err := c.Resolve(ctx, in.Container)
		if err != nil {
			return LogsOutput{}, err
		}
		tty := false
		if insp, err := c.Inspect(ctx, ct.ID); err == nil {
			if cfg, ok := insp["Config"].(map[string]any); ok {
				tty, _ = cfg["Tty"].(bool)
			}
		}
		tail := in.Tail
		if tail == 0 {
			tail = 200
		}
		lines, err := c.Logs(ctx, ct.ID, tail, in.Since, tty)
		return LogsOutput{Container: ct.Name, Lines: lines}, err
	})

	lifecycle := func(verb, desc string) {
		def := write
		def.ID, def.Name, def.Description = "containers."+verb, "Container "+verb, desc
		if verb == "restart" {
			def.Idempotent = false
		}
		actions.Register(reg, def, func(ctx context.Context, in StopInput, _ *actions.Exec) (LifecycleOutput, error) {
			c, err := p.Client(ctx)
			if err != nil {
				return LifecycleOutput{}, err
			}
			ct, err := c.Resolve(ctx, in.Container)
			if err != nil {
				return LifecycleOutput{}, err
			}
			t := in.Timeout
			if t == 0 {
				t = 10
			}
			changed, err := c.Lifecycle(ctx, ct.ID, verb, t)
			return LifecycleOutput{ID: ct.ID, Name: ct.Name, Action: verb, Changed: changed}, err
		})
	}
	lifecycle("start", "Start a stopped container")
	lifecycle("stop", "Stop a running container (SIGTERM, then SIGKILL after timeout)")
	lifecycle("restart", "Restart a container")
}
