package server

import (
	"time"

	"github.com/hashicorp/nomad/api"
)

// purgeEvalWait bounds how long purgeJob waits for the stop to be evaluated.
var purgeEvalWait = 15 * time.Second

// purgeJob removes a job for good; a job that does not exist is fine.
// Nomad 1.11 crashes (nil job in planApply) when a job is purged while one
// of its plans is applied, e.g. right after it was registered. So: stop it,
// wait until that evaluation is done (Nomad evaluates a job's evaluations
// one at a time, so the earlier ones are done too), then purge.
func (s *Server) purgeJob(id string, w *api.WriteOptions) error {
	evalID, _, err := s.nomad.Jobs().Deregister(id, false, w)
	if isNotFound(err) {
		return nil
	} else if err != nil {
		return err
	}
	if evalID != "" {
		s.waitEval(evalID, w)
	}
	if _, _, err := s.nomad.Jobs().Deregister(id, true, w); err != nil && !isNotFound(err) {
		return err
	}
	return nil
}

// purgeWithRuns removes a periodic or parameterized job and then its runs.
// Nomad leaves the runs of a removed job alone, and one still waiting for
// its variable or for room would hold its resources for good.
func (s *Server) purgeWithRuns(id string, w *api.WriteOptions) error {
	if err := s.purgeJob(id, w); err != nil {
		return err
	}
	q := &api.QueryOptions{Prefix: id + "/"}
	if w != nil {
		q.Namespace = w.Namespace
	}
	kids, _, err := s.nomad.Jobs().List(q)
	if err != nil && !isNotFound(err) {
		return err
	}
	for _, j := range kids {
		if j.ParentID == id {
			if err := s.purgeJob(j.ID, w); err != nil {
				return err
			}
		}
	}
	return nil
}

// waitEval waits until an evaluation is no longer pending (or the wait runs
// out: purging is then no worse than before).
func (s *Server) waitEval(id string, w *api.WriteOptions) {
	q := &api.QueryOptions{}
	if w != nil {
		q.Namespace = w.Namespace
	}
	for deadline := time.Now().Add(purgeEvalWait); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		ev, _, err := s.nomad.Evaluations().Info(id, q)
		if err != nil || ev.Status != api.EvalStatusPending {
			return
		}
	}
}
