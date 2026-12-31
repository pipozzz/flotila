package store

import (
	"bytes"
	"compress/gzip"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/hashicorp/nomad/api"

	"github.com/pipozzz/flotila/internal/templates"
)

const (
	templateRegistryPrefix = "flotila/template-registries/"
	templateCachePrefix    = "flotila/template-cache/"
	// What each registry says about its templates' projects, one variable
	// per registry (gzip: hundreds of projects fit).
	templateUpstreamPrefix = "flotila/template-upstream/"
)

// TemplateRegistry is an external source of templates (index.json at a
// URL) with the state of its last refresh. Its templates are cached in
// flotila/template-cache/<registry>/<template>, so listing and deploying
// never wait on the network.
type TemplateRegistry struct {
	Name      string `json:"name"`
	URL       string `json:"url"`
	Ref       string `json:"ref,omitempty"`        // github.com repositories: branch, tag or commit
	PublicKey string `json:"public_key,omitempty"` // base64 ed25519: index.json.sig must verify
	// RefreshHours: how often the background loop refreshes it (0: only
	// on demand).
	RefreshHours int `json:"refresh_hours"`

	// Set by refreshes.
	Revision    string            `json:"revision,omitempty"` // sha256 of the cached index
	Signed      bool              `json:"signed,omitempty"`
	RefreshedAt time.Time         `json:"refreshed_at,omitzero"` // last successful refresh
	CheckedAt   time.Time         `json:"checked_at,omitzero"`   // last attempt
	Error       string            `json:"error,omitempty"`       // of the last attempt
	Templates   int               `json:"templates"`
	Problems    map[string]string `json:"problems,omitempty"` // template → why it was not (re)cached
}

// CachedTemplate is one registry template as last fetched.
type CachedTemplate struct {
	Name    string
	Version string
	SHA256  string
	Source  []byte
}

func (s *Store) GetTemplateRegistry(name string) (*TemplateRegistry, error) {
	v, err := s.peekFresh(templateRegistryPrefix + name)
	if err != nil {
		return nil, err
	}
	if v == nil {
		return nil, ErrNotFound
	}
	var r TemplateRegistry
	if err := json.Unmarshal([]byte(v.Items["spec"]), &r); err != nil {
		return nil, fmt.Errorf("decode template registry %s: %w", name, err)
	}
	return &r, nil
}

func (s *Store) PutTemplateRegistry(r *TemplateRegistry) error {
	b, err := json.Marshal(r)
	if err != nil {
		return err
	}
	_, _, err = s.c.Variables().Create(&api.Variable{Path: templateRegistryPrefix + r.Name, Items: api.VariableItems{"spec": string(b)}}, nil)
	return err
}

// DeleteTemplateRegistry removes a registry and its cached templates.
func (s *Store) DeleteTemplateRegistry(name string) error {
	cached, err := s.cachedPaths(name)
	if err != nil {
		return err
	}
	for _, p := range cached {
		if _, err := s.c.Variables().Delete(p, nil); err != nil {
			return err
		}
	}
	if err := s.PutTemplateUpstream(name, nil); err != nil {
		return err
	}
	_, err = s.c.Variables().Delete(templateRegistryPrefix+name, nil)
	return err
}

// ListTemplateRegistries returns the registries by name.
func (s *Store) ListTemplateRegistries() ([]*TemplateRegistry, error) {
	metas, _, err := s.c.Variables().PrefixList(templateRegistryPrefix, nil)
	if err != nil {
		return nil, err
	}
	out := []*TemplateRegistry{}
	for _, m := range metas {
		r, err := s.GetTemplateRegistry(strings.TrimPrefix(m.Path, templateRegistryPrefix))
		if err == ErrNotFound {
			continue
		} else if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

func (s *Store) cachedPaths(registry string) ([]string, error) {
	metas, _, err := s.c.Variables().PrefixList(templateCachePrefix+registry+"/", nil)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, m := range metas {
		out = append(out, m.Path)
	}
	return out, nil
}

// CachedTemplates returns a registry's cached templates by name.
func (s *Store) CachedTemplates(registry string) ([]*CachedTemplate, error) {
	paths, err := s.cachedPaths(registry)
	if err != nil {
		return nil, err
	}
	var out []*CachedTemplate
	for _, p := range paths {
		c, err := s.CachedTemplate(registry, strings.TrimPrefix(p, templateCachePrefix+registry+"/"))
		if err == ErrNotFound {
			continue
		} else if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

func (s *Store) CachedTemplate(registry, name string) (*CachedTemplate, error) {
	v, err := s.peekFresh(templateCachePrefix + registry + "/" + name)
	if err != nil {
		return nil, err
	}
	if v == nil {
		return nil, ErrNotFound
	}
	return &CachedTemplate{Name: name, Version: v.Items["version"], SHA256: v.Items["sha256"], Source: []byte(v.Items["yaml"])}, nil
}

func (s *Store) PutCachedTemplate(registry string, c *CachedTemplate) error {
	_, _, err := s.c.Variables().Create(&api.Variable{Path: templateCachePrefix + registry + "/" + c.Name,
		Items: api.VariableItems{"yaml": string(c.Source), "version": c.Version, "sha256": c.SHA256}}, nil)
	return err
}

func (s *Store) DeleteCachedTemplate(registry, name string) error {
	_, err := s.c.Variables().Delete(templateCachePrefix+registry+"/"+name, nil)
	return err
}

// storedUpstream keeps HasLogo, which the API does not show.
type storedUpstream struct {
	templates.Upstream
	HasLogo bool `json:"has_logo,omitempty"`
}

// TemplateUpstream returns what a registry last said about its templates'
// projects, by template name.
func (s *Store) TemplateUpstream(registry string) (map[string]*templates.Upstream, error) {
	v, err := s.peekFresh(templateUpstreamPrefix + registry)
	if err != nil || v == nil {
		return nil, err
	}
	raw, err := base64.StdEncoding.DecodeString(v.Items["gz"])
	if err != nil {
		return nil, fmt.Errorf("decode template projects of %s: %w", registry, err)
	}
	zr, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		return nil, fmt.Errorf("decode template projects of %s: %w", registry, err)
	}
	var in map[string]storedUpstream
	if err := json.NewDecoder(zr).Decode(&in); err != nil {
		return nil, fmt.Errorf("decode template projects of %s: %w", registry, err)
	}
	out := map[string]*templates.Upstream{}
	for n, u := range in {
		u.Upstream.HasLogo = u.HasLogo
		out[n] = &u.Upstream
	}
	return out, nil
}

// PutTemplateUpstream replaces it, writing only a change; empty removes it.
func (s *Store) PutTemplateUpstream(registry string, m map[string]*templates.Upstream) error {
	path := templateUpstreamPrefix + registry
	if len(m) == 0 {
		_, err := s.c.Variables().Delete(path, nil)
		return err
	}
	in := map[string]storedUpstream{}
	for n, u := range m {
		in[n] = storedUpstream{Upstream: *u, HasLogo: u.HasLogo}
	}
	b, err := json.Marshal(in)
	if err != nil {
		return err
	}
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	zw.Write(b)
	if err := zw.Close(); err != nil {
		return err
	}
	gz := base64.StdEncoding.EncodeToString(buf.Bytes())
	if len(gz) > 60<<10 { // a Nomad variable holds 64 KiB
		return errors.New("site/stats.json: too large to keep")
	}
	if v, err := s.peekFresh(path); err != nil {
		return err
	} else if v != nil && v.Items["gz"] == gz {
		return nil
	}
	_, _, err = s.c.Variables().Create(&api.Variable{Path: path, Items: api.VariableItems{"gz": gz}}, nil)
	return err
}

// TakeTemplateRegistryLease: one replica at a time refreshes registries.
func (s *Store) TakeTemplateRegistryLease(owner string, now, until time.Time) (bool, error) {
	return s.takeLease("flotila/template-sync/lease", owner, now, until)
}
