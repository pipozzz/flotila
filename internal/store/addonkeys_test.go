package store

import (
	"encoding/json"
	"strings"
	"testing"
)

// Records from before the add-on rename (#902).
func TestOldAddonRecords(t *testing.T) {
	var q SavedQuery
	if err := json.Unmarshal([]byte(`{"id":"q","name":"n","database":"p--e--pg","query":"SELECT 1"}`), &q); err != nil ||
		q.Name != "n" || q.Database != "p--e--pg" {
		t.Fatalf("query: %+v %v", q, err)
	}
	if b, _ := json.Marshal(q); !strings.Contains(string(b), `"addon":"p--e--pg"`) || strings.Contains(string(b), `"database"`) {
		t.Errorf("query written: %s", b)
	}
}
