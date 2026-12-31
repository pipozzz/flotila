package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/store"
)

func TestSchedulerMode(t *testing.T) {
	alg, agent := "binpack", "4"
	var stored map[string]string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/v1/operator/scheduler/configuration" && r.Method == "GET":
			json.NewEncoder(w).Encode(api.SchedulerConfigurationResponse{SchedulerConfig: &api.SchedulerConfiguration{SchedulerAlgorithm: api.SchedulerAlgorithm(alg)}})
		case r.URL.Path == "/v1/vars":
			json.NewEncoder(w).Encode([]api.VariableMetadata{{Path: "flotila/cluster/agents/n1"}})
		case r.URL.Path == "/v1/var/flotila/cluster/agents/n1":
			json.NewEncoder(w).Encode(api.Variable{Path: "flotila/cluster/agents/n1", Items: map[string]string{"agent": agent, "mode": "init"}})
		case r.URL.Path == "/v1/var/flotila/cluster/scheduler" && r.Method == "PUT":
			var v api.Variable
			json.NewDecoder(r.Body).Decode(&v)
			stored = v.Items
			json.NewEncoder(w).Encode(v)
		case r.URL.Path == "/v1/var/flotila/cluster/scheduler" && stored != nil:
			json.NewEncoder(w).Encode(api.Variable{Path: "flotila/cluster/scheduler", Items: stored})
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()
	c, err := api.NewClient(&api.Config{Address: ts.URL})
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{nomad: c, store: store.New(c)}
	put := func(b string) *httptest.ResponseRecorder {
		return callAs(s.putScheduler, rootID, "PUT", "/api/cluster/scheduler", b)
	}
	if w := put(`{"algorithm":"random"}`); w.Code != 422 {
		t.Fatalf("unknown: %d %s", w.Code, w.Body)
	}
	// An agent from before: the command to run instead.
	if w := put(`{"algorithm":"spread"}`); w.Code != 409 || !strings.Contains(w.Body.String(), "-scheduler-algorithm=spread") || stored != nil {
		t.Fatalf("old agent: %d %s", w.Code, w.Body)
	}
	agent = "5"
	if w := put(`{"algorithm":"spread"}`); w.Code != 202 || stored["algorithm"] != "spread" || stored["id"] == "" {
		t.Fatalf("switch: %d %s %v", w.Code, w.Body, stored)
	}
	view := func(at time.Time) schedulerView {
		v := schedulerView{Algorithm: alg}
		s.schedulerRequested(&v, at)
		return v
	}
	now := time.Now()
	if v := view(now); !v.CanSwitch || v.Pending != "spread" || v.Failed != "" {
		t.Fatalf("pending: %+v", v)
	}
	if v := view(now.Add(5 * time.Minute)); v.Pending != "" || v.Failed != schedulerCommand("spread") {
		t.Fatalf("not applied: %+v", v)
	}
	if v := view(now.Add(time.Hour)); v.Pending != "" || v.Failed != "" {
		t.Fatalf("changed by hand later: %+v", v)
	}
	alg = "spread"
	if v := view(now); v.Pending != "" || v.Failed != "" {
		t.Fatalf("in force: %+v", v)
	}
}
