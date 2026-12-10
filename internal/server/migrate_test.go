package server

import (
	"testing"
	"time"

	"github.com/pipozzz/flotila/internal/store"
)

func TestReadOnlyReason(t *testing.T) {
	soon := time.Now().Add(time.Minute)
	for _, c := range []struct {
		name string
		sc   store.Schema
		ro   bool
	}{
		{"current", store.Schema{Version: SchemaVersion}, false},
		{"newer data", store.Schema{Version: SchemaVersion + 1}, true},
		{"not migrated yet", store.Schema{Version: SchemaVersion - 1}, true},
		{"someone migrating", store.Schema{Version: SchemaVersion - 1, Target: SchemaVersion, Owner: "other", LeaseUntil: soon}, true},
		{"I am migrating", store.Schema{Version: SchemaVersion - 1, Target: SchemaVersion, Owner: replicaID, LeaseUntil: soon}, false},
	} {
		if got := readOnlyReason(&c.sc, replicaID) != nil; got != c.ro {
			t.Errorf("%s: read-only %v, want %v", c.name, got, c.ro)
		}
	}
}

func TestMigrationsInOrder(t *testing.T) {
	for i, m := range migrations {
		if m.to != i+1 {
			t.Fatalf("migration %d (%s) goes to v%d", i, m.name, m.to)
		}
	}
}

func TestEqualJSON(t *testing.T) {
	if !equalJSON(`{"a":1,"b":[1,2]}`, `{"b":[1,2],"a":1}`) || equalJSON(`{"a":1}`, `{"a":2}`) {
		t.Fatal("equalJSON")
	}
}
