package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/render"
	"github.com/pipozzz/flotila/internal/store"
)

func TestParseAfterSpec(t *testing.T) {
	got := parseAfterSpec("import:success,load:always,:x,bad")
	if len(got) != 2 || got[0] != (app.CronAfter{Entry: "import", On: "success"}) || got[1].On != "always" {
		t.Fatalf("%+v", got)
	}
	if parseAfterSpec("") != nil {
		t.Fatal("empty")
	}
}

func TestChainCandidates(t *testing.T) {
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	since := now.Add(-time.Hour)
	run := func(id, status string, ended time.Duration) store.CronRun {
		return store.CronRun{ID: id, Status: status, Started: now.Add(ended - time.Minute), Finished: now.Add(ended)}
	}
	ups := map[string]*store.CronHistory{
		"import": {Runs: []store.CronRun{
			run("i4", "running", 0), run("i3", "succeeded", -5*time.Minute), run("i2", "failed", -10*time.Minute),
			run("i1", "succeeded", -2*time.Hour), // before since
		}},
		"load": {Runs: []store.CronRun{{ID: "l1", Status: "lost", Started: now.Add(-20 * time.Minute)}}},
	}
	st := &store.CronChainState{Since: since}
	after := []app.CronAfter{{Entry: "import", On: "success"}, {Entry: "load", On: "failure"}}
	got := chainCandidates(after, ups, st, now)
	if len(got) != 2 || got[0].run.ID != "l1" || got[1].run.ID != "i3" {
		t.Fatalf("%+v", got)
	}
	st.Add(store.CronChainMark{Entry: "import", Run: "i3", At: now})
	if got := chainCandidates(after, ups, st, now); len(got) != 1 || got[0].run.ID != "l1" {
		t.Fatalf("a handled run starts nothing again: %+v", got)
	}
	if got := chainCandidates(after, ups, st, now.Add(7*time.Hour)); len(got) != 0 {
		t.Fatalf("runs older than the window: %+v", got)
	}
}

// TestCronChainStep: an upstream run dispatches the downstream entry once,
// a paused app's chain is skipped with the reason.
func TestCronChainStep(t *testing.T) {
	vc, done := fakeVars(t)
	defer done()
	target, _ := url.Parse(vc.Address())
	proxy := httputil.NewSingleHostReverseProxy(target)
	var mu sync.Mutex
	var dispatched []map[string]string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/dispatch") {
			var req api.JobDispatchRequest
			json.NewDecoder(r.Body).Decode(&req)
			mu.Lock()
			dispatched = append(dispatched, req.Meta)
			mu.Unlock()
			json.NewEncoder(w).Encode(api.JobDispatchResponse{DispatchedJobID: req.JobID + "/dispatch-1-abc", EvalID: "e1"})
			return
		}
		proxy.ServeHTTP(w, r)
	}))
	defer ts.Close()
	nc, err := api.NewClient(&api.Config{Address: ts.URL})
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{nomad: nc, store: store.New(nc)}
	now := time.Now().UTC().Truncate(time.Second)
	a := &app.App{ID: "shop--prod--web", Name: "web", Project: "shop", Environment: "prod", Image: "busybox:1.37",
		Cron: []app.Cron{
			{Name: "import", Schedule: "0 2 * * *", Command: []string{"true"}},
			{Name: "report", Command: []string{"true"}, After: []app.CronAfter{{Entry: "import", On: "success"}}},
		}}
	a.Defaults()
	if err := s.store.Put(a); err != nil {
		t.Fatal(err)
	}
	job := &api.JobListStub{ID: app.CronJobID(a.ID, "report"), SubmitTime: now.Add(-time.Hour).UnixNano(),
		Meta: map[string]string{"flotila": "cron", "flotila.app": a.ID, "flotila.cron": "report", "flotila.after": "import:success"}}
	ups := map[string]*store.CronHistory{a.ID + "/import": {Runs: []store.CronRun{
		{ID: "imp/periodic-1", Status: "succeeded", Started: now.Add(-2 * time.Minute), Finished: now.Add(-time.Minute)},
	}}}
	// The first look only starts the chain's clock.
	if err := s.cronChainStep(job, ups, now); err != nil {
		t.Fatal(err)
	}
	h, _ := s.store.CronRuns(a.ID, "report")
	if h.Chain == nil || h.Chain.Spec != "import:success" || !h.Chain.Since.Equal(now.Add(-time.Hour)) {
		t.Fatalf("chain %+v", h.Chain)
	}
	for range 3 { // once per upstream run, however often the loop looks
		delete(ups, a.ID+"/report")
		if err := s.cronChainStep(job, ups, now); err != nil {
			t.Fatal(err)
		}
	}
	if len(dispatched) != 1 || dispatched[0][render.CronAfterRunMeta] != "imp/periodic-1" || dispatched[0][render.CronAfterEntryMeta] != "import" {
		t.Fatalf("dispatched %v", dispatched)
	}
	h, _ = s.store.CronRuns(a.ID, "report")
	if m := h.Chain.Mark("import", "imp/periodic-1"); m == nil || m.Job != job.ID+"/dispatch-1-abc" || m.Skipped != "" {
		t.Fatalf("mark %+v", h.Chain.Handled)
	}
	kid := &api.JobListStub{ID: job.ID + "/dispatch-1-abc", Meta: map[string]string{render.CronAfterRunMeta: "imp/periodic-1", render.CronAfterEntryMeta: "import"}}
	if u := runUpstream(kid, nil); u == nil || u.Run != "imp/periodic-1" {
		t.Fatalf("upstream %+v", u)
	}
	if u := runUpstream(&api.JobListStub{ID: kid.ID}, h); u == nil || u.Entry != "import" {
		t.Fatalf("upstream from the marks %+v", u)
	}
	// A paused app: the next upstream run is noted as skipped.
	a.Paused = &app.Pause{At: now}
	if err := s.store.Put(a); err != nil {
		t.Fatal(err)
	}
	ups[a.ID+"/import"].Runs = append([]store.CronRun{{ID: "imp/periodic-2", Status: "succeeded", Started: now, Finished: now}}, ups[a.ID+"/import"].Runs...)
	if err := s.cronChainStep(job, ups, now); err != nil {
		t.Fatal(err)
	}
	h, _ = s.store.CronRuns(a.ID, "report")
	if m := h.Chain.Mark("import", "imp/periodic-2"); m == nil || m.Skipped != "the app is paused" || m.Job != "" || len(dispatched) != 1 {
		t.Fatalf("paused: %+v %v", h.Chain.Handled, dispatched)
	}
	// A changed after starts over (no replay of old runs).
	job.Meta["flotila.after"] = "import:always"
	job.SubmitTime = now.Add(time.Minute).UnixNano()
	if err := s.cronChainStep(job, ups, now); err != nil {
		t.Fatal(err)
	}
	h, _ = s.store.CronRuns(a.ID, "report")
	if h.Chain.Spec != "import:always" || len(h.Chain.Handled) != 2 || !h.Chain.Since.Equal(now) {
		t.Fatalf("restart %+v", h.Chain)
	}
}
