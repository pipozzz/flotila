package server

import (
	"reflect"
	"testing"

	"github.com/pipozzz/flotila/internal/app"
)

func TestDesiredAppAndDiff(t *testing.T) {
	cur := &app.App{ID: "s--production--blog", Name: "blog", Project: "s", Environment: "production", Image: "ghost:5.1",
		Env:       map[string]string{"SECRET": "x", "OLD": "1"},
		Databases: []app.DBLink{{DB: "s--production--db", Name: "db", Kind: "postgres", Env: "DATABASE_URL"}},
		Services:  []app.Service{{Name: "web", Port: 2368, Count: 2, CPU: 200, MemoryMB: 256, Health: "/"}}}
	dbIDs := map[string]string{"production/db": "s--production--db"}
	kinds := map[string]string{"s--production--db": "postgres"}

	// The export of the app plans to no change.
	entry := canonApp(cur, "")
	for k := range cur.Env {
		entry["env"].(map[string]any)[k] = nil
	}
	var e map[string]any
	remarshal(entry, &e)
	_, want, err := desiredApp(e, cur, cur.ID, "s", "production", "blog", dbIDs, kinds)
	if err != nil {
		t.Fatal(err)
	}
	if f := diff(canonApp(cur, ""), canonApp(want, "")); len(f) != 0 {
		t.Fatalf("round trip differs: %v", f)
	}

	// Changes: image, one env value, a removed env key, count left out (default).
	remarshal(map[string]any{"image": "ghost:5.2", "env": map[string]any{"SECRET": nil, "NEW": 3},
		"databases": []any{map[string]any{"db": "db"}}, "services": []any{map[string]any{"name": "web", "port": 2368}}}, &e)
	body, want, err := desiredApp(e, cur, cur.ID, "s", "production", "blog", dbIDs, kinds)
	if err != nil {
		t.Fatal(err)
	}
	if got := body["env"].(map[string]any); got["SECRET"] != "x" || got["NEW"] != "3" {
		t.Fatalf("env body: %v", got)
	}
	got := diff(canonApp(cur, ""), canonApp(want, ""))
	if exp := []string{"env.NEW", "env.OLD", "image"}; !reflect.DeepEqual(got, exp) {
		t.Fatalf("diff %v, want %v", got, exp)
	}

	// null for a value that does not exist, and an unknown database.
	remarshal(map[string]any{"image": "x", "env": map[string]any{"NOPE": nil}, "services": []any{map[string]any{"name": "web"}}}, &e)
	if _, _, err := desiredApp(e, cur, cur.ID, "s", "production", "blog", dbIDs, kinds); err == nil {
		t.Fatal("null env without a current value: no error")
	}
	remarshal(map[string]any{"image": "x", "databases": []any{map[string]any{"db": "other"}}, "services": []any{map[string]any{"name": "web"}}}, &e)
	if _, _, err := desiredApp(e, cur, cur.ID, "s", "production", "blog", dbIDs, kinds); err == nil {
		t.Fatal("unknown database: no error")
	}
}
