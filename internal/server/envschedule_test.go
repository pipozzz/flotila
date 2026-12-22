package server

import (
	"strings"
	"testing"
	"time"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/store"
)

func TestEnvScheduleAdvance(t *testing.T) {
	rec := &store.EnvScheduleRec{Project: "p", Environment: "staging",
		Schedule: app.EnvSchedule{Pause: []string{"0 20 * * *"}, Resume: []string{"0 7 * * *"}}}
	t0 := time.Date(2026, 12, 16, 21, 0, 0, 0, time.UTC)
	if !advance(rec, t0) || rec.State.Action != app.EnvPause || !rec.State.Applied.Equal(t0) {
		t.Fatalf("%+v", rec.State)
	}
	rec.State.Done = []string{"web"}
	if advance(rec, t0.Add(time.Hour)) {
		t.Fatal("same entry")
	}
	// An override lasts until the next entry.
	setEnvState(rec, &store.EnvScheduleState{Action: app.EnvResume, Since: t0.Add(time.Hour), Applied: t0.Add(time.Hour), Override: true, By: "ann"})
	if advance(rec, t0.Add(2*time.Hour)) || rec.State.Action != app.EnvResume {
		t.Fatalf("override: %+v", rec.State)
	}
	if len(rec.History) != 1 || rec.History[0].Done != nil {
		t.Fatalf("history: %+v", rec.History)
	}
	next := time.Date(2026, 12, 17, 7, 0, 30, 0, time.UTC)
	if !advance(rec, next) || rec.State.Action != app.EnvResume || rec.State.Override || len(rec.History) != 2 {
		t.Fatalf("next: %+v", rec)
	}
	for i := 0; i < 30; i++ {
		setEnvState(rec, &store.EnvScheduleState{Action: app.EnvPause})
	}
	if len(rec.History) != store.MaxEnvScheduleHistory {
		t.Fatal(len(rec.History))
	}
}

func TestEnvStateEvents(t *testing.T) {
	t0 := time.Date(2026, 12, 16, 20, 0, 0, 0, time.UTC)
	rec := &store.EnvScheduleRec{Project: "p", Environment: "staging",
		State:   &store.EnvScheduleState{Action: app.EnvResume, Since: t0.Add(time.Hour), Applied: t0.Add(time.Hour), Override: true, By: "ann"},
		History: []store.EnvScheduleState{{Action: app.EnvPause, Cron: "0 20 * * *", Since: t0, Applied: t0.Add(30 * time.Second)}}}
	evs := envStateEvents(rec, t0)
	if len(evs) != 2 || evs[0].Event != "env_resumed" || !strings.Contains(evs[0].Detail, "by ann") ||
		evs[1].Event != "env_paused" || !strings.Contains(evs[1].Detail, "0 20 * * *") || evs[1].Name != "p/staging" {
		t.Fatalf("%+v", evs)
	}
	if evs := envStateEvents(rec, t0.Add(2*time.Hour)); len(evs) != 0 {
		t.Fatalf("old: %+v", evs)
	}
	for _, e := range []string{"env_paused", "env_resumed"} {
		found := false
		for _, x := range eventTypes {
			found = found || x == e
		}
		if !found {
			t.Fatal(e)
		}
	}
}
