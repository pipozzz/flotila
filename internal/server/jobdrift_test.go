package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/store"
)

// driftNomad: variables with check-and-set and jobs with their version
// history, as Nomad keeps them.
type driftNomad struct {
	mu       sync.Mutex
	vars     map[string]*api.Variable
	idx      uint64
	versions map[string][]*api.Job // ns/id → versions, oldest first
	diff     *api.JobDiff          // answered for the newest version
	diffBase uint64                // the diff_version asked for
}

func newDriftServer(t *testing.T) (*Server, *driftNomad) {
	t.Helper()
	n := &driftNomad{vars: map[string]*api.Variable{}, versions: map[string][]*api.Job{}}
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n.mu.Lock()
		defer n.mu.Unlock()
		p, q := r.URL.Path, r.URL.Query()
		ns := q.Get("namespace")
		if ns == "" {
			ns = "default"
		}
		switch {
		case p == "/v1/vars":
			metas := []*api.VariableMetadata{}
			for vp, v := range n.vars {
				if strings.HasPrefix(vp, q.Get("prefix")) {
					metas = append(metas, &api.VariableMetadata{Path: vp, ModifyIndex: v.ModifyIndex})
				}
			}
			json.NewEncoder(w).Encode(metas)
		case strings.HasPrefix(p, "/v1/var/"):
			path := strings.TrimPrefix(p, "/v1/var/")
			cur, ok := n.vars[path]
			if cas := q.Get("cas"); cas != "" && r.Method != "GET" {
				var have uint64
				if ok {
					have = cur.ModifyIndex
				}
				if fmt.Sprint(have) != cas {
					w.WriteHeader(http.StatusConflict)
					if !ok {
						cur = &api.Variable{Path: path}
					}
					json.NewEncoder(w).Encode(cur)
					return
				}
			}
			switch r.Method {
			case "GET":
				if !ok {
					http.NotFound(w, r)
					return
				}
				json.NewEncoder(w).Encode(cur)
			case "PUT":
				var v api.Variable
				json.NewDecoder(r.Body).Decode(&v)
				n.idx++
				v.Path, v.ModifyIndex = path, n.idx
				n.vars[path] = &v
				json.NewEncoder(w).Encode(v)
			case "DELETE":
				delete(n.vars, path)
				w.WriteHeader(http.StatusNoContent)
			}
		case p == "/v1/jobs":
			stubs := []*api.JobListStub{}
			for key, vs := range n.versions {
				if strings.HasPrefix(key, ns+"/") {
					j := vs[len(vs)-1]
					stubs = append(stubs, &api.JobListStub{ID: *j.ID, Namespace: ns, JobModifyIndex: *j.JobModifyIndex, Stop: j.Stop != nil && *j.Stop})
				}
			}
			json.NewEncoder(w).Encode(stubs)
		case strings.HasPrefix(p, "/v1/job/") && strings.HasSuffix(p, "/versions"):
			vs := n.versions[ns+"/"+strings.TrimSuffix(strings.TrimPrefix(p, "/v1/job/"), "/versions")]
			out := api.JobVersionsResponse{}
			for i := len(vs) - 1; i >= 0; i-- {
				out.Versions = append(out.Versions, vs[i])
				if q.Get("diffs") == "true" {
					if i == len(vs)-1 {
						out.Diffs = append(out.Diffs, n.diff)
					} else {
						out.Diffs = append(out.Diffs, &api.JobDiff{})
					}
				}
			}
			if b := q.Get("diff_version"); b != "" {
				n.diffBase, _ = strconv.ParseUint(b, 10, 64)
			}
			json.NewEncoder(w).Encode(out)
		case strings.HasPrefix(p, "/v1/job/"):
			vs := n.versions[ns+"/"+strings.TrimPrefix(p, "/v1/job/")]
			if len(vs) == 0 {
				http.NotFound(w, r)
				return
			}
			json.NewEncoder(w).Encode(vs[len(vs)-1])
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(ts.Close)
	c, err := api.NewClient(&api.Config{Address: ts.URL})
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{nomad: c, store: store.New(c), token: "root-token"}
	if err := s.store.PutSchema(&store.Schema{Version: SchemaVersion}); err != nil {
		t.Fatal(err)
	}
	return s, n
}

// register adds a version of a job: change edits a copy of the newest.
func (n *driftNomad) register(ns, id string, submitted time.Time, change func(*api.Job)) *api.Job {
	n.mu.Lock()
	defer n.mu.Unlock()
	key := ns + "/" + id
	vs := n.versions[key]
	var j *api.Job
	if len(vs) == 0 {
		j = &api.Job{ID: new(id), Namespace: new(ns), Type: new("service"), TaskGroups: []*api.TaskGroup{{
			Name: new("web"), Count: new(1),
			Tasks: []*api.Task{{Name: "app", Driver: "docker", Config: map[string]any{"image": "nginx:1"}}},
		}}}
	} else {
		b, _ := json.Marshal(vs[len(vs)-1])
		j = &api.Job{}
		json.Unmarshal(b, j)
	}
	change(j)
	n.idx++
	j.Version = new(uint64(len(vs)))
	j.JobModifyIndex, j.ModifyIndex = new(n.idx), new(n.idx)
	j.SubmitTime = new(submitted.UnixNano())
	n.versions[key] = append(vs, j)
	return j
}

func setImage(img string) func(*api.Job) {
	return func(j *api.Job) { j.TaskGroups[0].Tasks[0].Config["image"] = img }
}

func TestJobHash(t *testing.T) {
	base := func() *api.Job {
		return &api.Job{ID: new("a"), TaskGroups: []*api.TaskGroup{{Name: new("web"), Count: new(2),
			Scaling: &api.ScalingPolicy{Min: new(int64(1)), Max: new(int64(5)), ID: "p1", CreateIndex: 3},
			Tasks:   []*api.Task{{Name: "app", Config: map[string]any{"image": "nginx:1"}}}}}}
	}
	h := jobHash(base())
	// What Nomad and the autoscaler change by themselves.
	j := base()
	j.TaskGroups[0].Count = new(4)
	j.TaskGroups[0].Scaling.ID, j.TaskGroups[0].Scaling.ModifyIndex = "p2", 9
	j.Stop, j.Version, j.JobModifyIndex, j.SubmitTime, j.Stable = new(true), new(uint64(7)), new(uint64(99)), new(int64(5)), new(true)
	j.NomadTokenID, j.Status = new("acc"), new("running")
	if got := jobHash(j); got != h {
		t.Fatalf("counts and server fields changed the hash: %s != %s", got, h)
	}
	if j.TaskGroups[0].Count == nil || *j.TaskGroups[0].Count != 4 {
		t.Fatal("jobHash changed the job it hashed")
	}
	// What someone else changes.
	for name, change := range map[string]func(*api.Job){
		"image":   func(j *api.Job) { j.TaskGroups[0].Tasks[0].Config["image"] = "evil:1" },
		"max":     func(j *api.Job) { j.TaskGroups[0].Scaling.Max = new(int64(50)) },
		"meta":    func(j *api.Job) { j.Meta = map[string]string{"x": "y"} },
		"env":     func(j *api.Job) { j.TaskGroups[0].Tasks[0].Env = map[string]string{"A": "b"} },
		"newtask": func(j *api.Job) { j.TaskGroups[0].Tasks = append(j.TaskGroups[0].Tasks, &api.Task{Name: "side"}) },
	} {
		j := base()
		change(j)
		if jobHash(j) == h {
			t.Errorf("%s: same hash", name)
		}
	}
}

func TestFlattenJobDiff(t *testing.T) {
	d := &api.JobDiff{
		Type:   "Edited",
		Fields: []*api.FieldDiff{{Type: "Edited", Name: "Priority", Old: "50", New: "90"}, {Type: "Edited", Name: "Version", Old: "1", New: "2"}},
		TaskGroups: []*api.TaskGroupDiff{{Type: "Edited", Name: "web",
			Fields: []*api.FieldDiff{{Type: "Edited", Name: "Count", Old: "1", New: "3"}},
			Tasks: []*api.TaskDiff{{Type: "Edited", Name: "app",
				Objects: []*api.ObjectDiff{{Type: "Edited", Name: "Config", Fields: []*api.FieldDiff{
					{Type: "Edited", Name: "image", Old: "nginx:1", New: strings.Repeat("x", 300)},
					{Type: "None", Name: "ports", Old: "a", New: "a"},
				}}}}, {Type: "Added", Name: "miner"}, {Type: "None", Name: "same"}},
		}, {Type: "None", Name: "other"}},
	}
	got := flattenJobDiff(d)
	var paths []string
	for _, c := range got {
		paths = append(paths, c.Type+" "+c.Path)
	}
	want := "Edited Priority|Edited group web / task app / Config / image|Added group web / task miner"
	if strings.Join(paths, "|") != want {
		t.Fatalf("paths %q, want %q", strings.Join(paths, "|"), want)
	}
	if len(got[1].New) > driftValueMax+4 || !strings.HasSuffix(got[1].New, "…") {
		t.Fatalf("value not shortened: %d", len(got[1].New))
	}
}

func TestJobDriftLoop(t *testing.T) {
	s, n := newDriftServer(t)
	a := &app.App{ID: app.MakeID("shop", "prod", "web"), Name: "web", Project: "shop", Environment: "prod", Image: "nginx:1",
		Services: []app.Service{{Name: "web", Port: 80}}}
	b, _ := json.Marshal(a)
	n.vars["flotila/apps/"+a.ID] = &api.Variable{Path: "flotila/apps/" + a.ID, Items: api.VariableItems{"spec": string(b)}}
	now := time.Now().UTC()
	old := now.Add(-time.Hour)
	key := store.JobSpecKey("default", a.ID)
	rec := func() *store.JobSpec {
		t.Helper()
		r, err := s.store.GetJobSpec(key)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	run := func() {
		t.Helper()
		if err := s.jobDriftOnce(now); err != nil {
			t.Fatal(err)
		}
	}

	// A job registered before tracking: taken as it is.
	n.register("default", a.ID, old, func(*api.Job) {})
	run()
	if r := rec(); r == nil || len(r.Known) != 1 || r.Known[0].By != "baseline" || r.Drift != nil || r.Kind != "app" {
		t.Fatalf("baseline %+v", r)
	}

	// flotila registers a new version.
	n.register("default", a.ID, old, setImage("nginx:2"))
	s.noteJob("default", a.ID, "app", a.ID)
	if r := rec(); len(r.Known) != 2 || r.Known[0].By != "" || r.Known[0].Version != 1 {
		t.Fatalf("noted %+v", r.Known)
	}
	run()
	if r := rec(); r.Drift != nil {
		t.Fatalf("flotila's own version is drift: %+v", r.Drift)
	}

	// The autoscaler scales: a new version with another count.
	scaled := n.register("default", a.ID, old, func(j *api.Job) { j.TaskGroups[0].Count = new(5) })
	run()
	if r := rec(); r.Drift != nil || r.Checked != *scaled.JobModifyIndex {
		t.Fatalf("scaling is drift: %+v (checked %d)", r.Drift, r.Checked)
	}

	// Someone changes the image with the Nomad API, just now: within the
	// grace nothing is reported.
	n.diff = &api.JobDiff{Type: "Edited", TaskGroups: []*api.TaskGroupDiff{{Type: "Edited", Name: "web", Tasks: []*api.TaskDiff{{Type: "Edited", Name: "app",
		Objects: []*api.ObjectDiff{{Type: "Edited", Name: "Config", Fields: []*api.FieldDiff{{Type: "Edited", Name: "image", Old: "nginx:2", New: "evil:1"}}}}}}}}}
	evil := n.register("default", a.ID, now.Add(-10*time.Second), func(j *api.Job) {
		setImage("evil:1")(j)
		j.NomadTokenID = new("0123456789abcdef")
	})
	run()
	if r := rec(); r.Drift != nil {
		t.Fatal("drift reported within the grace")
	}
	evil.SubmitTime = new(old.Add(time.Minute).UnixNano())
	run()
	r := rec()
	if r.Drift == nil || r.Drift.Version != 3 || r.Drift.Token != "0123456789abcdef" || r.Drift.Base == nil || *r.Drift.Base != 2 || n.diffBase != 2 {
		t.Fatalf("drift %+v (diff against %d)", r.Drift, n.diffBase)
	}
	if len(r.Drift.Changes) != 1 || r.Drift.Changes[0].Path != "group web / task app / Config / image" || r.Drift.Changes[0].New != "evil:1" {
		t.Fatalf("changes %+v", r.Drift.Changes)
	}
	// The alert, the health check, the API.
	obs, err := s.driftObservations(map[string]workloadRef{a.ID: {"shop", "prod", "web"}})
	if err != nil || len(obs) != 1 || obs[0].kind != "job_drift" || obs[0].project != "shop" || obs[0].ws != "web" {
		t.Fatalf("observations %+v %v", obs, err)
	}
	if d := obs[0].detail(0); !strings.Contains(d, "Config / image") || strings.Contains(d, "evil:1") || !strings.Contains(d, "token 01234567") {
		t.Fatalf("detail %q", d)
	}
	if c := s.checkJobDrift(); c.Status != "fail" || len(c.Items) != 1 || c.Items[0] != a.ID {
		t.Fatalf("health %+v", c)
	}
	w := callAs(s.getJobDrift, rootID, "GET", "/api/job-drift", "")
	var list driftList
	json.Unmarshal(w.Body.Bytes(), &list)
	if w.Code != 200 || list.Tracked != 1 || len(list.Drifted) != 1 || list.Drifted[0].ID != key || list.Drifted[0].Project != "shop" {
		t.Fatalf("list %d %s", w.Code, w.Body)
	}
	seen := r.Drift.Seen
	run() // reported once
	if r := rec(); r.Drift == nil || !r.Drift.Seen.Equal(seen) {
		t.Fatalf("again %+v", r.Drift)
	}

	// Accept keeps it as known.
	accept := func(id string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", "/api/job-drift/"+id+"/accept", nil)
		r.SetPathValue("id", id)
		w := httptest.NewRecorder()
		s.acceptJobDrift(w, r.WithContext(context.WithValue(r.Context(), idKey{}, rootID)))
		return w
	}
	if w := accept("nothex"); w.Code != 404 {
		t.Fatalf("bad id: %d", w.Code)
	}
	if w := accept(key); w.Code != 200 {
		t.Fatalf("accept %d %s", w.Code, w.Body)
	}
	if r := rec(); r.Drift != nil || r.Known[0].By != "root" || r.Known[0].Version != 3 {
		t.Fatalf("accepted %+v", r)
	}
	if w := accept(key); w.Code != 404 {
		t.Fatalf("accept twice: %d", w.Code)
	}
	if c := s.checkJobDrift(); c.Status != "ok" {
		t.Fatalf("health %+v", c)
	}

	// An auto-revert to a version flotila registered is no drift.
	n.register("default", a.ID, old, setImage("nginx:2"))
	run()
	if r := rec(); r.Drift != nil {
		t.Fatalf("revert is drift: %+v", r.Drift)
	}

	// Hashes of another control-plane version are computed again from
	// the history; a version no longer there is dropped.
	r = rec()
	for i := range r.Known {
		r.Known[i].Hash, r.Known[i].Format = "old-"+r.Known[i].Hash, "1:v0.0.1"
	}
	r.Checked = 0
	if err := s.store.PutJobSpec(r); err != nil {
		t.Fatal(err)
	}
	run()
	if r := rec(); r.Drift != nil || len(r.Known) == 0 || r.Known[0].Format != hashFormat() || strings.HasPrefix(r.Known[0].Hash, "old-") {
		t.Fatalf("re-hashed %+v", r)
	}

	// The job gone (the app removed): its record goes too.
	n.mu.Lock()
	delete(n.versions, "default/"+a.ID)
	delete(n.vars, "flotila/apps/"+a.ID)
	n.mu.Unlock()
	run()
	if r := rec(); r != nil {
		t.Fatalf("record kept %+v", r)
	}
}

// Nomad going back to a version registered before an upgrade of flotila,
// gone from its history: known by the time it was submitted.
func TestJobDriftRevertAfterUpgrade(t *testing.T) {
	s, n := newDriftServer(t)
	old, now := time.Now().UTC().Add(-3*time.Hour), time.Now().UTC()
	n.register(defaultNS, "web", old, setImage("web:1"))
	s.noteJob(defaultNS, "web", "app", "web")
	n.register(defaultNS, "web", old.Add(time.Hour), setImage("web:2"))
	s.noteJob(defaultNS, "web", "app", "web")
	if _, err := s.store.UpdateJobSpec(defaultNS, "web", func(j *store.JobSpec) bool {
		for i := range j.Known {
			j.Known[i].Format, j.Known[i].Hash = "1:old", "old"
		}
		return true
	}); err != nil {
		t.Fatal(err)
	}
	check := func() *store.JobDrift {
		t.Helper()
		recs, err := s.store.ListJobSpecs()
		if err != nil || len(recs) != 1 {
			t.Fatal(recs, err)
		}
		if err := s.checkDrift(driftTarget{defaultNS, "web", "app", "web"}, recs[0], now); err != nil {
			t.Fatal(err)
		}
		recs, _ = s.store.ListJobSpecs()
		return recs[0].Drift
	}
	n.register(defaultNS, "web", old, setImage("web:1")) // the revert
	n.mu.Lock()
	n.versions[defaultNS+"/web"] = n.versions[defaultNS+"/web"][1:]
	n.mu.Unlock()
	if d := check(); d != nil {
		t.Fatalf("a revert reported as drift: %+v", d)
	}
	n.register(defaultNS, "web", now.Add(-time.Hour), setImage("evil:1"))
	if check() == nil {
		t.Fatal("a change by hand not reported")
	}
}
