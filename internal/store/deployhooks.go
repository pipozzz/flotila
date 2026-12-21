package store

// Deploy hooks: secret URLs that deploy an app.
//
//	flotila/deploy-hooks/<sha256 of the token>   a hook (item "hook"; its
//	                                             signing secret in "secret")
//
// Keyed by the token's hash, so a call finds its hook with one read and
// the token itself is never stored.

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"sort"
	"time"

	"github.com/hashicorp/nomad/api"
)

const deployHooksPrefix = "flotila/deploy-hooks/"

// DeployHooksMax is how many hooks an app takes.
const DeployHooksMax = 20

// DeployHook belongs to one app; its token is shown once when created.
type DeployHook struct {
	Hash    string    `json:"-"` // sha256 of the token (the variable's name)
	ID      string    `json:"id"`
	App     string    `json:"app"`
	Name    string    `json:"name"`
	Created time.Time `json:"created"`
	By      string    `json:"by,omitempty"`
	// Tags are globs a deployed tag must match (none: any tag).
	Tags []string `json:"tags,omitempty"`
	// Secret, when set, is required on every call: GitHub's
	// X-Hub-Signature-256 or an Authorization header. Never returned;
	// Signed says there is one.
	Secret string `json:"-"`
	Signed bool   `json:"signed,omitempty"`
	// The last call: when, what it did and how it ended (HTTP status and
	// error, if any).
	LastUsed   time.Time `json:"last_used,omitzero"`
	LastAction string    `json:"last_action,omitempty"`
	LastStatus int       `json:"last_status,omitempty"`
	LastError  string    `json:"last_error,omitempty"`
	// LastSource is who called: api (a plain call) or a registry's
	// webhook (dockerhub, github, harbor, quay, generic).
	LastSource string `json:"last_source,omitempty"`
}

// HookHash is the stored form of a hook's token.
func HookHash(token string) string {
	h := sha256.Sum256([]byte(token))
	return hex.EncodeToString(h[:])
}

// DeployHooks lists the hooks of an app ("" = all), oldest first.
func (s *Store) DeployHooks(appID string) ([]*DeployHook, error) {
	metas, _, err := s.c.Variables().PrefixList(deployHooksPrefix, &api.QueryOptions{AllowStale: true})
	if err != nil {
		return nil, err
	}
	out := []*DeployHook{}
	for _, m := range metas {
		h, err := s.deployHook(m.Path[len(deployHooksPrefix):], Stale)
		if err != nil || h == nil || (appID != "" && h.App != appID) {
			continue
		}
		out = append(out, h)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Created.Before(out[j].Created) })
	return out, nil
}

func (s *Store) deployHook(hash string, q *api.QueryOptions) (*DeployHook, error) {
	v, _, err := s.c.Variables().Peek(deployHooksPrefix+hash, q)
	if err != nil || v == nil {
		return nil, err
	}
	var h DeployHook
	if err := json.Unmarshal([]byte(v.Items["hook"]), &h); err != nil {
		return nil, err
	}
	h.Hash, h.Secret = hash, v.Items["secret"]
	h.Signed = h.Secret != ""
	return &h, nil
}

// DeployHookByToken finds the hook of a token (nil: none).
func (s *Store) DeployHookByToken(token string) (*DeployHook, error) {
	return s.deployHook(HookHash(token), nil)
}

// DeployHookByHash reads a hook from the leader (nil: none).
func (s *Store) DeployHookByHash(hash string) (*DeployHook, error) {
	return s.deployHook(hash, nil)
}

func (s *Store) PutDeployHook(h *DeployHook) error {
	h.Signed = h.Secret != ""
	b, _ := json.Marshal(h)
	items := api.VariableItems{"hook": string(b)}
	if h.Secret != "" {
		items["secret"] = h.Secret
	}
	_, _, err := s.c.Variables().Create(&api.Variable{Path: deployHooksPrefix + h.Hash, Items: items}, nil)
	return err
}

func (s *Store) DeleteDeployHook(h *DeployHook) error {
	_, err := s.c.Variables().Delete(deployHooksPrefix+h.Hash, nil)
	return err
}

// DeleteDeployHooks removes the hooks of an app (it is deleted).
func (s *Store) DeleteDeployHooks(appID string) {
	hs, err := s.DeployHooks(appID)
	if err != nil {
		return
	}
	for _, h := range hs {
		s.DeleteDeployHook(h)
	}
}
