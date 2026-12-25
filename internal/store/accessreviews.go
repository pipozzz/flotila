package store

// Access reviews (server/accessreview.go): per project, who attested that
// the project's access was reviewed, and how often a review is due.
//
//	flotila/access-reviews/<project>   item "reviews": AccessReviews

import (
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/hashicorp/nomad/api"
)

const accessReviewsPrefix = "flotila/access-reviews/"

// MaxAccessReviews is how many attestations a project keeps.
const MaxAccessReviews = 20

// AccessReviews is a project's record: the review interval and the last
// attestations, newest first.
type AccessReviews struct {
	// EveryDays: a review is due this many days after the last one (or
	// after Since when there is none); 0 = no reminders.
	EveryDays int                 `json:"every_days,omitempty"`
	Since     time.Time           `json:"since,omitzero"`
	Reviews   []AccessAttestation `json:"reviews"`
}

// AccessAttestation is one "reviewed" mark.
type AccessAttestation struct {
	By   string    `json:"by"`
	At   time.Time `json:"at"`
	Note string    `json:"note,omitempty"`
	// Rows and Flagged: the review's size when it was attested.
	Rows    int `json:"rows"`
	Flagged int `json:"flagged"`
}

// Last is the newest attestation (nil: never reviewed).
func (a *AccessReviews) Last() *AccessAttestation {
	if a == nil || len(a.Reviews) == 0 {
		return nil
	}
	return &a.Reviews[0]
}

// GetAccessReviews reads a project's record (none: an empty one).
func (s *Store) GetAccessReviews(project string) (*AccessReviews, error) {
	r, _, err := s.accessReviews(project, Stale)
	return r, err
}

func (s *Store) accessReviews(project string, q *api.QueryOptions) (*AccessReviews, uint64, error) {
	var opts *api.QueryOptions
	if q != nil {
		c := *q
		opts = &c
	}
	v, _, err := s.c.Variables().Peek(accessReviewsPrefix+project, opts)
	r := &AccessReviews{Reviews: []AccessAttestation{}}
	if err != nil || v == nil {
		return r, 0, err
	}
	if err := json.Unmarshal([]byte(v.Items["reviews"]), r); err != nil {
		return &AccessReviews{Reviews: []AccessAttestation{}}, 0, err
	}
	if r.Reviews == nil {
		r.Reviews = []AccessAttestation{}
	}
	return r, v.ModifyIndex, nil
}

// UpdateAccessReviews changes a project's record check-and-set (retrying
// on a concurrent write), keeping the newest MaxAccessReviews.
func (s *Store) UpdateAccessReviews(project string, fn func(*AccessReviews) error) (*AccessReviews, error) {
	for range 5 {
		r, idx, err := s.accessReviews(project, nil)
		if err != nil {
			return nil, err
		}
		if err := fn(r); err != nil {
			return nil, err
		}
		if len(r.Reviews) > MaxAccessReviews {
			r.Reviews = r.Reviews[:MaxAccessReviews]
		}
		b, _ := json.Marshal(r)
		err = s.checkedPut(&api.Variable{Path: accessReviewsPrefix + project, ModifyIndex: idx, Items: api.VariableItems{"reviews": string(b)}})
		if err == nil || !errors.As(err, new(api.ErrCASConflict)) {
			return r, err
		}
	}
	return nil, errors.New("access reviews: too many concurrent writes")
}

// ListAccessReviews reads every project's record.
func (s *Store) ListAccessReviews() (map[string]*AccessReviews, error) {
	metas, _, err := s.c.Variables().PrefixList(accessReviewsPrefix, &api.QueryOptions{AllowStale: true})
	if err != nil {
		return nil, err
	}
	out := map[string]*AccessReviews{}
	for _, m := range metas {
		project := strings.TrimPrefix(m.Path, accessReviewsPrefix)
		if r, err := s.GetAccessReviews(project); err == nil {
			out[project] = r
		}
	}
	return out, nil
}

// DeleteAccessReviews removes a project's record.
func (s *Store) DeleteAccessReviews(project string) {
	_, _ = s.c.Variables().Delete(accessReviewsPrefix+project, nil)
}
