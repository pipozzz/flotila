package server

import (
	"errors"
	"maps"
	"net/http"
	"slices"
	"strings"

	"github.com/pipozzz/flotila/internal/app"
)

// What an env value, a service's env or a config file in one environment
// may reference (#648): the reference picker's list and the forms' check of
// references typed by hand. Names and keys only, never a value.

type refService struct {
	Name    string `json:"name"`
	Port    int    `json:"port"`
	Default bool   `json:"default,omitempty"` // the one ${{app.HOSTPORT}} means
}

type refApp struct {
	Name     string       `json:"name"`
	EnvKeys  []string     `json:"env_keys"` // its own and its groups'
	Keys     []string     `json:"keys"`     // built-in: URL, DOMAIN when it has a domain
	Services []refService `json:"services"` // with a port: ${{app.svc.HOSTPORT}}; extra ports as svc--name
}

type refDB struct {
	Name string   `json:"name"`
	Kind string   `json:"kind"`
	Keys []string `json:"keys"` // URL, the parts and the kind's variable
}

type refStore struct {
	Name string `json:"name"`
	Kind string `json:"kind"`
}

type referencesView struct {
	Project      string     `json:"project"`
	Environment  string     `json:"environment"`
	Apps         []refApp   `json:"apps"`
	Databases    []refDB    `json:"databases"`
	SecretStores []refStore `json:"secret_stores"`
	AddressKeys  []string   `json:"address_keys"`
}

// getReferences: GET /api/projects/{project}/references?environment=.
func (s *Server) getReferences(w http.ResponseWriter, r *http.Request) {
	project, env, ok := s.envGroupTarget(w, r)
	if !ok {
		return
	}
	if env == "" {
		httpErr(w, 422, errors.New("environment is required: references resolve inside one environment"))
		return
	}
	v, err := s.references(project, env)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	writeJSON(w, v)
}

func (s *Server) references(project, env string) (*referencesView, error) {
	v := &referencesView{Project: project, Environment: env, Apps: []refApp{}, Databases: []refDB{},
		SecretStores: []refStore{}, AddressKeys: slices.Sorted(maps.Keys(app.AddrRefKeys))}
	prefix := app.MakeID(project, env, "")
	groups, err := s.store.ListEnvGroups(project)
	if err != nil {
		return nil, err
	}
	// A group of the environment wins over a project-wide one (envResolver.group).
	groupKeys := map[string][]string{}
	for _, g := range groups {
		if g.Environment == "" || g.Environment == env {
			if _, have := groupKeys[g.Name]; !have || g.Environment == env {
				groupKeys[g.Name] = slices.Collect(maps.Keys(g.Env))
			}
		}
	}
	ids, err := s.store.List()
	if err != nil {
		return nil, err
	}
	for _, id := range ids {
		if !strings.HasPrefix(id, prefix) {
			continue
		}
		a, err := s.store.Get(id)
		if err != nil {
			continue
		}
		keys := map[string]bool{}
		for _, g := range a.EnvGroups {
			for _, k := range groupKeys[g] {
				keys[k] = true
			}
		}
		for k := range a.Env {
			keys[k] = true
		}
		ra := refApp{Name: a.Name, EnvKeys: append([]string{}, slices.Sorted(maps.Keys(keys))...), Keys: []string{}, Services: []refService{}}
		if _, ok := a.RefValue("URL"); ok {
			ra.Keys = append(ra.Keys, app.AppRefKeys...)
		}
		first := true
		for _, sv := range a.Services {
			if sv.Port > 0 {
				ra.Services = append(ra.Services, refService{Name: sv.Name, Port: sv.Port, Default: first})
				first = false
				for _, ep := range sv.ExtraPorts {
					ra.Services = append(ra.Services, refService{Name: sv.Name + app.Sep + ep.Name, Port: ep.Port})
				}
			}
		}
		v.Apps = append(v.Apps, ra)
	}
	dbIDs, err := s.store.ListDBs()
	if err != nil {
		return nil, err
	}
	var mine []string
	for _, id := range dbIDs {
		if strings.HasPrefix(id, prefix) {
			mine = append(mine, id)
		}
	}
	for _, d := range s.store.GetDBs(mine) {
		if d == nil {
			continue
		}
		v.Databases = append(v.Databases, refDB{Name: d.Name, Kind: d.Kind, Keys: app.DBRefKeys(d.Kind)})
	}
	stores, err := s.store.ListSecretStores(project)
	if err != nil {
		return nil, err
	}
	for _, st := range stores {
		v.SecretStores = append(v.SecretStores, refStore{Name: st.Name, Kind: st.Kind})
	}
	slices.SortFunc(v.Apps, func(a, b refApp) int { return strings.Compare(a.Name, b.Name) })
	slices.SortFunc(v.Databases, func(a, b refDB) int { return strings.Compare(a.Name, b.Name) })
	slices.SortFunc(v.SecretStores, func(a, b refStore) int { return strings.Compare(a.Name, b.Name) })
	return v, nil
}
