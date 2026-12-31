package templates

import (
	"encoding/json"

	"github.com/pipozzz/flotila/internal/app"
)

// ReservedMB is the memory everything a template creates reserves, with its
// params left at their defaults: every instance of every service with its
// sidecars, and the add-ons. 0 when it cannot be worked out.
func (t *Template) ReservedMB() int {
	values := map[string]string{}
	for _, p := range t.Params {
		if p.Required && p.Default == "" && len(p.Options) == 0 {
			values[p.Name] = "x"
		}
	}
	dbs, apps, _, err := t.Expand("sample", values)
	if err != nil {
		return 0
	}
	mb := 0
	for _, raw := range dbs {
		var d app.Database
		if convert(raw, &d) != nil {
			return 0
		}
		d.Normalize()
		d.Defaults()
		mb += app.DBUsage(&d).MemoryMB
	}
	for _, raw := range apps {
		var a app.App
		if convert(raw, &a) != nil {
			return 0
		}
		svcs, _ := raw["services"].([]any)
		for i, sv := range svcs {
			if m, _ := sv.(map[string]any); m["count"] == nil && i < len(a.Services) {
				a.Services[i].Count = -1 // default, as PUT does
			}
		}
		a.Normalize()
		a.Defaults()
		for _, s := range a.Services {
			n := s.Count
			if s.Global() { // one per node; how many nodes is not the template's
				n = 1
			}
			mb += n * s.GroupMemoryMB()
		}
	}
	return mb
}

func convert(raw map[string]any, v any) error {
	b, err := json.Marshal(raw)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, v)
}
