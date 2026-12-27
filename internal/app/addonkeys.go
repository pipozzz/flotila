package app

import "encoding/json"

// The public name of a database (and of the other services like s3 or
// nats) is "add-on" (#902). Records stored before the rename, and YAML
// written for it (flotila.yaml, templates), still say "databases"/"db":
// this file is the one place that reads those keys, and only when the new
// key is absent. Everything is written with the new keys.

// UnmarshalJSON reads an app; an old record's "databases" are its addons.
func (a *App) UnmarshalJSON(b []byte) error {
	type plain App
	var v struct {
		plain
		Old []DBLink `json:"databases"`
	}
	if err := json.Unmarshal(b, &v); err != nil {
		return err
	}
	*a = App(v.plain)
	if a.Databases == nil && v.Old != nil {
		a.Databases = v.Old
	}
	return nil
}

// UnmarshalJSON reads a link; an old record names the add-on as "db".
func (l *DBLink) UnmarshalJSON(b []byte) error {
	type plain DBLink
	var v struct {
		plain
		Old string `json:"db"`
	}
	if err := json.Unmarshal(b, &v); err != nil {
		return err
	}
	*l = DBLink(v.plain)
	if l.DB == "" {
		l.DB = v.Old
	}
	return nil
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
// flotila.yaml or template entry): "databases" → "addons" and each link's
// "db" → "addon", unless the new key is there.
func UpgradeAppMap(m map[string]any) {
	if m == nil {
		return
	}
	if old, ok := m["databases"]; ok {
		if _, has := m["addons"]; !has {
			m["addons"] = old
		}
		delete(m, "databases")
	}
	links, _ := m["addons"].([]any)
	for _, l := range links {
		if lm, ok := l.(map[string]any); ok {
			if old, ok := lm["db"]; ok {
				if _, has := lm["addon"]; !has {
					lm["addon"] = old
				}
				delete(lm, "db")
			}
		}
	}
}

func hasJSONKey(b []byte, key string) bool {
	var m map[string]json.RawMessage
	if json.Unmarshal(b, &m) != nil {
		return false
	}
	_, ok := m[key]
	return ok
}
