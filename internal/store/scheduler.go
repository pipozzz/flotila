package store

import (
	"strconv"
	"time"

	"github.com/hashicorp/nomad/api"
)

// schedulerPath: the placement mode an admin asked for. The control plane
// may not change Nomad's scheduler configuration (that needs operator
// write, which also saves snapshots and reads the keyring): the agent on
// the first node reads the request and applies it, once per id.
const schedulerPath = "flotila/cluster/scheduler"

// SchedulerRequest is the last request, nil without one.
type SchedulerRequest struct {
	Algorithm string
	By        string
	At        time.Time
}

func (s *Store) SchedulerRequest() (*SchedulerRequest, error) {
	v, _, err := s.c.Variables().Peek(schedulerPath, nil)
	if err != nil || v == nil {
		return nil, err
	}
	at, _ := time.Parse(time.RFC3339, v.Items["at"])
	return &SchedulerRequest{Algorithm: v.Items["algorithm"], By: v.Items["by"], At: at}, nil
}

func (s *Store) PutSchedulerRequest(r SchedulerRequest) error {
	_, _, err := s.c.Variables().Update(&api.Variable{Path: schedulerPath, Items: api.VariableItems{
		"id": strconv.FormatInt(r.At.UnixNano(), 36), "algorithm": r.Algorithm, "by": r.By, "at": r.At.UTC().Format(time.RFC3339),
	}}, nil)
	return err
}
