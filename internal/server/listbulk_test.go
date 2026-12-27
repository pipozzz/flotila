package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/auth"
	"github.com/pipozzz/flotila/internal/store"
)

// listNomad: variables, jobs, host volumes and nodes for the list routes,
// counting the requests per kind. jobsDown makes the job list fail (the
// lists then read each job, as before #550).
type listNomad struct {
	mu       sync.Mutex
	vars     map[string]*api.Variable
	jobs     map[string]*api.Job
	hits     map[string]int
	jobsDown bool
}

func (n *listNomad) count(kind string) int {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.hits[kind]
}

func (n *listNomad) reset() {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.hits = map[string]int{}
}

func newListNomad(t *testing.T) (*Server, *listNomad) {
	t.Helper()
	n := &listNomad{vars: map[string]*api.Variable{}, jobs: map[string]*api.Job{}, hits: map[string]int{}}
	summary := func(j *api.Job) *api.JobSummary {
		js := &api.JobSummary{JobID: *j.ID, Summary: map[string]api.TaskGroupSummary{}}
		for _, tg := range j.TaskGroups {
			js.Summary[*tg.Name] = api.TaskGroupSummary{Running: *tg.Count}
		}
		return js
	}
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n.mu.Lock()
		defer n.mu.Unlock()
		p := r.URL.Path
		switch {
		case p == "/v1/vars":
			n.hits["var-list"]++
			metas := []*api.VariableMetadata{}
			for path := range n.vars {
				if strings.HasPrefix(path, r.URL.Query().Get("prefix")) {
					metas = append(metas, &api.VariableMetadata{Path: path})
				}
			}
			json.NewEncoder(w).Encode(metas)
		case strings.HasPrefix(p, "/v1/var/"):
			n.hits["var-read"]++
			v, ok := n.vars[strings.TrimPrefix(p, "/v1/var/")]
			if !ok {
				http.NotFound(w, r)
				return
			}
			json.NewEncoder(w).Encode(v)
		case p == "/v1/jobs":
			n.hits["job-list"]++
			if n.jobsDown {
				http.Error(w, "no leader", 500)
				return
			}
			out := []*api.JobListStub{}
			for _, j := range n.jobs {
				out = append(out, &api.JobListStub{ID: *j.ID, Status: *j.Status, JobSummary: summary(j)})
			}
			json.NewEncoder(w).Encode(out)
		case strings.HasSuffix(p, "/summary") && strings.HasPrefix(p, "/v1/job/"):
			n.hits["job-summary"]++
			j, ok := n.jobs[strings.TrimSuffix(strings.TrimPrefix(p, "/v1/job/"), "/summary")]
			if !ok {
				http.NotFound(w, r)
				return
			}
			json.NewEncoder(w).Encode(summary(j))
		case strings.HasPrefix(p, "/v1/job/"):
			n.hits["job-read"]++
			j, ok := n.jobs[strings.TrimPrefix(p, "/v1/job/")]
			if !ok {
				http.NotFound(w, r)
				return
			}
			json.NewEncoder(w).Encode(j)
		case p == "/v1/volumes":
			n.hits["volume-list"]++
			json.NewEncoder(w).Encode([]*api.HostVolumeStub{{Name: "shop--production--main-data", Namespace: "default", NodeID: "node-id-0001"}})
		case p == "/v1/nodes":
			n.hits["node-list"]++
			json.NewEncoder(w).Encode([]*api.NodeListStub{{ID: "node-id-0001", Name: "node-1"}})
		case strings.HasPrefix(p, "/v1/node/"):
			n.hits["node-read"]++
			json.NewEncoder(w).Encode(&api.Node{ID: "node-id-0001", Name: "node-1"})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(ts.Close)
	c, err := api.NewClient(&api.Config{Address: ts.URL})
	if err != nil {
		t.Fatal(err)
	}
	return &Server{nomad: c, store: store.New(c), token: "root-token"}, n
}

func (n *listNomad) put(path, item string, v any) {
	b, _ := json.Marshal(v)
	n.vars[path] = &api.Variable{Path: path, Items: api.VariableItems{item: string(b)}}
}

func (n *listNomad) job(id, status string, groups map[string]int, scaled ...string) {
	j := &api.Job{ID: &id, Status: &status}
	for g, c := range groups {
		tg := &api.TaskGroup{Name: new(g), Count: new(c)}
		for _, s := range scaled {
			if s == g {
				tg.Scaling = &api.ScalingPolicy{}
			}
		}
		j.TaskGroups = append(j.TaskGroups, tg)
	}
	n.jobs[id] = j
}

// A fleet of 40 apps and 10 databases in 4 projects: the lists answer from
// one pass (a bounded number of Nomad calls besides one read per record),
// with the same contents as before, also when the job list fails.
func TestListsOnePass(t *testing.T) {
	s, n := newListNomad(t)
	for p := range 4 {
		proj := fmt.Sprintf("p%d", p)
		n.put("flotila/projects/"+proj, "project", app.Project{Name: proj, Environments: []string{"production"}})
		for i := range 10 {
			id := fmt.Sprintf("%s--production--app%d", proj, i)
			a := app.App{Name: fmt.Sprintf("app%d", i), Project: proj, Environment: "production", Image: "nginx:1",
				Services: []app.Service{{Name: "web", Port: 80, Count: 2}}}
			if i == 0 {
				a.Databases = []app.DBLink{{DB: proj + "--production--main", Env: "DATABASE_URL"}}
				a.Services[0].Autoscale = &app.Autoscale{Min: 1, Max: 5}
			}
			n.put("flotila/apps/"+id, "spec", a)
			n.vars["nomad/jobs/"+id] = &api.Variable{Path: "nomad/jobs/" + id, Items: api.VariableItems{"SECRET": "x"}}
			if i < 9 { // app9 has no job
				n.job(id, "running", map[string]int{"web": 2 + map[bool]int{true: 2}[i == 0]}, "web")
			}
		}
		for i := range 2 {
			name := map[int]string{0: "main", 1: "cache"}[i]
			id := proj + "--production--" + name
			n.put("flotila/dbs/"+id, "spec", app.Database{Name: name, Kind: "postgres", Version: "17", Project: proj, Environment: "production"})
			n.job(id, "running", map[string]int{"db": 1, "pool": 1})
		}
	}
	n.put("flotila/dbs/p0--production--restoring", "spec", app.Database{Name: "restoring", Kind: "postgres", Version: "17", Project: "p0", Environment: "production",
		Origin: &app.DBOrigin{Status: "restoring"}})

	type listed struct {
		apps []appSummary
		dbs  []dbSummary
	}
	read := func(id identity) listed {
		var l listed
		w := callAs(s.listApps, id, "GET", "/api/apps", "")
		if err := json.Unmarshal(w.Body.Bytes(), &l.apps); err != nil {
			t.Fatalf("apps %d %s", w.Code, w.Body)
		}
		w = callAs(s.listDBs, id, "GET", "/api/addons", "")
		if err := json.Unmarshal(w.Body.Bytes(), &l.dbs); err != nil {
			t.Fatalf("dbs %d %s", w.Code, w.Body)
		}
		return l
	}
	n.reset()
	l := read(rootID)
	if len(l.apps) != 40 || len(l.dbs) != 9 {
		t.Fatalf("%d apps, %d dbs", len(l.apps), len(l.dbs))
	}
	// One read per record (no env), one job list per list, a job read only
	// for the 4 autoscaled apps (their live count), one volume and one node
	// list for the databases.
	if got := n.count("var-read"); got != 49 {
		t.Errorf("variable reads: %d, want 49", got)
	}
	if n.count("job-list") != 2 || n.count("job-read") != 4 || n.count("job-summary") != 0 ||
		n.count("volume-list") != 1 || n.count("node-list") != 1 || n.count("node-read") != 0 {
		t.Errorf("calls: %v", n.hits)
	}
	check := func(l listed, how string) {
		t.Helper()
		by := map[string]appSummary{}
		for _, a := range l.apps {
			by[a.ID] = a
		}
		a0, a1, a9 := by["p1--production--app0"], by["p1--production--app1"], by["p1--production--app9"]
		if a0.Status != "running" || a0.Count != 4 || a0.Running != 4 || len(a0.Databases) != 1 || a0.Databases[0] != (appLink{DB: "p1--production--main", Env: "DATABASE_URL"}) {
			t.Errorf("%s: autoscaled app with a link: %+v", how, a0)
		}
		if a1.Status != "running" || a1.Count != 2 || a1.Running != 2 || a1.Databases != nil {
			t.Errorf("%s: app: %+v", how, a1)
		}
		if a9.Status != "missing" || a9.Running != 0 || a9.Count != 2 {
			t.Errorf("%s: app without a job: %+v", how, a9)
		}
		dby := map[string]dbSummary{}
		for _, d := range l.dbs {
			dby[d.ID] = d
		}
		if d := dby["p0--production--restoring"]; d.Status != "restoring" || d.Running != 0 || d.Node != "" {
			t.Errorf("%s: restoring: %+v", how, d)
		}
		if d := dby["p0--production--cache"]; d.Status != "running" || d.Running != 1 || d.Node != "" {
			t.Errorf("%s: db (the pooler not counted): %+v", how, d)
		}
	}
	check(l, "one pass")
	// shop--production--main's volume is on node-1 (only in that list).
	s2, n2 := newListNomad(t)
	n2.put("flotila/dbs/shop--production--main", "spec", app.Database{Name: "main", Kind: "postgres", Project: "shop", Environment: "production"})
	if w := callAs(s2.listDBs, rootID, "GET", "/api/addons", ""); !strings.Contains(w.Body.String(), `"node":"node-1"`) {
		t.Errorf("node name: %s", w.Body)
	}

	// Nomad's job list fails: each job is read, as before (same answer).
	n.jobsDown = true
	n.reset()
	check(read(rootID), "job list down")
	if n.count("job-read") != 49 || n.count("job-summary") != 49 {
		t.Errorf("fallback calls: %v", n.hits)
	}
	n.jobsDown = false

	// A user limited to p2 sees its apps and databases only.
	lim := identity{Name: "eva", Role: auth.Viewer, Projects: []string{"p2"}, base: auth.Viewer, baseIn: []string{"p2"}}
	l = read(lim)
	if len(l.apps) != 10 || len(l.dbs) != 2 {
		t.Fatalf("limited: %d apps, %d dbs", len(l.apps), len(l.dbs))
	}
	for _, a := range l.apps {
		if a.Project != "p2" {
			t.Fatalf("limited sees %s", a.ID)
		}
	}

	// The project list counts every project's apps and databases from one
	// pass over the records (it read them all once per project).
	n.reset()
	w := callAs(s.listProjects, rootID, "GET", "/api/projects", "")
	var ps []struct {
		Name string         `json:"name"`
		Apps map[string]int `json:"apps"`
		DBs  map[string]int `json:"addons"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &ps); err != nil || len(ps) != 4 {
		t.Fatalf("projects %d %s", w.Code, w.Body)
	}
	if ps[0].Apps["production"] != 10 || ps[0].DBs["production"] != 3 || ps[3].DBs["production"] != 2 {
		t.Errorf("counts: %+v", ps)
	}
	// 4 projects read twice (record, ETag), 40 apps and 9 databases once.
	if got := n.count("var-read"); got != 4*2+49 {
		t.Errorf("project list reads: %d, want %d", got, 4*2+49)
	}
}
