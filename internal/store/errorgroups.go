package store

// Error groups (server/errors.go): the errors an app printed, grouped
// by service and fingerprint (internal/errtrack), one variable each.
//
//	flotila/error-groups/<app>/<fingerprint>   item "group": ErrorGroup
//	flotila/error-tracking                      item "state": ErrorTrackState
//	flotila/error-tracking-lease                the loop's lease
//
// The loop (under its lease) and the API (status changes) both write a
// group, so writes are check-and-set (UpdateErrorGroup).

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/hashicorp/nomad/api"
)

const (
	errGroupPrefix  = "flotila/error-groups/"
	errTrackPath    = "flotila/error-tracking"
	errTrackLease   = "flotila/error-tracking-lease"
	ErrorGroupsMax  = 50 // per app
	ErrorHoursKeep  = 7 * 24
	ErrorRecentKeep = 24 * time.Hour
)

// ErrorGroup is one kind of error of one service of an app.
type ErrorGroup struct {
	ID      string `json:"id"` // the fingerprint
	App     string `json:"app"`
	Service string `json:"service"`
	Type    string `json:"type,omitempty"`
	Title   string `json:"title"`             // masked
	Culprit string `json:"culprit,omitempty"` // the top frame
	// Source: "" (central logs) or "sdk" (Sentry SDK events, sentry.go).
	Source string `json:"source,omitempty"`
	// Frames: an SDK group's top app frames (file:line in function),
	// innermost first, and the latest event's release.
	Frames    []string  `json:"frames,omitempty"`
	Release   string    `json:"release,omitempty"`
	FirstSeen time.Time `json:"first_seen"`
	LastSeen  time.Time `json:"last_seen"`
	Count     int64     `json:"count"`
	// Hours: errors per hour (Unix time / 3600 → count), the last 7 days.
	Hours map[int64]int64 `json:"hours,omitempty"`
	// Sample is the latest occurrence, masked like other output.
	Sample      string    `json:"sample,omitempty"`
	SampleTime  time.Time `json:"sample_time,omitzero"`
	SampleAlloc string    `json:"sample_alloc,omitempty"`
	SampleTrace string    `json:"sample_trace,omitempty"`
	// FirstDeploy: the deploy that ran when the group was first seen (or
	// came back).
	FirstDeploy *ErrorDeploy `json:"first_deploy,omitempty"`
	// Status: open | resolved | ignored.
	Status   string    `json:"status"`
	StatusBy string    `json:"status_by,omitempty"`
	StatusAt time.Time `json:"status_at,omitzero"`
	// NewAt: when it was first seen or, resolved, came back (Regression).
	NewAt       time.Time `json:"new_at"`
	Regression  bool      `json:"regression,omitempty"`
	Regressions int       `json:"regressions,omitempty"`
}

// ErrorDeploy names a deploy record (deploys.go).
type ErrorDeploy struct {
	Seq        int    `json:"seq"`
	JobVersion uint64 `json:"job_version"`
	Image      string `json:"image,omitempty"`
}

// ErrorTrackState is the loop's cursor and the groups that became new
// recently (for the error_new alert, without reading every group).
type ErrorTrackState struct {
	Cursor time.Time     `json:"cursor,omitzero"`
	Recent []ErrorRecent `json:"recent,omitempty"`
	Pruned time.Time     `json:"pruned,omitzero"` // groups not seen for long dropped
}

// ErrorRecent is a group that became new at At.
type ErrorRecent struct {
	App   string    `json:"app"`
	Group string    `json:"group"`
	At    time.Time `json:"at"`
}

// errGroupDir is an app's directory of groups. Long app IDs (variable
// paths stop at 128 characters) keep their first 60 characters, so a
// project's prefix still finds them, and a hash of the whole ID.
func errGroupDir(app string) string {
	if len(app) > 80 {
		sum := sha256.Sum256([]byte(app))
		app = app[:60] + "~" + hex.EncodeToString(sum[:8])
	}
	return errGroupPrefix + app + "/"
}

func errGroupPath(app, id string) string { return errGroupDir(app) + id }

// ErrNoErrorGroup: no such group.
var ErrNoErrorGroup = errors.New("no such error group")

// GetErrorGroup reads one group (nil, nil: none).
func (s *Store) GetErrorGroup(app, id string) (*ErrorGroup, error) {
	g, _, err := s.readErrorGroup(app, id, Stale)
	return g, err
}

func (s *Store) readErrorGroup(app, id string, q *api.QueryOptions) (*ErrorGroup, uint64, error) {
	v, _, err := s.c.Variables().Peek(errGroupPath(app, id), q)
	if err != nil || v == nil {
		return nil, 0, err
	}
	var g ErrorGroup
	if err := json.Unmarshal([]byte(v.Items["group"]), &g); err != nil {
		return nil, 0, err
	}
	return &g, v.ModifyIndex, nil
}

// ErrorGroupIDs lists an app's group IDs (one list, no reads).
func (s *Store) ErrorGroupIDs(app string) ([]string, error) {
	dir := errGroupDir(app)
	metas, _, err := s.c.Variables().PrefixList(dir, &api.QueryOptions{AllowStale: true})
	if err != nil {
		return nil, err
	}
	var out []string
	for _, m := range metas {
		out = append(out, strings.TrimPrefix(m.Path, dir))
	}
	return out, nil
}

// AppErrorGroups reads an app's groups, newest LastSeen first.
func (s *Store) AppErrorGroups(app string) ([]*ErrorGroup, error) {
	gs, err := s.listErrorGroups(errGroupDir(app))
	if err != nil {
		return nil, err
	}
	out := gs[:0]
	for _, g := range gs {
		if g.App == app {
			out = append(out, g)
		}
	}
	return out, nil
}

// ListErrorGroups reads the groups of the apps whose ID starts with
// prefix ("<project>--" for a project, "" for all), newest LastSeen
// first; eight reads at a time.
func (s *Store) ListErrorGroups(prefix string) ([]*ErrorGroup, error) {
	return s.listErrorGroups(errGroupPrefix + prefix)
}

func (s *Store) listErrorGroups(prefix string) ([]*ErrorGroup, error) {
	metas, _, err := s.c.Variables().PrefixList(prefix, &api.QueryOptions{AllowStale: true})
	if err != nil {
		return nil, err
	}
	out := make([]*ErrorGroup, len(metas))
	var wg sync.WaitGroup
	sem := make(chan struct{}, 8)
	for i, m := range metas {
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer func() { <-sem; wg.Done() }()
			v, _, err := s.c.Variables().Peek(m.Path, Stale)
			if err != nil || v == nil {
				return
			}
			var g ErrorGroup
			if json.Unmarshal([]byte(v.Items["group"]), &g) == nil {
				out[i] = &g
			}
		}()
	}
	wg.Wait()
	groups := []*ErrorGroup{}
	for _, g := range out {
		if g != nil {
			groups = append(groups, g)
		}
	}
	sort.Slice(groups, func(i, j int) bool {
		if !groups[i].LastSeen.Equal(groups[j].LastSeen) {
			return groups[i].LastSeen.After(groups[j].LastSeen)
		}
		return groups[i].ID < groups[j].ID
	})
	return groups, nil
}

// UpdateErrorGroup changes a group check-and-set: fn gets the stored one
// (nil: none yet) and returns the new one (nil: leave it). Read from the
// leader; retried on a concurrent write.
func (s *Store) UpdateErrorGroup(app, id string, fn func(*ErrorGroup) (*ErrorGroup, error)) (*ErrorGroup, error) {
	for range 8 {
		cur, idx, err := s.readErrorGroup(app, id, nil)
		if err != nil {
			return nil, err
		}
		next, err := fn(cur)
		if err != nil || next == nil {
			return cur, err
		}
		b, _ := json.Marshal(next)
		v := &api.Variable{Path: errGroupPath(app, id), ModifyIndex: idx, Items: api.VariableItems{"group": string(b)}}
		if idx == 0 {
			_, _, err = s.c.Variables().CheckedCreate(v, nil)
		} else {
			_, _, err = s.c.Variables().CheckedUpdate(v, nil)
		}
		if err == nil {
			return next, nil
		}
		if !errors.As(err, new(api.ErrCASConflict)) {
			return nil, err
		}
	}
	return nil, errors.New("error group: too many concurrent writes")
}

// DeleteErrorGroup removes one group.
func (s *Store) DeleteErrorGroup(app, id string) {
	_, _ = s.c.Variables().Delete(errGroupPath(app, id), nil)
}

// DeleteErrorGroups removes an app's groups (the app was removed).
func (s *Store) DeleteErrorGroups(app string) {
	ids, _ := s.ErrorGroupIDs(app)
	for _, id := range ids {
		s.DeleteErrorGroup(app, id)
	}
}

// GetErrorTrackState reads the loop's state (none: an empty one); fresh
// reads from the leader (the loop: another replica wrote it last).
func (s *Store) GetErrorTrackState(fresh bool) (*ErrorTrackState, error) {
	q := Stale
	if fresh {
		q = nil
	}
	v, _, err := s.c.Variables().Peek(errTrackPath, q)
	if err != nil {
		return nil, err
	}
	st := &ErrorTrackState{}
	if v != nil {
		_ = json.Unmarshal([]byte(v.Items["state"]), st)
	}
	return st, nil
}

// PutErrorTrackState writes the loop's state (its lease holder only).
func (s *Store) PutErrorTrackState(st *ErrorTrackState) error {
	b, _ := json.Marshal(st)
	_, _, err := s.c.Variables().Create(&api.Variable{Path: errTrackPath, Items: api.VariableItems{"state": string(b)}}, nil)
	return err
}

func (s *Store) TakeErrorTrackLease(holder string, now, until time.Time) (bool, error) {
	return s.takeLease(errTrackLease, holder, now, until)
}
