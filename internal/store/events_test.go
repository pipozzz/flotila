package store

import (
	"encoding/json"
	"testing"
	"time"
)

func TestEventHash(t *testing.T) {
	e := Event{Seq: 7, Time: time.Date(2026, 12, 19, 10, 4, 5, 123456789, time.UTC), Type: "audit", Project: "shop", Name: "shop--prod--web",
		User: "eva", Method: "PUT", Path: "/api/apps/shop--prod--web", Status: 200, Prev: "ab12"}
	e.Hash = EventHash(e)
	// Stored and read back (the way verification sees it): the same hash.
	b, _ := json.Marshal([]Event{e})
	var back []Event
	if err := json.Unmarshal(b, &back); err != nil {
		t.Fatal(err)
	}
	if EventHash(back[0]) != e.Hash {
		t.Fatal("hash changed in a round trip")
	}
	for name, change := range map[string]func(*Event){
		"detail": func(x *Event) { x.Detail = "x" },
		"status": func(x *Event) { x.Status = 500 },
		"prev":   func(x *Event) { x.Prev = "cd34" },
		"seq":    func(x *Event) { x.Seq = 8 },
		"time":   func(x *Event) { x.Time = x.Time.Add(time.Second) },
	} {
		c := back[0]
		change(&c)
		if EventHash(c) == e.Hash {
			t.Errorf("%s: same hash", name)
		}
	}
}
