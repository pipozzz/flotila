package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/hashicorp/nomad/api"
)

// Removing a periodic job takes its runs too: Nomad leaves them, and a
// waiting one would hold its resources for good.
func TestPurgeWithRuns(t *testing.T) {
	var purged []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == "DELETE":
			if r.URL.Query().Get("purge") == "true" {
				purged = append(purged, strings.TrimPrefix(r.URL.Path, "/v1/job/"))
			}
			json.NewEncoder(w).Encode(map[string]string{})
		case r.URL.Path == "/v1/jobs":
			if r.URL.Query().Get("prefix") != "flotila-backup-a/" || r.URL.Query().Get("namespace") != "flotila-system" {
				t.Errorf("list %s", r.URL)
			}
			json.NewEncoder(w).Encode([]map[string]string{{"ID": "flotila-backup-a/periodic-1", "ParentID": "flotila-backup-a"}, {"ID": "flotila-backup-a/other", "ParentID": "x"}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	c, err := api.NewClient(&api.Config{Address: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	if err := (&Server{nomad: c}).purgeWithRuns("flotila-backup-a", sysW); err != nil {
		t.Fatal(err)
	}
	if want := []string{"flotila-backup-a", "flotila-backup-a/periodic-1"}; !slices.Equal(purged, want) {
		t.Errorf("purged %v, want %v", purged, want)
	}
}
