package server

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/store"
)

// floatNomad is a Nomad for a registry move: fakeVars plus jobs that are
// deployed the moment they are registered.
type floatNomad struct {
	mu         sync.Mutex
	jobs       map[string]*api.Job
	registered []string
	deploying  string // a job whose deployment still runs
	building   bool
	nodeDown   bool
}

func (f *floatNomad) client(t *testing.T) *api.Client {
	vars, done := fakeVars(t)
	t.Cleanup(done)
	u, _ := url.Parse(vars.Address())
	proxy := httputil.NewSingleHostReverseProxy(u)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/v1/var") {
			proxy.ServeHTTP(w, r)
			return
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		answer := func(v any) { json.NewEncoder(w).Encode(v) }
		str := func(s string) *string { return &s }
		switch p := r.URL.Path; {
		case p == "/v1/jobs/parse":
			var req api.JobsParseRequest
			json.NewDecoder(r.Body).Decode(&req)
			tg := api.NewTaskGroup("registry", 1).AddTask(api.NewTask("registry", "docker"))
			answer(&api.Job{ID: str("flotila-registry"), Name: str("flotila-registry"), Type: str("service"), TaskGroups: []*api.TaskGroup{tg}, Meta: map[string]string{"vars": req.Variables}})
		case p == "/v1/jobs" && r.Method == http.MethodGet:
			out := []*api.JobListStub{}
			if f.building {
				out = append(out, &api.JobListStub{ID: "flotila-build-x", Status: "running"})
			}
			answer(out)
		case p == "/v1/jobs":
			b, _ := io.ReadAll(r.Body)
			var req api.JobRegisterRequest
			json.Unmarshal(b, &req)
			req.Job.Status = str("running")
			var v uint64
			req.Job.Version, req.Job.JobModifyIndex = &v, &v
			f.jobs[*req.Job.ID] = req.Job
			f.registered = append(f.registered, *req.Job.ID)
			answer(api.JobRegisterResponse{})
		case p == "/v1/nodes":
			st := "ready"
			if f.nodeDown {
				st = "down"
			}
			answer([]*api.NodeListStub{{Address: "10.0.0.2", Status: st}, {Address: "10.0.0.3", Status: "ready"}})
		case strings.HasPrefix(p, "/v1/job/"):
			id, sub, _ := strings.Cut(strings.TrimPrefix(p, "/v1/job/"), "/")
			job := f.jobs[id]
			if job == nil {
				http.Error(w, "job not found", 404)
				return
			}
			switch sub {
			case "":
				answer(job)
			case "deployment":
				st := "successful"
				if f.deploying == id {
					st = "running"
				}
				answer(&api.Deployment{JobID: id, Status: st})
			case "allocations":
				answer([]*api.AllocationListStub{{ID: "a", JobID: id, ClientStatus: "running", DesiredStatus: "run", TaskGroup: "registry"}})
			case "versions":
				answer(&api.JobVersionsResponse{Versions: []*api.Job{job}})
			case "summary":
				answer(&api.JobSummary{JobID: id, Summary: map[string]api.TaskGroupSummary{"registry": {Running: 1}}})
			default:
				answer([]any{})
			}
		default:
			answer([]any{})
		}
	}))
	t.Cleanup(ts.Close)
	c, err := api.NewClient(&api.Config{Address: ts.URL})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

const floatAddr, floatDomain = "10.0.0.2:5000", "registry.example.com"

func floatServer(t *testing.T) (*floatNomad, *Server) {
	f := &floatNomad{jobs: map[string]*api.Job{}}
	nc := f.client(t)
	s := &Server{nomad: nc, store: store.New(nc)}
	s.store.OnImage(s.currentImage)
	s.regProbe = func(string) error { return nil }
	if err := s.putManagedRecord(&managedRegistry{Address: floatAddr, Install: true}); err != nil {
		t.Fatal(err)
	}
	if err := s.setupManagedRegistry(); err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"api", "web"} {
		a := &app.App{ID: "shop--prod--" + n, Project: "shop", Environment: "prod", Name: n, Image: floatAddr + "/shop--prod--" + n + ":b1",
			Release: []string{"migrate"}, Released: floatAddr + "/shop--prod--" + n + ":b1",
			Services: []app.Service{{Name: "web", Deploy: &app.DeployStrategy{Strategy: "canary"}}}}
		if err := s.store.Put(a); err != nil {
			t.Fatal(err)
		}
		if _, err := s.deployApp(a); err != nil {
			t.Fatal(err)
		}
	}
	// An app that does not run a build of the registry stays as it is.
	nginx := &app.App{ID: "shop--prod--nginx", Project: "shop", Environment: "prod", Name: "nginx", Image: "nginx:1", Services: []app.Service{{Name: "web"}}}
	if err := s.store.Put(nginx); err != nil {
		t.Fatal(err)
	}
	if _, err := s.deployApp(nginx); err != nil {
		t.Fatal(err)
	}
	f.registered = nil
	return f, s
}

func (f *floatNomad) image(id string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.jobs[id].TaskGroups[0].Tasks[0].Config["image"].(string)
}

func askSurvive(t *testing.T, s *Server, on bool) {
	t.Helper()
	m, err := s.managedRegistry()
	if err != nil {
		t.Fatal(err)
	}
	m.Survive, m.Domain = on, floatDomain
	if err := s.putManagedRecord(m); err != nil {
		t.Fatal(err)
	}
}

func record(t *testing.T, s *Server) *managedRegistry {
	t.Helper()
	m, err := s.managedRegistry()
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// The whole switch and back: nothing moves before the domain answers and
// the builds are done, then the registry loses its address and the apps
// are deployed one at a time under the new name.
func TestRegistrySurvives(t *testing.T) {
	f, s := floatServer(t)
	askSurvive(t, s, true)

	s.regProbe = func(h string) error { return errors.New(h + " does not answer") }
	s.moveRegistry()
	if m := record(t, s); m.Floating || m.Host() != floatAddr || m.moveView().Step != "registry" || !strings.Contains(m.MoveError, "registry.example.com does not answer") {
		t.Fatalf("moved without an answer: %+v", m.registryFloat)
	}
	s.regProbe = func(string) error { return nil }
	f.building = true
	s.moveRegistry()
	if m := record(t, s); m.Floating || !strings.Contains(m.MoveError, "builds") {
		t.Fatalf("moved under a build: %+v", m.registryFloat)
	}
	f.building = false

	s.moveRegistry()
	m := record(t, s)
	if !m.Floating || !m.Moving || m.Host() != floatDomain || m.MoveError != "" || len(m.Past) != 1 || m.Past[0] != floatAddr {
		t.Fatalf("not moved: %+v", m.registryFloat)
	}
	if v := s.registryValues(); v["address"] != "" || v["domain"] != floatDomain {
		t.Fatalf("registry job: %v", v)
	}
	if o := s.buildOpts(); o.Registry != floatDomain || o.Insecure {
		t.Fatalf("builds push to %+v", o)
	}
	if g, err := s.store.GetRegistry(floatDomain); err != nil || g.Password != m.PullPassword {
		t.Fatalf("pull credentials: %+v %v", g, err)
	}
	// Records read under the new name at once; other images as written.
	a, _ := s.store.Get("shop--prod--web")
	if a.Image != floatDomain+"/shop--prod--web:b1" || a.NeedsRelease() {
		t.Fatalf("record: %s (released %s)", a.Image, a.Released)
	}
	for _, r := range []string{"nginx:1", "ghcr.io/a/b:1", floatDomain + "/x:1", ""} {
		if s.currentImage(r) != r {
			t.Errorf("%s renamed", r)
		}
	}

	f.registered = nil
	s.moveRegistry()
	if len(f.registered) != 1 || f.registered[0] != "shop--prod--api" || f.image("shop--prod--api") != a.Image[:len(floatDomain)]+"/shop--prod--api:b1" {
		t.Fatalf("first app: %v", f.registered)
	}
	if up := f.jobs["shop--prod--api"].TaskGroups[0].Update; up != nil && up.Canary != nil && *up.Canary > 0 && (up.AutoPromote == nil || !*up.AutoPromote) {
		t.Fatal("the move waits for a promotion")
	}
	f.deploying = "shop--prod--api"
	s.moveRegistry()
	if len(f.registered) != 1 {
		t.Fatalf("two at once: %v", f.registered)
	}
	f.deploying = ""
	s.moveRegistry()
	s.moveRegistry()
	if m := record(t, s); m.Moving || m.moveView() != nil || len(f.registered) != 2 || f.image("shop--prod--web") != floatDomain+"/shop--prod--web:b1" || f.image("shop--prod--nginx") != "nginx:1" {
		t.Fatalf("not finished: %+v %v", m.registryFloat, f.registered)
	}
	if a, _ := s.store.Get("shop--prod--web"); a.Services[0].Deploy == nil {
		t.Fatal("the move changed the record")
	}

	// Back to the one machine.
	askSurvive(t, s, false)
	for range 5 {
		s.moveRegistry()
	}
	if m := record(t, s); m.Floating || m.Moving || m.Host() != floatAddr || f.image("shop--prod--web") != floatAddr+"/shop--prod--web:b1" {
		t.Fatalf("back: %+v", m.registryFloat)
	}
	if v := s.registryValues(); v["address"] != floatAddr {
		t.Fatalf("registry job: %v", v)
	}
}

// With its machine gone the registry is freed without waiting for it.
func TestRegistrySurvivesDeadNode(t *testing.T) {
	f, s := floatServer(t)
	askSurvive(t, s, true)
	f.nodeDown = true
	s.regProbe = func(string) error { return errors.New("down") }
	s.moveRegistry()
	if m := record(t, s); !m.Floating {
		t.Fatalf("still bound to a dead machine: %+v", m.registryFloat)
	}
	s.moveRegistry()
	if m := record(t, s); m.MoveError != "down" || !m.Moving {
		t.Fatalf("%+v", m.registryFloat)
	}
}

// The cleanup of old images knows them under their earlier name.
func TestRetentionKnowsPastHost(t *testing.T) {
	_, s := floatServer(t)
	askSurvive(t, s, true)
	s.moveRegistry()
	u, apps, err := s.recordUses()
	if err != nil {
		t.Fatal(err)
	}
	if err := s.ownUses(apps["shop--prod--web"], u); err != nil {
		t.Fatal(err)
	}
	if tags, _ := u.forRepo(s.buildRepo("shop--prod--web")); len(tags["b1"]) < 2 {
		t.Fatalf("in use: %v", tags)
	}
}
