// Package yamlx reads YAML 1.2 into JSON. YAML 1.1 readers turn keys and
// values such as Y, no or on into booleans, which breaks env variable names.
package yamlx

import (
	"encoding/json"
	"fmt"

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
