package server

import (
	"testing"
	"time"

	"github.com/hashicorp/nomad/api"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/store"
)

// An app with a release command is stored twice per new image: aborting
// its canary puts back the one before both.
func TestPreviousSpecSkipsUnreleased(t *testing.T) {
	nc, done := fakeVars(t)
	defer done()
	st := store.New(nc)
	put := func(image, released string) {
		t.Helper()
		if err := st.Put(&app.App{ID: "p--e--web", Project: "p", Environment: "e", Name: "web", Image: image, Released: released,
			Release: []string{"migrate"}, Services: []app.Service{{Name: "web", Port: 80, Count: 1}}}); err != nil {
			t.Fatal(err)
		}
	}
	put("web:1", "")
	put("web:1", "web:1") // released and deployed
	put("web:2", "web:1") // its release failed: never deployed
	put("web:3", "web:1")
	put("web:3", "web:3")
	prev, err := st.PreviousSpec("p--e--web")
	if err != nil || prev == nil || prev.Image != "web:1" || prev.NeedsRelease() {
		t.Fatalf("%+v %v", prev, err)
	}
}

// A deploy over a canary that waits (or was rolled back) keeps the spec
// before both: that one's version is what an abort brings back.
func TestPreviousSpecSkipsUnproven(t *testing.T) {
	nc, done := fakeVars(t)
	defer done()
	st := store.New(nc)
	waits := false
	st.OnUnproven(func(string) bool { return waits })
	put := func(image string) {
		t.Helper()
		if err := st.Put(&app.App{ID: "p--e--web", Project: "p", Environment: "e", Name: "web", Image: image,
			Services: []app.Service{{Name: "web", Port: 80, Count: 1}}}); err != nil {
			t.Fatal(err)
		}
	}
	previous := func(want string) {
		t.Helper()
		if prev, err := st.PreviousSpec("p--e--web"); err != nil || prev == nil || prev.Image != want {
			t.Fatalf("%+v %v, want %s", prev, err, want)
		}
	}
	put("web:1")
	put("web:2") // a canary
	waits = true
	put("web:3")
	previous("web:1")
	waits = false // promoted
	put("web:4")
	previous("web:3")
}

func TestAppAlertSince(t *testing.T) {
	nc, done := fakeVars(t)
	defer done()
	s := &Server{nomad: nc, store: store.New(nc)}
	at := time.Now().UTC()
	st := &store.NotifyState{Firing: map[string]store.Alert{"crash_loop/w/web": {Event: "crash_loop", Name: "w", Since: at}}}
	if err := s.store.ClaimNotifyState(st, 0); err != nil {
		t.Fatal(err)
	}
	a := &app.App{ID: "w"}
	if s.appAlert(a, at.Add(-time.Minute), canaryAlerts) == "" || s.appAlert(a, at.Add(time.Minute), nil) != "" || s.appAlert(a, time.Time{}, []string{"metric"}) != "" {
		t.Fatal("an alert from before the deployment counts, or one after it does not")
	}
}

func TestStableCount(t *testing.T) {
	job := func(v uint64, stable bool, count int) *api.Job {
		name := "web"
		return &api.Job{Version: &v, Stable: &stable, TaskGroups: []*api.TaskGroup{{Name: &name, Count: &count}}}
	}
	vs := []*api.Job{job(7, false, 5), job(6, false, 4), job(5, true, 2), job(3, true, 1)}
	if n := stableCount(vs, 7, "web", 5); n != 2 {
		t.Fatal(n)
	}
	if n := stableCount(vs, 7, "new", 3); n != 0 {
		t.Fatal(n)
	}
	if n := stableCount(vs[:2], 7, "web", 5); n != 5 {
		t.Fatal(n)
	}
}

func TestRegistryJobKeepsDisk(t *testing.T) {
	job := &api.Job{TaskGroups: []*api.TaskGroup{{}}}
	if registryJobKeepsDisk(job, true) || !registryJobKeepsDisk(job, false) {
		t.Fatal("an older job bound to a machine must be registered again")
	}
	job.TaskGroups[0].Disconnect = &api.DisconnectStrategy{}
	if !registryJobKeepsDisk(job, true) {
		t.Fatal("this release's job registered again")
	}
}

// The build a failed deploy came from counts as handled: the reconciler
// must not deploy it again.
func TestKeepState(t *testing.T) {
	prev := &app.App{Image: "web:1", Released: "web:1", Build: "b1", Release: []string{"migrate"}}
	keepState(prev, &app.App{Image: "web:2", Released: "web:2", Build: "b2"})
	if prev.Build != "b2" || prev.Image != "web:1" || prev.NeedsRelease() {
		t.Fatalf("%+v", prev)
	}
}

// A worker that rolls beside a canary does not hold its promotion; a
// canary without auto_promote_seconds does.
func TestPromoteDue(t *testing.T) {
	now := time.Now().UTC()
	at := func(d time.Duration) string { return now.Add(d).Format(time.RFC3339) }
	a := &app.App{Services: []app.Service{
		{Name: "web", Deploy: &app.DeployStrategy{Strategy: app.StrategyCanary}}, {Name: "api", Deploy: &app.DeployStrategy{Strategy: app.StrategyBlueGreen}}, {Name: "worker"}}}
	web, worker := canaryService{Service: "web", AutoPromote: 60, PromoteAt: at(-time.Minute)}, canaryService{Service: "worker"}
	if auto, due := promoteDue(a, []canaryService{web, worker}, now); !auto || !due {
		t.Fatal("the worker holds the promotion", auto, due)
	}
	if auto, due := promoteDue(a, []canaryService{web, {Service: "api"}, worker}, now); !auto || due {
		t.Fatal("promoted without a hand", auto, due)
	}
	web.PromoteAt = at(time.Minute)
	if _, due := promoteDue(a, []canaryService{web, worker}, now); due {
		t.Fatal("promoted too early")
	}
}
