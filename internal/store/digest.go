package store

// Project digests: when each project's digest was last sent.
//
//	flotila/digests/<project>   item "state": DigestState
//	flotila/digest-lease        the sending loop's lease

import (
	"encoding/json"
	"time"

	"github.com/hashicorp/nomad/api"
)

const (
	digestPrefix = "flotila/digests/"
	digestLease  = "flotila/digest-lease"
)

// DigestState: Due is the due time last sent for (the next one is due
// after it), Sent when, Error what failed.
type DigestState struct {
	Due   time.Time `json:"due,omitzero"`
	Sent  time.Time `json:"sent,omitzero"`
	Error string    `json:"error,omitempty"`
}

func (s *Store) GetDigestState(project string) (*DigestState, error) {
	v, _, err := s.c.Variables().Peek(digestPrefix+project, nil)
	if err != nil {
		return nil, err
	}
	st := &DigestState{}
	if v != nil {
		_ = json.Unmarshal([]byte(v.Items["state"]), st)
	}
	return st, nil
}

func (s *Store) PutDigestState(project string, st *DigestState) error {
	b, _ := json.Marshal(st)
	_, _, err := s.c.Variables().Create(&api.Variable{Path: digestPrefix + project, Items: api.VariableItems{"state": string(b)}}, nil)
	return err
}

func (s *Store) DeleteDigestState(project string) {
	_, _ = s.c.Variables().Delete(digestPrefix+project, nil)
}

func (s *Store) TakeDigestLease(holder string, now, until time.Time) (bool, error) {
	return s.takeLease(digestLease, holder, now, until)
}
