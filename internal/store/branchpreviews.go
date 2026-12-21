package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/hashicorp/nomad/api"
)

// Branch previews, flotila/branch-previews/<project>: which branch each
// br-<slug> environment of the project previews (server/branchpreviews.go),
// so a push or a deletion of the branch finds its environment whatever its
// name became, and the UI shows the branch.

const branchPreviewsPrefix = "flotila/branch-previews/"

// BranchPreview is one branch's preview environment.
type BranchPreview struct {
	Branch  string    `json:"branch"`
	Repo    string    `json:"repo"`
	Created time.Time `json:"created"`
}

func branchPreviewsPath(project string) string { return branchPreviewsPrefix + project }

// BranchPreviews maps the project's branch preview environments to their
// branches (entries of removed environments may linger: callers check
// the project's environments).
func (s *Store) BranchPreviews(project string) (map[string]BranchPreview, error) {
	v, _, err := s.c.Variables().Peek(branchPreviewsPath(project), nil)
	if err != nil || v == nil {
		return map[string]BranchPreview{}, err
	}
	out := map[string]BranchPreview{}
	err = json.Unmarshal([]byte(v.Items["previews"]), &out)
	return out, err
}

// SetBranchPreview records (or, with nil, forgets) env's branch
// (check-and-set: pushes arrive at any replica).
func (s *Store) SetBranchPreview(project, env string, bp *BranchPreview) error {
	path := branchPreviewsPath(project)
	for range 10 {
		v, _, err := s.c.Variables().Peek(path, nil)
		if err != nil {
			return err
		}
		m := map[string]BranchPreview{}
		var idx uint64
		if v != nil {
			idx = v.ModifyIndex
			json.Unmarshal([]byte(v.Items["previews"]), &m)
		}
		if bp == nil {
			if _, ok := m[env]; !ok {
				return nil
			}
			delete(m, env)
		} else {
			m[env] = *bp
		}
		if len(m) == 0 {
			_, err = s.c.Variables().CheckedDelete(path, idx, nil)
		} else {
			raw, _ := json.Marshal(m)
			err = s.checkedPut(&api.Variable{Path: path, ModifyIndex: idx, Items: api.VariableItems{"previews": string(raw)}})
		}
		if err == nil {
			return nil
		}
		if !errors.As(err, new(api.ErrCASConflict)) {
			return err
		}
	}
	return fmt.Errorf("branch previews of %s changed too often", project)
}

// DeleteBranchPreviews removes the record of a deleted project.
func (s *Store) DeleteBranchPreviews(project string) error {
	_, err := s.c.Variables().Delete(branchPreviewsPath(project), nil)
	return err
}
