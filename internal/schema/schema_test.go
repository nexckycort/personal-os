package schema

import (
	"bytes"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"
)

type inner struct {
	A string `json:"a"`
}

type Embedded struct {
	E int `json:"e"`
}

type sample struct {
	Embedded
	Name    string           `json:"name" jsonschema:"the name"`
	Opt     string           `json:"opt,omitempty"`
	Zero    int              `json:"zero,omitzero"`
	Skip    string           `json:"-"`
	private string           //nolint:unused // exercises unexported-field skipping
	Ptr     *int             `json:"ptr"`
	List    []string         `json:"list"`
	Arr     [2]bool          `json:"arr"`
	Bytes   []byte           `json:"bytes"`
	Map     map[string]inner `json:"map"`
	When    time.Time        `json:"when"`
	Raw     json.RawMessage  `json:"raw"`
	Any     any              `json:"any"`
	Small   uint8            `json:"small"`
	F       float64          `json:"f"`
	Str     int              `json:"str,string"`
	NoTag   bool
	Nested  *inner       `json:"nested,omitempty"`
	IntKeys map[int]bool `json:"int_keys"`
}

func TestInferSample(t *testing.T) {
	s, err := For[sample](nil)
	if err != nil {
		t.Fatal(err)
	}
	got, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"type":"object","properties":{` +
		`"e":{"type":"integer"},` +
		`"name":{"type":"string","description":"the name"},` +
		`"opt":{"type":"string"},` +
		`"zero":{"type":"integer"},` +
		`"ptr":{"type":["null","integer"]},` +
		`"list":{"type":["null","array"],"items":{"type":"string"}},` +
		`"arr":{"type":"array","items":{"type":"boolean"},"minItems":2,"maxItems":2},` +
		`"bytes":{"type":["null","string"]},` +
		`"map":{"type":"object","additionalProperties":{"type":"object","properties":{"a":{"type":"string"}},"required":["a"],"additionalProperties":false}},` +
		`"when":{"type":"string","format":"date-time"},` +
		`"raw":true,` +
		`"any":true,` +
		`"small":{"type":"integer","minimum":0,"maximum":255},` +
		`"f":{"type":"number"},` +
		`"str":{"type":"string"},` +
		`"NoTag":{"type":"boolean"},` +
		`"nested":{"type":["null","object"],"properties":{"a":{"type":"string"}},"required":["a"],"additionalProperties":false},` +
		`"int_keys":{"type":"object","additionalProperties":{"type":"boolean"}}` +
		`},"required":["e","name","ptr","list","arr","bytes","map","when","raw","any","small","f","str","NoTag","int_keys"],` +
		`"additionalProperties":false}`
	if string(got) != want {
		t.Errorf("schema mismatch\n got: %s\nwant: %s", got, want)
	}
}

type cyclic struct {
	Next *cyclic `json:"next"`
}

type cyclicSlice struct {
	Kids []cyclicSlice `json:"kids"`
}

type badTag struct {
	X int `jsonschema:""`
}

func TestInferErrors(t *testing.T) {
	cases := map[string]func() error{
		"pointer cycle": func() error { _, err := For[cyclic](nil); return err },
		"slice cycle":   func() error { _, err := For[cyclicSlice](nil); return err },
		"empty tag":     func() error { _, err := For[badTag](nil); return err },
		"chan":          func() error { _, err := For[chan int](nil); return err },
		"func field":    func() error { _, err := For[struct{ F func() }](nil); return err },
		"bad map key":   func() error { _, err := For[map[[2]int]int](nil); return err },
	}
	for name, fn := range cases {
		if fn() == nil {
			t.Errorf("%s: expected error", name)
		}
	}
}

func TestInferRepeatedTypeIsNotCycle(t *testing.T) {
	type pair struct {
		A inner  `json:"a"`
		B *inner `json:"b"`
	}
	if _, err := For[pair](nil); err != nil {
		t.Fatal(err)
	}
}

func TestOverrides(t *testing.T) {
	type wrap struct {
		T  inner  `json:"t"`
		PT *inner `json:"pt"`
	}
	ref := &Schema{Ref: "#/components/schemas/Inner"}
	str := &Schema{Type: "string"}
	s, err := For[wrap](&ForOptions{TypeSchemas: map[reflect.Type]*Schema{reflect.TypeFor[inner](): str}})
	if err != nil {
		t.Fatal(err)
	}
	if got := mustJSON(s.Properties["pt"]); got != `{"type":["null","string"]}` {
		t.Errorf("pointer override: %s", got)
	}
	s, err = For[wrap](&ForOptions{TypeSchemas: map[reflect.Type]*Schema{reflect.TypeFor[inner](): ref}})
	if err != nil {
		t.Fatal(err)
	}
	if s.Properties["t"].Ref != ref.Ref || s.Properties["t"] == ref {
		t.Error("override must be a clone")
	}
}

func TestMarshalRoundTrip(t *testing.T) {
	s, err := For[sample](nil)
	if err != nil {
		t.Fatal(err)
	}
	s.Enum = []any{json.Number("1"), "a", nil}
	s.AnyOf = []*Schema{{Type: "string"}, {Type: "null"}}
	s.Pattern, s.MinLength, s.Title = "^a", new(1), "T"
	raw, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	var back Schema
	if err := json.Unmarshal(raw, &back); err != nil {
		t.Fatal(err)
	}
	if !Equal(s, &back) {
		t.Errorf("round trip changed schema:\n%s\n%s", raw, mustJSON(&back))
	}
	if mustJSON(True()) != "true" || mustJSON(False()) != "false" {
		t.Error("boolean schemas")
	}
	if err := json.Unmarshal([]byte(`{"oneOf":[]}`), &back); err == nil {
		t.Error("unknown keyword must be rejected")
	}
	if err := json.Unmarshal([]byte(`false`), &back); err != nil || !back.IsFalse() {
		t.Error("false schema")
	}
	c := s.Clone()
	c.Properties["name"].Description = "changed"
	*c.MinLength = 9
	if s.Properties["name"].Description != "the name" || *s.MinLength != 1 {
		t.Error("Clone is shallow")
	}
}

func TestCheck(t *testing.T) {
	bad := []*Schema{
		{Ref: "#/x"},
		{Type: "string", Types: []string{"null"}},
		{Type: "tuple"},
		{Pattern: "("},
		{Type: "object", Properties: map[string]*Schema{"a": {Type: "bogus"}}},
		{Items: &Schema{Ref: "#"}},
	}
	for i, s := range bad {
		if err := s.Check(); !errors.Is(err, ErrUnsupported) {
			t.Errorf("%d: want ErrUnsupported, got %v", i, err)
		}
	}
	s, _ := For[sample](nil)
	if err := s.Check(); err != nil {
		t.Error(err)
	}
}

func TestValidate(t *testing.T) {
	type in struct {
		Name  string          `json:"name"`
		Level int             `json:"level"`
		Ratio float64         `json:"ratio,omitempty"`
		Tags  []string        `json:"tags,omitempty"`
		Small int8            `json:"small,omitempty"`
		Ptr   *bool           `json:"ptr,omitempty"`
		Meta  map[string]int  `json:"meta,omitempty"`
		Sub   *inner          `json:"sub,omitempty"`
		Raw   json.RawMessage `json:"raw,omitempty"`
	}
	s, err := For[in](nil)
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		json, ptr, msg string // msg empty → valid
	}{
		{`{"name":"a","level":1}`, "", ""},
		{`{"name":"a","level":1.0}`, "", ""},
		{`{"name":"a","level":1e2,"ratio":0.5}`, "", ""},
		{`{"name":"a","level":1,"tags":null,"ptr":null,"sub":null,"raw":{"x":[1]}}`, "", ""},
		{`{"name":"a","level":1,"meta":{"k":3},"sub":{"a":"b"},"tags":["x"]}`, "", ""},
		{`{"name":"a","level":99999999999999999999}`, "", ""},
		{`{"name":"a"}`, "(root)", `missing required property "level"`},
		{`{"name":"a","level":1.5}`, "/level", "got number, want integer"},
		{`{"name":1,"level":1}`, "/name", "got integer, want string"},
		{`{"name":"a","level":1,"x":1,"b":2}`, "(root)", `unexpected additional properties ["b","x"]`},
		{`{"name":"a","level":1,"small":200}`, "/small", "greater than the maximum 127"},
		{`{"name":"a","level":1,"tags":["x",2]}`, "/tags/1", "want string"},
		{`{"name":"a","level":1,"meta":{"a/b":"s"}}`, "/meta/a~1b", "want integer"},
		{`{"name":"a","level":1,"sub":{"a":"b","c":1}}`, "/sub", `unexpected additional properties ["c"]`},
		{`[]`, "(root)", "got array, want object"},
		{`null`, "(root)", "got null, want object"},
		{`{"name":"a","level":1} {}`, "(root)", "trailing data"},
		{`{"name":`, "(root)", "invalid JSON"},
	}
	for _, c := range cases {
		err := s.ValidateJSON([]byte(c.json))
		if c.msg == "" {
			if err != nil {
				t.Errorf("%s: unexpected error %v", c.json, err)
			}
			continue
		}
		if _, ok := errors.AsType[*ValidationError](err); !ok {
			t.Errorf("%s: want ValidationError, got %v", c.json, err)
			continue
		}
		if !strings.HasPrefix(err.Error(), c.ptr+": ") || !strings.Contains(err.Error(), c.msg) {
			t.Errorf("%s: got %q, want %s: …%s…", c.json, err, c.ptr, c.msg)
		}
	}
}

func TestValidateKeywords(t *testing.T) {
	cases := []struct {
		s     *Schema
		value string
		ok    bool
	}{
		{&Schema{Enum: []any{"a", json.Number("1")}}, `1.0`, true},
		{&Schema{Enum: []any{"a", json.Number("1")}}, `"b"`, false},
		{&Schema{Type: "string", MinLength: new(2)}, `"ñ"`, false},
		{&Schema{Type: "string", MaxLength: new(1)}, `"ñ"`, true},
		{&Schema{Type: "string", Pattern: "^[a-z]+$"}, `"abc"`, true},
		{&Schema{Type: "string", Pattern: "^[a-z]+$"}, `"aB"`, false},
		{&Schema{Type: "number", Minimum: new(float64(1))}, `0.5`, false},
		{&Schema{Type: "array", MinItems: new(1)}, `[]`, false},
		{&Schema{Type: "array", MaxItems: new(1)}, `[1,2]`, false},
		{&Schema{AnyOf: []*Schema{{Type: "string"}, {Type: "null"}}}, `null`, true},
		{&Schema{AnyOf: []*Schema{{Type: "string"}, {Type: "null"}}}, `1`, false},
		{&Schema{Not: &Schema{Type: "string"}}, `"x"`, false},
		{&Schema{Not: &Schema{Type: "string"}}, `1`, true},
		{&Schema{Type: "object", AdditionalProperties: &Schema{Type: "integer"}}, `{"a":"x"}`, false},
		{&Schema{Type: "object"}, `{"a":"x"}`, true},
		{True(), `{"anything":[1,"x",null]}`, true},
		{False(), `1`, false},
		{&Schema{Type: "number"}, `3`, true},
	}
	for i, c := range cases {
		err := c.s.ValidateJSON([]byte(c.value))
		if (err == nil) != c.ok {
			t.Errorf("%d: %s against %s: ok=%v, err=%v", i, c.value, mustJSON(c.s), c.ok, err)
		}
	}
}

func TestValidateGoValues(t *testing.T) {
	s := &Schema{Type: "integer"}
	for _, v := range []any{1, int64(2), 3.0, float32(4)} {
		if err := s.Validate(v); err != nil {
			t.Errorf("%T: %v", v, err)
		}
	}
	if err := s.Validate(struct{}{}); err == nil {
		t.Error("unsupported Go value accepted")
	}
}

// FuzzValidateJSON checks that validation never panics, that validating raw
// JSON agrees with validating the value decoded by encoding/json, and that
// whatever the schema accepts (written with integer literals only) decodes
// strictly into the Go type the schema was inferred from.
func FuzzValidateJSON(f *testing.F) {
	type target struct {
		N int32    `json:"n"`
		S string   `json:"s,omitempty"`
		L []uint16 `json:"l,omitempty"`
		P *inner   `json:"p,omitempty"`
	}
	s, err := For[target](nil)
	if err != nil {
		f.Fatal(err)
	}
	for _, seed := range []string{`{"n":1}`, `{"n":1,"l":[1,70000]}`, `{"n":-1,"p":{"a":"x"}}`, `{"n":"1"}`, `[]`, `1e400`, `{"n":1,"x":2}`, `{"n":1.0}`} {
		f.Add([]byte(seed))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		err := s.ValidateJSON(data)
		var v any
		if json.Unmarshal(data, &v) == nil {
			if verr := s.Validate(v); (verr == nil) != (err == nil) {
				t.Fatalf("%q: ValidateJSON=%v, Validate=%v", data, err, verr)
			}
		}
		// JSON Schema treats 1.0 as an integer while encoding/json does not;
		// the registry decodes strictly after validation, so skip those.
		if err != nil || bytes.ContainsAny(data, ".eE") {
			return
		}
		var out target
		dec := json.NewDecoder(bytes.NewReader(data))
		dec.DisallowUnknownFields()
		if derr := dec.Decode(&out); derr != nil {
			t.Fatalf("schema accepted %q but strict decode failed: %v", data, derr)
		}
	})
}
