package store

import (
	"encoding/json"
	"fmt"
	"sort"
	"time"

	"github.com/hashicorp/nomad/api"
)

const (
	githubPrefix  = "flotila/github/apps/"
	githubReports = "flotila/github/reports/"
)

// GitHubApp is a GitHub App flotila created from a manifest. Until GitHub
// sends the browser back, only Name, Org and State are set (AppID 0).
type GitHubApp struct {
	Name      string    `json:"name"` // flotila's name for it
	Org       string    `json:"org,omitempty"`
	AppID     int64     `json:"app_id,omitempty"`
	Slug      string    `json:"slug,omitempty"`
	HTMLURL   string    `json:"html_url,omitempty"`
	Owner     string    `json:"owner,omitempty"`
	Base      string    `json:"base,omitempty"` // flotila's public URL when it was created (links in statuses)
	Created   time.Time `json:"created,omitzero"`
	CreatedBy string    `json:"created_by,omitempty"`

	// Own items, never in the API.
	State         string `json:"-"` // manifest flow state
	PrivateKey    string `json:"-"`
	WebhookSecret string `json:"-"`
}

func (s *Store) GetGitHubApp(name string) (*GitHubApp, error) {
	v, err := s.peekFresh(githubPrefix + name)
	if err != nil {
		return nil, err
	}
	if v == nil {
		return nil, ErrNotFound
	}
	return decodeGitHubApp(v)
}

func decodeGitHubApp(v *api.Variable) (*GitHubApp, error) {
	var g GitHubApp
	if err := json.Unmarshal([]byte(v.Items["app"]), &g); err != nil {
		return nil, fmt.Errorf("decode github app: %w", err)
	}
	g.State, g.PrivateKey, g.WebhookSecret = v.Items["state"], v.Items["key"], v.Items["webhook_secret"]
	return &g, nil
}

func (s *Store) PutGitHubApp(g *GitHubApp) error {
	b, _ := json.Marshal(g)
	items := api.VariableItems{"app": string(b)}
	for k, val := range map[string]string{"state": g.State, "key": g.PrivateKey, "webhook_secret": g.WebhookSecret} {
		if val != "" {
			items[k] = val
		}
	}
	_, _, err := s.c.Variables().Create(&api.Variable{Path: githubPrefix + g.Name, Items: items}, nil)
	return err
}

func (s *Store) DeleteGitHubApp(name string) error {
	_, err := s.c.Variables().Delete(githubPrefix+name, nil)
	return err
}

// ListGitHubApps returns every app with its secrets (callers strip them).
func (s *Store) ListGitHubApps() ([]*GitHubApp, error) {
	metas, _, err := s.c.Variables().PrefixList(githubPrefix, &api.QueryOptions{AllowStale: true})
	if err != nil {
		return nil, err
	}
	out := []*GitHubApp{}
	for _, m := range metas {
		v, _, err := s.c.Variables().Peek(m.Path, Stale)
		if err != nil || v == nil {
			continue
		}
		if g, err := decodeGitHubApp(v); err == nil {
			out = append(out, g)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// GitHubReported is what was last reported to GitHub for an app's builds
// ("<build id>:<state>"), so replicas do not repeat commit statuses.
func (s *Store) GitHubReported(appID string) (string, uint64) {
	v, _, err := s.c.Variables().Peek(githubReports+appID, nil)
	if err != nil || v == nil {
		return "", 0
	}
	return v.Items["reported"], v.ModifyIndex
}

// SetGitHubReported records it with check-and-set (index 0: create); false
// when another replica got there first.
func (s *Store) SetGitHubReported(appID, val string, index uint64) bool {
	v := &api.Variable{Path: githubReports + appID, Items: api.VariableItems{"reported": val}, ModifyIndex: index}
	var err error
	if index == 0 {
		_, _, err = s.c.Variables().CheckedCreate(v, nil)
	} else {
		_, _, err = s.c.Variables().CheckedUpdate(v, nil)
	}
	return err == nil
}

func (s *Store) DeleteGitHubReported(appID string) {
	s.c.Variables().Delete(githubReports+appID, nil)
}
