package store

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
)

const dbPrefix = "flotila/dbs/"

// GetDB returns the database record.
func (s *Store) GetDB(id string) (*app.Database, error) {
	return orLeader(func(q *api.QueryOptions) (*app.Database, error) { return s.getDB(id, q) })
}

// GetDBFresh is GetDB from the leader.
func (s *Store) GetDBFresh(id string) (*app.Database, error) { return s.getDB(id, nil) }

func (s *Store) getDB(id string, q *api.QueryOptions) (*app.Database, error) {
	v, _, err := s.c.Variables().Peek(dbPrefix+id, q)
	if err != nil {
		return nil, err
	}
	if v == nil {
		return nil, ErrNotFound
	}
	var d app.Database
	if err := json.Unmarshal([]byte(v.Items["spec"]), &d); err != nil {
		return nil, fmt.Errorf("decode %s: %w", id, err)
	}
	d.ID = id
	d.Normalize()
	return &d, nil
}

// PutDB stores the spec and, on first write, mints the password into
// nomad/jobs/<id>, which only the database's own job can read.
func (s *Store) PutDB(d *app.Database) error {
	b, err := json.Marshal(d)
	if err != nil {
		return err
	}
	if err := s.expectIndex(dbPrefix+d.ID, d.Expect); err != nil {
		return err
	}
	if _, err := s.DBPassword(d.ID); err == ErrNotFound {
		// hex: safe inside URLs and shell without escaping
		items := api.VariableItems{"PASSWORD": randHex(20)}
		switch d.Kind {
		case "libsql":
			items = libsqlAuth()
		case "s3":
			// The access key ID and the secret key in one (app.S3Key), so a
			// link carries both; Garage's own secrets next to it.
			items = api.VariableItems{"PASSWORD": randHex(44), "RPC_SECRET": randHex(32), "ADMIN_TOKEN": randHex(32)}
		}
		if _, _, err := s.c.Variables().Create(&api.Variable{
			Path: EnvPath(d.ID), Items: items,
		}, nil); err != nil {
			return fmt.Errorf("write password: %w", err)
		}
	} else if err != nil {
		return err
	}
	if err := s.writeRecord(&api.Variable{
		Path: dbPrefix + d.ID, Items: api.VariableItems{"spec": string(b)},
	}, d.Expect); err != nil {
		return err
	}
	d.Expect = 0 // checked once: later writes of this request are its own
	return nil
}

// DBPassword reads the generated password.
func (s *Store) DBPassword(name string) (string, error) {
	return orLeader(func(q *api.QueryOptions) (string, error) { return s.dbPassword(name, q) })
}

func (s *Store) dbPassword(name string, q *api.QueryOptions) (string, error) {
	v, _, err := s.c.Variables().Peek(EnvPath(name), q)
	if err != nil {
		return "", err
	}
	if v == nil || v.Items["PASSWORD"] == "" {
		return "", ErrNotFound
	}
	return v.Items["PASSWORD"], nil
}

// DeleteDB removes the record. The password is removed only with the data:
// Postgres/MySQL keep the password they were initialised with in the data
// directory, so a re-created database must get the same one.
func (s *Store) DeleteDB(name string, withPassword bool) error {
	if withPassword {
		if _, err := s.c.Variables().Delete(EnvPath(name), nil); err != nil {
			return err
		}
	}
	_, err := s.c.Variables().Delete(dbPrefix+name, nil)
	return err
}

func (s *Store) ListDBs() ([]string, error) {
	return s.listDBs(&api.QueryOptions{AllowStale: true})
}

// ListDBsFresh is ListDBs from the leader.
func (s *Store) ListDBsFresh() ([]string, error) { return s.listDBs(nil) }

func (s *Store) listDBs(q *api.QueryOptions) ([]string, error) {
	metas, _, err := s.c.Variables().PrefixList(dbPrefix, q)
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(metas))
	for _, m := range metas {
		names = append(names, strings.TrimPrefix(m.Path, dbPrefix))
	}
	sort.Strings(names)
	return names, nil
}

// GetVar reads a variable's items (nil when it does not exist).
func (s *Store) GetVar(ns, path string) (map[string]string, error) {
	v, _, err := s.c.Variables().Peek(path, &api.QueryOptions{Namespace: ns})
	if err != nil || v == nil {
		return nil, err
	}
	return map[string]string(v.Items), nil
}

// PutVar writes (or, with no items, deletes) a variable.
func (s *Store) PutVar(ns, path string, items map[string]string) error {
	w := &api.WriteOptions{Namespace: ns}
	if len(items) == 0 {
		_, err := s.c.Variables().Delete(path, w)
		return err
	}
	_, _, err := s.c.Variables().Create(&api.Variable{Namespace: ns, Path: path, Items: items}, w)
	return err
}

// libsqlAuth mints a libsql database's credentials: sqld verifies Ed25519
// JWTs with the public key (JWT_KEY), and PASSWORD is a token with full
// access. The private key is not kept: a new token means a new key pair.
// NewPassword is a fresh database password (as a database gets at
// creation).
func NewPassword() string { return randHex(20) }

func randHex(n int) string {
	buf := make([]byte, n)
	rand.Read(buf)
	return hex.EncodeToString(buf)
}

func libsqlAuth() api.VariableItems {
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	b := base64.RawURLEncoding
	signed := b.EncodeToString([]byte(`{"alg":"EdDSA","typ":"JWT"}`)) + "." + b.EncodeToString([]byte(`{}`))
	token := signed + "." + b.EncodeToString(ed25519.Sign(priv, []byte(signed)))
	return api.VariableItems{"PASSWORD": token, "JWT_KEY": b.EncodeToString(pub)}
}

// SetDBVars sets items in a database's own variable (nomad/jobs/<id>),
// keeping the others: the role of a postgres member with replicas
// (render.PrimaryKey, render.ResyncKey). Check-and-set, retried.
func (s *Store) SetDBVars(id string, items map[string]string) error {
	for range 5 {
		v, _, err := s.c.Variables().Read(EnvPath(id), nil)
		if err != nil {
			return err
		}
		changed := false
		for k, val := range items {
			if v.Items[k] != val {
				v.Items[k], changed = val, true
			}
		}
		if !changed {
			return nil
		}
		if _, _, err = s.c.Variables().CheckedUpdate(v, nil); err == nil {
			return nil
		} else if !errors.As(err, new(api.ErrCASConflict)) {
			return err
		}
	}
	return errors.New("the database's variable keeps changing; try again")
}

// TakeFailoverLease: one replica at a time checks the databases with
// automatic failover.
func (s *Store) TakeFailoverLease(owner string, now, until time.Time) (bool, error) {
	return s.takeLease("flotila/dbfailover/lease", owner, now, until)
}

// TakeMongoSetsLease is the lease of the loop that looks after MongoDB
// replica sets.
func (s *Store) TakeMongoSetsLease(owner string, now, until time.Time) (bool, error) {
	return s.takeLease("flotila/mongosets/lease", owner, now, until)
}

// TakeSleepLease is the lease of the loop that puts idle services to sleep.
func (s *Store) TakeSleepLease(owner string, now, until time.Time) (bool, error) {
	return s.takeLease("flotila/sleep/lease", owner, now, until)
}

// TakeScheduleLease is the lease of the loop that applies services'
// scaling schedules.
func (s *Store) TakeScheduleLease(owner string, now, until time.Time) (bool, error) {
	return s.takeLease("flotila/schedule/lease", owner, now, until)
}

// UpdateDB reads the record from the leader, applies fn and writes it with
// check-and-set, again on a conflict. fn's error is returned as is
// (ErrNoChange: nothing is written).
func (s *Store) UpdateDB(id string, fn func(*app.Database) error) (*app.Database, error) {
	var err error
	for range 5 {
		var v *api.Variable
		if v, _, err = s.c.Variables().Peek(dbPrefix+id, nil); err != nil {
			return nil, err
		}
		if v == nil {
			return nil, ErrNotFound
		}
		d := &app.Database{}
		if err := json.Unmarshal([]byte(v.Items["spec"]), d); err != nil {
			return nil, fmt.Errorf("decode %s: %w", id, err)
		}
		d.ID = id
		d.Normalize()
		if err := fn(d); errors.Is(err, ErrNoChange) {
			return d, nil
		} else if err != nil {
			return nil, err
		}
		d.Expect = v.ModifyIndex
		if err = s.PutDB(d); !errors.Is(err, ErrConflict) {
			return d, err
		}
	}
	return nil, err
}

// TakeDBMovesLease is the lease of the loop that moves databases.
func (s *Store) TakeDBMovesLease(owner string, now, until time.Time) (bool, error) {
	return s.takeLease("flotila/db-moves/lease", owner, now, until)
}
