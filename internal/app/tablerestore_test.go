package app

import (
	"strings"
	"testing"
)

func TestPickTables(t *testing.T) {
	avail := []string{"billing.Invoices", "public.orders", "public.users"}
	got, err := PickTables("postgres", []string{"users", "billing.Invoices", "public.users"}, avail)
	if err != nil || strings.Join(got, ",") != "public.users,billing.Invoices" {
		t.Fatalf("pick: %v %v", got, err)
	}
	for _, bad := range [][]string{nil, {"nope"}, {"public.users; DROP"}, {"users'"}, {"a.b.c"}} {
		if _, err := PickTables("postgres", bad, avail); err == nil {
			t.Errorf("%q passed", bad)
		}
	}
	if _, err := PickTables("mysql", []string{"public.users"}, []string{"public.users"}); err == nil {
		t.Error("a dotted mysql name passed")
	}
	if got, err := PickTables("mysql", []string{"users"}, []string{"users"}); err != nil || got[0] != "users" {
		t.Fatalf("mysql: %v %v", got, err)
	}
	many := make([]string, MaxRestoreTables+1)
	if _, err := PickTables("mysql", many, nil); err == nil || !strings.Contains(err.Error(), "at most") {
		t.Fatalf("too many: %v", err)
	}
}

func TestRestoredName(t *testing.T) {
	if n := RestoredName("users", "20261221100000"); n != "users_restored_20261221100000" {
		t.Fatal(n)
	}
	long := strings.Repeat("x", 63)
	if n := RestoredName(long, "20261221100000"); len(n) != 63 || !strings.HasSuffix(n, "_restored_20261221100000") {
		t.Fatalf("%s (%d)", n, len(n))
	}
	ts := TableTargets("postgres", []string{"s.t"}, TablesOriginal, "1")
	if ts[0].As != "s.t" {
		t.Fatal(ts)
	}
	if ts := TableTargets("mysql", []string{"t"}, TablesRename, "1"); ts[0].As != "t_restored_1" {
		t.Fatal(ts)
	}
}
