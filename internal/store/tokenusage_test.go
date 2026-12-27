package store

import (
	"encoding/json"
	"testing"
	"time"
)

// A record from before the add-on rename keeps its "db" scope as "addons".
func TestTokenUsageOldScope(t *testing.T) {
	var u TokenUsage
	in := `{"first":"2026-01-01T00:00:00Z","last":"2026-01-02T00:00:00Z","scopes":{"db":{"first":"2026-01-01T00:00:00Z","last":"2026-01-02T00:00:00Z"},"read":{"first":"2026-01-01T00:00:00Z","last":"2026-01-01T00:00:00Z"}}}`
	if err := json.Unmarshal([]byte(in), &u); err != nil {
		t.Fatal(err)
	}
	if _, ok := u.Scopes["db"]; ok {
		t.Fatal("db kept")
	}
	if got := u.Scopes["addons"].Last; !got.Equal(time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("addons last = %v", got)
	}
}
