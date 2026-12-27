package store

import (
	"encoding/json"
	"log/slog"
	"sort"
	"time"

	"github.com/hashicorp/nomad/api"

	"github.com/pipozzz/flotila/internal/auth"
)

// CI trust rules (server/citrust.go): a project trusts the ID tokens of
// an OIDC issuer (GitHub Actions, GitLab CI, …) whose claims match, and
// exchanges them for short-lived tokens limited to the project.

const ciTrustPrefix = "flotila/ci-trust/"

type CITrust struct {
	Name     string            `json:"name"`
	Project  string            `json:"project"`
	Issuer   string            `json:"issuer"`
	Audience string            `json:"audience"`
	Claims   map[string]string `json:"claims"` // claim → pattern (* any run)
	Role     string            `json:"role"`   // viewer | deployer
	TTL      int               `json:"ttl_minutes"`
	// AllowIPs: CIDRs the exchange and its tokens may be used from
	// (empty: anywhere).
	AllowIPs []string `json:"allow_ips,omitempty"`
	// Scopes: what its tokens are for (read, deploy, env, logs, exec,
	// db, admin; empty: all the role allows).
	Scopes  []string  `json:"scopes,omitempty"`
	Created time.Time `json:"created"`
	By      string    `json:"created_by,omitempty"`
	// LastUsed: the last exchange (best effort, one write per minute at most).
	LastUsed    time.Time `json:"last_used,omitzero"`
	LastSubject string    `json:"last_subject,omitempty"`
}

func (s *Store) GetCITrust(project, name string) (*CITrust, error) {
	v, _, err := s.c.Variables().Peek(ciTrustPrefix+project+"/"+name, Stale)
	if err != nil {
		return nil, err
	}
	if v == nil {
		return nil, ErrNotFound
	}
	var t CITrust
	return &t, json.Unmarshal([]byte(v.Items["trust"]), &t)
}

func (s *Store) PutCITrust(t *CITrust) error {
	b, _ := json.Marshal(t)
	_, _, err := s.c.Variables().Create(&api.Variable{Path: ciTrustPrefix + t.Project + "/" + t.Name, Items: api.VariableItems{"trust": string(b)}}, nil)
	return err
}

func (s *Store) DeleteCITrust(project, name string) error {
	if _, err := s.c.Variables().Delete(ciTrustPrefix+project+"/"+name, nil); err != nil {
		return err
	}
	// The usage record is best effort: the rule is gone already.
	if err := s.DeleteTokenUsage(CIUsageKey(project, name)); err != nil {
		slog.Warn("token usage: not removed", "project", project, "rule", name, "err", err)
	}
	return nil
}

// ListCITrust: a project's rules (all with project ""), by project and name.
func (s *Store) ListCITrust(project string) ([]*CITrust, error) {
	prefix := ciTrustPrefix
	if project != "" {
		prefix += project + "/"
	}
	metas, _, err := s.c.Variables().PrefixList(prefix, &api.QueryOptions{AllowStale: true})
	if err != nil {
		return nil, err
	}
	out := []*CITrust{}
	for _, m := range metas {
		v, _, err := s.c.Variables().Peek(m.Path, Stale)
		if err != nil || v == nil {
			continue
		}
		var t CITrust
		if json.Unmarshal([]byte(v.Items["trust"]), &t) == nil {
			out = append(out, &t)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Project != out[j].Project {
			return out[i].Project < out[j].Project
		}
		return out[i].Name < out[j].Name
	})
	return out, nil
}

// UnmarshalJSON reads a CI trust rule (old scope names, auth.UpgradeScopes).
func (c *CITrust) UnmarshalJSON(b []byte) error {
	type plain CITrust
	if err := json.Unmarshal(b, (*plain)(c)); err != nil {
		return err
	}
	c.Scopes = auth.UpgradeScopes(c.Scopes)
	return nil
}
