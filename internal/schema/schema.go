// Package schema implements the small subset of JSON Schema (2020-12) that
// Personal OS needs: inferring schemas from Go types (action inputs/outputs
// and wire types) and validating JSON values against them.
//
// It intentionally supports only the keywords the inference emits plus a few
// common constraints (enum, numeric bounds, string length/pattern, array
// length, anyOf, not). Unsupported keywords cannot be expressed by the Schema
// type, so they can never be silently ignored during validation.
package schema

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
)

// Schema is a JSON Schema node. Marshalling is deterministic: keys appear in
// a fixed order and object properties follow PropertyOrder (Go field order).
type Schema struct {
	Ref         string
	Type        string   // single type; mutually exclusive with Types
	Types       []string // multiple types, e.g. ["null","string"] for pointers
	Title       string
	Description string
	Enum        []any

	Minimum   *float64
	Maximum   *float64
	MinLength *int
	MaxLength *int
	Pattern   string

	Items    *Schema
	MinItems *int
	MaxItems *int

	Required             []string
	Properties           map[string]*Schema
	PropertyOrder        []string // marshalling order of Properties
	AdditionalProperties *Schema

	AnyOf  []*Schema
	Not    *Schema
	Format string
}

// True returns a schema that accepts any value (marshals as true).
func True() *Schema { return &Schema{} }

// False returns a schema that rejects every value (marshals as false).
func False() *Schema { return &Schema{Not: &Schema{}} }

// IsFalse reports whether s is the canonical false schema.
func (s *Schema) IsFalse() bool {
	return s != nil && s.Not != nil && s.Not.isEmpty() && s.withoutNot().isEmpty()
}

func (s *Schema) withoutNot() *Schema {
	c := *s
	c.Not = nil
	return &c
}

func (s *Schema) isEmpty() bool {
	return s.Ref == "" && s.Type == "" && len(s.Types) == 0 && s.Title == "" && s.Description == "" &&
		s.Enum == nil && s.Minimum == nil && s.Maximum == nil && s.MinLength == nil && s.MaxLength == nil &&
		s.Pattern == "" && s.Items == nil && s.MinItems == nil && s.MaxItems == nil && s.Required == nil &&
		s.Properties == nil && s.AdditionalProperties == nil && s.AnyOf == nil && s.Not == nil && s.Format == ""
}

// Clone returns a deep copy.
func (s *Schema) Clone() *Schema {
	if s == nil {
		return nil
	}
	c := *s
	c.Types = slices.Clone(s.Types)
	c.Enum = slices.Clone(s.Enum)
	c.Required = slices.Clone(s.Required)
	c.PropertyOrder = slices.Clone(s.PropertyOrder)
	c.Minimum, c.Maximum = clonePtr(s.Minimum), clonePtr(s.Maximum)
	c.MinLength, c.MaxLength = clonePtr(s.MinLength), clonePtr(s.MaxLength)
	c.MinItems, c.MaxItems = clonePtr(s.MinItems), clonePtr(s.MaxItems)
	c.Items = s.Items.Clone()
	c.AdditionalProperties = s.AdditionalProperties.Clone()
	c.Not = s.Not.Clone()
	if s.Properties != nil {
		c.Properties = make(map[string]*Schema, len(s.Properties))
		for k, v := range s.Properties {
			c.Properties[k] = v.Clone()
		}
	}
	if s.AnyOf != nil {
		c.AnyOf = make([]*Schema, len(s.AnyOf))
		for i, a := range s.AnyOf {
			c.AnyOf[i] = a.Clone()
		}
	}
	return &c
}

func clonePtr[T any](p *T) *T {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

// orderedKeys returns property names in PropertyOrder first, then any
// remaining names sorted.
func (s *Schema) orderedKeys() []string {
	keys := make([]string, 0, len(s.Properties))
	seen := make(map[string]bool, len(s.Properties))
	for _, k := range s.PropertyOrder {
		if _, ok := s.Properties[k]; ok && !seen[k] {
			keys = append(keys, k)
			seen[k] = true
		}
	}
	rest := make([]string, 0)
	for k := range s.Properties {
		if !seen[k] {
			rest = append(rest, k)
		}
	}
	slices.Sort(rest)
	return append(keys, rest...)
}

// MarshalJSON emits keys in a stable order: type, properties, items, then
// the remaining keywords. {} marshals as true and {"not":{}} as false.
func (s *Schema) MarshalJSON() ([]byte, error) {
	if s.isEmpty() {
		return []byte("true"), nil
	}
	if s.IsFalse() {
		return []byte("false"), nil
	}
	var b bytes.Buffer
	b.WriteByte('{')
	first := true
	field := func(key string, v any) error {
		raw, err := json.Marshal(v)
		if err != nil {
			return fmt.Errorf("schema keyword %s: %w", key, err)
		}
		if !first {
			b.WriteByte(',')
		}
		first = false
		k, _ := json.Marshal(key)
		b.Write(k)
		b.WriteByte(':')
		b.Write(raw)
		return nil
	}
	type kv struct {
		key string
		val any
		ok  bool
	}
	var typ any
	switch {
	case len(s.Types) > 0:
		typ = s.Types
	case s.Type != "":
		typ = s.Type
	}
	fields := []kv{
		{"type", typ, typ != nil},
		{"properties", orderedProps{s}, s.Properties != nil},
		{"items", s.Items, s.Items != nil},
		{"$ref", s.Ref, s.Ref != ""},
		{"title", s.Title, s.Title != ""},
		{"description", s.Description, s.Description != ""},
		{"enum", s.Enum, s.Enum != nil},
		{"minimum", s.Minimum, s.Minimum != nil},
		{"maximum", s.Maximum, s.Maximum != nil},
		{"minLength", s.MinLength, s.MinLength != nil},
		{"maxLength", s.MaxLength, s.MaxLength != nil},
		{"pattern", s.Pattern, s.Pattern != ""},
		{"minItems", s.MinItems, s.MinItems != nil},
		{"maxItems", s.MaxItems, s.MaxItems != nil},
		{"required", s.Required, len(s.Required) > 0},
		{"additionalProperties", s.AdditionalProperties, s.AdditionalProperties != nil},
		{"anyOf", s.AnyOf, len(s.AnyOf) > 0},
		{"not", s.Not, s.Not != nil},
		{"format", s.Format, s.Format != ""},
	}
	for _, f := range fields {
		if !f.ok {
			continue
		}
		if err := field(f.key, f.val); err != nil {
			return nil, err
		}
	}
	b.WriteByte('}')
	return b.Bytes(), nil
}

type orderedProps struct{ s *Schema }

func (o orderedProps) MarshalJSON() ([]byte, error) {
	var b bytes.Buffer
	b.WriteByte('{')
	for i, k := range o.s.orderedKeys() {
		if i > 0 {
			b.WriteByte(',')
		}
		kb, _ := json.Marshal(k)
		vb, err := json.Marshal(o.s.Properties[k])
		if err != nil {
			return nil, err
		}
		b.Write(kb)
		b.WriteByte(':')
		b.Write(vb)
	}
	b.WriteByte('}')
	return b.Bytes(), nil
}

// UnmarshalJSON parses the subset produced by MarshalJSON (also accepts the
// boolean schemas true/false). Unknown keywords are rejected so a schema can
// never claim a constraint the validator would ignore.
func (s *Schema) UnmarshalJSON(data []byte) error {
	data = bytes.TrimSpace(data)
	switch string(data) {
	case "true":
		*s = Schema{}
		return nil
	case "false":
		*s = *False()
		return nil
	}
	var raw map[string]json.RawMessage
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	if err := dec.Decode(&raw); err != nil {
		return err
	}
	*s = Schema{}
	for k, v := range raw {
		var err error
		switch k {
		case "type":
			if len(v) > 0 && v[0] == '[' {
				err = json.Unmarshal(v, &s.Types)
			} else {
				err = json.Unmarshal(v, &s.Type)
			}
		case "properties":
			err = s.unmarshalProperties(v)
		case "items":
			err = json.Unmarshal(v, &s.Items)
		case "$ref":
			err = json.Unmarshal(v, &s.Ref)
		case "title":
			err = json.Unmarshal(v, &s.Title)
		case "description":
			err = json.Unmarshal(v, &s.Description)
		case "enum":
			d := json.NewDecoder(bytes.NewReader(v))
			d.UseNumber()
			err = d.Decode(&s.Enum)
		case "minimum":
			err = json.Unmarshal(v, &s.Minimum)
		case "maximum":
			err = json.Unmarshal(v, &s.Maximum)
		case "minLength":
			err = json.Unmarshal(v, &s.MinLength)
		case "maxLength":
			err = json.Unmarshal(v, &s.MaxLength)
		case "pattern":
			err = json.Unmarshal(v, &s.Pattern)
		case "minItems":
			err = json.Unmarshal(v, &s.MinItems)
		case "maxItems":
			err = json.Unmarshal(v, &s.MaxItems)
		case "required":
			err = json.Unmarshal(v, &s.Required)
		case "additionalProperties":
			err = json.Unmarshal(v, &s.AdditionalProperties)
		case "anyOf":
			err = json.Unmarshal(v, &s.AnyOf)
		case "not":
			err = json.Unmarshal(v, &s.Not)
		case "format":
			err = json.Unmarshal(v, &s.Format)
		default:
			return fmt.Errorf("unsupported schema keyword %q", k)
		}
		if err != nil {
			return fmt.Errorf("schema keyword %s: %w", k, err)
		}
	}
	return nil
}

func (s *Schema) unmarshalProperties(v json.RawMessage) error {
	dec := json.NewDecoder(bytes.NewReader(v))
	tok, err := dec.Token()
	if err != nil {
		return err
	}
	if d, ok := tok.(json.Delim); !ok || d != '{' {
		return errors.New("properties must be an object")
	}
	s.Properties = map[string]*Schema{}
	for dec.More() {
		kt, err := dec.Token()
		if err != nil {
			return err
		}
		key, _ := kt.(string)
		var p Schema
		if err := dec.Decode(&p); err != nil {
			return err
		}
		s.Properties[key] = &p
		s.PropertyOrder = append(s.PropertyOrder, key)
	}
	_, err = dec.Token()
	return err
}

// Equal reports whether two schemas marshal identically.
func Equal(a, b *Schema) bool {
	ja, err1 := json.Marshal(a)
	jb, err2 := json.Marshal(b)
	return err1 == nil && err2 == nil && bytes.Equal(ja, jb)
}
