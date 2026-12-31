package sharedfs

import (
	"context"
	"errors"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// The records and the fence on a real Postgres: FLOTILA_TEST_POSTGRES is a
// superuser's URL of a server used for nothing else (CI starts one).
func testStore(t *testing.T) (*Store, func(role, pass string) *pgxpool.Pool) {
	base := os.Getenv("FLOTILA_TEST_POSTGRES")
	if base == "" {
		t.Skip("FLOTILA_TEST_POSTGRES is not set")
	}
	ctx := t.Context()
	open := func(u string) *pgxpool.Pool {
		p, err := pgxpool.New(ctx, u)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(p.Close)
		return p
	}
	admin := open(base)
	name := "t" + random()[:10]
	if _, err := admin.Exec(ctx, "create database "+name); err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(base)
	u.Path = "/" + name
	s := &Store{DB: open(u.String()), Down: func(context.Context, string) (bool, error) { return false, nil }}
	for range 2 { // may run again
		if err := s.Init(ctx, S3{"https://s3.example/b", "ak", "sk"}); err != nil {
			t.Fatal(err)
		}
	}
	return s, func(role, pass string) *pgxpool.Pool {
		w := *u
		w.User = url.UserPassword(role, pass)
		return open(w.String())
	}
}

func addNode(t *testing.T, s *Store, as func(string, string) *pgxpool.Pool, node string) NodeRecords {
	role, pass := "node_"+node+"_"+random()[:6], random()
	if err := s.AddNode(t.Context(), node, role, pass); err != nil {
		t.Fatal(err)
	}
	return NodeRecords{as(role, pass)}
}

func volume(t *testing.T, s *Store) string {
	v := "vol-" + random()[:8] // roles are the whole server's
	for range 2 {
		if err := s.Create(t.Context(), v); err != nil {
			t.Fatal(err)
		}
	}
	return v
}

func get(t *testing.T, r NodeRecords, v string) *Attachment {
	l, err := r.Mine(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range l {
		if a.Name == v {
			return &a
		}
	}
	return nil
}

func TestFence(t *testing.T) {
	s, as := testStore(t)
	ctx := t.Context()
	a, b := addNode(t, s, as, "a"), addNode(t, s, as, "b")
	v := volume(t, s)
	fence := func() {
		t.Helper()
		if err := s.FenceOnce(ctx); err != nil {
			t.Fatal(err)
		}
	}
	want := func(r NodeRecords, req string, fresh bool) {
		t.Helper()
		if err := r.Want(ctx, v, req, fresh); err != nil {
			t.Fatal(err)
		}
	}
	want(a, "r1", false)
	fence()
	first := get(t, a, v)
	if first == nil || first.Req != "r1" || first.SecretKey != "sk" || !strings.Contains(first.PEM, "RSA PRIVATE KEY") {
		t.Fatalf("not granted: %+v", first)
	}
	if get(t, b, v) != nil {
		t.Fatal("another node reads the holder's password")
	}

	// The mount: tables of its own, a lock, an open session.
	mount := as(first.Role, first.Pass)
	if _, err := mount.Exec(ctx, "create table "+ident(v)+".jfs_flock(i int); insert into "+ident(v)+".jfs_flock values (1); create table "+ident(v)+".data(i int)"); err != nil {
		t.Fatal(err)
	}

	// Node b asks while a is up: a keeps it.
	want(b, "r2", false)
	fence()
	if get(t, a, v) == nil || get(t, b, v) != nil {
		t.Fatal("taken from a node that is up")
	}
	s.Down = func(context.Context, string) (bool, error) { return true, errors.New("no answer") }
	if s.FenceOnce(ctx) == nil || get(t, a, v) == nil {
		t.Fatal("taken from a node whose state is unknown")
	}

	// Node a is down; the loop dies after each step and starts again.
	s.Down = func(_ context.Context, n string) (bool, error) { return n == "a", nil }
	for _, step := range []string{"mark", "cut", "grant"} {
		s.at = func(at string) {
			if at == step {
				panic(errors.New("killed"))
			}
		}
		func() {
			defer func() { recover() }()
			rows, _ := s.DB.Query(ctx, "select name, state, node, role, rev, want_node, want_req, want_fresh from flotila.volumes where name = $1", v)
			r, err := pgx.CollectExactlyOneRow(rows, func(r pgx.CollectableRow) (v record, err error) {
				err = r.Scan(&v.name, &v.state, &v.node, &v.role, &v.rev, &v.wantNode, &v.wantReq, &v.wantFresh)
				return
			})
			if err != nil {
				t.Error(err)
			}
			s.grant(ctx, r)
			t.Errorf("not killed at %s", step)
		}()
		if get(t, a, v) != nil || get(t, b, v) != nil {
			t.Fatalf("held by somebody after the loop died at %s", step)
		}
	}
	s.at = nil
	if _, err := mount.Exec(ctx, "insert into "+ident(v)+".data values (1)"); err == nil {
		t.Fatal("the old mount still commits")
	}
	fence()
	second := get(t, b, v)
	if second == nil || second.Role == first.Role {
		t.Fatalf("not granted to b: %+v", second)
	}
	if ok, _ := a.Take(ctx, v); ok {
		t.Fatal("the old holder took it back")
	}
	if err := a.Release(ctx, v, first.Role, true); err != nil || get(t, b, v) == nil {
		t.Fatal("the old holder released it", err)
	}
	next := as(second.Role, second.Pass)
	var locks int
	if err := next.QueryRow(ctx, "select count(*) from "+ident(v)+".jfs_flock").Scan(&locks); err != nil || locks != 0 {
		t.Fatalf("locks left: %d, %v", locks, err)
	}
	if _, err := next.Exec(ctx, "insert into "+ident(v)+".data values (2)"); err != nil {
		t.Fatal("tables of the old role:", err)
	}
	if there, _ := roleExists(ctx, s.DB, first.Role); there {
		t.Fatal("the old role was left")
	}

	// A clean release: the same node takes it back alone, with its role.
	b.Release(ctx, v, second.Role, true)
	if ok, err := b.Take(ctx, v); !ok || err != nil || get(t, b, v).Role != second.Role {
		t.Fatal("not taken back", err)
	}
	// Not a clean one: only through a fence, with a new role.
	b.Release(ctx, v, second.Role, false)
	if ok, _ := b.Take(ctx, v); ok {
		t.Fatal("taken back after a mount that died")
	}
	want(b, "r3", false)
	fence()
	if h := get(t, b, v); h == nil || h.Role == second.Role {
		t.Fatalf("not granted again: %+v", h)
	}
	// Asked by a node that has gone meanwhile: nobody gets it.
	s.DB.Exec(ctx, "update flotila.volumes set want_node = 'a', want_at = now() - interval '2 minutes'")
	s.Down = func(context.Context, string) (bool, error) { return true, nil }
	fence()
	if get(t, a, v) != nil {
		t.Fatal("an old request was granted")
	}
}

func TestNodeRights(t *testing.T) {
	s, as := testStore(t)
	a := addNode(t, s, as, "a")
	v := volume(t, s)
	for _, q := range []string{"select * from flotila.volumes", "select * from flotila.settings", "update flotila.nodes set node = 'b'",
		"select * from " + ident(v) + ".x", "create role x", "create schema x"} {
		if _, err := a.DB.Exec(t.Context(), q); err == nil || !strings.Contains(err.Error(), "permission denied") {
			t.Errorf("%s: %v", q, err)
		}
	}
	// A volume's role is no storage node.
	a.Want(t.Context(), v, "r", false)
	s.FenceOnce(t.Context())
	h := get(t, a, v)
	if _, err := (NodeRecords{as(h.Role, h.Pass)}).Mine(t.Context()); err == nil {
		t.Error("a volume's role reads the records")
	}
	if s.Create(t.Context(), "Bad;name") == nil {
		t.Error("invalid name accepted")
	}
}

func TestTwoLoops(t *testing.T) {
	s, as := testStore(t)
	a := addNode(t, s, as, "a")
	v := volume(t, s)
	for i := range 5 {
		req := string(rune('a' + i))
		a.Want(t.Context(), v, req, true)
		done := make(chan error, 2)
		for range 2 {
			go func() { done <- s.FenceOnce(t.Context()) }()
		}
		<-done
		<-done
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		for get(t, a, v) == nil || get(t, a, v).Req != req {
			if s.FenceOnce(ctx); ctx.Err() != nil {
				t.Fatal("never granted")
			}
		}
		cancel()
		var n int
		s.DB.QueryRow(t.Context(), "select count(*) from pg_roles where rolname like $1", v+".%").Scan(&n)
		if n != 1 {
			t.Fatalf("%d roles", n)
		}
	}
}
