package store

import "time"

// TakeCPSpreadLease allows one move of a control plane replica to another
// node until the given time (server/cpspread.go).
func (s *Store) TakeCPSpreadLease(owner string, now, until time.Time) (bool, error) {
	return s.takeLease("flotila/cp-spread-lease", owner, now, until)
}
