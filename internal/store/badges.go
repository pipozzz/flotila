package store

// Status badges: public SVG images of an app's deploy state or version,
// an uptime check's uptime or a status page's overall state.
//
//	flotila/badges/<sha256 of the token>   a badge (item "badge")
//
// Keyed by the token's hash like deploy hooks: a badge request finds its
// record with one read and the token itself is never stored.

import (
	"encoding/json"
	"sort"
	"time"

	"github.com/hashicorp/nomad/api"
)

const badgesPrefix = "flotila/badges/"

// BadgesMax is how many badges a project takes.
const BadgesMax = 50

// Badge kinds.
const (
	BadgeApp   = "app"   // Target: an app ID; Metric: status | version
	BadgeCheck = "check" // Target: a check ID; Metric: 24h | 7d | 30d | 90d
	BadgePage  = "page"  // Target: a status page name; Metric: status
)

// Badge is one public image; its token (in the URL) is shown once.
type Badge struct {
	Hash    string    `json:"-"` // sha256 of the token (the variable's name)
	ID      string    `json:"id"`
	Project string    `json:"project"`
	Kind    string    `json:"kind"`
	Target  string    `json:"target"`
	Metric  string    `json:"metric"`
	Label   string    `json:"label"` // the only text besides the value
	Created time.Time `json:"created"`
	By      string    `json:"by,omitempty"`
}

// Badges lists the badges of a project ("" = all), oldest first.
func (s *Store) Badges(project string) ([]*Badge, error) {
	metas, _, err := s.c.Variables().PrefixList(badgesPrefix, &api.QueryOptions{AllowStale: true})
	if err != nil {
		return nil, err
	}
	out := []*Badge{}
	for _, m := range metas {
		b, err := s.badge(m.Path[len(badgesPrefix):], Stale)
		if err != nil || b == nil || (project != "" && b.Project != project) {
			continue
		}
		out = append(out, b)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Created.Before(out[j].Created) })
	return out, nil
}

func (s *Store) badge(hash string, q *api.QueryOptions) (*Badge, error) {
	v, _, err := s.c.Variables().Peek(badgesPrefix+hash, q)
	if err != nil || v == nil {
		return nil, err
	}
	var b Badge
	if err := json.Unmarshal([]byte(v.Items["badge"]), &b); err != nil {
		return nil, err
	}
	b.Hash = hash
	return &b, nil
}

// BadgeByToken finds the badge of a token (nil: none). Stale reads are
// fine: a badge is a picture, and a revoked one is gone from every
// server within moments.
func (s *Store) BadgeByToken(token string) (*Badge, error) {
	return s.badge(HookHash(token), Stale)
}

func (s *Store) PutBadge(b *Badge) error {
	j, _ := json.Marshal(b)
	_, _, err := s.c.Variables().Create(&api.Variable{Path: badgesPrefix + b.Hash, Items: api.VariableItems{"badge": string(j)}}, nil)
	return err
}

func (s *Store) DeleteBadge(b *Badge) error {
	_, err := s.c.Variables().Delete(badgesPrefix+b.Hash, nil)
	return err
}

// DeleteBadgesOf removes the badges of a project's kind and target (kind
// "": all of the project's, it is deleted) and returns their hashes.
// Best effort.
func (s *Store) DeleteBadgesOf(project, kind, target string) []string {
	bs, err := s.Badges(project)
	if err != nil {
		return nil
	}
	var out []string
	for _, b := range bs {
		if kind == "" || (b.Kind == kind && b.Target == target) {
			if s.DeleteBadge(b) == nil {
				out = append(out, b.Hash)
			}
		}
	}
	return out
}
