// Package sharedfs is the shared storage component: app volumes that are not
// tied to a node. Each volume is a JuiceFS filesystem of its own: file data in
// S3, metadata in a schema of its own in Postgres (two servers run by Patroni,
// outside Nomad). Nomad attaches volumes through CSI (node.go).
//
// One node at a time holds a volume, unless its app says that several may
// (Store.Several, many.go). The record of who does is in the same Postgres,
// and each attachment signs in with a role of its own: before a volume goes to
// another node, the role of a mount that is lost is cut off, so what it still
// tries to commit fails (Store.FenceOnce). Nomad's own claims are not relied on.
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
	// Several says whether several nodes may hold the volume with the label
	// at once, now (nil: never).
	Several func(ctx context.Context, label string) (bool, error)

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
const schemaVersion = 3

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
	Label string `json:"label,omitempty"` // what it is for (Ensure)
	State string `json:"state"`           // free, held, idle, dirty, fencing, deleting
	Node  string `json:"node,omitempty"`
	// WaitingNode asked for the volume and has not got it yet.
	WaitingNode  string    `json:"waiting_node,omitempty"`
	WaitingSince time.Time `json:"waiting_since,omitzero"`
	// Holders: every node with a mount or a record of one; more than one
	// only when several may hold it.
	Holders []Holder `json:"holders,omitempty"`
}

// Volumes lists the volumes by name.
func (s *Store) Volumes(ctx context.Context) ([]Volume, error) {
	rows, err := s.DB.Query(ctx, `select name, label, case when deleted_at is null then state else 'deleting' end, node, case when w then want_node else '' end, case when w then want_at end
		from (select *, want_node <> '' and want_at > now() - make_interval(secs => $1) as w from flotila.volumes) v order by name`, wantTTL.Seconds())
	if err != nil {
		return nil, err
	}
	l, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (v Volume, err error) {
		var at *time.Time
		if err = r.Scan(&v.Name, &v.Label, &v.State, &v.Node, &v.WaitingNode, &at); at != nil {
			v.WaitingSince = at.UTC()
		}
		if v.Node != "" {
			v.Holders = []Holder{{v.Node, v.State}}
		}
		return
	})
	if err != nil {
		return nil, err
	}
	return l, s.addHolders(ctx, l)
}

// ErrNoVolume: there is no volume of that name.
var ErrNoVolume = errors.New("no such shared volume")

// Detach takes a volume from the node that holds it whether or not Nomad
// calls the node lost (its daemon hangs, say): the mount there fails from now
// on, and the next node that asks gets the volume. node "": whoever holds it.
func (s *Store) Detach(ctx context.Context, name, node string) error {
	v := record{name: name}
	many := false
	err := s.DB.QueryRow(ctx, "select state, node, role, many from flotila.volumes where name = $1 and deleted_at is null", name).Scan(&v.state, &v.node, &v.role, &many)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNoVolume
	}
	if err == nil && many {
		return s.detachMany(ctx, name, node)
	}
	if err != nil || v.state == "free" || node != "" && node != v.node {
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

// Ensure returns the name of the volume with the label, a new one when there
// is none.
func (s *Store) Ensure(ctx context.Context, label string) (name string, err error) {
	if label == "" {
		return "", errors.New("a shared volume needs a label")
	}
	for range 2 { // another replica may make it meanwhile
		err = s.DB.QueryRow(ctx, "select name from flotila.volumes where label = $1 and deleted_at is null", label).Scan(&name)
		if !errors.Is(err, pgx.ErrNoRows) {
			return name, err
		}
		if err = s.create(ctx, "v"+random()[:16], label); err != nil {
			return "", err
		}
	}
	return "", errChanged
}

// Delete ends a volume: nobody can mount it any more. Destroy removes what is
// left of it once its files are gone from the bucket. It may be repeated.
func (s *Store) Delete(ctx context.Context, name string) error {
	v := record{name: name}
	err := s.DB.QueryRow(ctx, `update flotila.volumes set deleted_at = coalesce(deleted_at, now()), state = 'fencing', want_node = '', rev = rev + 1
		where name = $1 returning role`, name).Scan(&v.role)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNoVolume
	}
	if err != nil {
		return err
	}
	if err := s.cutOff(ctx, v); err != nil {
		return err
	}
	l, err := s.holders(ctx, s.DB, name)
	if err != nil {
		return err
	}
	for _, h := range l {
		if err := s.cutOff(ctx, record{name: name, role: h.role}); err != nil {
			return err
		}
	}
	return nil
}

// Deleted lists the volumes whose data is to be removed, with how long ago
// they were deleted.
func (s *Store) Deleted(ctx context.Context) (map[string]time.Duration, error) {
	rows, err := s.DB.Query(ctx, "select name, extract(epoch from now() - deleted_at)::float8 from flotila.volumes where deleted_at is not null")
	if err != nil {
		return nil, err
	}
	out := map[string]time.Duration{}
	var name string
	var age float64
	_, err = pgx.ForEachRow(rows, []any{&name, &age}, func() error { out[name] = time.Duration(age * float64(time.Second)); return nil })
	return out, err
}

// Destroy removes a deleted volume's metadata, roles and record.
func (s *Store) Destroy(ctx context.Context, name string) error {
	v := record{name: name}
	err := s.DB.QueryRow(ctx, "select role from flotila.volumes where name = $1 and deleted_at is not null", name).Scan(&v.role)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNoVolume
	}
	if err != nil {
		return err
	}
	roles := []string{v.role}
	l, err := s.holders(ctx, s.DB, name)
	if err != nil {
		return err
	}
	for _, h := range l {
		roles = append(roles, h.role)
	}
	for _, r := range roles {
		if err := s.cutOff(ctx, record{name: name, role: r}); err != nil {
			return err
		}
	}
	return pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "drop schema if exists "+ident(name)+" cascade"); err != nil {
			return err
		}
		for _, role := range append(roles, name+".ro", name) {
			there, err := roleExists(ctx, tx, role)
			if err != nil {
				return err
			}
			if there {
				if _, err := tx.Exec(ctx, "drop owned by "+ident(role)+"; drop role "+ident(role)); err != nil {
					return err
				}
			}
		}
		_, err := tx.Exec(ctx, "delete from flotila.volumes where name = $1 and deleted_at is not null", name)
		return err
	})
}

// Ping commits a record that holds nothing: a standby has to have it too
// before the primary answers.
func (s *Store) Ping(ctx context.Context) error {
	_, err := s.DB.Exec(ctx, "select pg_logical_emit_message(true, 'flotila', '')")
	return err
}

// Used returns the size of the volumes' files by name, as JuiceFS counts
// them; a volume that was never mounted has none.
func (s *Store) Used(ctx context.Context) (map[string]int64, error) {
	rows, err := s.DB.Query(ctx, `select v.name from flotila.volumes v join pg_tables t on t.schemaname = v.name and t.tablename = 'jfs_counter' where v.deleted_at is null`)
	if err != nil {
		return nil, err
	}
	names, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, err
	}
	out := map[string]int64{}
	for _, v := range names {
		var n int64
		err := s.DB.QueryRow(ctx, "select value from "+ident(v)+".jfs_counter where name = 'usedSpace'").Scan(&n)
		if errors.Is(err, pgx.ErrNoRows) {
			err = nil
		}
		if err != nil {
			return nil, fmt.Errorf("size of shared volume %s: %w", v, err)
		}
		out[v] = max(n, 0)
	}
	return out, nil
}

// Limit sets the most the volumes (by label) may hold, in bytes; 0 is no
// limit. JuiceFS keeps it in its settings, which a mount reads again every
// few seconds; a volume that was never mounted has none yet, so this is
// repeated.
func (s *Store) Limit(ctx context.Context, limits map[string]int64) error {
	rows, err := s.DB.Query(ctx, `select v.name, v.label from flotila.volumes v join pg_tables t on t.schemaname = v.name and t.tablename = 'jfs_setting' where v.deleted_at is null`)
	if err != nil {
		return err
	}
	labels := map[string]string{}
	var name, label string
	if _, err := pgx.ForEachRow(rows, []any{&name, &label}, func() error { labels[name] = label; return nil }); err != nil {
		return err
	}
	for name, label := range labels {
		n, known := limits[label]
		if !known {
			continue
		}
		if _, err := s.DB.Exec(ctx, "update "+ident(name)+`.jfs_setting set value = jsonb_set(value::jsonb, '{Capacity}', to_jsonb($1::bigint))::text
			where name = 'format' and coalesce((value::jsonb->>'Capacity')::bigint, 0) <> $1`, n); err != nil {
			return fmt.Errorf("size limit of shared volume %s: %w", name, err)
		}
	}
	return nil
}

// create records a volume; the first mount formats it. It may be repeated:
// the encryption key made first is kept.
func (s *Store) create(ctx context.Context, name, label string) error {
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
		tag, err := tx.Exec(ctx, "insert into flotila.volumes(name, passphrase, pem, label) values ($1, $2, $3, $4) on conflict do nothing",
			name, pass, string(pem.EncodeToMemory(block)), label)
		if err != nil || tag.RowsAffected() == 0 {
			return err
		}
		_, err = tx.Exec(ctx, "create role "+ident(name)+" nologin; create schema "+ident(name)+" authorization "+ident(name))
		return err
	})
}

type record struct {
	name, label, state, node, role string
	rev                            int64
	wantNode, wantReq              string
	wantFresh                      bool
}

// FenceOnce grants the volumes nodes wait for. Every step may be repeated and
// two replicas may do it at once: the record changes check-and-set.
func (s *Store) FenceOnce(ctx context.Context) error {
	rows, err := s.DB.Query(ctx, `select name, label, state, node, role, rev, want_node, want_req, want_fresh
		from flotila.volumes where want_node <> '' and want_at > now() - make_interval(secs => $1)`, wantTTL.Seconds())
	if err != nil {
		return err
	}
	recs, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (v record, err error) {
		err = r.Scan(&v.name, &v.label, &v.state, &v.node, &v.role, &v.rev, &v.wantNode, &v.wantReq, &v.wantFresh)
		return
	})
	if err != nil {
		return err
	}
	// Before the first grant: want_node knows only the last node that asked.
	single := recs[:0]
	for _, v := range recs {
		if ok, _ := s.several(ctx, v.label); ok {
			if err := s.makeMany(ctx, v.name); err != nil {
				return err
			}
		} else {
			single = append(single, v)
		}
	}
	recs = single
	many, err := s.wanted(ctx)
	if err != nil {
		return err
	}
	var wg sync.WaitGroup
	errs := make([]error, len(recs)+len(many))
	for i, v := range many {
		wg.Go(func() {
			if err := s.grantMany(ctx, v); err != nil {
				errs[len(recs)+i] = fmt.Errorf("shared volume %s: %w", v.name, err)
			}
		})
	}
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
		if _, err := tx.Exec(ctx, "delete from flotila.wants where volume = $1 and node = $2 and req = $3", v.name, v.wantNode, v.wantReq); err != nil {
			return err
		}
		// The locks the old mount left would block the new one.
		if err := dropLocks(ctx, tx, v.name); err != nil {
			return err
		}
		if err := dropRole(ctx, tx, v.name, v.role); err != nil {
			return err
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

// dropLocks forgets the locks of mounts that are gone, when there is no other.
func dropLocks(ctx context.Context, tx pgx.Tx, volume string) error {
	for _, t := range []string{"jfs_flock", "jfs_plock"} {
		there, err := tableExists(ctx, tx, volume, t)
		if err != nil {
			return err
		}
		if there {
			if _, err := tx.Exec(ctx, "delete from "+ident(volume)+"."+t); err != nil {
				return err
			}
		}
	}
	return nil
}

func tableExists(ctx context.Context, q queryer, volume, table string) (there bool, err error) {
	err = q.QueryRow(ctx, "select to_regclass($1) is not null", ident(volume)+"."+table).Scan(&there)
	return
}

// dropRole removes a mount's role; the tables it made go to the volume's.
func dropRole(ctx context.Context, tx pgx.Tx, volume, role string) error {
	there, err := roleExists(ctx, tx, role)
	if err != nil || !there {
		return err
	}
	_, err = tx.Exec(ctx, "reassign owned by "+ident(role)+" to "+ident(volume)+"; drop owned by "+ident(role)+"; drop role "+ident(role))
	return err
}

type queryer interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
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
