package store

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/hashicorp/nomad/api"
)

// Ephemeral environments, flotila/ephemeral/<project>/<env>: an
// environment deleted when it expires (server/ephemeral.go).
const ephemeralPrefix = "flotila/ephemeral/"

type EphemeralEnv struct {
	Project     string    `json:"project"`
	Environment string    `json:"environment"`
	From        string    `json:"from,omitempty"`
	CreatedBy   string    `json:"created_by,omitempty"`
	Created     time.Time `json:"created"`
	Expires     time.Time `json:"expires"`
	// Status: active, deleting (expired; removal under way), failed
	// (removal failed: retried, Error says why) or removed (kept a day
	// for the notification).
	Status  string    `json:"status"`
	Error   string    `json:"error,omitempty"`
	Removed time.Time `json:"removed,omitzero"`

	Owner      string    `json:"owner,omitempty"`
	LeaseUntil time.Time `json:"lease_until,omitzero"`
	Index      uint64    `json:"-"`
}

func ephemeralPath(project, env string) string { return ephemeralPrefix + project + "/" + env }

func (s *Store) GetEphemeral(project, env string) (*EphemeralEnv, error) {
	v, _, err := s.c.Variables().Peek(ephemeralPath(project, env), nil)
	if err != nil {
		return nil, err
	}
	if v == nil {
		return nil, ErrNotFound
	}
	var out EphemeralEnv
	if err := json.Unmarshal([]byte(v.Items["state"]), &out); err != nil {
		return nil, fmt.Errorf("decode ephemeral %s/%s: %w", project, env, err)
	}
	out.Index = v.ModifyIndex
	return &out, nil
}

// PutEphemeral writes it if nobody changed it since it was read (Index;
// 0: it must not exist yet).
func (s *Store) PutEphemeral(e *EphemeralEnv) error {
	b, err := json.Marshal(e)
	if err != nil {
		return err
	}
	rec := &api.Variable{Path: ephemeralPath(e.Project, e.Environment), Items: api.VariableItems{"state": string(b)}, ModifyIndex: e.Index}
	var out *api.Variable
	if e.Index == 0 {
		out, _, err = s.c.Variables().CheckedCreate(rec, nil)
	} else {
		out, _, err = s.c.Variables().CheckedUpdate(rec, nil)
	}
	if err == nil {
		e.Index = out.ModifyIndex
	}
	return err
}

// ListEphemeral lists the records (of one project, or all with "").
func (s *Store) ListEphemeral(project string) ([]*EphemeralEnv, error) {
	prefix := ephemeralPrefix
	if project != "" {
		prefix += project + "/"
	}
	metas, _, err := s.c.Variables().PrefixList(prefix, &api.QueryOptions{AllowStale: true})
	if err != nil {
		return nil, err
	}
	var out []*EphemeralEnv
	for _, m := range metas {
		p, env, ok := strings.Cut(strings.TrimPrefix(m.Path, ephemeralPrefix), "/")
		if !ok {
			continue
		}
		e, err := s.GetEphemeral(p, env)
		if err != nil {
			continue
		}
		out = append(out, e)
	}
	return out, nil
}

func (s *Store) DeleteEphemeral(project, env string) error {
	_, err := s.c.Variables().Delete(ephemeralPath(project, env), nil)
	return err
}
