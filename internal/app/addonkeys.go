package app

import (
	"bytes"
	"encoding/json"
	"regexp"
)

// The public name of a database (and of the other services like s3 or
// nats) is "add-on" (#902). Records stored before the rename, and YAML
// written for it (flotila.yaml, templates), still say "databases"/"db":
// this file is the one place that reads those keys, and only when the new
// key is absent. Everything is written with the new keys.

// UnmarshalJSON reads an app; an old record's keys are renamed first
// (UpgradeAppMap).
func (a *App) UnmarshalJSON(b []byte) error {
	type plain App
	return json.Unmarshal(upgradeJSON(b, UpgradeAppMap), (*plain)(a))
}

// UnmarshalJSON reads what a preview's or an environment copy's add-on
// starts with; an old record names it as "db".
func (d *PreviewData) UnmarshalJSON(b []byte) error {
	type plain PreviewData
	return json.Unmarshal(RenameOldKey(b, "db", "addon"), (*plain)(d))
}

// UnmarshalJSON reads a point-in-time restore's origin; an old record
// names the source as "db".
func (o *DBOrigin) UnmarshalJSON(b []byte) error {
	type plain DBOrigin
	return json.Unmarshal(RenameOldKey(b, "db", "addon"), (*plain)(o))
}

// UnmarshalJSON reads an archive; an old record's "databases" are its
// addons.
func (ar *Archive) UnmarshalJSON(b []byte) error {
	type plain Archive
	return json.Unmarshal(RenameOldKey(b, "databases", "addons"), (*plain)(ar))
}

// UnmarshalJSON reads a quota; an old record's "databases" are its addons.
func (q *Quota) UnmarshalJSON(b []byte) error {
	type plain Quota
	var v struct {
		plain
		Old *int `json:"databases"`
	}
	if err := json.Unmarshal(b, &v); err != nil {
		return err
	}
	*q = Quota(v.plain)
	if q.Databases == 0 && v.Old != nil && !hasJSONKey(b, "addons") {
		q.Databases = *v.Old
	}
	return nil
}

// UnmarshalJSON reads an environment of a flotila.yaml: "databases" (old)
// are its addons, and its apps' links are upgraded (UpgradeAppMap).
func (e *EnvironmentFile) UnmarshalJSON(b []byte) error {
	type plain EnvironmentFile
	var v struct {
		plain
		Old map[string]map[string]any `json:"databases"`
	}
	if err := json.Unmarshal(b, &v); err != nil {
		return err
	}
	*e = EnvironmentFile(v.plain)
	if e.Databases == nil && v.Old != nil {
		e.Databases = v.Old
	}
	for _, m := range e.Apps {
		UpgradeAppMap(m)
	}
	return nil
}

// UpgradeAppMap renames an app's old keys in its generic form (a
// flotila.yaml or template entry, a PATCH, a deploy record): "databases" →
// "addons", each link's "db" → "addon", and in its services depends_on's
// and autoscale.metric.queue's "database" → "addon", unless the new key is
// there.
func UpgradeAppMap(m map[string]any) {
	if m == nil {
		return
	}
	renameKey(m, "databases", "addons")
	links, _ := m["addons"].([]any)
	for _, l := range links {
		renameKey(l, "db", "addon")
	}
	switch svcs := m["services"].(type) {
	case []any:
		for _, sv := range svcs {
			UpgradeServiceMap(sv)
		}
	case map[string]any: // a PATCH: by name
		for _, sv := range svcs {
			UpgradeServiceMap(sv)
		}
	}
}

// UpgradeServiceMap is UpgradeAppMap for one service.
func UpgradeServiceMap(sv any) {
	m, _ := sv.(map[string]any)
	deps, _ := m["depends_on"].([]any)
	for _, d := range deps {
		renameKey(d, "database", "addon")
	}
	as, _ := m["autoscale"].(map[string]any)
	metric, _ := as["metric"].(map[string]any)
	renameKey(metric["queue"], "database", "addon")
}

// UpgradeDashboard renames the old "database" of a dashboard's panels and
// their kind "db_metric" (JSON). Not an UnmarshalJSON: dashboards are decoded strictly, and
// embedded in the stored record.
func UpgradeDashboard(b []byte) []byte {
	return upgradeJSON(b, func(m map[string]any) {
		ps, _ := m["panels"].([]any)
		for _, p := range ps {
			renameKey(p, "database", "addon")
			if m, _ := p.(map[string]any); m["kind"] == "db_metric" {
				m["kind"] = PanelDBMetric
			}
		}
	})
}

// AddonKind reads a stored record's kind: an add-on was a "database" or
// "db" before the rename.
func AddonKind(kind string) string {
	if kind == "database" || kind == "db" {
		return "addon"
	}
	return kind
}

// RenameOldKey renames an old top-level key of a record's JSON, unless it
// has the new one.
func RenameOldKey(b []byte, old, new string) []byte {
	return upgradeJSON(b, func(m map[string]any) { renameKey(m, old, new) })
}

// renameKey renames a key of an object unless it has the new one.
func renameKey(v any, old, new string) {
	m, _ := v.(map[string]any)
	x, ok := m[old]
	if !ok {
		return
	}
	if _, has := m[new]; !has {
		m[new] = x
	}
	delete(m, old)
}

var oldKeyRe = regexp.MustCompile(`"(db|databases?|rotate_with_db)"\s*:|"db_metric"`)

// upgradeJSON runs up over the object in b when it may have an old key.
func upgradeJSON(b []byte, up func(map[string]any)) []byte {
	if !oldKeyRe.Match(b) {
		return b
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	var m map[string]any
	if d.Decode(&m) != nil || m == nil {
		return b
	}
	up(m)
	out, err := json.Marshal(m)
	if err != nil {
		return b
	}
	return out
}

func hasJSONKey(b []byte, key string) bool {
	var m map[string]json.RawMessage
	if json.Unmarshal(b, &m) != nil {
		return false
	}
	_, ok := m[key]
	return ok
}
