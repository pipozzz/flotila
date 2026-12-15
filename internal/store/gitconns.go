package store

import (
	"encoding/json"
	"fmt"
	"sort"
	"time"

	"github.com/hashicorp/nomad/api"
)

const gitConnPrefix = "flotila/git/connections/"

// GitConn is a connection to a GitLab or Gitea/Forgejo instance with an
// access token (internal/gitforge).
type GitConn struct {
	Name      string    `json:"name"`
	Kind      string    `json:"kind"` // gitlab | gitea
	URL       string    `json:"url"`  // the instance's web address
	Login     string    `json:"login"`
	Base      string    `json:"base,omitempty"` // flotila's public URL (webhooks, links)
	Created   time.Time `json:"created,omitzero"`
	CreatedBy string    `json:"created_by,omitempty"`

	// Own items, never in the API.
	Token         string `json:"-"`
	WebhookSecret string `json:"-"`
}

func (s *Store) GetGitConn(name string) (*GitConn, error) {
	v, err := s.peekFresh(gitConnPrefix + name)
	if err != nil {
		return nil, err
	}
	if v == nil {
		return nil, ErrNotFound
	}
	return decodeGitConn(v)
}

func decodeGitConn(v *api.Variable) (*GitConn, error) {
	var g GitConn
	if err := json.Unmarshal([]byte(v.Items["conn"]), &g); err != nil {
		return nil, fmt.Errorf("decode git connection: %w", err)
	}
	g.Token, g.WebhookSecret = v.Items["token"], v.Items["webhook_secret"]
	return &g, nil
}

func (s *Store) PutGitConn(g *GitConn) error {
	b, _ := json.Marshal(g)
	items := api.VariableItems{"conn": string(b), "token": g.Token, "webhook_secret": g.WebhookSecret}
	_, _, err := s.c.Variables().Create(&api.Variable{Path: gitConnPrefix + g.Name, Items: items}, nil)
	return err
}

func (s *Store) DeleteGitConn(name string) error {
	_, err := s.c.Variables().Delete(gitConnPrefix+name, nil)
	return err
}

// ListGitConns returns every connection with its secrets (callers strip
// them: they are json:"-").
func (s *Store) ListGitConns() ([]*GitConn, error) {
	metas, _, err := s.c.Variables().PrefixList(gitConnPrefix, &api.QueryOptions{AllowStale: true})
	if err != nil {
		return nil, err
	}
	out := []*GitConn{}
	for _, m := range metas {
		v, _, err := s.c.Variables().Peek(m.Path, Stale)
		if err != nil || v == nil {
			continue
		}
		if g, err := decodeGitConn(v); err == nil {
			out = append(out, g)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// PutGitCredentials stores the user and token a build job clones with
// (git connections; GIT_USER defaults to x-access-token in the script).
func (s *Store) PutGitCredentials(ns, jobID, user, token string) error {
	_, _, err := s.c.Variables().Create(&api.Variable{
		Namespace: ns,
		Path:      EnvPath(jobID),
		Items:     api.VariableItems{"GIT_TOKEN": token, "GIT_USER": user},
	}, &api.WriteOptions{Namespace: ns})
	return err
}
