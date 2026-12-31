package sharedfs

import (
	"errors"
	"testing"
)

func TestRestored(t *testing.T) {
	s, as := testStore(t)
	ctx := t.Context()
	one := func(q string, args ...any) (v string) {
		t.Helper()
		if err := s.DB.QueryRow(ctx, q, args...).Scan(&v); err != nil {
			t.Fatal(err)
		}
		return
	}
	db := one("select current_database()")
	if err := s.Restored(ctx, "0123abcd"); !errors.Is(err, ErrNotRestored) {
		t.Fatalf("the database from before: %v", err)
	}
	n := addNode(t, s, as, "a")
	vol, err := s.Ensure(ctx, "shop--prod--web.data-data")
	if err != nil {
		t.Fatal(err)
	}
	if err := n.Want(ctx, vol, "r1", false); err != nil {
		t.Fatal(err)
	}
	if err := s.FenceOnce(ctx); err != nil {
		t.Fatal(err)
	}
	mine, err := n.Mine(ctx)
	if err != nil || len(mine) != 1 {
		t.Fatalf("%v %v", mine, err)
	}
	mount := as(mine[0].Role, mine[0].Pass)
	if _, err := mount.Exec(ctx, "create table "+ident(vol)+".jfs_counter (name text, value bigint); insert into "+ident(vol)+".jfs_counter values ('nextChunk', 7), ('usedSpace', 7)"); err != nil {
		t.Fatal(err)
	}
	if _, err := n.Read(ctx, vol); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.Exec(ctx, "comment on database "+ident(db)+" is 'restored 0123abcd'"); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := s.Restored(ctx, "0123abcd"); err != nil {
			t.Fatal(err)
		}
	}
	if v := one("select string_agg(value::text, ' ' order by name) from " + ident(vol) + ".jfs_counter"); v != "100000007 7" {
		t.Errorf("counters %s", v)
	}
	if _, err := mount.Exec(ctx, "update "+ident(vol)+".jfs_counter set value = 0"); err == nil {
		t.Error("a mount from before may still write")
	}
	if v := one("select count(*)::text from pg_roles where rolname like $1", vol+".%"); v != "0" {
		t.Errorf("%s roles of mounts left", v)
	}
	if l, err := s.Nodes(ctx); err != nil || len(l) != 0 {
		t.Errorf("nodes %v %v", l, err)
	}
	// Everything works as with a new database, with the data there.
	b := addNode(t, s, as, "a")
	b.Want(ctx, vol, "r2", false)
	if err := s.FenceOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if mine, err = b.Mine(ctx); err != nil || len(mine) != 1 {
		t.Fatalf("not granted again: %v %v", mine, err)
	}
	if _, err := as(mine[0].Role, mine[0].Pass).Exec(ctx, "update "+ident(vol)+".jfs_counter set value = value + 1"); err != nil {
		t.Errorf("the new mount: %v", err)
	}
	if _, err := b.Read(ctx, vol); err != nil {
		t.Errorf("the reader: %v", err)
	}
}
