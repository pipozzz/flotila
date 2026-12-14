package store

import "github.com/hashicorp/nomad/api"

// EdgeVarPath is the edge job's own variable (namespace default): its
// settings (ACME, DNS providers, trusted proxies) and secrets.
const EdgeVarPath = "nomad/jobs/flotila-edge"

// SetEdgeVar sets (value "": removes) one item of the edge job's variable,
// keeping the others (check-and-set, so an operator's edit is not lost).
func (s *Store) SetEdgeVar(key, value string) error {
	w := &api.WriteOptions{Namespace: "default"}
	v, _, err := s.c.Variables().Peek(EdgeVarPath, &api.QueryOptions{Namespace: "default"})
	if err != nil {
		return err
	}
	if v == nil {
		if value == "" {
			return nil
		}
		_, _, err = s.c.Variables().CheckedCreate(&api.Variable{Namespace: "default", Path: EdgeVarPath, Items: api.VariableItems{key: value}}, w)
		return err
	}
	if v.Items[key] == value {
		return nil
	}
	if value == "" {
		delete(v.Items, key)
	} else {
		v.Items[key] = value
	}
	if len(v.Items) == 0 {
		_, err = s.c.Variables().CheckedDelete(EdgeVarPath, v.ModifyIndex, w)
		return err
	}
	_, _, err = s.c.Variables().CheckedUpdate(v, w)
	return err
}

// EdgeVarItem reads one item of the edge job's variable ("" when unset).
func (s *Store) EdgeVarItem(key string) (string, error) {
	v, _, err := s.c.Variables().Peek(EdgeVarPath, &api.QueryOptions{Namespace: "default"})
	if err != nil || v == nil {
		return "", err
	}
	return v.Items[key], nil
}

// EdgeVarItems reads the whole edge variable (nil when unset). It holds
// secrets: callers show only what is safe.
func (s *Store) EdgeVarItems() (map[string]string, error) {
	v, _, err := s.c.Variables().Peek(EdgeVarPath, &api.QueryOptions{Namespace: "default"})
	if err != nil || v == nil {
		return nil, err
	}
	return v.Items, nil
}
