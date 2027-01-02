package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hashicorp/nomad/api"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/render"
	"github.com/pipozzz/flotila/internal/store"
)

func TestBuildQueueOrder(t *testing.T) {
	at := func(m int) time.Time { return time.Date(2027, 1, 1, 10, m, 0, 0, time.UTC) }
	q := func(running ...string) *queueState {
		s := &queueState{max: 2, running: map[string]bool{}, ready: map[string]bool{"default": true}, waiting: []*store.QueuedBuild{
			{App: "a", Pool: "builds", Since: at(0)}, {App: "b", Pool: "default", Since: at(1)}, {App: "c", Pool: "default", Since: at(2)}, {App: "d", Pool: "default", Since: at(3)}}}
		for _, r := range running {
			s.running[r] = true
		}
		return s
	}
	none := func(*store.QueuedBuild) bool { return false }
	names := func(bs []*store.QueuedBuild) string {
		var out []string
		for _, b := range bs {
			out = append(out, b.App)
		}
		return strings.Join(out, ",")
	}
	for _, c := range []struct {
		name string
		q    *queueState
		held func(*store.QueuedBuild) bool
		want string
	}{
		{"the oldest two, past one without a node", q(), none, "b,c"},
		{"one place left", q("x"), none, "b"},
		{"full", q("x", "y"), none, ""},
		{"takes its own app's place", q("x", "c"), none, "c"},
		{"over the limit after it was lowered", q("x", "y", "d"), none, ""},
		{"held by a lockdown", q(), func(b *store.QueuedBuild) bool { return b.App == "b" }, "c,d"},
	} {
		if got := names(c.q.next(c.held)); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
	all := q("x", "y")
	all.max = 0
	if got := names(all.next(none)); got != "b,c,d" {
		t.Errorf("no limit: %q", got)
	}
	s := q("x", "y")
	if got := s.waits(s.waiting[0]); !strings.Contains(got, `node pool "builds" has no ready node`) {
		t.Errorf("no node: %q", got)
	}
	if got := s.waits(s.waiting[1]); !strings.Contains(got, "waiting for its turn: 2 of at most 2 builds") {
		t.Errorf("limit: %q", got)
	}
}

func TestCheckBuildPool(t *testing.T) {
	ps := []app.Policy{{Name: "pools", NodePools: []string{"default", "team-*"}}, {Name: "soft", Mode: "warn", NodePools: []string{"default"}}}
	if err := app.CheckBuildPool(ps, "production", "team-a"); err != nil {
		t.Errorf("allowed (only a warning): %v", err)
	}
	if err := app.CheckBuildPool(ps, "production", "builds"); err == nil || !strings.Contains(err.Error(), "builds") {
		t.Errorf("not allowed: %v", err)
	}
	for p, ok := range map[string]bool{"": true, "builds": true, "all": false, "a b": false, "../x": false} {
		if err := (&app.BuildSettings{Pool: p}).Validate(); (err == nil) != ok {
			t.Errorf("%q: %v", p, err)
		}
	}
}

// fakeBuildCluster is a Nomad with variables, nodes and build jobs.
type fakeBuildCluster struct {
	mu         sync.Mutex
	nodes      []*api.NodeListStub
	jobs       map[string]*api.Job
	registered []string // builds, in the order they started
}

func newBuildCluster(t *testing.T) (*Server, *fakeBuildCluster) {
	vars, done := fakeVars(t)
	t.Cleanup(done)
	vu, _ := url.Parse(vars.Address())
	f := &fakeBuildCluster{jobs: map[string]*api.Job{}, nodes: []*api.NodeListStub{{ID: "n1", Name: "n1", NodePool: "default", Status: "ready", SchedulingEligibility: "eligible"}}}
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/v1/var") {
			r.URL.Scheme, r.URL.Host, r.RequestURI = vu.Scheme, vu.Host, ""
			res, err := http.DefaultTransport.RoundTrip(r)
			if err != nil {
				http.Error(w, err.Error(), 502)
				return
			}
			defer res.Body.Close()
			w.WriteHeader(res.StatusCode)
			buf := json.RawMessage{}
			if json.NewDecoder(res.Body).Decode(&buf) == nil {
				w.Write(buf)
			}
			return
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		switch {
		case r.URL.Path == "/v1/nodes":
			json.NewEncoder(w).Encode(f.nodes)
		case r.URL.Path == "/v1/jobs" && r.Method == "GET":
			out := []*api.JobListStub{}
			for id, j := range f.jobs {
				if strings.HasPrefix(id, r.URL.Query().Get("prefix")) {
					out = append(out, &api.JobListStub{ID: id, Status: *j.Status, Meta: j.Meta})
				}
			}
			json.NewEncoder(w).Encode(out)
		case r.Method == "PUT" && strings.HasPrefix(r.URL.Path, "/v1/job"):
			var req api.JobRegisterRequest
			json.NewDecoder(r.Body).Decode(&req)
			st := "running"
			req.Job.Status = &st
			f.jobs[*req.Job.ID] = req.Job
			f.registered = append(f.registered, req.Job.Meta["flotila.build"])
			json.NewEncoder(w).Encode(api.JobRegisterResponse{})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(ts.Close)
	c, err := api.NewClient(&api.Config{Address: ts.URL})
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{nomad: c, store: store.New(c)}
	sc, err := s.store.GetSchema()
	if err != nil {
		t.Fatal(err)
	}
	sc.Version = SchemaVersion
	if err := s.store.PutSchema(sc); err != nil {
		t.Fatal(err)
	}
	return s, f
}

func (f *fakeBuildCluster) finish(appID string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	st := "dead"
	f.jobs[render.BuildJobID(appID)].Status = &st
}

func (f *fakeBuildCluster) started() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return strings.Join(f.registered, ",")
}

func TestBuildQueue(t *testing.T) {
	s, f := newBuildCluster(t)
	if err := s.store.PutProject(&app.Project{Name: "p", Environments: []string{"e"}}); err != nil {
		t.Fatal(err)
	}
	apps := map[string]*app.App{}
	for _, n := range []string{"a", "b"} {
		a := &app.App{ID: "p--e--" + n, Project: "p", Environment: "e", Name: n, Source: &app.GitSource{Repo: "https://example.com/x.git"}, Services: []app.Service{{Name: "web", Port: 80}}}
		if err := s.store.Put(a); err != nil {
			t.Fatal(err)
		}
		apps[n] = a
	}
	submit := func(n, id string, c store.BuildConfig) {
		t.Helper()
		o := render.BuildOpts{Registry: "r:5000", Pool: c.Pool, By: "anna"}
		if err := s.submitBuild(apps[n], render.BuildJob(apps[n], id, "main", o), o, c, ""); err != nil {
			t.Fatal(err)
		}
	}
	one := store.BuildConfig{MaxRunning: 1}
	if err := s.store.PutBuildConfig(one); err != nil {
		t.Fatal(err)
	}
	submit("a", "a1", one)
	submit("b", "b1", one)
	submit("b", "b2", one) // takes b1's place
	if got := f.started(); got != "a1" {
		t.Fatalf("started %s", got)
	}
	v := s.queuedView("p--e--b")
	if v == nil || v.ID != "b2" || v.Status != "queued" || v.By != "anna" || !strings.Contains(v.Reason, "1 of at most 1") {
		t.Fatalf("waiting: %+v", v)
	}
	if sk, _ := s.store.SkippedBuilds("p--e--b"); len(sk) != 1 || sk[0].ID != "b1" {
		t.Errorf("replaced build: %+v", sk)
	}
	f.finish("p--e--a")
	s.runBuildQueue(time.Now())
	if got := f.started(); got != "a1,b2" {
		t.Errorf("after a finished: %s", got)
	}
	if v := s.queuedView("p--e--b"); v != nil {
		t.Errorf("still queued: %+v", v)
	}

	// A pool without a node: waits, counts for its autoscaling group, and
	// starts there once a node joins.
	pool := store.BuildConfig{Pool: "builds"}
	s.store.PutBuildConfig(pool)
	submit("a", "a2", pool)
	if v := s.queuedView("p--e--a"); v == nil || !strings.Contains(v.Reason, `node pool "builds" has no ready node`) {
		t.Fatalf("no node: %+v", v)
	}
	if n := s.buildsWaitingForNode("builds"); n != 1 {
		t.Errorf("%d wait for a node", n)
	}
	if n := s.buildsWaitingForNode("default"); n != 0 {
		t.Errorf("%d wait for a default node", n)
	}
	f.mu.Lock()
	f.nodes = append(f.nodes, &api.NodeListStub{ID: "n2", Name: "n2", NodePool: "builds", Status: "ready", SchedulingEligibility: "eligible"})
	f.mu.Unlock()
	s.runBuildQueue(time.Now())
	if got := f.started(); got != "a1,b2,a2" {
		t.Fatalf("after the node joined: %s", got)
	}
	if j := f.jobs[render.BuildJobID("p--e--a")]; j.NodePool == nil || *j.NodePool != "builds" {
		t.Errorf("pool: %v", j.NodePool)
	}

	// A project's own pool, unless a policy forbids it.
	p := &app.Project{Name: "p", Environments: []string{"e"}, Builds: &app.BuildSettings{Pool: "gpu"}}
	s.store.PutProject(p)
	if got, err := s.buildPoolFor(apps["a"], pool); err != nil || got != "gpu" {
		t.Errorf("project pool: %q %v", got, err)
	}
	p.Policies = []app.Policy{{Name: "x", NodePools: []string{"default"}}}
	s.store.PutProject(p)
	if _, err := s.buildPoolFor(apps["a"], pool); err == nil {
		t.Error("a policy that denies the pool let it through")
	}
}

func TestBuildArchsPool(t *testing.T) {
	a := &app.App{Services: []app.Service{{Name: "web", Port: 80}}}
	nodes := map[string]nodeArch{"n1": {pool: "default", arch: "arm64", ready: true}, "n2": {pool: "builds", arch: "amd64", ready: true}}
	if _, _, err := buildArchs(a, nodes, nil, "builds"); err == nil || !strings.Contains(err.Error(), "builds") {
		t.Errorf("a build pool of another architecture: %v", err)
	}
	if must, _, err := buildArchs(a, nodes, nil, "new"); err != nil || !slices.Equal(must, []string{"arm64"}) {
		t.Errorf("a pool without nodes: %v %v", must, err)
	}
}
