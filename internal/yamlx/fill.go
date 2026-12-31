package yamlx

import (
	"encoding/json"
	"regexp"
	"slices"
)

var varRe = regexp.MustCompile(`\$\$\{|\$\{([A-Za-z_][A-Za-z0-9_]*)\}`)

// Fill converts a YAML or JSON document to JSON and replaces ${NAME} in its
// string values with what lookup gives, so a value never has to be
// YAML-escaped; $${ stands for a literal ${. missing: the names lookup does
// not know, sorted.
func Fill(b []byte, lookup func(string) (string, bool)) (js []byte, missing []string, err error) {
	if js, err = ToJSON(b); err != nil {
		return nil, nil, err
	}
	var doc any
	if err := json.Unmarshal(js, &doc); err != nil {
		return nil, nil, err
	}
	var walk func(v any) any
	walk = func(v any) any {
		switch x := v.(type) {
		case string:
			return varRe.ReplaceAllStringFunc(x, func(m string) string {
				if m == "$${" {
					return "${"
				}
				name := m[2 : len(m)-1]
				val, ok := lookup(name)
				if !ok && !slices.Contains(missing, name) {
					missing = append(missing, name)
				}
				return val
			})
		case map[string]any:
			for k, e := range x {
				x[k] = walk(e)
			}
		case []any:
			for i, e := range x {
				x[i] = walk(e)
			}
		}
		return v
	}
	js, err = json.Marshal(walk(doc))
	slices.Sort(missing)
	return js, missing, err
}
