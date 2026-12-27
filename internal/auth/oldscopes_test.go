package auth

import (
	"encoding/json"
	"slices"
	"testing"
)

// A token stored with the scope "db" (before the add-ons, #902) has "addons".
func TestOldScopeDB(t *testing.T) {
	var tok Token
	if err := json.Unmarshal([]byte(`{"id":"x","scopes":["read","db"]}`), &tok); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(tok.Scopes, []string{"read", "addons"}) {
		t.Errorf("scopes %v", tok.Scopes)
	}
}
