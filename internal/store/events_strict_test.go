package store

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/hashicorp/nomad/api"
)

// fakeEventLog serves the event log's variables (reads only): segments
// from first to last segment, each full but the last.
func fakeEventLog(t *testing.T, firstSeg, lastSeg uint64, lastLen int, missing ...uint64) *Store {
	t.Helper()
	vars := map[string]map[string]string{eventHeadPath: {"seg": strconv.FormatUint(lastSeg, 10)}}
	for seg := firstSeg; seg <= lastSeg; seg++ {
		n := EventsPerSegment
		if seg == lastSeg {
			n = lastLen
		}
		var evs []Event
		for i := range n {
			seq := seg*EventsPerSegment + uint64(i) + 1
			typ := "deploy_succeeded"
			if seq%2 == 0 {
				typ = "audit"
			}
			evs = append(evs, Event{Seq: seq, Type: typ})
		}
		b, _ := json.Marshal(evs)
		vars[eventSegPath(seg)] = map[string]string{"events": string(b)}
	}
	for _, seg := range missing {
		delete(vars, eventSegPath(seg))
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		items, ok := vars[strings.TrimPrefix(r.URL.Path, "/v1/var/")]
		if !ok || r.Method != http.MethodGet {
			http.NotFound(w, r)
			return
		}
		json.NewEncoder(w).Encode(api.Variable{Path: strings.TrimPrefix(r.URL.Path, "/v1/var/"), Items: items, ModifyIndex: 1})
	}))
	t.Cleanup(srv.Close)
	c, err := api.NewClient(&api.Config{Address: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	return New(c)
}

func TestEventsAfterStrict(t *testing.T) {
	all := func(*Event) bool { return true }
	audit := func(e *Event) bool { return e.Type == "audit" }

	// No gap: the same as EventsAfter.
	s := fakeEventLog(t, 0, 3, 10)
	evs, next, gone, err := s.EventsAfterStrict(40, 20, all)
	if err != nil || gone != 0 || len(evs) != 20 || evs[0].Seq != 41 || next != 60 {
		t.Fatalf("plain: %d events, next %d, gone %d, %v", len(evs), next, gone, err)
	}

	// The oldest segments left the log: nothing read past them, the last
	// missing number reported (EventsAfter would skip them silently).
	s = fakeEventLog(t, 3, EventSegmentsMax+2, 5)
	if evs, next, _ := s.EventsAfter(10, 5, all); len(evs) != 5 || evs[0].Seq != 151 || next != 155 {
		t.Fatalf("EventsAfter: %v %d", evs, next)
	}
	evs, next, gone, err = s.EventsAfterStrict(10, 5, all)
	if err != nil || len(evs) != 0 || next != 10 || gone != 150 {
		t.Fatalf("dropped: %d events, next %d, gone %d, %v", len(evs), next, gone, err)
	}
	// From there on it reads (filtered events move next too).
	evs, next, gone, _ = s.EventsAfterStrict(gone, 3, audit)
	if gone != 0 || len(evs) != 3 || evs[0].Seq != 152 || next != 156 {
		t.Fatalf("after the gap: %v next %d gone %d", evs, next, gone)
	}

	// A segment dropped while being read (a hole after events looked at):
	// the read ends before it, so the next read reports it.
	s = fakeEventLog(t, 0, 5, 10, 2)
	evs, next, gone, _ = s.EventsAfterStrict(90, 100, all)
	if gone != 0 || len(evs) != 10 || next != 100 {
		t.Fatalf("hole: %d events next %d gone %d", len(evs), next, gone)
	}
	if evs, next, gone, _ = s.EventsAfterStrict(next, 100, all); len(evs) != 0 || next != 100 || gone != 150 {
		t.Fatalf("hole, next read: %d events next %d gone %d", len(evs), next, gone)
	}
}
