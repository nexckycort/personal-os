package schema

import (
	"encoding"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"reflect"
	"slices"
	"strings"
	"time"
)

// ForOptions configures inference.
type ForOptions struct {
	// TypeSchemas overrides the schema of specific types (cloned on use). A
	// pointer to an overridden type additionally allows null.
	TypeSchemas map[reflect.Type]*Schema
}

// For infers the schema of T.
func For[T any](opts *ForOptions) (*Schema, error) {
	return ForType(reflect.TypeFor[T](), opts)
}

// ForType infers the schema of t, following encoding/json conventions:
//   - struct fields use their json tag name; `json:"-"` and unexported fields
//     are skipped; embedded structs are flattened; fields without omitempty
//     or omitzero are required; structs reject additional properties;
//   - a `jsonschema:"..."` tag sets the property description;
//   - pointers and slices also accept null (nil marshals as null);
//   - []byte is a (base64) string, time.Time a date-time string, and types
//     implementing encoding.TextMarshaler or json.Marshaler (non-struct
//     JSON shape unknown) are strings / unconstrained respectively;
//   - interfaces and json.RawMessage are unconstrained;
//   - recursive named types are an error.
func ForType(t reflect.Type, opts *ForOptions) (*Schema, error) {
	var overrides map[reflect.Type]*Schema
	if opts != nil {
		overrides = opts.TypeSchemas
	}
	return forType(t, map[reflect.Type]bool{}, overrides)
}

var (
	timeType          = reflect.TypeFor[time.Time]()
	rawMessageType    = reflect.TypeFor[json.RawMessage]()
	textMarshalerType = reflect.TypeFor[encoding.TextMarshaler]()
	jsonMarshalerType = reflect.TypeFor[json.Marshaler]()
)

func forType(t reflect.Type, seen map[reflect.Type]bool, overrides map[reflect.Type]*Schema) (*Schema, error) {
	allowNull := false
	for t.Kind() == reflect.Pointer {
		allowNull = true
		t = t.Elem()
	}
	if t.Name() != "" {
		if seen[t] {
			return nil, fmt.Errorf("cycle detected for type %v", t)
		}
		seen[t] = true
		defer delete(seen, t)
	}
	if o := overrides[t]; o != nil {
		c := o.Clone()
		if allowNull {
			switch {
			case c.Type != "":
				c.Types, c.Type = []string{"null", c.Type}, ""
			case !slices.Contains(c.Types, "null"):
				c.Types = append([]string{"null"}, c.Types...)
			}
		}
		return c, nil
	}

	s, err := baseSchema(t, seen, overrides)
	if err != nil {
		return nil, err
	}
	if allowNull && s.Type != "" {
		s.Types, s.Type = []string{"null", s.Type}, ""
	}
	return s, nil
}

func baseSchema(t reflect.Type, seen map[reflect.Type]bool, overrides map[reflect.Type]*Schema) (*Schema, error) {
	switch {
	case t == timeType:
		return &Schema{Type: "string", Format: "date-time"}, nil
	case t == rawMessageType:
		return &Schema{}, nil
	case t.Kind() != reflect.String && (t.Implements(textMarshalerType) || reflect.PointerTo(t).Implements(textMarshalerType)) &&
		!t.Implements(jsonMarshalerType) && !reflect.PointerTo(t).Implements(jsonMarshalerType):
		return &Schema{Type: "string"}, nil
	case t.Kind() != reflect.Struct && t.Kind() != reflect.Interface && (t.Implements(jsonMarshalerType) || reflect.PointerTo(t).Implements(jsonMarshalerType)):
		return &Schema{}, nil // custom JSON shape: unconstrained
	}

	s := &Schema{}
	switch t.Kind() {
	case reflect.Bool:
		s.Type = "boolean"
	case reflect.Int, reflect.Int64:
		s.Type = "integer"
	case reflect.Uint, reflect.Uint64, reflect.Uintptr:
		s.Type, s.Minimum = "integer", new(float64(0))
	case reflect.Int8:
		s.Type, s.Minimum, s.Maximum = "integer", new(float64(math.MinInt8)), new(float64(math.MaxInt8))
	case reflect.Uint8:
		s.Type, s.Minimum, s.Maximum = "integer", new(float64(0)), new(float64(math.MaxUint8))
	case reflect.Int16:
		s.Type, s.Minimum, s.Maximum = "integer", new(float64(math.MinInt16)), new(float64(math.MaxInt16))
	case reflect.Uint16:
		s.Type, s.Minimum, s.Maximum = "integer", new(float64(0)), new(float64(math.MaxUint16))
	case reflect.Int32:
		s.Type, s.Minimum, s.Maximum = "integer", new(float64(math.MinInt32)), new(float64(math.MaxInt32))
	case reflect.Uint32:
		s.Type, s.Minimum, s.Maximum = "integer", new(float64(0)), new(float64(math.MaxUint32))
	case reflect.Float32, reflect.Float64:
		s.Type = "number"
	case reflect.String:
		s.Type = "string"
	case reflect.Interface:
		// unconstrained
	case reflect.Map:
		k := t.Key()
		if k.Kind() != reflect.String && !k.Implements(textMarshalerType) && !isIntKind(k.Kind()) {
			return nil, fmt.Errorf("unsupported map key type %v", k)
		}
		v, err := forType(t.Elem(), seen, overrides)
		if err != nil {
			return nil, fmt.Errorf("map value of %v: %w", t, err)
		}
		s.Type, s.AdditionalProperties = "object", v
	case reflect.Slice, reflect.Array:
		if t.Elem().Kind() == reflect.Uint8 && t.Kind() == reflect.Slice && !t.Elem().Implements(textMarshalerType) {
			s.Types = []string{"null", "string"} // encoding/json: base64 string, nil → null
			return s, nil
		}
		items, err := forType(t.Elem(), seen, overrides)
		if err != nil {
			return nil, fmt.Errorf("element of %v: %w", t, err)
		}
		s.Items = items
		if t.Kind() == reflect.Slice {
			s.Types = []string{"null", "array"}
		} else {
			s.Type, s.MinItems, s.MaxItems = "array", new(t.Len()), new(t.Len())
		}
	case reflect.Struct:
		if err := structSchema(s, t, seen, overrides); err != nil {
			return nil, err
		}
	default:
		return nil, fmt.Errorf("type %v is unsupported", t)
	}
	return s, nil
}

func isIntKind(k reflect.Kind) bool {
	switch k {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return true
	}
	return false
}

func structSchema(s *Schema, t reflect.Type, seen map[reflect.Type]bool, overrides map[reflect.Type]*Schema) error {
	s.Type = "object"
	s.AdditionalProperties = False()
	for _, f := range reflect.VisibleFields(t) {
		if f.Anonymous {
			continue // promoted fields are visited individually
		}
		name, opts, skip := jsonField(f)
		if skip {
			continue
		}
		fs, err := forType(f.Type, seen, overrides)
		if err != nil {
			return err
		}
		if opts["string"] {
			switch fs.Type {
			case "integer", "number", "boolean":
				fs.Type = "string"
			}
		}
		if tag, ok := f.Tag.Lookup("jsonschema"); ok {
			if tag == "" {
				return fmt.Errorf("empty jsonschema tag on %s.%s", t, f.Name)
			}
			fs.Description = tag
		}
		if s.Properties == nil {
			s.Properties = map[string]*Schema{}
		}
		if _, dup := s.Properties[name]; dup {
			// Keep the last occurrence (matches the previous generator).
			s.PropertyOrder = slices.DeleteFunc(s.PropertyOrder, func(n string) bool { return n == name })
			s.Required = slices.DeleteFunc(s.Required, func(n string) bool { return n == name })
		}
		s.Properties[name] = fs
		s.PropertyOrder = append(s.PropertyOrder, name)
		if !opts["omitempty"] && !opts["omitzero"] {
			s.Required = append(s.Required, name)
		}
	}
	return nil
}

func jsonField(f reflect.StructField) (name string, opts map[string]bool, skip bool) {
	if !f.IsExported() {
		return "", nil, true
	}
	name = f.Name
	opts = map[string]bool{}
	tag, ok := f.Tag.Lookup("json")
	if !ok {
		return name, opts, false
	}
	n, rest, found := strings.Cut(tag, ",")
	if n == "-" && !found {
		return "", nil, true
	}
	if n != "" {
		name = n
	}
	for o := range strings.SplitSeq(rest, ",") {
		if o != "" {
			opts[o] = true
		}
	}
	return name, opts, false
}

// ErrUnsupported is returned by Check for schemas the validator cannot honour.
var ErrUnsupported = errors.New("unsupported schema")
