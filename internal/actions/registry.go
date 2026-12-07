// Package actions implements the Action Registry: typed action definitions,
// JSON Schema generation and validation, and capability availability.
//
// Actions are registered only from trusted Go code at daemon start-up. There
// is no way to register an action from a request.
package actions

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"sync"
	"time"

	"github.com/google/jsonschema-go/jsonschema"

	"github.com/nexckycort/personal-os/internal/protocol"
)

// Exec carries per-execution context into handlers.
type Exec struct {
	ExecutionID string
	ClientID    string
	ClientKind  string
	DryRun      bool
	// Progress reports task progress (0..1). It is a no-op for sync actions.
	Progress func(fraction float64, message string)
}

// ReportProgress is nil-safe.
func (e *Exec) ReportProgress(f float64, msg string) {
	if e != nil && e.Progress != nil {
		e.Progress(f, msg)
	}
}

// Definition is the static description of an action.
type Definition struct {
	ID          string
	Name        string
	Description string
	Category    string
	// Capability is the capability ID whose availability gates this action.
	Capability  string
	Risk        string // protocol.RiskRead|RiskWrite|RiskDangerous
	Permissions []string
	// Privileged means the action needs elevated privileges (polkit/pkexec)
	// independently of its risk level.
	Privileged           bool
	Timeout              time.Duration
	Dependencies         []string // external tools/services, informational
	RequiresConfirmation bool
	DryRun               bool
	Idempotent           bool
	Mode                 string // protocol.ModeSync (default) or ModeTask
	// Summarize renders a human summary of an invocation for approvals.
	Summarize func(input json.RawMessage) string
}

// Validator may be implemented by input types for semantic checks that JSON
// Schema inference cannot express (ranges, formats, mutual exclusion).
type Validator interface {
	Validate() error
}

// Handler is the type-erased handler stored in the registry.
type handler func(ctx context.Context, input json.RawMessage, x *Exec) (any, error)

// Action is a registered action.
type Action struct {
	Def          Definition
	inputSchema  json.RawMessage
	outputSchema json.RawMessage
	resolved     *jsonschema.Resolved
	decode       func(json.RawMessage) (any, error)
	run          handler
}

// InputSchema returns the JSON Schema of the input.
func (a *Action) InputSchema() json.RawMessage { return a.inputSchema }

// OutputSchema returns the JSON Schema of the output.
func (a *Action) OutputSchema() json.RawMessage { return a.outputSchema }

// AvailabilityFunc reports whether a capability can be used right now.
type AvailabilityFunc func(ctx context.Context) protocol.Availability

// Capability groups actions of a domain under one availability check.
type Capability struct {
	ID          string
	Description string
	Check       AvailabilityFunc
}

// Registry stores actions and capabilities.
type Registry struct {
	mu           sync.RWMutex
	actions      map[string]*Action
	capabilities map[string]Capability
}

// NewRegistry returns an empty registry.
func NewRegistry() *Registry {
	return &Registry{actions: map[string]*Action{}, capabilities: map[string]Capability{}}
}

var idPattern = regexp.MustCompile(`^[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*)+$`)

// Empty is used as input or output type for actions without one.
type Empty struct{}

// AddCapability registers a capability. Check may be nil (always available).
func (r *Registry) AddCapability(c Capability) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, dup := r.capabilities[c.ID]; dup {
		panic("duplicate capability " + c.ID)
	}
	r.capabilities[c.ID] = c
}

// Register adds a typed action. It panics on programming errors (invalid
// definition, duplicated ID, uninferable schema) because registration only
// happens from trusted code at start-up.
func Register[I, O any](r *Registry, def Definition, fn func(ctx context.Context, in I, x *Exec) (O, error)) {
	if !idPattern.MatchString(def.ID) {
		panic(fmt.Sprintf("action %q: invalid id", def.ID))
	}
	switch def.Risk {
	case protocol.RiskRead, protocol.RiskWrite, protocol.RiskDangerous:
	default:
		panic(fmt.Sprintf("action %q: invalid risk %q", def.ID, def.Risk))
	}
	if len(def.Permissions) == 0 {
		panic(fmt.Sprintf("action %q: at least one permission is required", def.ID))
	}
	if def.Mode == "" {
		def.Mode = protocol.ModeSync
	}
	if def.Timeout <= 0 {
		def.Timeout = 15 * time.Second
	}
	if def.Name == "" {
		def.Name = def.ID
	}
	in, err := jsonschema.For[I](nil)
	if err != nil {
		panic(fmt.Sprintf("action %q: input schema: %v", def.ID, err))
	}
	// Reject unknown fields: inputs are strict contracts.
	if in.Type == "object" && in.AdditionalProperties == nil {
		in.AdditionalProperties = &jsonschema.Schema{Not: &jsonschema.Schema{}}
	}
	out, err := jsonschema.For[O](nil)
	if err != nil {
		panic(fmt.Sprintf("action %q: output schema: %v", def.ID, err))
	}
	resolved, err := in.Resolve(nil)
	if err != nil {
		panic(fmt.Sprintf("action %q: resolve schema: %v", def.ID, err))
	}
	inJSON, _ := json.Marshal(in)
	outJSON, _ := json.Marshal(out)

	a := &Action{
		Def:          def,
		inputSchema:  inJSON,
		outputSchema: outJSON,
		resolved:     resolved,
	}
	a.decode = func(raw json.RawMessage) (any, error) {
		var v I
		if err := strictUnmarshal(raw, &v); err != nil {
			return nil, err
		}
		if val, ok := any(&v).(Validator); ok {
			if err := val.Validate(); err != nil {
				return nil, err
			}
		}
		return v, nil
	}
	a.run = func(ctx context.Context, raw json.RawMessage, x *Exec) (any, error) {
		v, err := a.decode(raw)
		if err != nil {
			return nil, protocol.Errorf(protocol.CodeInvalidInput, "%v", err)
		}
		return fn(ctx, v.(I), x)
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	if _, dup := r.actions[def.ID]; dup {
		panic("duplicate action " + def.ID)
	}
	r.actions[def.ID] = a
}

func strictUnmarshal(raw json.RawMessage, v any) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return err
	}
	if dec.More() {
		return errors.New("trailing data after input object")
	}
	return nil
}

// NormalizeInput returns canonical JSON for an input ("{}" when empty).
func NormalizeInput(raw json.RawMessage) (json.RawMessage, error) {
	if len(bytes.TrimSpace(raw)) == 0 || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return json.RawMessage(`{}`), nil
	}
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return nil, err
	}
	// json.Marshal sorts map keys, giving a canonical form for hashing.
	return json.Marshal(v)
}

// Validate checks the input against the JSON Schema and the Go type.
func (a *Action) Validate(raw json.RawMessage) error {
	var inst any
	if err := json.Unmarshal(raw, &inst); err != nil {
		return protocol.Errorf(protocol.CodeInvalidInput, "input is not valid JSON: %v", err)
	}
	if err := a.resolved.Validate(inst); err != nil {
		return protocol.Errorf(protocol.CodeInvalidInput, "%v", err)
	}
	if _, err := a.decode(raw); err != nil {
		return protocol.Errorf(protocol.CodeInvalidInput, "%v", err)
	}
	return nil
}

// Run executes the handler. Callers must validate and authorize first.
func (a *Action) Run(ctx context.Context, raw json.RawMessage, x *Exec) (any, error) {
	return a.run(ctx, raw, x)
}

// Get returns an action by ID.
func (r *Registry) Get(id string) (*Action, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	a, ok := r.actions[id]
	return a, ok
}

// List returns all actions sorted by ID.
func (r *Registry) List() []*Action {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]*Action, 0, len(r.actions))
	for _, a := range r.actions {
		out = append(out, a)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Def.ID < out[j].Def.ID })
	return out
}

// Capabilities returns all capabilities sorted by ID.
func (r *Registry) Capabilities() []Capability {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]Capability, 0, len(r.capabilities))
	for _, c := range r.capabilities {
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// Availability evaluates the capability gating an action.
func (r *Registry) Availability(ctx context.Context, a *Action) protocol.Availability {
	if a.Def.Capability == "" {
		return protocol.Availability{Status: protocol.Available}
	}
	r.mu.RLock()
	c, ok := r.capabilities[a.Def.Capability]
	r.mu.RUnlock()
	if !ok {
		return protocol.Availability{Status: protocol.Unavailable, Reason: "unknown capability " + a.Def.Capability}
	}
	return CheckCapability(ctx, c)
}

// CheckCapability runs a capability check with panic protection.
func CheckCapability(ctx context.Context, c Capability) (av protocol.Availability) {
	if c.Check == nil {
		return protocol.Availability{Status: protocol.Available}
	}
	defer func() {
		if p := recover(); p != nil {
			av = protocol.Availability{Status: protocol.Unavailable, Reason: fmt.Sprintf("availability check panicked: %v", p)}
		}
	}()
	return c.Check(ctx)
}

// Describe converts an action into its wire representation.
func (r *Registry) Describe(ctx context.Context, a *Action) protocol.Action {
	return protocol.Action{
		ID:                   a.Def.ID,
		Name:                 a.Def.Name,
		Description:          a.Def.Description,
		Category:             a.Def.Category,
		Capability:           a.Def.Capability,
		Risk:                 a.Def.Risk,
		Permissions:          a.Def.Permissions,
		Privileged:           a.Def.Privileged,
		TimeoutMS:            a.Def.Timeout.Milliseconds(),
		Dependencies:         a.Def.Dependencies,
		Platforms:            []string{"linux"},
		RequiresConfirmation: a.Def.RequiresConfirmation || a.Def.Risk == protocol.RiskDangerous,
		DryRun:               a.Def.DryRun,
		Idempotent:           a.Def.Idempotent,
		Mode:                 a.Def.Mode,
		InputSchema:          a.inputSchema,
		OutputSchema:         a.outputSchema,
		Availability:         r.Availability(ctx, a),
	}
}
