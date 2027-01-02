package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/hashicorp/nomad/api"

	"github.com/pipozzz/flotila/internal/store"
)

// A blocked evaluation of a job that runs on every node is not a lack of
// room in the pool.
func TestBlockedSystemJobsNeedNoNode(t *testing.T) {
	type M = map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/nodes", "/v1/allocations", "/v1/volumes":
			w.Write([]byte("[]"))
		case "/v1/evaluations":
			json.NewEncoder(w).Encode([]M{
				{"ID": "1", "Namespace": "default", "JobID": "flotila-edge", "Type": "system", "Status": "blocked"},
				{"ID": "2", "Namespace": "default", "JobID": "web", "Type": "service", "Status": "blocked"},
			})
		default:
			json.NewEncoder(w).Encode(M{"ID": "x", "NodePool": "default"})
		}
	}))
	defer srv.Close()
	nc, err := api.NewClient(&api.Config{Address: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	ps, err := (&Server{nomad: nc, store: store.New(nc)}).observePool(t.Context(), &store.ScalingGroup{Name: "w", NodePool: "default"}, &volCloud{})
	if err != nil || ps.obs.Blocked != 1 {
		t.Fatalf("%v, blocked %+v", err, ps)
	}
}
