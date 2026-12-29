package store

import "github.com/hashicorp/nomad/api"

// dbPoolPath holds the node pool of new databases that name none.
const dbPoolPath = "flotila/database-pool"

// DatabasePool is the pool new databases go to ("": the default one).
func (s *Store) DatabasePool() (string, error) {
	v, _, err := s.c.Variables().Peek(dbPoolPath, nil)
	if err != nil || v == nil {
		return "", err
	}
	return v.Items["pool"], nil
}

// PutDatabasePool stores it ("" removes it).
func (s *Store) PutDatabasePool(pool string) error {
	if pool == "" {
		_, err := s.c.Variables().Delete(dbPoolPath, nil)
		return err
	}
	_, _, err := s.c.Variables().Update(&api.Variable{Path: dbPoolPath, Items: api.VariableItems{"pool": pool}}, nil)
	return err
}
