package store

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestCapChanges(t *testing.T) {
	var cs []Change
	for i := range 40 {
		cs = append(cs, Change{Path: fmt.Sprintf("services[web-%d].%s", i, strings.Repeat("p", 150)), Kind: "changed",
			From: strings.Repeat("ü", 200), To: strings.Repeat("x", 200)})
	}
	cs[0].Path, cs[0].From, cs[0].To = "image", "nginx:1.27", "nginx:1.28"
	out, more := CapChanges(cs, 0, ChangesBytes)
	if len(out) == 0 || more == 0 || len(out)+more != len(cs) {
		t.Fatalf("kept %d, more %d", len(out), more)
	}
	b, _ := json.Marshal(out)
	if len(b) > ChangesBytes {
		t.Errorf("change set %d bytes, over %d", len(b), ChangesBytes)
	}
	if out[0].From == "" || out[len(out)-1].From != "" {
		t.Errorf("values first, then paths alone: %+v", out)
	}
	if out, more := CapChanges([]Change{{Path: "image", Kind: "changed", From: "a", To: "b"}}, 0, ChangesBytes); len(out) != 1 || more != 0 || out[0].To != "b" {
		t.Errorf("small: %+v %d", out, more)
	}
}

// A full segment of the largest events stays under a variable's 64 KiB.
func TestEventSegmentFits(t *testing.T) {
	var cs []Change
	for i := range 40 {
		cs = append(cs, Change{Path: strings.Repeat("\"", 300) + fmt.Sprint(i), Kind: "changed", From: strings.Repeat("\\", 300), To: strings.Repeat("&", 300)})
	}
	big := strings.Repeat("x", 400) // the clipped fields at their longest: few changes fit
	evs := make([]Event, EventsPerSegment)
	for i := range evs {
		e := Event{Seq: 1 << 40, Time: time.Now(), Type: "audit", Project: strings.Repeat("p", 40), Name: big, Detail: big,
			User: strings.Repeat("u", 64), Method: "DELETE", Path: big, Status: 503, Rule: strings.Repeat("r", 64)}
		e.Detail, e.Path, e.Name = clip(e.Detail, 240), clip(e.Path, 200), clip(e.Name, 128)
		e.Changes = cs
		capEventChanges(&e)
		if len(e.Changes)+e.ChangesMore != len(cs) {
			t.Fatalf("%d changes + %d more", len(e.Changes), e.ChangesMore)
		}
		e.Prev, e.Hash = strings.Repeat("a", 64), strings.Repeat("b", 64)
		evs[i] = e
	}
	b, _ := json.Marshal(evs)
	if len(b) >= 63<<10 {
		t.Errorf("a full segment is %d bytes", len(b))
	}
	// A usual write keeps its whole change set.
	e := Event{Seq: 1234, Time: time.Now(), Type: "audit", Project: "shop", Name: "shop--prod--web", User: "ana",
		Method: "PATCH", Path: "/api/apps/shop--prod--web", Status: 200, Detail: "via session",
		Changes: []Change{{Path: "image", Kind: "changed", From: "ghcr.io/acme/web:1.4.2", To: "ghcr.io/acme/web:1.4.3"},
			{Path: "services[web].memory_mb", Kind: "changed", From: "256", To: "512"}, {Path: "env.API_KEY", Kind: "changed", To: "(changed)"}}}
	capEventChanges(&e)
	if len(e.Changes) != 3 || e.ChangesMore != 0 || e.Changes[0].To != "ghcr.io/acme/web:1.4.3" {
		t.Errorf("usual write: %+v %d", e.Changes, e.ChangesMore)
	}
}

// Events without changes hash as before: the chain's form is unchanged.
func TestEventHashWithoutChanges(t *testing.T) {
	e := Event{Seq: 3, Type: "audit", User: "ana", Method: "PUT", Path: "/api/apps/x", Status: 200}
	b, _ := json.Marshal(e)
	if strings.Contains(string(b), "changes") {
		t.Errorf("empty changes marshalled: %s", b)
	}
}
