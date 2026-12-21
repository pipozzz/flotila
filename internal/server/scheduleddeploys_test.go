package server

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/store"
)

func TestSchedDeployAction(t *testing.T) {
	now := time.Date(2026, 12, 24, 2, 0, 0, 0, time.UTC)
	rec := func(status string, f func(*store.ScheduledDeploy)) *store.ScheduledDeploy {
		d := &store.ScheduledDeploy{ID: "a1", Status: status, At: now.Add(-time.Second), Created: now.Add(-time.Hour)}
		if f != nil {
			f(d)
		}
		return d
	}
	cases := []struct {
		name string
		d    *store.ScheduledDeploy
		want string
	}{
		{"pending, later", rec("pending", func(d *store.ScheduledDeploy) { d.At = now.Add(time.Minute) }), ""},
		{"pending, due", rec("pending", nil), "run"},
		{"pending, frozen, retry later", rec("pending", func(d *store.ScheduledDeploy) { d.LeaseUntil = now.Add(30 * time.Second) }), ""},
		{"pending, frozen, retry now", rec("pending", func(d *store.ScheduledDeploy) { d.LeaseUntil = now.Add(-time.Second) }), "run"},
		{"running", rec("running", func(d *store.ScheduledDeploy) { d.LeaseUntil = now.Add(time.Minute) }), ""},
		{"running, replica died", rec("running", func(d *store.ScheduledDeploy) { d.LeaseUntil = now.Add(-time.Second) }), "run"},
		{"done recently", rec("done", func(d *store.ScheduledDeploy) { d.Finished = now.Add(-time.Hour) }), ""},
		{"done long ago", rec("done", func(d *store.ScheduledDeploy) { d.Finished = now.Add(-31 * 24 * time.Hour) }), "purge"},
		{"cancelled long ago", rec("cancelled", func(d *store.ScheduledDeploy) { d.Finished = now.Add(-31 * 24 * time.Hour) }), "purge"},
	}
	for _, c := range cases {
		if got := schedDeployAction(c.d, now); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

func TestSummarizePatch(t *testing.T) {
	var p map[string]any
	json.Unmarshal([]byte(`{"image":"acme/web:1.5","env":{"B":"secret-value","A":"x","OLD":null},"services":{"worker":{"count":2},"web":{"cpu":200}},"labels":{"a":"b"}}`), &p)
	got := summarizePatch(p)
	want := "env A, B (removed OLD); image acme/web:1.5; labels; services web, worker"
	if got != want {
		t.Fatalf("summary %q, want %q", got, want)
	}
	if strings.Contains(got, "secret") {
		t.Fatal("an env value in the summary")
	}
}

func TestCheckScheduledPatch(t *testing.T) {
	a := &app.App{ID: "p--e--w", Name: "w", Project: "p", Environment: "e", Image: "busybox:1.37"}
	for body, ok := range map[string]bool{
		`{"image":"busybox:1.36"}`:        true,
		`{"env":{"A":"1"}}`:               true,
		`{"env_restore":3}`:               true,
		`{}`:                              false,
		`[1]`:                             false,
		`{"project":"other"}`:             false,
		`{"services":[{"count":"many"}]}`: false,
		`"image"`:                         false,
	} {
		if _, err := checkScheduledPatch(a, json.RawMessage(body)); (err == nil) != ok {
			t.Errorf("%s: %v", body, err)
		}
	}
}

func TestScheduledDeployEventTypes(t *testing.T) {
	for _, e := range []string{"deploy_scheduled", "scheduled_deploy_done", "scheduled_deploy_failed"} {
		if !slices.Contains(eventTypes, e) {
			t.Errorf("%s is not an event type", e)
		}
	}
}

func TestScheduledIdentityNonUser(t *testing.T) {
	s := &Server{}
	id, err := s.scheduledIdentity(&store.ScheduledDeploy{ID: "a1", By: "root", Role: "admin", Project: "p"})
	if err != nil || id.roleIn("p") != "admin" || id.sees("q") || id.Name != "root" {
		t.Fatalf("root: %+v %v", id, err)
	}
	if _, err := s.scheduledIdentity(&store.ScheduledDeploy{ID: "a1", By: "ci", Role: "viewer", Project: "p"}); err == nil {
		t.Fatal("a viewer runs a scheduled deploy")
	}
}
