package contract

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

// jsonToYAML renders ordered JSON as block YAML at the given indent.
func jsonToYAML(w *strings.Builder, raw []byte, indent int) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	v, err := readOrdered(dec)
	if err != nil {
		return err
	}
	writeYAML(w, v, indent)
	return nil
}

type kv struct {
	k string
	v any
}

func readOrdered(dec *json.Decoder) (any, error) {
	t, err := dec.Token()
	if err != nil {
		return nil, err
	}
	switch d := t.(type) {
	case json.Delim:
		if d == '{' {
			var obj []kv
			for dec.More() {
				kt, err := dec.Token()
				if err != nil {
					return nil, err
				}
				v, err := readOrdered(dec)
				if err != nil {
					return nil, err
				}
				obj = append(obj, kv{kt.(string), v})
			}
			_, err := dec.Token()
			if obj == nil {
				obj = []kv{}
			}
			return obj, err
		}
		var arr []any
		for dec.More() {
			v, err := readOrdered(dec)
			if err != nil {
				return nil, err
			}
			arr = append(arr, v)
		}
		_, err := dec.Token()
		if arr == nil {
			arr = []any{}
		}
		return arr, err
	default:
		return t, nil
	}
}

func scalar(v any) string {
	switch x := v.(type) {
	case nil:
		return "null"
	case bool:
		return strconv.FormatBool(x)
	case json.Number:
		return x.String()
	case string:
		return strconv.Quote(x)
	}
	return fmt.Sprint(v)
}

func writeYAML(w *strings.Builder, v any, indent int) {
	pad := strings.Repeat(" ", indent)
	switch x := v.(type) {
	case []kv:
		if len(x) == 0 {
			w.WriteString(pad + "{}\n")
			return
		}
		for _, e := range x {
			key := e.k
			if strings.ContainsAny(key, "$:#") {
				key = strconv.Quote(key)
			}
			switch c := e.v.(type) {
			case []kv:
				if len(c) == 0 {
					fmt.Fprintf(w, "%s%s: {}\n", pad, key)
					continue
				}
				fmt.Fprintf(w, "%s%s:\n", pad, key)
				writeYAML(w, c, indent+2)
			case []any:
				if len(c) == 0 {
					fmt.Fprintf(w, "%s%s: []\n", pad, key)
					continue
				}
				fmt.Fprintf(w, "%s%s:\n", pad, key)
				writeYAML(w, c, indent+2)
			default:
				fmt.Fprintf(w, "%s%s: %s\n", pad, key, scalar(c))
			}
		}
	case []any:
		for _, e := range x {
			switch c := e.(type) {
			case []kv, []any:
				var sub strings.Builder
				writeYAML(&sub, c, indent+2)
				s := sub.String()
				w.WriteString(pad + "- " + strings.TrimPrefix(s, strings.Repeat(" ", indent+2)))
			default:
				fmt.Fprintf(w, "%s- %s\n", pad, scalar(c))
			}
		}
	default:
		fmt.Fprintf(w, "%s%s\n", pad, scalar(x))
	}
}
