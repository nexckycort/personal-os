package schema

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"
)

// ValidationError describes the first violation found, located by a JSON
// Pointer (RFC 6901) into the instance.
type ValidationError struct {
	Pointer string // "" is the root
	Message string
}

func (e *ValidationError) Error() string {
	p := e.Pointer
	if p == "" {
		p = "(root)"
	}
	return p + ": " + e.Message
}

// Check verifies that s only uses constructs the validator understands
// (resolvable patterns, no unresolved $ref). Call it once at registration.
func (s *Schema) Check() error {
	if s == nil {
		return nil
	}
	if s.Ref != "" {
		return fmt.Errorf("%w: $ref %q cannot be validated", ErrUnsupported, s.Ref)
	}
	if s.Type != "" && len(s.Types) > 0 {
		return fmt.Errorf("%w: both type and types set", ErrUnsupported)
	}
	for _, t := range append(slices.Clone(s.Types), s.Type) {
		switch t {
		case "", "null", "boolean", "integer", "number", "string", "array", "object":
		default:
			return fmt.Errorf("%w: unknown type %q", ErrUnsupported, t)
		}
	}
	if s.Pattern != "" {
		if _, err := compilePattern(s.Pattern); err != nil {
			return fmt.Errorf("%w: pattern %q: %w", ErrUnsupported, s.Pattern, err)
		}
	}
	subs := []*Schema{s.Items, s.AdditionalProperties, s.Not}
	subs = append(subs, s.AnyOf...)
	for _, k := range s.orderedKeys() {
		subs = append(subs, s.Properties[k])
	}
	for _, sub := range subs {
		if err := sub.Check(); err != nil {
			return err
		}
	}
	return nil
}

// ValidateJSON decodes raw (preserving number precision) and validates it.
func (s *Schema) ValidateJSON(raw []byte) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return &ValidationError{Message: "invalid JSON: " + err.Error()}
	}
	if dec.More() {
		return &ValidationError{Message: "trailing data after JSON value"}
	}
	return s.Validate(v)
}

// Validate checks a decoded JSON value (as produced by encoding/json into
// any; json.Number and float64 are both accepted for numbers).
func (s *Schema) Validate(v any) error { return s.validate(v, "") }

func (s *Schema) validate(v any, ptr string) error {
	if s == nil {
		return nil
	}
	fail := func(format string, args ...any) error {
		return &ValidationError{Pointer: ptr, Message: fmt.Sprintf(format, args...)}
	}
	if s.IsFalse() {
		return fail("no value is allowed here")
	}
	if s.Ref != "" {
		return fail("cannot validate unresolved $ref %q", s.Ref)
	}

	kind, num, err := jsonKind(v)
	if err != nil {
		return fail("%v", err)
	}
	if types := s.allowedTypes(); len(types) > 0 && !typeMatches(types, kind, num) {
		return fail("got %s, want %s", kind, strings.Join(types, " or "))
	}
	if s.Enum != nil {
		ok := false
		for _, e := range s.Enum {
			if jsonEqual(e, v) {
				ok = true
				break
			}
		}
		if !ok {
			return fail("value is not one of the allowed values %s", mustJSON(s.Enum))
		}
	}

	switch kind {
	case "number", "integer":
		if s.Minimum != nil && num < *s.Minimum {
			return fail("%v is less than the minimum %v", num, *s.Minimum)
		}
		if s.Maximum != nil && num > *s.Maximum {
			return fail("%v is greater than the maximum %v", num, *s.Maximum)
		}
	case "string":
		str, _ := v.(string)
		n := utf8.RuneCountInString(str)
		if s.MinLength != nil && n < *s.MinLength {
			return fail("string is shorter than %d characters", *s.MinLength)
		}
		if s.MaxLength != nil && n > *s.MaxLength {
			return fail("string is longer than %d characters", *s.MaxLength)
		}
		if s.Pattern != "" {
			re, err := compilePattern(s.Pattern)
			if err != nil {
				return fail("invalid pattern %q", s.Pattern)
			}
			if !re.MatchString(str) {
				return fail("string does not match pattern %q", s.Pattern)
			}
		}
	case "array":
		arr, _ := v.([]any)
		if s.MinItems != nil && len(arr) < *s.MinItems {
			return fail("array has fewer than %d items", *s.MinItems)
		}
		if s.MaxItems != nil && len(arr) > *s.MaxItems {
			return fail("array has more than %d items", *s.MaxItems)
		}
		if s.Items != nil {
			for i, item := range arr {
				if err := s.Items.validate(item, ptr+"/"+strconv.Itoa(i)); err != nil {
					return err
				}
			}
		}
	case "object":
		obj, _ := v.(map[string]any)
		for _, r := range s.Required {
			if _, ok := obj[r]; !ok {
				return fail("missing required property %q", r)
			}
		}
		var extra []string
		for k, pv := range obj {
			child := ptr + "/" + escapePointer(k)
			if ps, ok := s.Properties[k]; ok {
				if err := ps.validate(pv, child); err != nil {
					return err
				}
				continue
			}
			if s.AdditionalProperties == nil {
				continue
			}
			if s.AdditionalProperties.IsFalse() {
				extra = append(extra, k)
				continue
			}
			if err := s.AdditionalProperties.validate(pv, child); err != nil {
				return err
			}
		}
		if len(extra) > 0 {
			slices.Sort(extra)
			return fail("unexpected additional properties %s", mustJSON(extra))
		}
	}

	if len(s.AnyOf) > 0 {
		var errs []error
		for _, a := range s.AnyOf {
			err := a.validate(v, ptr)
			if err == nil {
				errs = nil
				break
			}
			errs = append(errs, err)
		}
		if errs != nil {
			return fail("value matches none of the anyOf alternatives (%v)", errors.Join(errs...))
		}
	}
	if s.Not != nil && !s.Not.isEmpty() {
		if s.Not.validate(v, ptr) == nil {
			return fail("value matches a forbidden schema")
		}
	}
	return nil
}

func (s *Schema) allowedTypes() []string {
	if s.Type != "" {
		return []string{s.Type}
	}
	return s.Types
}

func typeMatches(types []string, kind string, num float64) bool {
	for _, t := range types {
		switch {
		case t == kind:
			return true
		case t == "number" && kind == "integer":
			return true
		case t == "integer" && kind == "number" && num == math.Trunc(num) && !math.IsInf(num, 0):
			return true
		}
	}
	return false
}

// jsonKind classifies a decoded JSON value. Integral numbers are "integer".
func jsonKind(v any) (kind string, num float64, err error) {
	switch x := v.(type) {
	case nil:
		return "null", 0, nil
	case bool:
		return "boolean", 0, nil
	case string:
		return "string", 0, nil
	case []any:
		return "array", 0, nil
	case map[string]any:
		return "object", 0, nil
	case json.Number:
		if i, err := x.Int64(); err == nil {
			return "integer", float64(i), nil
		}
		f, err := x.Float64()
		if err != nil {
			return "", 0, fmt.Errorf("invalid number %q", x.String())
		}
		if f == math.Trunc(f) && !strings.ContainsAny(x.String(), ".eE") {
			return "integer", f, nil // integer literal beyond int64 range
		}
		return "number", f, nil
	case float64:
		if x == math.Trunc(x) && !math.IsInf(x, 0) {
			return "integer", x, nil
		}
		return "number", x, nil
	case float32:
		return jsonKind(float64(x))
	case int:
		return "integer", float64(x), nil
	case int64:
		return "integer", float64(x), nil
	default:
		return "", 0, fmt.Errorf("unsupported Go value of type %T", v)
	}
}

func jsonEqual(a, b any) bool {
	ja, err1 := canonical(a)
	jb, err2 := canonical(b)
	return err1 == nil && err2 == nil && bytes.Equal(ja, jb)
}

// canonical re-encodes a value so that 1, 1.0 and json.Number("1") compare equal.
func canonical(v any) ([]byte, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	var x any
	if err := json.Unmarshal(raw, &x); err != nil {
		return nil, err
	}
	return json.Marshal(x)
}

func mustJSON(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return fmt.Sprint(v)
	}
	return string(b)
}

func escapePointer(s string) string {
	return strings.ReplaceAll(strings.ReplaceAll(s, "~", "~0"), "/", "~1")
}

var patterns sync.Map // string → *regexp.Regexp

func compilePattern(p string) (*regexp.Regexp, error) {
	if re, ok := patterns.Load(p); ok {
		return re.(*regexp.Regexp), nil
	}
	re, err := regexp.Compile(p)
	if err != nil {
		return nil, err
	}
	patterns.Store(p, re)
	return re, nil
}
