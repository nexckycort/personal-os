package actions

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/nexckycort/personal-os/internal/protocol"
)

type volIn struct {
	Volume int    `json:"volume" jsonschema:"percent 0-100"`
	Device string `json:"device,omitempty"`
}

func (v *volIn) Validate() error {
	if v.Volume < 0 || v.Volume > 100 {
		return errors.New("volume must be 0..100")
	}
	return nil
}

type volOut struct {
	Volume int `json:"volume"`
}

func newReg(t *testing.T) (*Registry, *Action) {
	r := NewRegistry()
	Register(r, Definition{ID: "audio.volume.set", Risk: protocol.RiskWrite, Permissions: []string{"audio.write"}},
		func(ctx context.Context, in volIn, _ *Exec) (volOut, error) { return volOut{in.Volume}, nil })
	a, ok := r.Get("audio.volume.set")
	if !ok {
		t.Fatal("not registered")
	}
	return r, a
}

func TestValidate(t *testing.T) {
	_, a := newReg(t)
	for in, ok := range map[string]bool{
		`{"volume":50}`:              true,
		`{"volume":50,"device":"x"}`: true,
		`{}`:                         false, // required
		`{"volume":"50"}`:            false, // type
		`{"volume":50,"extra":1}`:    false, // unknown field
		`{"volume":500}`:             false, // Validate()
		`[1]`:                        false,
	} {
		err := a.Validate(json.RawMessage(in))
		if (err == nil) != ok {
			t.Errorf("%s: %v", in, err)
		}
	}
	out, err := a.Run(context.Background(), json.RawMessage(`{"volume":7}`), &Exec{})
	if err != nil || out.(volOut).Volume != 7 {
		t.Fatalf("%v %v", out, err)
	}
}

func TestDescribeAndSchemas(t *testing.T) {
	r, a := newReg(t)
	d := r.Describe(context.Background(), a)
	if d.Mode != protocol.ModeSync || d.TimeoutMS <= 0 || d.Availability.Status != protocol.Available {
		t.Fatalf("%+v", d)
	}
	var s map[string]any
	json.Unmarshal(d.InputSchema, &s)
	if s["type"] != "object" || s["properties"].(map[string]any)["volume"] == nil {
		t.Fatalf("schema %s", d.InputSchema)
	}
}

func TestRegisterPanics(t *testing.T) {
	cases := map[string]Definition{
		"bad id":   {ID: "Bad", Risk: protocol.RiskRead, Permissions: []string{"system.read"}},
		"bad risk": {ID: "a.b", Risk: "x", Permissions: []string{"system.read"}},
		"no perms": {ID: "a.b", Risk: protocol.RiskRead},
	}
	for name, def := range cases {
		t.Run(name, func(t *testing.T) {
			defer func() {
				if recover() == nil {
					t.Fatal("expected panic")
				}
			}()
			Register(NewRegistry(), def, func(context.Context, Empty, *Exec) (Empty, error) { return Empty{}, nil })
		})
	}
}

func TestAvailabilityPanicContained(t *testing.T) {
	r := NewRegistry()
	r.AddCapability(Capability{ID: "x", Check: func(context.Context) protocol.Availability { panic("boom") }})
	Register(r, Definition{ID: "x.y", Capability: "x", Risk: protocol.RiskRead, Permissions: []string{"system.read"}},
		func(context.Context, Empty, *Exec) (Empty, error) { return Empty{}, nil })
	a, _ := r.Get("x.y")
	if av := r.Availability(context.Background(), a); av.Status != protocol.Unavailable {
		t.Fatalf("%+v", av)
	}
}

func TestNormalizeInput(t *testing.T) {
	a, _ := NormalizeInput(json.RawMessage(`{"b":1, "a":2}`))
	b, _ := NormalizeInput(json.RawMessage(`{"a":2,"b":1}`))
	if string(a) != string(b) {
		t.Fatalf("%s != %s", a, b)
	}
	if e, _ := NormalizeInput(nil); string(e) != "{}" {
		t.Fatal(string(e))
	}
}

// FuzzValidate ensures arbitrary input never panics validation or decoding.
func FuzzValidate(f *testing.F) {
	for _, s := range []string{`{"volume":1}`, `{}`, `null`, `[`, `{"volume":1e400}`, `{"volume":-1,"device":"\u0000"}`} {
		f.Add([]byte(s))
	}
	r := NewRegistry()
	Register(r, Definition{ID: "audio.volume.set", Risk: protocol.RiskWrite, Permissions: []string{"audio.write"}},
		func(ctx context.Context, in volIn, _ *Exec) (volOut, error) { return volOut{in.Volume}, nil })
	a, _ := r.Get("audio.volume.set")
	f.Fuzz(func(t *testing.T, b []byte) {
		n, err := NormalizeInput(b)
		if err != nil {
			return
		}
		if a.Validate(n) == nil {
			if _, err := a.Run(context.Background(), n, &Exec{}); err != nil {
				t.Fatalf("validated input failed to run: %s: %v", n, err)
			}
		}
	})
}
