package server

import (
	"encoding/json"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/pipozzz/flotila/internal/store"
)

func dep(t time.Time, v uint64, image, spec string) *store.Deploy {
	return &store.Deploy{Time: t, JobVersion: v, Image: image, Spec: json.RawMessage(spec)}
}

func TestClassifyDeploy(t *testing.T) {
	base := `{"image":"a:1","services":[{"name":"web","count":2}]}`
	cases := []struct {
		name, prev, cur, prevImg, curImg string
		earlier                          []string
		kind, detail                     string
	}{
		{"image", base, `{"image":"a:2","services":[{"name":"web","count":2}]}`, "a:1", "a:2", nil, "deploy", ""},
		{"rollback", base, `{"image":"a:0","services":[{"name":"web","count":2}]}`, "a:1", "a:0", []string{"a:0"}, "rollback", ""},
		{"restart", base, `{"image":"a:1","restarted":"x","services":[{"name":"web","count":2}]}`, "a:1", "a:1", nil, "restart", ""},
		{"scale", base, `{"image":"a:1","services":[{"name":"web","count":4}]}`, "a:1", "a:1", nil, "scale", "web 2 → 4"},
		{"autoscale", base, `{"image":"a:1","services":[{"name":"web","count":2,"autoscale":{"max":5}}]}`, "a:1", "a:1", nil, "scale", ""},
		{"pause", base, `{"image":"a:1","paused":{"at":"2026-01-01T00:00:00Z"},"services":[{"name":"web","count":2}]}`, "a:1", "a:1", nil, "pause", ""},
		{"resume", `{"image":"a:1","paused":{"at":"2026-01-01T00:00:00Z"}}`, `{"image":"a:1","resumed":{"at":"2026-01-01T00:00:00Z"}}`, "a:1", "a:1", nil, "resume", ""},
		{"sleep", base, `{"image":"a:1","sleeping":{"web":"2026-01-01T00:00:00Z"},"services":[{"name":"web","count":2}]}`, "a:1", "a:1", nil, "sleep", "web"},
		{"wake", `{"image":"a:1","sleeping":{"web":"2026-01-01T00:00:00Z"}}`, `{"image":"a:1","woken":{"web":"2026-01-01T00:00:00Z"}}`, "a:1", "a:1", nil, "wake", ""},
		{"settings", base, `{"image":"a:1","services":[{"name":"web","count":2,"cpu":200}]}`, "a:1", "a:1", nil, "deploy", ""},
	}
	now := time.Now()
	for _, c := range cases {
		kind, detail := classifyDeploy(dep(now, 1, c.prevImg, c.prev), dep(now, 2, c.curImg, c.cur), c.earlier)
		if kind != c.kind || detail != c.detail {
			t.Errorf("%s: got %q %q, want %q %q", c.name, kind, detail, c.kind, c.detail)
		}
	}
	if k, _ := classifyDeploy(nil, dep(now, 0, "a:1", base), nil); k != "deploy" {
		t.Errorf("first: %q", k)
	}
}

func TestDeployMarkers(t *testing.T) {
	t0 := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	spec := func(img string) string { return `{"image":"` + img + `"}` }
	rs := []*store.Deploy{
		dep(t0, 0, "a:1", spec("a:1")),
		dep(t0.Add(time.Hour), 1, "a:2", spec("a:2")),
		dep(t0.Add(2*time.Hour), 2, "a:3", spec("a:3")),
		dep(t0.Add(3*time.Hour), 3, "a:1", spec("a:1")), // back to an earlier image
	}
	rs[2].By, rs[2].Commit = "ann", "abc123"
	ms := deployMarkers(rs, t0.Add(90*time.Minute), t0.Add(4*time.Hour))
	if len(ms) != 2 {
		t.Fatalf("markers: %+v", ms)
	}
	if ms[0].Kind != "deploy" || ms[0].By != "ann" || ms[0].Commit != "abc123" || *ms[0].Version != 2 {
		t.Errorf("first: %+v", ms[0])
	}
	if ms[1].Kind != "rollback" || ms[1].Image != "a:1" {
		t.Errorf("second: %+v", ms[1])
	}
}

func TestEventMarkers(t *testing.T) {
	t0 := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	evs := []store.Event{
		{Time: t0, Type: "deploy_succeeded", Name: "p--e--a"},
		{Time: t0.Add(time.Minute), Type: "app_paused", Name: "p--e--a"},
		{Time: t0.Add(2 * time.Hour), Type: "deploy_succeeded", Name: "p--e--a"}, // covered by records
		{Time: t0.Add(2 * time.Hour), Type: "deploy_failed", Name: "p--e--a", Detail: "boom"},
		{Time: t0.Add(3 * time.Hour), Type: "audit", Name: "p--e--a", User: "bob", Method: "POST", Path: "/api/apps/p--e--a/restart", Status: 200},
		{Time: t0.Add(3 * time.Hour), Type: "deploy_failed", Name: "p--e--b"},
		{Time: t0.Add(30 * time.Hour), Type: "deploy_failed", Name: "p--e--a"}, // after the window
	}
	ms := eventMarkers(evs, "p--e--a", t0, t0.Add(24*time.Hour), t0.Add(time.Hour))
	var kinds []string
	for _, m := range ms {
		kinds = append(kinds, m.Kind)
	}
	want := []string{"deploy", "pause", "failed", "restart"}
	if len(kinds) != len(want) {
		t.Fatalf("kinds %v, want %v", kinds, want)
	}
	for i := range want {
		if kinds[i] != want[i] {
			t.Fatalf("kinds %v, want %v", kinds, want)
		}
	}
	if ms[3].By != "bob" || ms[2].Detail != "boom" {
		t.Errorf("markers: %+v", ms)
	}
	db := []store.Event{
		{Time: t0, Type: "audit", Name: "p--e--d", Method: "PUT", Path: "/api/addons/p--e--d", Status: 200, User: "ann"},
		{Time: t0, Type: "audit", Name: "p--e--d", Method: "POST", Path: "/api/addons/p--e--d/restore", Status: 202},
		{Time: t0, Type: "db_failover", Name: "p--e--d"},
	}
	for i := range db {
		if !markerEvent(&db[i]) {
			t.Errorf("event %d not a marker", i)
		}
	}
	ms = eventMarkers(db, "p--e--d", t0, t0.Add(time.Hour), time.Time{})
	if len(ms) != 3 || ms[0].Kind != "change" || ms[1].Kind != "restore" || ms[2].Kind != "failover" {
		t.Errorf("db markers: %+v", ms)
	}
}

func TestMarkerEvent(t *testing.T) {
	no := []store.Event{
		{Type: "audit", Name: "x", Method: "POST", Path: "/api/apps/x/restart", Status: 403},
		{Type: "audit", Name: "x", Method: "PUT", Path: "/api/apps/x", Status: 200}, // deploy records hold these
		{Type: "audit", Name: "x", Method: "PUT", Path: "/api/addons/x/notes", Status: 200},
		{Type: "build_failed", Name: "x"},
	}
	for i := range no {
		if markerEvent(&no[i]) {
			t.Errorf("event %d is a marker: %+v", i, no[i])
		}
	}
}

func TestMarkerWindow(t *testing.T) {
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	r := httptest.NewRequest("GET", "/x", nil)
	from, to, err := markerWindow(r, now)
	if err != nil || !to.Equal(now) || !from.Equal(now.Add(-24*time.Hour)) {
		t.Errorf("default: %v %v %v", from, to, err)
	}
	r = httptest.NewRequest("GET", "/x?from=1797930000&to=2026-12-22T13:00:00Z", nil)
	if from, _, err = markerWindow(r, now); err != nil || from.Unix() != 1797930000 {
		t.Errorf("parsed: %v %v", from, err)
	}
	for _, q := range []string{"?from=x", "?to=x", "?from=1798000000&to=1797930000", "?from=1700000000&to=1797930000"} {
		if _, _, err := markerWindow(httptest.NewRequest("GET", "/x"+q, nil), now); err == nil {
			t.Errorf("%s: no error", q)
		}
	}
	ms := make([]Marker, markersMax+5)
	for i := range ms {
		ms[i].Time = now.Add(time.Duration(-i) * time.Minute)
	}
	v := finishMarkers(now, now, ms)
	if !v.Truncated || len(v.Markers) != markersMax || !v.Markers[len(v.Markers)-1].Time.Equal(now) {
		t.Errorf("truncate: %v %d", v.Truncated, len(v.Markers))
	}
}
