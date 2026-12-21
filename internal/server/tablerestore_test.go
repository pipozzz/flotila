package server

import (
	"strings"
	"testing"
)

func TestParseTables(t *testing.T) {
	out := "public.users\n_timescaledb_internal._hyper_1_1_chunk\npublic.users\nbilling.Invoices\nweird.has space\n\n"
	if got := strings.Join(parseTables("postgres", out), ","); got != "billing.Invoices,public.users" {
		t.Fatal(got)
	}
	if got := strings.Join(parseTables("mysql", "orders\nusers\nbad-name\n"), ","); got != "orders,users" {
		t.Fatal(got)
	}
	if got := parseTables("mysql", ""); got == nil || len(got) != 0 {
		t.Fatalf("empty: %#v", got)
	}
}
