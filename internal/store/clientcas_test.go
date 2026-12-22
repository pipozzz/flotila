package store

import (
	"errors"
	"strings"
	"testing"

	"github.com/pipozzz/flotila/internal/app"
)

// The CA sets in the edge's variable: kept once per set, with the apps
// using it, gone with the last one.
func TestNextClientCAs(t *testing.T) {
	items, err := nextClientCAs(nil, "shop--prod--a", map[string]string{"aaaa": "QUFB", "bbbb": "QkJC"}, false)
	if err != nil || len(items) != 4 || items["refs_aaaa"] != "shop--prod--a" || items["ca_bbbb"] != "QkJC" {
		t.Fatalf("%v %v", items, err)
	}
	// b shares aaaa; a drops bbbb.
	items, _ = nextClientCAs(items, "shop--prod--b", map[string]string{"aaaa": "QUFB"}, false)
	items, _ = nextClientCAs(items, "shop--prod--a", map[string]string{"aaaa": "QUFB"}, false)
	if items["refs_aaaa"] != "shop--prod--a shop--prod--b" || items["ca_bbbb"] != "" || len(items) != 2 {
		t.Fatalf("shared: %v", items)
	}
	// Saving again changes nothing.
	again, _ := nextClientCAs(items, "shop--prod--b", map[string]string{"aaaa": "QUFB"}, false)
	if len(again) != 2 || again["refs_aaaa"] != items["refs_aaaa"] {
		t.Fatalf("idempotent: %v", again)
	}
	// a gone: b keeps it; b gone: empty (the variable is deleted).
	items, _ = nextClientCAs(items, "shop--prod--a", nil, false)
	if items["refs_aaaa"] != "shop--prod--b" || items["ca_aaaa"] != "QUFB" {
		t.Fatalf("one left: %v", items)
	}
	if items, _ = nextClientCAs(items, "shop--prod--b", nil, false); len(items) != 0 {
		t.Fatalf("none left: %v", items)
	}
	// Adding (a save on its way) keeps the app's other sets.
	items, _ = nextClientCAs(nil, "shop--prod--a", map[string]string{"aaaa": "QUFB"}, false)
	items, _ = nextClientCAs(items, "shop--prod--a", map[string]string{"bbbb": "QkJC"}, true)
	if items["refs_aaaa"] != "shop--prod--a" || items["refs_bbbb"] != "shop--prod--a" || len(items) != 4 {
		t.Fatalf("add: %v", items)
	}
	if items, _ = nextClientCAs(items, "shop--prod--a", map[string]string{"bbbb": "QkJC"}, false); len(items) != 2 || items["ca_aaaa"] != "" {
		t.Fatalf("set after add: %v", items)
	}
	// An app ID that is a prefix of another's is not confused with it.
	items, _ = nextClientCAs(map[string]string{"ca_aaaa": "QUFB", "refs_aaaa": "shop--prod--ab"}, "shop--prod--a", nil, false)
	if items["refs_aaaa"] != "shop--prod--ab" {
		t.Fatalf("prefix: %v", items)
	}
	// The size limit counts the sets kept and the new ones.
	big := strings.Repeat("A", app.ClientCAsMaxBytes-10)
	items, _ = nextClientCAs(nil, "shop--prod--a", map[string]string{"aaaa": big}, false)
	if _, err := nextClientCAs(items, "shop--prod--b", map[string]string{"bbbb": strings.Repeat("B", 20)}, false); !errors.Is(err, ErrClientCAsFull) {
		t.Fatalf("full: %v", err)
	}
	if _, err := nextClientCAs(items, "shop--prod--b", map[string]string{"aaaa": big}, false); err != nil {
		t.Fatalf("a shared set takes no room: %v", err)
	}
	if _, err := nextClientCAs(items, "shop--prod--a", map[string]string{"bbbb": strings.Repeat("B", 20)}, false); err != nil {
		t.Fatalf("replacing its own set: %v", err)
	}
}
