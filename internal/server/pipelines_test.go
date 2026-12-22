package server

import (
	"testing"
	"time"

	"github.com/pipozzz/flotila/internal/store"
)

func TestDecideMove(t *testing.T) {
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	healthy := stageHealth{State: "healthy", Since: now.Add(-3 * time.Hour), Version: 4}
	none := func() (string, string) { return "", "" }
	asked := false
	alert := func() (string, string) { asked = true; return "alert", "firing alert service_down" }
	cases := []struct {
		name   string
		f      moveFacts
		conds  func() (string, string)
		status string
		hold   string
	}{
		{"no source", moveFacts{NoSource: true}, none, "none", ""},
		{"no target", moveFacts{NoTarget: true}, none, "no_target", ""},
		{"in sync", moveFacts{Same: true, Health: healthy}, none, "in_sync", ""},
		{"deploying", moveFacts{Health: stageHealth{State: "deploying"}, Soak: time.Hour}, none, "deploying", ""},
		{"failed deploy", moveFacts{Health: stageHealth{State: "failed", Reason: "x"}, Soak: time.Hour}, none, "held", "unhealthy"},
		{"paused app", moveFacts{Health: stageHealth{State: "paused"}, Soak: time.Hour}, none, "held", "paused"},
		{"soaking", moveFacts{Health: healthy, Soak: 4 * time.Hour}, alert, "soaking", ""},
		{"pipeline paused", moveFacts{Health: healthy, Soak: time.Hour, Paused: true}, alert, "paused", ""},
		{"alert", moveFacts{Health: healthy, Soak: time.Hour}, alert, "held", "alert"},
		{"frozen", moveFacts{Health: healthy, Soak: time.Hour, Frozen: "frozen until"}, none, "held", "frozen"},
		{"ready", moveFacts{Health: healthy, Soak: time.Hour}, none, "ready", ""},
		{"pending approval", moveFacts{Health: healthy, Soak: time.Hour, Rec: &store.PipelineMove{Status: "pending_approval", Approval: "a1"},
			Approval: &store.Approval{ID: "a1", Status: "pending"}}, none, "pending_approval", ""},
		{"rejected approval", moveFacts{Health: healthy, Soak: time.Hour, Rec: &store.PipelineMove{Status: "pending_approval", Approval: "a1"},
			Approval: &store.Approval{ID: "a1", Status: "rejected", DecidedBy: "ann"}}, none, "rejected", ""},
		{"approval gone", moveFacts{Health: healthy, Soak: time.Hour, Rec: &store.PipelineMove{Status: "pending_approval", Approval: "a1"}}, none, "rejected", ""},
		{"approved, failed", moveFacts{Health: healthy, Soak: time.Hour, Rec: &store.PipelineMove{Status: "pending_approval", Approval: "a1"},
			Approval: &store.Approval{ID: "a1", Status: "approved", Error: "policy"}}, none, "failed", ""},
		{"approved", moveFacts{Health: healthy, Soak: time.Hour, Rec: &store.PipelineMove{Status: "pending_approval", Approval: "a1"},
			Approval: &store.Approval{ID: "a1", Status: "approved"}}, none, "ready", ""},
		{"stays rejected", moveFacts{Health: healthy, Soak: time.Hour, Rec: &store.PipelineMove{Status: "rejected"}}, none, "rejected", ""},
		{"failed recently", moveFacts{Health: healthy, Soak: time.Hour, Rec: &store.PipelineMove{Status: "failed", Since: now.Add(-time.Minute)}}, none, "failed", ""},
		{"failed long ago", moveFacts{Health: healthy, Soak: time.Hour, Rec: &store.PipelineMove{Status: "failed", Since: now.Add(-time.Hour)}}, none, "ready", ""},
	}
	for _, c := range cases {
		asked = false
		got := decideMove(c.f, c.conds, now)
		if got.Status != c.status || got.Hold != c.hold {
			t.Errorf("%s: %+v, want %s/%s", c.name, got, c.status, c.hold)
		}
		if c.name == "soaking" && (asked || !got.SoakUntil.Equal(now.Add(time.Hour))) {
			t.Errorf("soaking: conditions asked %v, until %v", asked, got.SoakUntil)
		}
	}
}
