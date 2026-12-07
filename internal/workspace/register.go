package workspace

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/nexckycort/personal-os/internal/actions"
	"github.com/nexckycort/personal-os/internal/capabilities"
	"github.com/nexckycort/personal-os/internal/capabilities/containers"
	"github.com/nexckycort/personal-os/internal/protocol"
)

// NameInput addresses a workspace.
type NameInput struct {
	Name string `json:"name"`
}

// DefinitionInput carries a full definition.
type DefinitionInput struct {
	Definition Definition `json:"definition"`
}

// StartInput is the input of workspace.start/restart.
type StartInput struct {
	Name string `json:"name"`
	Open bool   `json:"open,omitempty" jsonschema:"open application URLs with the desktop default handler"`
}

// LogsInput is the input of workspace.logs.
type LogsInput struct {
	Name        string `json:"name"`
	Process     string `json:"process,omitempty"`
	Lines       int    `json:"lines,omitempty" jsonschema:"number of lines (default 200, max 5000)"`
	AfterCursor string `json:"after_cursor,omitempty" jsonschema:"journald cursor from a previous call, to follow new lines"`
}

func (in *LogsInput) Validate() error {
	if in.Lines < 0 || in.Lines > 5000 {
		return errors.New("lines must be 0..5000")
	}
	return nil
}

// LogsOutput is the output of workspace.logs.
type LogsOutput struct {
	Lines  []LogLine `json:"lines"`
	Cursor string    `json:"cursor,omitempty"`
}

// ListOutput is the output of workspace.list.
type ListOutput struct {
	Workspaces []Summary `json:"workspaces"`
}

// Summary is a list row.
type Summary struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Root        string `json:"root"`
	Processes   int    `json:"processes"`
	State       string `json:"state"`
}

// DeleteOutput is the output of workspace.delete.
type DeleteOutput struct {
	Name    string `json:"name"`
	Deleted bool   `json:"deleted"`
}

// RestartOutput is the output of workspace.restart.
type RestartOutput struct {
	Stopped StopResult  `json:"stopped"`
	Started StartResult `json:"started"`
}

type containerAdapter struct{ p *containers.Provider }

func (a containerAdapter) do(ctx context.Context, name, verb string) error {
	c, err := a.p.Client(ctx)
	if err != nil {
		return err
	}
	ct, err := c.Resolve(ctx, name)
	if err != nil {
		return err
	}
	_, err = c.Lifecycle(ctx, ct.ID, verb, 10)
	return err
}

func (a containerAdapter) Start(ctx context.Context, n string) error { return a.do(ctx, n, "start") }
func (a containerAdapter) Stop(ctx context.Context, n string) error  { return a.do(ctx, n, "stop") }

// NewManager builds a manager from capability deps.
func NewManager(d capabilities.Deps) *Manager {
	return &Manager{
		DB: d.DB.DB, FS: d.FS, Runner: d.Runner, Systemd: Systemd{Runner: d.Runner}, Bus: d.Bus,
		Containers: containerAdapter{p: containers.NewProvider()}, Log: d.Log,
	}
}

// Register adds the workspace capability and actions, and reconciles state.
func Register(reg *actions.Registry, d capabilities.Deps) {
	m := NewManager(d)
	if d.BaseCtx != nil {
		go m.Reconcile(d.BaseCtx)
	}
	RegisterWith(reg, m, capabilities.RequireTools(d.Runner, "systemd-run", "systemctl", "journalctl"))
}

func summarize(raw json.RawMessage) string {
	var m map[string]any
	if json.Unmarshal(raw, &m) != nil {
		return "workspace"
	}
	return fmt.Sprintf("workspace %v", m["name"])
}

// RegisterWith registers actions on an existing manager (tests).
func RegisterWith(reg *actions.Registry, m *Manager, check actions.AvailabilityFunc) {
	reg.AddCapability(actions.Capability{
		ID:          "workspace",
		Description: "Reproducible development environments run as systemd transient user units",
		Check:       check,
	})
	read := actions.Definition{Category: "workspace", Capability: "workspace", Risk: protocol.RiskRead, Permissions: []string{"workspace.read"}, Idempotent: true, Timeout: 15 * time.Second}
	conf := actions.Definition{Category: "workspace", Capability: "workspace", Risk: protocol.RiskWrite, Permissions: []string{"workspace.configure"}, Timeout: 10 * time.Second,
		Summarize: func(raw json.RawMessage) string { return "configure workspace (defines commands executed as the user)" }}
	exec := actions.Definition{Category: "workspace", Capability: "workspace", Risk: protocol.RiskWrite, Permissions: []string{"workspace.execute"}, Timeout: 5 * time.Minute,
		Dependencies: []string{"systemd-run", "systemctl"}, Summarize: summarize}

	def := read
	def.ID, def.Name, def.Description = "workspace.list", "List workspaces", "List workspaces and their live state"
	actions.Register(reg, def, func(ctx context.Context, _ actions.Empty, _ *actions.Exec) (ListOutput, error) {
		list, err := m.List(ctx)
		if err != nil {
			return ListOutput{}, err
		}
		out := ListOutput{Workspaces: []Summary{}}
		for _, r := range list {
			s := Summary{Name: r.Definition.Name, Description: r.Definition.Description, Root: r.Definition.Root, Processes: len(r.Definition.Processes), State: r.LastState}
			if st, err := m.Status(ctx, r.Definition.Name); err == nil {
				s.State = st.State
			}
			out.Workspaces = append(out.Workspaces, s)
		}
		return out, nil
	})

	def = read
	def.ID, def.Name, def.Description = "workspace.inspect", "Inspect workspace", "Full workspace definition"
	actions.Register(reg, def, func(ctx context.Context, in NameInput, _ *actions.Exec) (Record, error) {
		return m.Get(ctx, in.Name)
	})

	def = read
	def.ID, def.Name, def.Description = "workspace.status", "Workspace status", "Live state of each process (systemd unit, PID, port, health)"
	actions.Register(reg, def, func(ctx context.Context, in NameInput, _ *actions.Exec) (Status, error) {
		return m.Status(ctx, in.Name)
	})

	def = read
	def.ID, def.Name, def.Description = "workspace.logs", "Workspace logs", "Journald output of the workspace processes"
	actions.Register(reg, def, func(ctx context.Context, in LogsInput, _ *actions.Exec) (LogsOutput, error) {
		n := in.Lines
		if n == 0 {
			n = 200
		}
		lines, cur, err := m.Logs(ctx, in.Name, in.Process, n, in.AfterCursor)
		return LogsOutput{Lines: lines, Cursor: cur}, err
	})

	def = conf
	def.ID, def.Name, def.Description = "workspace.create", "Create workspace", "Store a new workspace definition (its commands will run as the user)"
	actions.Register(reg, def, func(ctx context.Context, in DefinitionInput, _ *actions.Exec) (Record, error) {
		if err := m.Save(ctx, in.Definition, true); err != nil {
			return Record{}, err
		}
		return m.Get(ctx, in.Definition.Name)
	})

	def = conf
	def.ID, def.Name, def.Description = "workspace.update", "Update workspace", "Replace a workspace definition (takes effect on next start)"
	actions.Register(reg, def, func(ctx context.Context, in DefinitionInput, _ *actions.Exec) (Record, error) {
		if err := m.Save(ctx, in.Definition, false); err != nil {
			return Record{}, err
		}
		return m.Get(ctx, in.Definition.Name)
	})

	def = conf
	def.ID, def.Name, def.Description = "workspace.delete", "Delete workspace", "Delete a stopped workspace definition"
	actions.Register(reg, def, func(ctx context.Context, in NameInput, _ *actions.Exec) (DeleteOutput, error) {
		if err := m.Delete(ctx, in.Name); err != nil {
			return DeleteOutput{}, err
		}
		return DeleteOutput{Name: in.Name, Deleted: true}, nil
	})

	def = exec
	def.ID, def.Name, def.Description, def.Mode, def.Idempotent = "workspace.start", "Start workspace", "Start containers and processes in dependency order, waiting for health checks", protocol.ModeTask, true
	actions.Register(reg, def, func(ctx context.Context, in StartInput, x *actions.Exec) (StartResult, error) {
		return m.Start(ctx, in.Name, StartOptions{OpenURLs: in.Open, Progress: x.ReportProgress})
	})

	def = exec
	def.ID, def.Name, def.Description, def.Idempotent = "workspace.stop", "Stop workspace", "Stop the workspace processes (reverse dependency order) and its containers", true
	actions.Register(reg, def, func(ctx context.Context, in NameInput, _ *actions.Exec) (StopResult, error) {
		return m.Stop(ctx, in.Name)
	})

	def = exec
	def.ID, def.Name, def.Description, def.Mode = "workspace.restart", "Restart workspace", "Stop then start the workspace", protocol.ModeTask
	actions.Register(reg, def, func(ctx context.Context, in StartInput, x *actions.Exec) (RestartOutput, error) {
		stopped, err := m.Stop(ctx, in.Name)
		if err != nil {
			return RestartOutput{Stopped: stopped}, err
		}
		started, err := m.Start(ctx, in.Name, StartOptions{OpenURLs: in.Open, Progress: x.ReportProgress})
		return RestartOutput{Stopped: stopped, Started: started}, err
	})
}
