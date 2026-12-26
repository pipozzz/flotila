package server

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"testing"

	"github.com/pipozzz/flotila/internal/auth"
	"github.com/pipozzz/flotila/internal/store"
)

// Alert events carry the condition's key and the silence (#873: TV mode
// works out what fires from them), and type=alerts lists every alert kind.
func TestAlertEventsKeyed(t *testing.T) {
	nc, done := fakeVars(t)
	defer done()
	s := &Server{nomad: nc, store: store.New(nc)}
	if err := s.store.PutSchema(&store.Schema{Version: SchemaVersion}); err != nil {
		t.Fatal(err)
	}
	s.logNotified([]event{
		{Event: "service_down", Name: "shop--prod--web", Project: "shop", Rule: "service_down", alertKey: "service_down/shop--prod--web/web"},
		{Event: "service_down", Name: "shop--prod--web", Project: "shop", Rule: "service_down", alertKey: "service_down/shop--prod--web/worker", silenced: true},
		{Event: "deploy_failed", Name: "shop--prod--web", Project: "shop"},
		{Event: "service_down", Name: "shop--prod--web", Project: "shop", Rule: "service_down", Resolved: true, alertKey: "service_down/shop--prod--web/web"},
	})
	s.flushEvents()

	r := httptest.NewRequest("GET", "/api/events?type=alerts,deploy_failed&project=shop", nil)
	r = r.WithContext(context.WithValue(r.Context(), idKey{}, identity{Name: "admin", Role: auth.Admin, base: auth.Admin, baseAll: true}))
	w := httptest.NewRecorder()
	s.listEvents(w, r)
	var out struct{ Events []store.Event }
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil || w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if len(out.Events) != 4 {
		t.Fatalf("%+v", out.Events)
	}
	// Newest first.
	if e := out.Events[0]; e.Alert != "service_down/shop--prod--web/web" || !e.Resolved {
		t.Errorf("resolved: %+v", e)
	}
	if e := out.Events[2]; e.Alert != "service_down/shop--prod--web/worker" || !e.Silenced {
		t.Errorf("silenced: %+v", e)
	}
	if e := out.Events[1]; e.Alert != "" || e.Silenced {
		t.Errorf("not an alert: %+v", e)
	}

	r = httptest.NewRequest("GET", "/api/events?type=alerts", nil)
	r = r.WithContext(context.WithValue(r.Context(), idKey{}, identity{Name: "admin", Role: auth.Admin, base: auth.Admin, baseAll: true}))
	w = httptest.NewRecorder()
	s.listEvents(w, r)
	out.Events = nil
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	if len(out.Events) != 3 {
		t.Fatalf("type=alerts: %+v", out.Events)
	}
}
