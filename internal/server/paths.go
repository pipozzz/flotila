package server

import (
	"fmt"
	"slices"

	"github.com/pipozzz/flotila/internal/app"
)

// checkRoutes is putApp's check of the routes (domain + path) a save adds
// against the other apps: a route once in the cluster; a domain shared
// (at distinct paths) only by apps of one project; a redirect_from domain
// nobody else's. Routes the app already had are kept as they are.
func (s *Server) checkRoutes(a, old *app.App) error {
	if len(a.Routes())+len(a.RedirectDomains()) == 0 {
		return nil
	}
	// (An app without routes has no client_auth either: Validate.)
	var had []string
	var hadRedir []string
	if old != nil {
		for _, r := range old.Routes() {
			had = append(had, r.Key())
		}
		hadRedir = old.RedirectDomains()
	}
	ids, err := s.store.List()
	if err != nil {
		return err
	}
	var others []*app.App
	for _, id := range ids {
		if id == a.ID {
			continue
		}
		if o, err := s.store.Get(id); err == nil { // else deleted meanwhile
			others = append(others, o)
		}
	}
	if err := routeConflict(a, had, hadRedir, others); err != nil {
		return err
	}
	return clientAuthConflict(a, old, others)
}

// routeConflict checks a's new routes and redirect domains (those not in
// had and hadRedir) against the other apps.
func routeConflict(a *app.App, had, hadRedir []string, others []*app.App) error {
	type owner struct{ app, project string }
	routes := map[string]owner{}    // route key → app
	domains := map[string][]owner{} // domain → apps with a route on it
	redirects := map[string]owner{} // redirect_from domain → app
	for _, o := range others {
		for _, r := range o.Routes() {
			routes[r.Key()] = owner{o.ID, o.Project}
			domains[r.Domain] = append(domains[r.Domain], owner{o.ID, o.Project})
		}
		for _, d := range o.RedirectDomains() {
			redirects[d] = owner{o.ID, o.Project}
		}
	}
	for _, r := range a.Routes() {
		if slices.Contains(had, r.Key()) {
			continue
		}
		if o, ok := routes[r.Key()]; ok {
			if r.Path == "" {
				return fmt.Errorf("%s is used by %s (several apps share a domain only at distinct paths)", r, o.app)
			}
			return fmt.Errorf("%s is used by %s", r, o.app)
		}
		for _, o := range domains[r.Domain] {
			if o.project != a.Project {
				return fmt.Errorf("%s is used by %s of project %s: apps share a domain only within one project", r.Domain, o.app, o.project)
			}
		}
		if o, ok := redirects[r.Domain]; ok {
			return fmt.Errorf("%s redirects to another domain (redirect_from of %s)", r.Domain, o.app)
		}
	}
	for _, d := range a.RedirectDomains() {
		if slices.Contains(hadRedir, d) {
			continue
		}
		if os := domains[d]; len(os) > 0 {
			return fmt.Errorf("redirect_from: %s is a domain of %s", d, os[0].app)
		}
		if o, ok := redirects[d]; ok {
			return fmt.Errorf("redirect_from: %s already redirects for %s", d, o.app)
		}
	}
	return nil
}
