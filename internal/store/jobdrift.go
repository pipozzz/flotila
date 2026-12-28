package store

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/hashicorp/nomad/api"
)

// Job drift (server/jobdrift.go): each Nomad job flotila renders from a
// record (an app's, a cron entry's, a database's, their backup, WAL and
// drill jobs, CrowdSec's) has a record in flotila/job-specs/<key>, key a
// hash of the namespace and job ID (job IDs can be longer than a variable
// path allows). Known holds the content hashes of the versions flotila
// registered (and of drift an admin accepted); a registered job whose
// hash is none of them changed outside flotila: Drift describes it.

const (
	jobSpecPrefix = "flotila/job-specs/"
	jobDriftLease = "flotila/job-drift-lease"
)

// JobSpecKeep is how many known versions a record keeps (an auto-revert
// to an older one is no drift).
const JobSpecKeep = 10

// KnownSpec is one version of a job that flotila stands behind.
type KnownSpec struct {
	Hash string `json:"hash"`
	// Index: the job's JobModifyIndex then, and the hash's format (the
	// control-plane version that computed it: another one computes it
	// again from that version in Nomad's history).
	Index   uint64 `json:"index"`
	Version uint64 `json:"version"`
	Format  string `json:"format,omitempty"`
	// Submitted: when Nomad took the registration (unix nanoseconds).
	// Nomad copies it when it goes back to that version by itself, so an
	// auto-revert is recognized after an upgrade of flotila too.
	Submitted int64     `json:"submitted,omitempty"`
	At        time.Time `json:"at"`
	// By: "" flotila registered it, "baseline" the job was found so when
	// it was first tracked, else the admin who accepted it as drift.
	By string `json:"by,omitempty"`
}

// DriftChange is one changed field between the version flotila
// registered and the drifted one (Nomad's job diff).
type DriftChange struct {
	Path string `json:"path"`          // e.g. "group web / task app / Config.image"
	Type string `json:"type"`          // Added, Deleted, Edited
	Old  string `json:"old,omitempty"` // shortened
	New  string `json:"new,omitempty"` // shortened
}

// JobDrift is a job changed outside flotila.
type JobDrift struct {
	Seen      time.Time `json:"seen"`    // when the loop found it
	Hash      string    `json:"hash"`    // of the drifted version
	Version   uint64    `json:"version"` // the drifted version in Nomad
	Index     uint64    `json:"index"`   // its JobModifyIndex
	Submitted time.Time `json:"submitted,omitzero"`
	// Token: the accessor ID of the Nomad ACL token that registered it,
	// when Nomad recorded one.
	Token string `json:"token,omitempty"`
	// Base: the version compared with (the newest one flotila
	// registered still in Nomad's history; nil when none is).
	Base    *uint64       `json:"base,omitempty"`
	Changes []DriftChange `json:"changes"`
}

// JobSpec is a tracked job's record.
type JobSpec struct {
	Key       string `json:"-"`
	Namespace string `json:"namespace"`
	Job       string `json:"job"`
	// Kind: app, cron, db or platform (backup, WAL, drill, CrowdSec);
	// Owner: the app or database it belongs to ("crowdsec").
	Kind  string      `json:"kind"`
	Owner string      `json:"owner"`
	Known []KnownSpec `json:"known"`
	// Checked: the JobModifyIndex last found matching (a scaled version
	// is checked once).
	Checked uint64    `json:"checked,omitempty"`
	Drift   *JobDrift `json:"drift,omitempty"`
	Index   uint64    `json:"-"`
}

// JobSpecKey is the record key of a job.
func JobSpecKey(ns, job string) string {
	sum := sha256.Sum256([]byte(ns + "\x00" + job))
	return hex.EncodeToString(sum[:12])
}

// KnowsHash reports whether h is a known version's hash.
func (j *JobSpec) KnowsHash(h string) bool {
	for _, k := range j.Known {
		if k.Hash == h {
			return true
		}
	}
	return false
}

// KnowsIndex reports whether the job's JobModifyIndex i is one flotila
// registered or already checked.
func (j *JobSpec) KnowsIndex(i uint64) bool {
	if i != 0 && i == j.Checked {
		return true
	}
	for _, k := range j.Known {
		if k.Index == i {
			return true
		}
	}
	return false
}

// AddKnown records k as the newest known version (a hash already known
// moves to the front), at most JobSpecKeep.
func (j *JobSpec) AddKnown(k KnownSpec) {
	out := []KnownSpec{k}
	for _, o := range j.Known {
		if o.Hash != k.Hash {
			out = append(out, o)
		}
	}
	if len(out) > JobSpecKeep {
		out = out[:JobSpecKeep]
	}
	j.Known = out
}

func decodeJobSpec(v *api.Variable) (*JobSpec, error) {
	j := &JobSpec{}
	if err := json.Unmarshal([]byte(v.Items["rec"]), j); err != nil {
		return nil, fmt.Errorf("decode %s: %w", v.Path, err)
	}
	j.Key = strings.TrimPrefix(v.Path, jobSpecPrefix)
	j.Index = v.ModifyIndex
	return j, nil
}

// GetJobSpec reads a job's record from the leader (nil: none).
func (s *Store) GetJobSpec(key string) (*JobSpec, error) {
	v, _, err := s.c.Variables().Peek(jobSpecPrefix+key, nil)
	if err != nil || v == nil {
		return nil, err
	}
	return decodeJobSpec(v)
}

// PutJobSpec writes with check-and-set on Index (0: create).
func (s *Store) PutJobSpec(j *JobSpec) error {
	if j.Key == "" {
		j.Key = JobSpecKey(j.Namespace, j.Job)
	}
	if j.Known == nil {
		j.Known = []KnownSpec{}
	}
	b, _ := json.Marshal(j)
	v := &api.Variable{Path: jobSpecPrefix + j.Key, ModifyIndex: j.Index, Items: api.VariableItems{"rec": string(b)}}
	var err error
	if j.Index == 0 {
		v, _, err = s.c.Variables().CheckedCreate(v, nil)
	} else {
		v, _, err = s.c.Variables().CheckedUpdate(v, nil)
	}
	if err == nil && v != nil {
		j.Index = v.ModifyIndex
	}
	return err
}

// UpdateJobSpec reads a job's record (a new one if none), applies f and
// writes it check-and-set, again on a conflict. f returning false writes
// nothing.
func (s *Store) UpdateJobSpec(ns, job string, f func(*JobSpec) bool) (*JobSpec, error) {
	key := JobSpecKey(ns, job)
	for range 5 {
		j, err := s.GetJobSpec(key)
		if err != nil {
			return nil, err
		}
		if j == nil {
			j = &JobSpec{Key: key, Namespace: ns, Job: job}
		}
		if !f(j) {
			return j, nil
		}
		err = s.PutJobSpec(j)
		if err == nil || !errors.As(err, new(api.ErrCASConflict)) {
			return j, err
		}
	}
	return nil, errors.New("job drift record keeps changing")
}

// DeleteJobSpec removes a record (check-and-set on its index).
func (s *Store) DeleteJobSpec(j *JobSpec) error {
	_, err := s.c.Variables().CheckedDelete(jobSpecPrefix+j.Key, j.Index, nil)
	return err
}

// jobSpecCache keeps decoded records by their variable's index, so the
// loop and the alert check read only the records that changed.
type jobSpecCache struct {
	mu   sync.Mutex
	recs map[string]*JobSpec
}

// ListJobSpecs reads every record (stale reads, unchanged ones from a
// cache). The records are shared: callers copy before changing one.
func (s *Store) ListJobSpecs() ([]*JobSpec, error) {
	metas, _, err := s.c.Variables().PrefixList(jobSpecPrefix, &api.QueryOptions{AllowStale: true})
	if err != nil {
		return nil, err
	}
	s.specs.mu.Lock()
	defer s.specs.mu.Unlock()
	seen := map[string]bool{}
	out := make([]*JobSpec, 0, len(metas))
	for _, m := range metas {
		seen[m.Path] = true
		if j := s.specs.recs[m.Path]; j != nil && j.Index == m.ModifyIndex {
			out = append(out, j)
			continue
		}
		v, _, err := s.c.Variables().Peek(m.Path, Stale)
		if err != nil {
			return nil, err
		}
		if v == nil {
			continue
		}
		j, err := decodeJobSpec(v)
		if err != nil {
			continue // unreadable: tracked again from scratch
		}
		s.specs.recs[m.Path] = j
		out = append(out, j)
	}
	for p := range s.specs.recs {
		if !seen[p] {
			delete(s.specs.recs, p)
		}
	}
	return out, nil
}

// TakeJobDriftLease: one replica at a time compares the jobs.
func (s *Store) TakeJobDriftLease(owner string, now, until time.Time) (bool, error) {
	return s.takeLease(jobDriftLease, owner, now, until)
}
