package store

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/hashicorp/nomad/api"
)

const rolloutPrefix = "flotila/rollouts/"

// Rollout applies one patch to many apps in batches. Its state lives in a
// Nomad variable written with check-and-set, so any replica can drive it
// and two replicas never act on the same step.
type Rollout struct {
	ID        string    `json:"id"`
	Created   time.Time `json:"created"`
	CreatedBy string    `json:"created_by"`
	Projects  []string  `json:"-"`      // scope of the creator, kept for the executor
	Status    string    `json:"status"` // running | paused | succeeded | failed | aborted
	Message   string    `json:"message,omitempty"`
	// Reason is set on redeploys the platform starts: "env group shared
	// changed".
	Reason    string          `json:"reason,omitempty"`
	Selector  Selector        `json:"selector"`
	Patch     json.RawMessage `json:"patch"`
	BatchSize int             `json:"batch_size"`
	First     int             `json:"first_batch"`
	Wait      int             `json:"wait_seconds"`
	Backup    bool            `json:"backup"`
	// OverrideFreeze: an admin started it during a deploy freeze
	// (?override_freeze=true); its batches do not wait for the window.
	OverrideFreeze bool      `json:"override_freeze,omitempty"`
	Updated        time.Time `json:"updated"`
	Targets        []Target  `json:"targets"`
	// Lease: the replica acting on the rollout until LeaseUntil.
	Owner      string    `json:"owner,omitempty"`
	LeaseUntil time.Time `json:"lease_until,omitempty"`
	// NextBatchAt: when the next batch may start (after wait_seconds).
	NextBatchAt time.Time `json:"next_batch_at,omitempty"`

	Index uint64 `json:"-"` // modify index for check-and-set
}

// Selector picks the apps of a rollout.
type Selector struct {
	Labels      map[string]string `json:"labels"`
	Project     string            `json:"project,omitempty"`
	Environment string            `json:"environment,omitempty"`
	// Apps limits the rollout to these app IDs (set by image watches).
	Apps []string `json:"apps,omitempty"`
}

// Target is one app of a rollout.
type Target struct {
	ID       string          `json:"id"`
	Batch    int             `json:"batch"`
	Status   string          `json:"status"` // pending | backing_up | releasing | deploying | healthy | unchanged | failed
	Error    string          `json:"error,omitempty"`
	Started  time.Time       `json:"started,omitzero"`
	Finished time.Time       `json:"finished,omitzero"`
	Version  uint64          `json:"version,omitempty"`  // job version the patch produced
	Backups  []string        `json:"backups,omitempty"`  // periodic jobs forced before the change
	Previous json.RawMessage `json:"previous,omitempty"` // values the patch replaced, to put back on failure
}

// Done reports whether the rollout no longer runs.
func (r *Rollout) Done() bool {
	return r.Status == "succeeded" || r.Status == "failed" || r.Status == "aborted"
}

type rolloutRecord struct {
	Rollout
	Projects []string `json:"projects,omitempty"`
}

func (s *Store) GetRollout(id string) (*Rollout, error) {
	v, _, err := s.c.Variables().Peek(rolloutPrefix+id, nil)
	if err != nil {
		v, _, err = s.c.Variables().Peek(rolloutPrefix+id, Stale)
	}
	if err != nil {
		return nil, err
	}
	if v == nil {
		return nil, ErrNotFound
	}
	var rec rolloutRecord
	if err := json.Unmarshal([]byte(v.Items["rollout"]), &rec); err != nil {
		return nil, fmt.Errorf("decode rollout %s: %w", id, err)
	}
	r := rec.Rollout
	r.Projects, r.Index = rec.Projects, v.ModifyIndex
	return &r, nil
}

// PutRollout writes the rollout if nobody changed it since it was read
// (Index); on success Index is the new one.
func (s *Store) PutRollout(r *Rollout) error {
	r.Updated = time.Now().UTC()
	b, err := json.Marshal(rolloutRecord{Rollout: *r, Projects: r.Projects})
	if err != nil {
		return err
	}
	v := &api.Variable{Path: rolloutPrefix + r.ID, Items: api.VariableItems{"rollout": string(b)}, ModifyIndex: r.Index}
	if r.Index == 0 {
		out, _, err := s.c.Variables().CheckedCreate(v, nil)
		if err == nil {
			r.Index = out.ModifyIndex
		}
		return err
	}
	out, _, err := s.c.Variables().CheckedUpdate(v, nil)
	if err == nil {
		r.Index = out.ModifyIndex
	}
	return err
}

// ListRollouts returns rollouts newest first.
func (s *Store) ListRollouts() ([]*Rollout, error) {
	metas, _, err := s.c.Variables().PrefixList(rolloutPrefix, &api.QueryOptions{AllowStale: true})
	if err != nil {
		return nil, err
	}
	var out []*Rollout
	for _, m := range metas {
		r, err := s.GetRollout(strings.TrimPrefix(m.Path, rolloutPrefix))
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID > out[j].ID })
	return out, nil
}

func (s *Store) DeleteRollout(id string) error {
	_, err := s.c.Variables().Delete(rolloutPrefix+id, nil)
	return err
}

// Indexes: the modify index of each variable under the rollouts' or the
// watches' prefix by its ID (what = "rollouts" or "watches"), so a
// caller re-reads only the records that changed.
func (s *Store) Indexes(what string) (map[string]uint64, error) {
	prefix := map[string]string{"rollouts": rolloutPrefix, "watches": watchPrefix}[what]
	if prefix == "" {
		return nil, fmt.Errorf("unknown records %q", what)
	}
	metas, _, err := s.c.Variables().PrefixList(prefix, &api.QueryOptions{AllowStale: true})
	if err != nil {
		return nil, err
	}
	out := make(map[string]uint64, len(metas))
	for _, m := range metas {
		out[strings.TrimPrefix(m.Path, prefix)] = m.ModifyIndex
	}
	return out, nil
}
