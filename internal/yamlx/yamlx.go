// Package yamlx reads YAML 1.2 into JSON. YAML 1.1 readers turn keys and
// values such as Y, no or on into booleans, which breaks env variable names.
package yamlx

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

// ToJSON converts one YAML 1.2 document (or JSON) to JSON.
func ToJSON(b []byte) ([]byte, error) {
	var v any
	if err := yaml.Unmarshal(b, &v); err != nil {
		return nil, err
	}
	return json.Marshal(clean(v))
}

// ToJSONAll converts a stream of YAML 1.2 documents (separated by ---)
// to JSON, one per document; empty documents are skipped. At most max
// documents are read (an error past it).
func ToJSONAll(b []byte, max int) ([][]byte, error) {
	dec := yaml.NewDecoder(bytes.NewReader(b))
	var out [][]byte
	for i := 1; ; i++ {
		var v any
		err := dec.Decode(&v)
		if err == io.EOF {
			return out, nil
		}
		if err != nil {
			return nil, fmt.Errorf("document %d: %w", i, err)
		}
		if v == nil {
			continue
		}
		if len(out) >= max {
			return nil, fmt.Errorf("more than %d documents", max)
		}
		js, err := json.Marshal(clean(v))
		if err != nil {
			return nil, fmt.Errorf("document %d: %w", i, err)
		}
		out = append(out, js)
	}
}

func clean(v any) any {
	switch x := v.(type) {
	case map[string]any:
		for k, e := range x {
			x[k] = clean(e)
		}
		return x
	case map[any]any:
		m := make(map[string]any, len(x))
		for k, e := range x {
			m[fmt.Sprint(k)] = clean(e)
		}
		return m
	case []any:
		for i, e := range x {
			x[i] = clean(e)
		}
	}
	return v
}

// FromJSON writes a JSON document as YAML: keys sorted, two-space indent.
// Every value reads back as itself with ToJSON (and YAML 1.1 readers):
// control characters (DEL, C1, a NEL that YAML 1.1 reads as a line break)
// are escaped, words such as on or y and the merge key << are quoted,
// numbers keep their text, and a multi-line string is a literal block
// only when that block reads back as the same string. A conversion through a YAML 1.1 library
// refused DEL and folded NEL into a space; yaml.v3's own choice of a
// literal block loses a leading line break.
func FromJSON(js []byte) ([]byte, error) {
	d := json.NewDecoder(bytes.NewReader(js))
	d.UseNumber()
	var v any
	if err := d.Decode(&v); err != nil {
		return nil, err
	}
	var b bytes.Buffer
	e := yaml.NewEncoder(&b)
	e.SetIndent(2)
	if err := e.Encode(toNode(v)); err != nil {
		return nil, err
	}
	if err := e.Close(); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

func scalar(tag, value string) *yaml.Node {
	return &yaml.Node{Kind: yaml.ScalarNode, Tag: tag, Value: value}
}

func toNode(v any) *yaml.Node {
	switch x := v.(type) {
	case nil:
		return scalar("!!null", "null")
	case bool:
		return scalar("!!bool", strconv.FormatBool(x))
	case json.Number:
		if _, err := strconv.ParseInt(string(x), 10, 64); err == nil {
			return scalar("!!int", string(x))
		}
		if _, err := strconv.ParseUint(string(x), 10, 64); err == nil {
			return scalar("!!int", string(x))
		}
		return scalar("!!float", string(x))
	case string:
		n := scalar("!!str", x)
		switch {
		case strings.Contains(x, "\n"):
			n.Style = yaml.DoubleQuotedStyle
			if literalKeeps(x) {
				n.Style = yaml.LiteralStyle
			}
		case oldBool(x) || x == "<<": // "<<" is the merge key
			n.Style = yaml.DoubleQuotedStyle
		}
		return n
	case []any:
		n := &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"}
		for _, e := range x {
			n.Content = append(n.Content, toNode(e))
		}
		return n
	case map[string]any:
		n := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			n.Content = append(n.Content, toNode(k), toNode(x[k]))
		}
		return n
	}
	return scalar("!!str", fmt.Sprint(v))
}

// literalKeeps: s written as a literal block reads back as s.
func literalKeeps(s string) bool {
	out, err := yaml.Marshal(&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: s, Style: yaml.LiteralStyle})
	if err != nil {
		return false
	}
	var back string
	return yaml.Unmarshal(out, &back) == nil && back == s
}

// oldBool: s is a boolean in YAML 1.1 (a string in YAML 1.2).
func oldBool(s string) bool {
	switch s {
	case "y", "Y", "yes", "Yes", "YES", "n", "N", "no", "No", "NO", "on", "On", "ON", "off", "Off", "OFF":
		return true
	}
	return false
}
