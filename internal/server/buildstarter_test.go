package server

import (
	"context"
	"net/http/httptest"
	"testing"

	"github.com/pipozzz/flotila/internal/store"
)

// A build's events name the user who started it (#800: their desktop
// notifications follow the event log's user).
func TestBuildEventsNameStarter(t *testing.T) {
	nc, done := fakeVars(t)
	defer done()
	s := &Server{nomad: nc, store: store.New(nc)}
	if err := s.store.PutSchema(&store.Schema{Version: SchemaVersion}); err != nil {
		t.Fatal(err)
	}
	s.logNotified([]event{
		{Event: "build_succeeded", Name: "shop--prod--web", Project: "shop", subject: "ana"},
		{Event: "build_failed", Name: "shop--prod--web", Project: "shop"},
	})
	s.flushEvents()
	evs, _, err := s.store.EventsAfter(0, 10, func(*store.Event) bool { return true })
	if err != nil || len(evs) != 2 {
		t.Fatalf("%v %+v", err, evs)
	}
	if evs[0].User != "ana" || evs[1].User != "" {
		t.Fatalf("users %q %q", evs[0].User, evs[1].User)
	}

	for via, want := range map[string]string{"session": "ana", "token": "ana", "session+mcp": "ana", "root": "", "open": "", "ci": ""} {
		r := httptest.NewRequest("POST", "/api/apps/x/build", nil)
		r = r.WithContext(context.WithValue(r.Context(), idKey{}, identity{Name: "ana", Via: via}))
		if got := starter(r); got != want {
			t.Errorf("%s: %q", via, got)
		}
	}
	// An approved build replayed as the approver is the requester's.
	r := httptest.NewRequest("POST", "/api/apps/x/build", nil)
	ctx := context.WithValue(context.WithValue(r.Context(), idKey{}, identity{Name: "boss", Via: "session"}), requesterKey{}, "ana")
	if got := starter(r.WithContext(ctx)); got != "ana" {
		t.Errorf("replayed: %q", got)
	}
	// A build's deploy is recorded for its starter.
	if by, _ := withDeployBy(r, "ana").Context().Value(deployByKey{}).(string); by != "ana" {
		t.Errorf("deploy by %q", by)
	}
	if withDeployBy(r, "") != r {
		t.Error("no starter: request unchanged")
	}
}
