package store

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/hashicorp/nomad/api"
)

// Database health, flotila/db-health/<database id>: what the health loop
// (server/dbhealth.go) measured last in a postgres, mysql or mariadb
// database: connections against max_connections, the oldest open
// transaction or running statement, and each replica's lag. The alerts
// db_connections, db_long_transaction and db_replication_lag read it.
// One replica writes it (the loop's lease), so writes are plain puts.
const dbHealthPrefix = "flotila/db-health/"

// DBHealth is one database's latest measurement.
type DBHealth struct {
	DB   string `json:"addon"`
	Kind string `json:"kind"`
	// Checked is the last try, Measured the last success; Error is the
	// last try's error (the values stay those of Measured).
	Checked  time.Time `json:"checked,omitzero"`
	Measured time.Time `json:"measured,omitzero"`
	Error    string    `json:"error,omitempty"`
	// Connections: client connections now; MaxConnections the server's
	// max_connections.
	Connections    int `json:"connections"`
	MaxConnections int `json:"max_connections"`
	// Longest is the oldest open transaction or running statement of a
	// client (nil: none).
	Longest *LongTxn `json:"longest,omitempty"`
	// Replicas of an HA database, as measured in each member.
	Replicas []ReplicaLag `json:"replicas,omitempty"`
}

// LongTxn is a client session with an open transaction or a statement
// running.
type LongTxn struct {
	PID      int64   `json:"pid"`
	User     string  `json:"user,omitempty"`
	Database string  `json:"database,omitempty"`
	State    string  `json:"state,omitempty"` // postgres: active, idle in transaction, ...; mysql: the command
	Seconds  float64 `json:"seconds"`
	Query    string  `json:"query,omitempty"` // the first 200 characters
}

// ReplicaLag is one replica member's replication state.
type ReplicaLag struct {
	Member    int     `json:"member"`
	Group     string  `json:"group"`
	Streaming bool    `json:"streaming"` // replicating from the primary
	Seconds   float64 `json:"lag_seconds"`
	Bytes     int64   `json:"lag_bytes,omitempty"` // postgres: WAL received, not yet applied
	Error     string  `json:"error,omitempty"`
}

// GetDBHealth reads a database's record (none: nil).
func (s *Store) GetDBHealth(db string) (*DBHealth, error) {
	v, _, err := s.c.Variables().Peek(dbHealthPrefix+db, &api.QueryOptions{AllowStale: true})
	if err != nil || v == nil {
		return nil, err
	}
	return decodeDBHealth(db, v)
}

func decodeDBHealth(db string, v *api.Variable) (*DBHealth, error) {
	h := &DBHealth{}
	if err := json.Unmarshal([]byte(v.Items["state"]), h); err != nil {
		return nil, fmt.Errorf("decode health of %s: %w", db, err)
	}
	h.DB = db
	return h, nil
}

// PutDBHealth writes a database's record.
func (s *Store) PutDBHealth(h *DBHealth) error {
	b, err := json.Marshal(h)
	if err != nil {
		return err
	}
	_, _, err = s.c.Variables().Create(&api.Variable{Path: dbHealthPrefix + h.DB, Items: api.VariableItems{"state": string(b)}}, nil)
	return err
}

// ListDBHealth reads every database's record from any server.
func (s *Store) ListDBHealth() ([]*DBHealth, error) {
	metas, _, err := s.c.Variables().PrefixList(dbHealthPrefix, &api.QueryOptions{AllowStale: true})
	if err != nil {
		return nil, err
	}
	var out []*DBHealth
	for _, meta := range metas {
		db := strings.TrimPrefix(meta.Path, dbHealthPrefix)
		v, _, err := s.c.Variables().Peek(meta.Path, &api.QueryOptions{AllowStale: true})
		if err != nil {
			return nil, err
		}
		if v == nil {
			continue // deleted meanwhile
		}
		h, err := decodeDBHealth(db, v)
		if err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, nil
}

// DeleteDBHealth removes a database's record.
func (s *Store) DeleteDBHealth(db string) error {
	_, err := s.c.Variables().Delete(dbHealthPrefix+db, nil)
	return err
}

// TakeDBHealthLease: one replica at a time measures.
func (s *Store) TakeDBHealthLease(owner string, now, until time.Time) (bool, error) {
	return s.takeLease("flotila/db-health-lease", owner, now, until)
}
