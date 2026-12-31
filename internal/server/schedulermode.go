package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/store"
)

// Where Nomad puts new instances: binpack fills one node before the next,
// spread prefers the emptier ones. Changing it needs operator write, which
// would also let the control plane save snapshots (every secret), so the
// agent on the first node does it (sched_step in deploy/bootstrap.sh).

const (
	schedulerAgent   = 5 // the first agent version that knows sched_step
	schedulerPending = 2 * time.Minute
	schedulerForget  = 15 * time.Minute // a later difference was made by hand
)

func schedulerCommand(alg string) string {
	return "nomad operator scheduler set-config -scheduler-algorithm=" + alg
}

// schedulerSwitch: whether an agent can carry out the switch.
func (s *Server) schedulerSwitch() (bool, error) {
	as, err := s.store.ListAgents()
	if err != nil {
		return false, err
	}
	for _, a := range as {
		if v, _ := strconv.Atoi(a.Version); a.Mode == "init" && v >= schedulerAgent {
			return true, nil
		}
	}
	return false, nil
}

// schedulerRequested adds to v what was asked for and is not in force.
func (s *Server) schedulerRequested(v *schedulerView, now time.Time) {
	v.CanSwitch, _ = s.schedulerSwitch()
	r, err := s.store.SchedulerRequest()
	if err != nil || r == nil || r.Algorithm == v.Algorithm {
		return
	}
	switch age := now.Sub(r.At); {
	case age < schedulerPending:
		v.Pending = r.Algorithm
	case age < schedulerForget:
		v.Failed = schedulerCommand(r.Algorithm)
	}
}

// putScheduler: PUT /api/cluster/scheduler {"algorithm":"binpack|spread"}
// (admin) → 202, applied by the agent within a minute. Instances that
// run stay where they are.
func (s *Server) putScheduler(w http.ResponseWriter, r *http.Request) {
	var b struct {
		Algorithm string `json:"algorithm"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&b); err != nil {
		httpErr(w, 400, err)
		return
	}
	if b.Algorithm != string(api.SchedulerAlgorithmBinpack) && b.Algorithm != string(api.SchedulerAlgorithmSpread) {
		httpErr(w, 422, errors.New("algorithm: binpack or spread"))
		return
	}
	ok, err := s.schedulerSwitch()
	if err != nil {
		httpErr(w, 502, err)
		return
	}
	if !ok {
		httpErr(w, 409, fmt.Errorf("the first node has no flotila agent that can switch it (bootstrap.sh of this release installs one); there, run: %s", schedulerCommand(b.Algorithm)))
		return
	}
	now := time.Now().UTC()
	if err := s.store.PutSchedulerRequest(store.SchedulerRequest{Algorithm: b.Algorithm, By: who(r).Name, At: now}); err != nil {
		httpErr(w, 500, err)
		return
	}
	s.emit(store.Event{Time: now, Type: "scheduler_changed", Name: "scheduler", User: who(r).Name, Detail: "new instances: " + b.Algorithm})
	w.WriteHeader(202)
	json.NewEncoder(w).Encode(map[string]string{"algorithm": b.Algorithm})
}
