// Package automation implements declarative automations: ordered steps that
// execute registered actions through the same daemon Dispatcher used by
// every other client, so permissions, approvals, auditing and events apply.
//
// Identity and permissions: steps run as client kind "automation" with ID
// "automation:<name>". The automation kind has no default permissions; the
// user grants them explicitly and persistently (e.g.
// `pc permissions grant automation audio.write`). That grant is the
// "persistent, limited authorization" required for scheduled and
// event-triggered runs. Dangerous steps still require a human approval.
//
// There is no scripting language: inputs support only ${variable}
// substitution and steps support a single equality condition.
package automation

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/nexckycort/personal-os/internal/actions"
	"github.com/nexckycort/personal-os/internal/scheduler"
)

// Limits that guard against runaway automations.
const (
	MaxSteps        = 50 // including parallel children
	MaxParallel     = 8
	MaxDepth        = 3 // nested automation.run
	MaxRetries      = 5
	MaxConcurrent   = 4  // simultaneous top-level runs
	MaxEventRuns    = 10 // per automation per minute
	DefaultDebounce = 5 * time.Second
)

// Approval policies when a step needs human confirmation.
const (
	OnApprovalFail = "fail" // default: fail the run, leaving the approval visible
	OnApprovalWait = "wait" // wait (until the approval expires) in waiting_for_approval
)

// Definition is the declarative automation format.
type Definition struct {
	Name        string            `json:"name" toml:"name" jsonschema:"lowercase letters, digits and dashes"`
	Description string            `json:"description,omitempty" toml:"description"`
	Variables   map[string]string `json:"variables,omitempty" toml:"variables" jsonschema:"defaults for ${name} placeholders in step inputs"`
	Steps       []Step            `json:"steps" toml:"steps"`
	Triggers    []Trigger         `json:"triggers,omitempty" toml:"triggers" jsonschema:"manual runs are always possible; add schedule or event triggers"`
	OnApproval  string            `json:"on_approval,omitempty" toml:"on_approval" jsonschema:"fail (default) or wait when a step needs approval"`
}

// Step runs one action, or a group of actions in parallel.
type Step struct {
	ID              string         `json:"id,omitempty" toml:"id" jsonschema:"step identifier, referenced by conditions"`
	Action          string         `json:"action,omitempty" toml:"action" jsonschema:"action ID; empty when parallel is set"`
	Input           map[string]any `json:"input,omitempty" toml:"input"`
	Timeout         string         `json:"timeout,omitempty" toml:"timeout" jsonschema:"step timeout, e.g. 30s (max 1h)"`
	Retries         int            `json:"retries,omitempty" toml:"retries" jsonschema:"retries on failure; only allowed for idempotent actions"`
	ContinueOnError bool           `json:"continue_on_error,omitempty" toml:"continue_on_error"`
	OnlyIf          *Condition     `json:"only_if,omitempty" toml:"only_if"`
	Parallel        []Substep      `json:"parallel,omitempty" toml:"parallel" jsonschema:"actions executed concurrently"`
}

// Substep is a step inside a parallel group.
type Substep struct {
	ID              string         `json:"id,omitempty" toml:"id"`
	Action          string         `json:"action" toml:"action"`
	Input           map[string]any `json:"input,omitempty" toml:"input"`
	Timeout         string         `json:"timeout,omitempty" toml:"timeout"`
	Retries         int            `json:"retries,omitempty" toml:"retries"`
	ContinueOnError bool           `json:"continue_on_error,omitempty" toml:"continue_on_error"`
}

// Condition runs a step only if an earlier step's output field equals a value.
type Condition struct {
	Step   string `json:"step" toml:"step" jsonschema:"id of an earlier step"`
	Field  string `json:"field" toml:"field" jsonschema:"dot path in that step's output, e.g. muted or sink.volume"`
	Equals any    `json:"equals" toml:"equals"`
}

// Trigger starts an automation automatically (only while enabled).
type Trigger struct {
	Type     string          `json:"type" toml:"type" jsonschema:"schedule or event"`
	Schedule *scheduler.Spec `json:"schedule,omitempty" toml:"schedule"`
	Event    string          `json:"event,omitempty" toml:"event" jsonschema:"event type, or prefix ending in .* (e.g. network.*)"`
	Debounce string          `json:"debounce,omitempty" toml:"debounce" jsonschema:"minimum time between event-triggered runs (default 5s)"`
}

var (
	nameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,47}$`)
	idRe   = regexp.MustCompile(`^[a-z0-9_-]{1,32}$`)
	varRe  = regexp.MustCompile(`\$\{([A-Za-z_][A-Za-z0-9_]*)\}`)
)

// Events produced by Personal OS itself cannot trigger automations: they
// are emitted by automations and would allow feedback loops (event storms).
var forbiddenEventPrefixes = []string{"action.", "task.", "automation.", "approval."}

// ActionLookup resolves action definitions.
type ActionLookup interface {
	Get(id string) (*actions.Action, bool)
}

// RunAction is the action that runs automations (executed inline when nested).
const RunAction = "automation.run"

func (s Substep) asStep() Step {
	return Step{ID: s.ID, Action: s.Action, Input: s.Input, Timeout: s.Timeout, Retries: s.Retries, ContinueOnError: s.ContinueOnError}
}

// Validate checks structure, references, limits and variables.
func (d *Definition) Validate(reg ActionLookup) error {
	if !nameRe.MatchString(d.Name) {
		return fmt.Errorf("name %q must match %s", d.Name, nameRe)
	}
	switch d.OnApproval {
	case "", OnApprovalFail, OnApprovalWait:
	default:
		return errors.New("on_approval must be fail or wait")
	}
	if len(d.Steps) == 0 {
		return errors.New("at least one step is required")
	}
	for k := range d.Variables {
		if !regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`).MatchString(k) {
			return fmt.Errorf("invalid variable name %q", k)
		}
	}
	count := 0
	ids := map[string]bool{}
	checkStep := func(s Step) error {
		if s.ID != "" {
			if !idRe.MatchString(s.ID) {
				return fmt.Errorf("invalid step id %q", s.ID)
			}
			if ids[s.ID] {
				return fmt.Errorf("duplicate step id %q", s.ID)
			}
		}
		if s.Timeout != "" {
			if t, err := time.ParseDuration(s.Timeout); err != nil || t <= 0 || t > time.Hour {
				return fmt.Errorf("step %s: timeout must be a duration up to 1h", s.label())
			}
		}
		if s.Retries < 0 || s.Retries > MaxRetries {
			return fmt.Errorf("step %s: retries must be 0..%d", s.label(), MaxRetries)
		}
		if s.Action == RunAction {
			n, _ := s.Input["name"].(string)
			if n == "" {
				return fmt.Errorf("step %s: automation.run needs input.name", s.label())
			}
			if n == d.Name {
				return fmt.Errorf("step %s: an automation cannot run itself", s.label())
			}
			if s.Retries > 0 {
				return fmt.Errorf("step %s: automation.run cannot be retried", s.label())
			}
		} else {
			a, ok := reg.Get(s.Action)
			if !ok {
				return fmt.Errorf("step %s: unknown action %q", s.label(), s.Action)
			}
			if s.Retries > 0 && !a.Def.Idempotent {
				return fmt.Errorf("step %s: %s is not idempotent and cannot be retried", s.label(), s.Action)
			}
		}
		if err := checkVars(s.Input, d.Variables); err != nil {
			return fmt.Errorf("step %s: %w", s.label(), err)
		}
		return nil
	}
	for _, s := range d.Steps {
		if s.OnlyIf != nil {
			if !ids[s.OnlyIf.Step] {
				return fmt.Errorf("step %s: condition references unknown or later step %q", s.label(), s.OnlyIf.Step)
			}
			if s.OnlyIf.Field == "" {
				return fmt.Errorf("step %s: condition field is required", s.label())
			}
		}
		if len(s.Parallel) > 0 {
			if s.Action != "" || s.Input != nil {
				return fmt.Errorf("step %s: a parallel group cannot also have an action", s.label())
			}
			if len(s.Parallel) > MaxParallel {
				return fmt.Errorf("step %s: at most %d parallel actions", s.label(), MaxParallel)
			}
			for _, sub := range s.Parallel {
				count++
				if err := checkStep(sub.asStep()); err != nil {
					return err
				}
				if sub.ID != "" {
					ids[sub.ID] = true
				}
			}
			if s.ID != "" {
				ids[s.ID] = true
			}
			continue
		}
		count++
		if s.Action == "" {
			return fmt.Errorf("step %s: action is required", s.label())
		}
		if err := checkStep(s); err != nil {
			return err
		}
		if s.ID != "" {
			ids[s.ID] = true
		}
	}
	if count > MaxSteps {
		return fmt.Errorf("at most %d steps", MaxSteps)
	}
	for i, t := range d.Triggers {
		switch t.Type {
		case "manual":
		case "schedule":
			if t.Schedule == nil {
				return fmt.Errorf("trigger %d: schedule is required", i)
			}
			if err := t.Schedule.Validate(); err != nil {
				return fmt.Errorf("trigger %d: %w", i, err)
			}
		case "event":
			if t.Event == "" || strings.ContainsAny(t.Event, " ,") {
				return fmt.Errorf("trigger %d: event type is required", i)
			}
			for _, p := range forbiddenEventPrefixes {
				if strings.HasPrefix(t.Event, p) || t.Event == "*" {
					return fmt.Errorf("trigger %d: %s events cannot trigger automations (feedback loop risk)", i, strings.TrimSuffix(p, "."))
				}
			}
			if t.Debounce != "" {
				if dd, err := time.ParseDuration(t.Debounce); err != nil || dd < time.Second {
					return fmt.Errorf("trigger %d: debounce must be at least 1s", i)
				}
			}
		default:
			return fmt.Errorf("trigger %d: type must be manual, schedule or event", i)
		}
	}
	return nil
}

func (s Step) label() string {
	if s.ID != "" {
		return s.ID
	}
	if s.Action != "" {
		return s.Action
	}
	return "(group)"
}

func checkVars(v any, vars map[string]string) error {
	switch t := v.(type) {
	case string:
		for _, m := range varRe.FindAllStringSubmatch(t, -1) {
			if _, ok := vars[m[1]]; !ok {
				return fmt.Errorf("undefined variable ${%s}", m[1])
			}
		}
	case map[string]any:
		for _, x := range t {
			if err := checkVars(x, vars); err != nil {
				return err
			}
		}
	case []any:
		for _, x := range t {
			if err := checkVars(x, vars); err != nil {
				return err
			}
		}
	}
	return nil
}

// substitute replaces ${var} placeholders in all strings of v.
func substitute(v any, vars map[string]string) (any, error) {
	switch t := v.(type) {
	case string:
		// A string that is exactly one placeholder takes the variable's JSON
		// type when it is a number or boolean ("${volume}" -> 30).
		if m := varRe.FindStringSubmatch(t); m != nil && m[0] == t {
			val, ok := vars[m[1]]
			if !ok {
				return nil, fmt.Errorf("undefined variable ${%s}", m[1])
			}
			var typed any
			if json.Unmarshal([]byte(val), &typed) == nil {
				switch typed.(type) {
				case float64, bool:
					return typed, nil
				}
			}
			return val, nil
		}
		var err error
		out := varRe.ReplaceAllStringFunc(t, func(m string) string {
			name := varRe.FindStringSubmatch(m)[1]
			val, ok := vars[name]
			if !ok {
				err = fmt.Errorf("undefined variable ${%s}", name)
			}
			return val
		})
		return out, err
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, x := range t {
			s, err := substitute(x, vars)
			if err != nil {
				return nil, err
			}
			out[k] = s
		}
		return out, nil
	case []any:
		out := make([]any, len(t))
		for i, x := range t {
			s, err := substitute(x, vars)
			if err != nil {
				return nil, err
			}
			out[i] = s
		}
		return out, nil
	}
	return v, nil
}

// fieldEquals evaluates a condition against a JSON output.
func fieldEquals(output json.RawMessage, field string, want any) bool {
	var v any
	if json.Unmarshal(output, &v) != nil {
		return false
	}
	for part := range strings.SplitSeq(field, ".") {
		m, ok := v.(map[string]any)
		if !ok {
			return false
		}
		v = m[part]
	}
	a, _ := json.Marshal(v)
	b, _ := json.Marshal(want)
	return string(a) == string(b)
}

// EventMatches reports whether an event type matches a trigger pattern.
func EventMatches(pattern, eventType string) bool {
	if p, ok := strings.CutSuffix(pattern, ".*"); ok {
		return strings.HasPrefix(eventType, p+".")
	}
	return pattern == eventType
}
