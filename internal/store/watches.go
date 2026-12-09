package store

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/hashicorp/nomad/api"
)

const watchPrefix = "flotila/watches/"

// Watch looks for newer tags of the images of selected apps and, by its
// policy, notifies or starts a rollout.
type Watch struct {
	Name     string       `json:"name"`
	Selector Selector     `json:"selector"`
	Policy   string       `json:"policy"` // patch | minor | major
	Action   string       `json:"action"` // notify | rollout
	Rollout  WatchRollout `json:"rollout"`
	Every    int          `json:"every_minutes"`

	CreatedBy string   `json:"created_by"`
	Projects  []string `json:"-"` // scope of the creator

	LastCheck time.Time  `json:"last_check,omitzero"`
	LastError string     `json:"last_error,omitempty"`
	Apps      []WatchApp `json:"apps,omitempty"` // result of the last check

	Owner      string    `json:"owner,omitempty"`
	LeaseUntil time.Time `json:"lease_until,omitzero"`
	Index      uint64    `json:"-"`
}

type WatchRollout struct {
	BatchSize  int  `json:"batch_size,omitempty"`
	FirstBatch int  `json:"first_batch,omitempty"`
	Wait       *int `json:"wait_seconds,omitempty"`
	Backup     bool `json:"backup"`
}

// WatchApp is one app in a check.
type WatchApp struct {
	ID      string    `json:"id"`
	Image   string    `json:"image"`
	Newest  string    `json:"newest,omitempty"` // the tag to move to, if any
	Status  string    `json:"status"`           // current | update | rollout | failed | skipped
	Detail  string    `json:"detail,omitempty"`
	Rollout string    `json:"rollout,omitempty"`
	Found   time.Time `json:"found,omitzero"` // when Newest was first seen
}

type watchRecord struct {
	Watch
	Projects []string `json:"projects,omitempty"`
}

func (s *Store) GetWatch(name string) (*Watch, error) {
	v, _, err := s.c.Variables().Peek(watchPrefix+name, nil)
	if err != nil {
		return nil, err
	}
	if v == nil {
		return nil, ErrNotFound
	}
	var rec watchRecord
	if err := json.Unmarshal([]byte(v.Items["watch"]), &rec); err != nil {
		return nil, fmt.Errorf("decode watch %s: %w", name, err)
	}
	w := rec.Watch
	w.Projects, w.Index = rec.Projects, v.ModifyIndex
	return &w, nil
}

// PutWatch writes with check-and-set on Index (0: create).
func (s *Store) PutWatch(w *Watch) error {
	b, err := json.Marshal(watchRecord{Watch: *w, Projects: w.Projects})
	if err != nil {
		return err
	}
	v := &api.Variable{Path: watchPrefix + w.Name, Items: api.VariableItems{"watch": string(b)}, ModifyIndex: w.Index}
	var out *api.Variable
	if w.Index == 0 {
		out, _, err = s.c.Variables().CheckedCreate(v, nil)
	} else {
		out, _, err = s.c.Variables().CheckedUpdate(v, nil)
	}
	if err == nil {
		w.Index = out.ModifyIndex
	}
	return err
}

func (s *Store) DeleteWatch(name string) error {
	_, err := s.c.Variables().Delete(watchPrefix+name, nil)
	return err
}

func (s *Store) ListWatches() ([]*Watch, error) {
	metas, _, err := s.c.Variables().PrefixList(watchPrefix, nil)
	if err != nil {
		return nil, err
	}
	var out []*Watch
	for _, m := range metas {
		w, err := s.GetWatch(strings.TrimPrefix(m.Path, watchPrefix))
		if err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}
