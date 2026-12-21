package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/hashicorp/nomad/api"
)

// Skipped builds: pushes to a git app with source.watch_paths whose
// changed files matched none of the patterns, newest first in
// flotila/skipped-builds/<app>, so the Builds tab shows why nothing built.

const skippedBuildsPrefix = "flotila/skipped-builds/"

// SkippedBuildsKeep bounds the skipped pushes kept per app.
const SkippedBuildsKeep = 20

// SkippedBuild is one push that did not build.
type SkippedBuild struct {
	ID     string    `json:"id"`  // sortable like a build's ID
	Ref    string    `json:"ref"` // the pushed commit (or branch)
	Time   time.Time `json:"time"`
	Reason string    `json:"reason"`
	Files  []string  `json:"files,omitempty"` // a few of the changed files
}

func skippedBuildsPath(appID string) string { return skippedBuildsPrefix + appID }

// SkippedBuilds lists an app's skipped pushes, newest first.
func (s *Store) SkippedBuilds(appID string) ([]SkippedBuild, error) {
	v, _, err := s.c.Variables().Peek(skippedBuildsPath(appID), Stale)
	if err != nil || v == nil {
		return nil, err
	}
	var out []SkippedBuild
	err = json.Unmarshal([]byte(v.Items["builds"]), &out)
	return out, err
}

// AddSkippedBuild records a skipped push (check-and-set: pushes arrive at
// any replica).
func (s *Store) AddSkippedBuild(appID string, b SkippedBuild) error {
	path := skippedBuildsPath(appID)
	for range 10 {
		v, _, err := s.c.Variables().Peek(path, nil)
		if err != nil {
			return err
		}
		var list []SkippedBuild
		var idx uint64
		if v != nil {
			idx = v.ModifyIndex
			json.Unmarshal([]byte(v.Items["builds"]), &list)
		}
		list = append([]SkippedBuild{b}, list...)
		if len(list) > SkippedBuildsKeep {
			list = list[:SkippedBuildsKeep]
		}
		raw, _ := json.Marshal(list)
		err = s.checkedPut(&api.Variable{Path: path, ModifyIndex: idx, Items: api.VariableItems{"builds": string(raw)}})
		if err == nil {
			return nil
		}
		if !errors.As(err, new(api.ErrCASConflict)) {
			return err
		}
	}
	return fmt.Errorf("skipped builds of %s changed too often", appID)
}

// DeleteSkippedBuilds removes the record of a deleted app.
func (s *Store) DeleteSkippedBuilds(appID string) error {
	_, err := s.c.Variables().Delete(skippedBuildsPath(appID), nil)
	return err
}
