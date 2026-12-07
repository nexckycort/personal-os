package automation

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/nexckycort/personal-os/internal/actions"
	"github.com/nexckycort/personal-os/internal/protocol"
)

// NameInput addresses an automation.
type NameInput struct {
	Name string `json:"name"`
}

// CreateInput is the input of automation.create.
type CreateInput struct {
	Definition Definition `json:"definition"`
	Enabled    bool       `json:"enabled,omitempty" jsonschema:"enable schedule/event triggers immediately"`
}

// UpdateInput is the input of automation.update.
type UpdateInput struct {
	Definition Definition `json:"definition"`
}

// RunInput is the input of automation.run.
type RunInput struct {
	Name      string            `json:"name"`
	Variables map[string]string `json:"variables,omitempty" jsonschema:"override declared variables"`
	DryRun    bool              `json:"dry_run,omitempty" jsonschema:"validate steps, permissions and inputs without executing"`
}

// HistoryInput is the input of automation.history.
type HistoryInput struct {
	Name  string `json:"name,omitempty"`
	Limit int    `json:"limit,omitempty" jsonschema:"default 50, max 500"`
}

func (in *HistoryInput) Validate() error {
	if in.Limit < 0 || in.Limit > 500 {
		return errors.New("limit must be 0..500")
	}
	return nil
}

// HistoryOutput is the output of automation.history.
type HistoryOutput struct {
	Runs []RunRecord `json:"runs"`
}

// Summary is a list row.
type Summary struct {
	Name        string     `json:"name"`
	Description string     `json:"description,omitempty"`
	Enabled     bool       `json:"enabled"`
	Steps       int        `json:"steps"`
	Triggers    []string   `json:"triggers"`
	NextRun     *time.Time `json:"next_run,omitempty"`
	LastStatus  string     `json:"last_status,omitempty"`
}

// ListOutput is the output of automation.list.
type ListOutput struct {
	Automations []Summary `json:"automations"`
}

// DeleteOutput is the output of automation.delete.
type DeleteOutput struct {
	Name    string `json:"name"`
	Deleted bool   `json:"deleted"`
}

// Register adds the automation capability and actions.
func Register(reg *actions.Registry, e *Engine) {
	reg.AddCapability(actions.Capability{ID: "automation", Description: "Declarative automations executed through the action dispatcher"})
	read := actions.Definition{Category: "automation", Capability: "automation", Risk: protocol.RiskRead, Permissions: []string{"automation.read"}, Idempotent: true, Timeout: 10 * time.Second}
	conf := actions.Definition{Category: "automation", Capability: "automation", Risk: protocol.RiskWrite, Permissions: []string{"automation.configure"}, Timeout: 10 * time.Second}

	def := read
	def.ID, def.Name, def.Description = "automation.list", "List automations", "List automations with triggers and last run status"
	actions.Register(reg, def, func(ctx context.Context, _ actions.Empty, _ *actions.Exec) (ListOutput, error) {
		list, err := e.List(ctx)
		if err != nil {
			return ListOutput{}, err
		}
		out := ListOutput{Automations: []Summary{}}
		for _, r := range list {
			s := Summary{Name: r.Definition.Name, Description: r.Definition.Description, Enabled: r.Enabled, Triggers: []string{"manual"}}
			for _, st := range r.Definition.Steps {
				s.Steps += max(1, len(st.Parallel))
			}
			for _, t := range r.Definition.Triggers {
				switch t.Type {
				case "schedule":
					s.Triggers = append(s.Triggers, "schedule:"+t.Schedule.Kind+" "+t.Schedule.Value)
				case "event":
					s.Triggers = append(s.Triggers, "event:"+t.Event)
				}
			}
			for _, j := range r.Jobs {
				if j.Enabled && j.NextRun != nil && (s.NextRun == nil || j.NextRun.Before(*s.NextRun)) {
					s.NextRun = j.NextRun
				}
			}
			if h, err := e.History(ctx, r.Definition.Name, 1); err == nil && len(h) == 1 {
				s.LastStatus = h[0].Status
			}
			out.Automations = append(out.Automations, s)
		}
		return out, nil
	})

	def = read
	def.ID, def.Name, def.Description = "automation.inspect", "Inspect automation", "Definition, enabled state and schedule jobs"
	actions.Register(reg, def, func(ctx context.Context, in NameInput, _ *actions.Exec) (Record, error) {
		return e.Get(ctx, in.Name)
	})

	def = read
	def.ID, def.Name, def.Description = "automation.history", "Automation history", "Past runs with per-step status (outputs are not stored)"
	actions.Register(reg, def, func(ctx context.Context, in HistoryInput, _ *actions.Exec) (HistoryOutput, error) {
		runs, err := e.History(ctx, in.Name, in.Limit)
		return HistoryOutput{Runs: runs}, err
	})

	def = conf
	def.ID, def.Name, def.Description = "automation.create", "Create automation", "Store a new automation definition"
	actions.Register(reg, def, func(ctx context.Context, in CreateInput, _ *actions.Exec) (Record, error) {
		en := in.Enabled
		return e.Save(ctx, in.Definition, true, &en)
	})

	def = conf
	def.ID, def.Name, def.Description = "automation.update", "Update automation", "Replace an automation definition"
	actions.Register(reg, def, func(ctx context.Context, in UpdateInput, _ *actions.Exec) (Record, error) {
		return e.Save(ctx, in.Definition, false, nil)
	})

	def = conf
	def.ID, def.Name, def.Description = "automation.delete", "Delete automation", "Delete an automation and its schedules (history is kept)"
	actions.Register(reg, def, func(ctx context.Context, in NameInput, _ *actions.Exec) (DeleteOutput, error) {
		if err := e.Delete(ctx, in.Name); err != nil {
			return DeleteOutput{}, err
		}
		return DeleteOutput{Name: in.Name, Deleted: true}, nil
	})

	def = conf
	def.ID, def.Name, def.Description, def.Idempotent = "automation.enable", "Enable automation", "Enable schedule and event triggers (missed runs are not replayed)", true
	actions.Register(reg, def, func(ctx context.Context, in NameInput, _ *actions.Exec) (Record, error) {
		return e.SetEnabled(ctx, in.Name, true)
	})

	def = conf
	def.ID, def.Name, def.Description, def.Idempotent = "automation.disable", "Disable automation", "Disable schedule and event triggers (manual runs remain possible)", true
	actions.Register(reg, def, func(ctx context.Context, in NameInput, _ *actions.Exec) (Record, error) {
		return e.SetEnabled(ctx, in.Name, false)
	})

	def = actions.Definition{
		ID: RunAction, Name: "Run automation", Category: "automation", Capability: "automation",
		Description: "Run an automation now. Steps execute as client kind 'automation' and need explicit grants (pc permissions grant automation <perm>).",
		Risk:        protocol.RiskWrite, Permissions: []string{"automation.execute"}, Mode: protocol.ModeTask, Timeout: 2 * time.Hour,
		DryRun: true,
		Summarize: func(raw json.RawMessage) string {
			var in RunInput
			if json.Unmarshal(raw, &in) != nil {
				return "run automation"
			}
			return "run automation " + in.Name
		},
	}
	actions.Register(reg, def, func(ctx context.Context, in RunInput, x *actions.Exec) (RunRecord, error) {
		return e.Run(ctx, in.Name, RunOptions{Trigger: "manual:" + x.ClientID, Variables: in.Variables, DryRun: in.DryRun || x.DryRun, Progress: x.ReportProgress})
	})
}
