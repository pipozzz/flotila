package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/store"
)

func TestCheckMemoryMax(t *testing.T) {
	var on atomic.Bool
	var reads atomic.Int32
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/operator/scheduler/configuration" {
			http.NotFound(w, r)
			return
		}
		reads.Add(1)
		json.NewEncoder(w).Encode(api.SchedulerConfigurationResponse{SchedulerConfig: &api.SchedulerConfiguration{
			SchedulerAlgorithm: "binpack", MemoryOversubscriptionEnabled: on.Load()}})
	}))
	defer ts.Close()
	c, err := api.NewClient(&api.Config{Address: ts.URL})
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{nomad: c, store: store.New(c)}
	mk := func(mem, max int) *app.App {
		return &app.App{Services: []app.Service{{Name: "web", MemoryMB: mem, MemoryMaxMB: max}}}
	}
	if err := s.checkMemoryMax(mk(256, 0), nil); err != nil || reads.Load() != 0 {
		t.Fatalf("no memory_max: %v, %d reads", err, reads.Load())
	}
	err = s.checkMemoryMax(mk(256, 1024), nil)
	if err == nil || !strings.Contains(err.Error(), app.MemoryOversubscriptionHint) {
		t.Fatalf("off: %v", err)
	}
	// Kept as stored (or lowered): allowed while off.
	if err := s.checkMemoryMax(mk(256, 512), mk(256, 1024)); err != nil {
		t.Fatalf("kept: %v", err)
	}
	if err := s.checkMemoryMax(mk(256, 2048), mk(256, 1024)); err == nil {
		t.Fatal("raised while off")
	}
	// Turned on: the refusal path reads it again at once.
	on.Store(true)
	if err := s.checkMemoryMax(mk(256, 1024), nil); err != nil {
		t.Fatalf("on: %v", err)
	}
	n := reads.Load()
	if err := s.checkMemoryMax(mk(256, 1024), nil); err != nil || reads.Load() != n {
		t.Fatalf("cached: %v, %d reads", err, reads.Load()-n)
	}
	if v := s.memoryOversubscription(); v == nil || !*v {
		t.Fatal("flag")
	}
	on.Store(false)
	if v, err := s.schedulerView(); err != nil || v.MemoryOversubscription || v.Hint == "" || v.Algorithm != "binpack" {
		t.Fatalf("view %+v %v", v, err)
	}
}
