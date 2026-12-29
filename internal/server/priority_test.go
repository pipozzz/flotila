package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/render"
)

// Components of an older release get this one's priority; their source and
// anything set by hand stay.
func TestRaisePlatformPriority(t *testing.T) {
	var got []string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := strings.Split(strings.TrimPrefix(r.URL.Path, "/v1/job/"), "/")[0]
		switch {
		case r.URL.Path == "/v1/jobs" && r.Method == "PUT":
			var b api.JobRegisterRequest
			json.NewDecoder(r.Body).Decode(&b)
			if *b.Job.Priority != render.PriorityPlatform || !b.EnforceIndex || b.JobModifyIndex != 7 || b.Submission == nil || b.Submission.Source != "src" {
				t.Errorf("registered %+v", b)
			}
			got = append(got, *b.Job.ID)
			w.Write([]byte("{}"))
		case strings.HasSuffix(r.URL.Path, "/submission"):
			json.NewEncoder(w).Encode(api.JobSubmission{Source: "src", Format: "hcl2"})
		case id == "flotila-logs" || id == "flotila-registry":
			j := api.NewServiceJob(id, id, "", map[string]int{"flotila-logs": 50, "flotila-registry": 80}[id])
			j.Version, j.JobModifyIndex = new(uint64(3)), new(uint64(7))
			json.NewEncoder(w).Encode(j)
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()
	c, err := api.NewClient(&api.Config{Address: ts.URL})
	if err != nil {
		t.Fatal(err)
	}
	if err := (&Server{nomad: c}).raisePlatformPriority(); err != nil || !slices.Equal(got, []string{"flotila-logs"}) {
		t.Errorf("%v, registered %v", err, got)
	}
}
