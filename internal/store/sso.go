package store

import (
	"encoding/json"
	"sort"
	"strings"

	"github.com/hashicorp/nomad/api"
)

const ssoPrefix = "flotila/sso/"

// SSOProvider is a single sign-on provider: any OpenID Connect issuer
// (Google, Microsoft, GitLab, Keycloak, Authentik, …), GitHub (OAuth) or a
// SAML 2.0 identity provider (Okta, Entra ID, ADFS, …).
// ClientSecret is write-only in the API.
type SSOProvider struct {
	Name         string `json:"name"`
	Kind         string `json:"kind"`             // oidc | github
	Title        string `json:"title,omitempty"`  // button label, default the name
	Issuer       string `json:"issuer,omitempty"` // oidc: https://accounts.google.com
	ClientID     string `json:"client_id"`
	ClientSecret string `json:"client_secret,omitempty"`
	// Scopes beyond the default (oidc: openid email profile; github: read:user
	// user:email, + read:org with Orgs).
	Scopes []string `json:"scopes,omitempty"`
	// Who may sign in at all (each empty = no limit): email domains (oidc),
	// GitHub organisations, or values of the OIDC "groups" claim.
	Domains []string `json:"domains,omitempty"`
	Orgs    []string `json:"orgs,omitempty"`
	Groups  []string `json:"groups,omitempty"`
	// AutoCreate: a role ("viewer", …) gives people the provider lets in an
	// account on first sign-in. Empty: only users an admin linked can sign in.
	AutoCreate string `json:"auto_create,omitempty"`

	// SAML 2.0: the identity provider's metadata XML (fetched from
	// MetadataURL when that is set) and the attributes with the email,
	// display name and groups (defaults: the NameID for email, then
	// common names; see samlAttr).
	MetadataURL string `json:"metadata_url,omitempty"`
	Metadata    string `json:"metadata,omitempty"`
	EmailAttr   string `json:"email_attribute,omitempty"`
	NameAttr    string `json:"name_attribute,omitempty"`
	GroupsAttr  string `json:"groups_attribute,omitempty"`

	// GroupMappings give people in a group (an OIDC "groups" claim value,
	// a SAML groups attribute value, a GitHub organisation) a team and/or
	// a role in a project, synced at every sign-in.
	GroupMappings []GroupMapping `json:"group_mappings,omitempty"`

	// SCIMHash is the SHA-256 (hex) of the SCIM provisioning token; empty =
	// SCIM off. Never in the API.
	SCIMHash string `json:"scim_hash,omitempty"`
}

// GroupMapping: members of Group join Team and/or get Role in Project.
type GroupMapping struct {
	Group   string `json:"group"`
	Team    string `json:"team,omitempty"`
	Project string `json:"project,omitempty"`
	Role    string `json:"role,omitempty"`
}

func (s *Store) GetSSO(name string) (*SSOProvider, error) {
	v, err := s.peekFresh(ssoPrefix + name)
	if err != nil {
		return nil, err
	}
	if v == nil {
		return nil, ErrNotFound
	}
	var p SSOProvider
	return &p, json.Unmarshal([]byte(v.Items["provider"]), &p)
}

func (s *Store) PutSSO(p *SSOProvider) error {
	b, _ := json.Marshal(p)
	_, _, err := s.c.Variables().Create(&api.Variable{Path: ssoPrefix + p.Name, Items: api.VariableItems{"provider": string(b)}}, nil)
	return err
}

func (s *Store) DeleteSSO(name string) error {
	_, err := s.c.Variables().Delete(ssoPrefix+name, nil)
	return err
}

func (s *Store) ListSSO() ([]*SSOProvider, error) {
	metas, _, err := s.c.Variables().PrefixList(ssoPrefix, &api.QueryOptions{AllowStale: true})
	if err != nil {
		return nil, err
	}
	out := []*SSOProvider{}
	for _, m := range metas {
		if p, err := s.GetSSO(strings.TrimPrefix(m.Path, ssoPrefix)); err == nil {
			out = append(out, p)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}
