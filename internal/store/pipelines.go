package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/hashicorp/nomad/api"
)

// Release pipelines, flotila/pipelines/<project>: what the pipeline loop
// (server/pipelines.go) did for each app and step (from one stage to the
// next). The pipeline itself is the project's `pipeline`.
const pipelinePrefix = "flotila/pipelines/"

// PipelineState is a project's pipeline state.
type PipelineState struct {
	Project string `json:"project"`
	// Steps by "<app name>/<to environment>".
	Steps map[string]*PipelineMove `json:"steps,omitempty"`
	// Checked: the loop's last pass.
	Checked time.Time `json:"checked,omitzero"`
	Index   uint64    `json:"-"`
}

// PipelineMove is the last thing the loop did moving one app's image to
// one stage.
type PipelineMove struct {
	App  string `json:"app"`
	From string `json:"from"`
	To   string `json:"to"`
	// Image: the source stage's image this record is about.
	Image string `json:"image"`
	// Status: promoted, pending_approval, rejected (the approval was
	// declined: waits for a new image), failed (retried after a while)
	// or held (a condition, a freeze, an unhealthy deploy).
	Status string `json:"status"`
	// Hold: what holds it (alert, verify, slo, frozen, unhealthy, paused).
	Hold     string    `json:"hold,omitempty"`
	Reason   string    `json:"reason,omitempty"`
	Approval string    `json:"approval,omitempty"`
	Since    time.Time `json:"since"` // the status (and hold) began
	// Promoted: the last promotion of this step (any image) and what it
	// promoted.
	Promoted      time.Time `json:"promoted,omitzero"`
	PromotedImage string    `json:"promoted_image,omitempty"`
	PromotedFrom  string    `json:"promoted_from,omitempty"` // the target's image before
}

// MoveKey is the key of an app's step to an environment.
func MoveKey(app, to string) string { return app + "/" + to }

func pipelinePath(project string) string { return pipelinePrefix + project }

// GetPipelineState reads a project's state (an empty one when none).
func (s *Store) GetPipelineState(project string) (*PipelineState, error) {
	v, _, err := s.c.Variables().Peek(pipelinePath(project), nil)
	if err != nil {
		return nil, err
	}
	out := &PipelineState{Project: project}
	if v == nil {
		return out, nil
	}
	if err := json.Unmarshal([]byte(v.Items["state"]), out); err != nil {
		return nil, fmt.Errorf("decode pipeline state %s: %w", project, err)
	}
	out.Index = v.ModifyIndex
	return out, nil
}

// PutPipelineState writes it if nobody changed it since it was read
// (Index; 0: it must not exist yet).
func (s *Store) PutPipelineState(st *PipelineState) error {
	b, err := json.Marshal(st)
	if err != nil {
		return err
	}
	rec := &api.Variable{Path: pipelinePath(st.Project), Items: api.VariableItems{"state": string(b)}, ModifyIndex: st.Index}
	var out *api.Variable
	if st.Index == 0 {
		out, _, err = s.c.Variables().CheckedCreate(rec, nil)
	} else {
		out, _, err = s.c.Variables().CheckedUpdate(rec, nil)
	}
	var conflict api.ErrCASConflict
	if errors.As(err, &conflict) {
		return ErrChanged
	}
	if err == nil {
		st.Index = out.ModifyIndex
	}
	return err
}

// PipelineStates lists every project's state (stale reads), by project.
func (s *Store) PipelineStates() ([]*PipelineState, error) {
	metas, _, err := s.c.Variables().PrefixList(pipelinePrefix, &api.QueryOptions{AllowStale: true})
	if err != nil {
		return nil, err
	}
	var out []*PipelineState
	for _, m := range metas {
		p := strings.TrimPrefix(m.Path, pipelinePrefix)
		if strings.Contains(p, "/") {
			continue
		}
		v, _, err := s.c.Variables().Peek(m.Path, Stale)
		if err != nil || v == nil {
			continue
		}
		st := &PipelineState{Project: p}
		if json.Unmarshal([]byte(v.Items["state"]), st) == nil {
			out = append(out, st)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Project < out[j].Project })
	return out, nil
}

// DeletePipelineState removes a project's state (the project is gone).
func (s *Store) DeletePipelineState(project string) error {
	_, err := s.c.Variables().Delete(pipelinePath(project), nil)
	return err
}

// TakePipelinesLease: the replica that runs the pipelines.
func (s *Store) TakePipelinesLease(owner string, now, until time.Time) (bool, error) {
	return s.takeLease("flotila/pipelines-lease", owner, now, until)
}
