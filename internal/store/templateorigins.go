package store

// Template origins (server/templateupdates.go): which template, version
// and params an app was deployed from, so a newer version of the template
// can be offered as an update.
//
//	flotila/template-origins/<app id>   item "origin": TemplateOrigin
//	flotila/template-updates-lease      the update check's lease

import (
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/hashicorp/nomad/api"
)

const (
	templateOriginPrefix = "flotila/template-origins/"
	templateUpdatesLease = "flotila/template-updates-lease"
)

// TemplateOrigin is where an app came from. Params holds only the
// non-secret values given at the deploy that differ from the param's
// default (a default that changes in a newer version is followed);
// secret params are never recorded, an update keeps the app's values.
type TemplateOrigin struct {
	App      string `json:"app"`      // the app's ID
	Ref      string `json:"ref"`      // to find the template again: "name" or "registry:name"
	Template string `json:"template"` // its name
	Source   string `json:"source,omitempty"`
	Version  string `json:"version,omitempty"` // the version the app is at
	Instance string `json:"instance"`          // the instance name the template was expanded for
	// Key: the app's name among the template's expanded apps.
	Key     string            `json:"key"`
	Params  map[string]string `json:"params,omitempty"`
	Secrets []string          `json:"secrets,omitempty"` // names of the secret params
	// SpecHash: of the template's expanded app (secret params as
	// placeholders), for templates without versions.
	SpecHash string `json:"spec_hash"`
	// Hashes: each setting of the app as the template made it (path →
	// hash of its value), to tell what the user changed since.
	Hashes  map[string]string `json:"hashes,omitempty"`
	At      time.Time         `json:"at"`
	By      string            `json:"by,omitempty"`
	Updated time.Time         `json:"updated,omitzero"` // the last update applied
	// Available: the newer version (or "changed" for a template without
	// versions) the check last found; Found when; Notified the one a
	// template_update_available went out for.
	Available string    `json:"available,omitempty"`
	Found     time.Time `json:"found,omitzero"`
	Notified  string    `json:"notified,omitempty"`
	// Pending: an update waiting for an approval or running as a rollout;
	// the check makes it the baseline once the app has its changes.
	Pending *TemplatePending `json:"pending,omitempty"`
	Index   uint64           `json:"-"`
}

// TemplatePending is an update applied later (an approval, a rollout).
type TemplatePending struct {
	Version  string            `json:"version,omitempty"`
	SpecHash string            `json:"spec_hash"`
	Hashes   map[string]string `json:"hashes,omitempty"`
	Paths    []string          `json:"paths"` // the changes chosen
	At       time.Time         `json:"at"`
}

// GetTemplateOrigin reads an app's origin from the leader (ErrNotFound:
// none).
func (s *Store) GetTemplateOrigin(id string) (*TemplateOrigin, error) {
	return s.getTemplateOrigin(id, nil)
}

// GetTemplateOriginStale reads it from any server (views).
func (s *Store) GetTemplateOriginStale(id string) (*TemplateOrigin, error) {
	return s.getTemplateOrigin(id, Stale)
}

func (s *Store) getTemplateOrigin(id string, q *api.QueryOptions) (*TemplateOrigin, error) {
	v, _, err := s.c.Variables().Peek(templateOriginPrefix+id, q)
	if err != nil {
		return nil, err
	}
	if v == nil {
		return nil, ErrNotFound
	}
	var o TemplateOrigin
	if err := json.Unmarshal([]byte(v.Items["origin"]), &o); err != nil {
		return nil, err
	}
	o.App, o.Index = id, v.ModifyIndex
	return &o, nil
}

// PutTemplateOrigin writes o if unchanged since read (Index; 0 = any).
func (s *Store) PutTemplateOrigin(o *TemplateOrigin) error {
	b, err := json.Marshal(o)
	if err != nil {
		return err
	}
	v := &api.Variable{Path: templateOriginPrefix + o.App, Items: api.VariableItems{"origin": string(b)}}
	if o.Index == 0 {
		_, _, err = s.c.Variables().Create(v, nil)
		return err
	}
	v.ModifyIndex = o.Index
	_, _, err = s.c.Variables().CheckedUpdate(v, nil)
	if errors.As(err, new(api.ErrCASConflict)) {
		return ErrChanged
	}
	return err
}

// ListTemplateOrigins lists the IDs of the apps with an origin.
func (s *Store) ListTemplateOrigins() ([]string, error) {
	metas, _, err := s.c.Variables().PrefixList(templateOriginPrefix, &api.QueryOptions{AllowStale: true})
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(metas))
	for _, m := range metas {
		if id := strings.TrimPrefix(m.Path, templateOriginPrefix); id != "" && !strings.Contains(id, "/") {
			ids = append(ids, id)
		}
	}
	return ids, nil
}

// DeleteTemplateOrigin removes an app's origin (with the app).
func (s *Store) DeleteTemplateOrigin(id string) error {
	_, err := s.c.Variables().Delete(templateOriginPrefix+id, nil)
	return err
}

// TakeTemplateUpdatesLease takes the update check's lease.
func (s *Store) TakeTemplateUpdatesLease(holder string, now, until time.Time) (bool, error) {
	return s.takeLease(templateUpdatesLease, holder, now, until)
}
