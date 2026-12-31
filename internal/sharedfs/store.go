// Package sharedfs is the shared storage component: app volumes that are not
// tied to a node. Each volume is a JuiceFS filesystem of its own: file data in
// S3, metadata in a schema of its own in Postgres (two servers run by Patroni,
// outside Nomad). Nomad attaches volumes through CSI (node.go).
//
// One node at a time holds a volume. The record of who does is in the same
// Postgres, and each attachment signs in with a role of its own: before a
// volume goes to another node, that role is cut off, so what the old mount
// still tries to commit fails (Store.FenceOnce). Nomad's own claims are not
// relied on.
package sharedfs

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	_ "embed"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"regexp"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

//go:embed schema.sql
var schema string

// wantTTL: a request older than this has nobody waiting for it any more
// (Node.acquire gives up before, and Nomad asks again).
const wantTTL = 70 * time.Second

var nameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,39}$`)

// ValidName says whether name can be a shared volume: a schema, a role and a
// bucket prefix are named after it.
func ValidName(name string) bool {
	return nameRe.MatchString(name) && name != "flotila" && name != "public" && name != "postgres"
}

// Store is the control plane's side: it signs in as the owner of the records.
type Store struct {
	DB *pgxpool.Pool
	// Down says whether a node is lost (and only then); an error means it
	// is not known, and nothing is taken from it.
	Down func(ctx context.Context, node string) (bool, error)

	at func(step string) // tests: called after each step of a fence
}

// S3 is where the volumes' data goes.
type S3 struct{ Bucket, AccessKey, SecretKey string }

func random() string {
	b := make([]byte, 16)
	rand.Read(b)
	return hex.EncodeToString(b)
}

// Database is the component's database on the Postgres servers.
const Database = "shared"

// Open connects to the primary that p follows, over its TLS connections.
func Open(ctx context.Context, p *Primary, user, password string, conns int32) (*pgxpool.Pool, error) {
	cf, err := pgxpool.ParseConfig("postgres://primary/" + Database + "?sslmode=disable")
	if err != nil {
		return nil, err
	}
	cf.MaxConns = conns
	cf.ConnConfig.User, cf.ConnConfig.Password = user, password
	cf.ConnConfig.DefaultQueryExecMode = pgx.QueryExecModeExec                                                       // no statements of an old primary
	cf.ConnConfig.LookupFunc = func(_ context.Context, host string) ([]string, error) { return []string{host}, nil } // a name for errors
	cf.ConnConfig.DialFunc = func(ctx context.Context, _, _ string) (net.Conn, error) { return p.Dial(ctx) }
	return pgxpool.NewWithConfig(ctx, cf)
}

func ident(s string) string { return pgx.Identifier{s}.Sanitize() }

// schemaVersion goes up with every change of schema.sql, so that a replica of
// an older release does not put its functions back during an upgrade.
const schemaVersion = 1

// Init makes or updates the records' schema and where the data goes.
func (s *Store) Init(ctx context.Context, data S3) error {
	return pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		// Two replicas may start at once.
		if _, err := tx.Exec(ctx, "select pg_advisory_xact_lock(7261001)"); err != nil {
			return err
		}
		var there bool
		version := 0
		if err := tx.QueryRow(ctx, "select to_regclass('flotila.settings') is not null").Scan(&there); err != nil {
			return err
		}
		if there {
			if err := tx.QueryRow(ctx, "select coalesce(max(version), 0) from flotila.settings").Scan(&version); err != nil {
				return err
			}
		}
		if version < schemaVersion {
			if _, err := tx.Exec(ctx, schema); err != nil {
				return err
			}
		}
		_, err := tx.Exec(ctx, `insert into flotila.settings as s (version, bucket, access_key, secret_key) values ($1, $2, $3, $4)
			on conflict (one) do update set version = greatest(s.version, excluded.version), bucket = excluded.bucket,
				access_key = excluded.access_key, secret_key = excluded.secret_key
			where s.version < excluded.version or (s.bucket, s.access_key, s.secret_key) is distinct from (excluded.bucket, excluded.access_key, excluded.secret_key)`,
			schemaVersion, data.Bucket, data.AccessKey, data.SecretKey)
		return err
	})
}

// Nodes lists the nodes with access: node -> role.
func (s *Store) Nodes(ctx context.Context) (map[string]string, error) {
	rows, err := s.DB.Query(ctx, "select node, role::text from flotila.nodes")
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	var node, role string
	_, err = pgx.ForEachRow(rows, []any{&node, &role}, func() error { out[node] = role; return nil })
	return out, err
}

// Volume is a volume's record without its secrets.
type Volume struct {
	Name  string `json:"name"`
	State string `json:"state"` // free, held, idle, dirty, fencing
	Node  string `json:"node,omitempty"`
	// WaitingNode asked for the volume and has not got it yet.
	WaitingNode  string    `json:"waiting_node,omitempty"`
	WaitingSince time.Time `json:"waiting_since,omitzero"`
}

// Volumes lists the volumes by name.
func (s *Store) Volumes(ctx context.Context) ([]Volume, error) {
	rows, err := s.DB.Query(ctx, `select name, state, node, case when w then want_node else '' end, case when w then want_at end
		from (select *, want_node <> '' and want_at > now() - make_interval(secs => $1) as w from flotila.volumes) v order by name`, wantTTL.Seconds())
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (v Volume, err error) {
		var at *time.Time
		if err = r.Scan(&v.Name, &v.State, &v.Node, &v.WaitingNode, &at); at != nil {
			v.WaitingSince = at.UTC()
		}
		return
	})
}

// ErrNoVolume: there is no volume of that name.
var ErrNoVolume = errors.New("no such shared volume")

// Detach takes a volume from the node that holds it whether or not Nomad
// calls the node lost (its daemon hangs, say): the mount there fails from now
// on, and the next node that asks gets the volume.
func (s *Store) Detach(ctx context.Context, name string) error {
	v := record{name: name}
	err := s.DB.QueryRow(ctx, "select state, role from flotila.volumes where name = $1", name).Scan(&v.state, &v.role)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNoVolume
	}
	if err != nil || v.state == "free" {
		return err
	}
	// Of the role seen: a node that got the volume meanwhile keeps it.
	tag, err := s.DB.Exec(ctx, "update flotila.volumes set state = 'fencing', rev = rev + 1 where name = $1 and role = $2 and state <> 'free'", name, v.role)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return errChanged
	}
	return s.cutOff(ctx, v)
}

// AddNode lets a node sign in as role with the password.
func (s *Store) AddNode(ctx context.Context, node, role, password string) error {
	if !regexp.MustCompile(`^node_[a-z0-9_]{1,50}$`).MatchString(role) || !regexp.MustCompile(`^[0-9a-zA-Z]{16,128}$`).MatchString(password) {
		return errors.New("invalid node role or password")
	}
	return pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, "do $$ begin create role "+ident(role)+"; exception when duplicate_object then null; end $$;"+
			"alter role "+ident(role)+" login password '"+password+"'; grant flotila_nodes to "+ident(role))
		if err == nil {
			_, err = tx.Exec(ctx, "insert into flotila.nodes(role, node) values ($1, $2) on conflict (role) do update set node = excluded.node", role, node)
		}
		return err
	})
}

// RemoveNode ends a node's access to the records. Its mounts have roles of
// their own: they end with the fence of each volume.
func (s *Store) RemoveNode(ctx context.Context, role string) error {
	return pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, "delete from flotila.nodes where role = $1", role)
		if err != nil || tag.RowsAffected() == 0 {
			return err
		}
		_, err = tx.Exec(ctx, "drop role if exists "+ident(role))
		return err
	})
}

// Create records a volume; the first mount formats it. It may be repeated:
// the encryption key made first is kept.
func (s *Store) Create(ctx context.Context, name string) error {
	if !ValidName(name) {
		return fmt.Errorf("invalid shared volume name %q", name)
	}
	pass := random()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return err
	}
	// The format JuiceFS reads (an encrypted PKCS#1 key).
	block, err := x509.EncryptPEMBlock(rand.Reader, "RSA PRIVATE KEY", x509.MarshalPKCS1PrivateKey(key), []byte(pass), x509.PEMCipherAES256) //nolint:staticcheck
	if err != nil {
		return err
	}
	return pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, "insert into flotila.volumes(name, passphrase, pem) values ($1, $2, $3) on conflict do nothing",
			name, pass, string(pem.EncodeToMemory(block)))
		if err != nil || tag.RowsAffected() == 0 {
			return err
		}
		_, err = tx.Exec(ctx, "create role "+ident(name)+" nologin; create schema "+ident(name)+" authorization "+ident(name))
		return err
	})
}

type record struct {
	name, state, node, role string
	rev                     int64
	wantNode, wantReq       string
	wantFresh               bool
}

// FenceOnce grants the volumes nodes wait for. Every step may be repeated and
// two replicas may do it at once: the record changes check-and-set.
func (s *Store) FenceOnce(ctx context.Context) error {
	rows, err := s.DB.Query(ctx, `select name, state, node, role, rev, want_node, want_req, want_fresh
		from flotila.volumes where want_node <> '' and want_at > now() - make_interval(secs => $1)`, wantTTL.Seconds())
	if err != nil {
		return err
	}
	recs, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (v record, err error) {
		err = r.Scan(&v.name, &v.state, &v.node, &v.role, &v.rev, &v.wantNode, &v.wantReq, &v.wantFresh)
		return
	})
	if err != nil {
		return err
	}
	var wg sync.WaitGroup
	errs := make([]error, len(recs))
	for i, v := range recs { // one volume never waits for another
		wg.Go(func() {
			if err := s.grant(ctx, v); err != nil {
				errs[i] = fmt.Errorf("shared volume %s for node %s: %w", v.name, v.wantNode, err)
			}
		})
	}
	wg.Wait()
	return errors.Join(errs...)
}

var errChanged = errors.New("changed meanwhile")

func (s *Store) step(name string) {
	if s.at != nil {
		s.at(name)
	}
}

func (s *Store) grant(ctx context.Context, v record) error {
	if v.state == "held" {
		if v.node != v.wantNode || !v.wantFresh {
			if down, err := s.Down(ctx, v.node); err != nil || !down {
				return err // in use there: the new instance waits
			}
		}
	}
	if v.state != "free" {
		// Marked first: from here the old holder is never given it back.
		err := s.DB.QueryRow(ctx, "update flotila.volumes set state = 'fencing', rev = rev + 1 where name = $1 and rev = $2 returning rev", v.name, v.rev).Scan(&v.rev)
		if errors.Is(err, pgx.ErrNoRows) {
			return errChanged
		}
		if err != nil {
			return err
		}
		s.step("mark")
		if err := s.cutOff(ctx, v); err != nil {
			return err
		}
		s.step("cut")
	}
	role, pass := v.name+"."+random()[:12], random()
	err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `update flotila.volumes set state = 'held', node = want_node, req = want_req, role = $3, pass = $4, rev = rev + 1, want_node = ''
			where name = $1 and rev = $2 and want_req = $5`, v.name, v.rev, role, pass, v.wantReq)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return errChanged
		}
		// The locks the old mount left would block the new one.
		for _, t := range []string{"jfs_flock", "jfs_plock"} {
			var there bool
			if err := tx.QueryRow(ctx, "select to_regclass($1) is not null", ident(v.name)+"."+t).Scan(&there); err != nil {
				return err
			}
			if there {
				if _, err := tx.Exec(ctx, "delete from "+ident(v.name)+"."+t); err != nil {
					return err
				}
			}
		}
		if there, err := roleExists(ctx, tx, v.role); err != nil {
			return err
		} else if there { // the tables it made go to the volume's role
			if _, err := tx.Exec(ctx, "reassign owned by "+ident(v.role)+" to "+ident(v.name)+"; drop owned by "+ident(v.role)+"; drop role "+ident(v.role)); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(ctx, "create role "+ident(role)+" login password '"+pass+"' in role "+ident(v.name)); err != nil {
			return err
		}
		s.step("grant")
		return nil
	})
	if err == nil {
		slog.Info("shared volume granted", "volume", v.name, "node", v.wantNode, "from", v.node, "state", v.state)
	}
	return err
}

type queryer interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}

func roleExists(ctx context.Context, q queryer, role string) (there bool, err error) {
	if role == "" {
		return false, nil
	}
	err = q.QueryRow(ctx, "select exists(select from pg_roles where rolname = $1)", role).Scan(&there)
	return
}

// cutOff ends the old mount's access: no new session, no rights for an open
// one, then no session at all.
func (s *Store) cutOff(ctx context.Context, v record) error {
	there, err := roleExists(ctx, s.DB, v.role)
	if err != nil || !there {
		return err
	}
	if _, err := s.DB.Exec(ctx, "alter role "+ident(v.role)+" nologin; revoke "+ident(v.name)+" from "+ident(v.role)); err != nil {
		return err
	}
	for {
		var n int
		if err := s.DB.QueryRow(ctx, "select count(pg_terminate_backend(pid)) from pg_stat_activity where usename = $1", v.role).Scan(&n); err != nil || n == 0 {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
}
