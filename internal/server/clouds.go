package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/autoscale"
	"github.com/pipozzz/flotila/internal/store"
)

// Cloud accounts: a provider API token (one Hetzner Cloud project) stored
// once. Autoscaling groups name the account they make servers in, and the
// group form lists what the project offers (locations, server types,
// images, networks, firewalls, SSH keys) through it.

func cloudView(c *store.CloudAccount) *store.CloudAccount {
	v := *c
	v.Token = ""
	return &v
}

func (s *Server) listClouds(w http.ResponseWriter, r *http.Request) {
	cs, err := s.store.ListClouds()
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	for i, c := range cs {
		cs[i] = cloudView(c)
	}
	writeJSON(w, cs)
}

func (s *Server) loadCloud(w http.ResponseWriter, r *http.Request) *store.CloudAccount {
	c, err := s.store.GetCloud(r.PathValue("name"))
	if errors.Is(err, store.ErrNotFound) {
		httpErr(w, 404, err)
		return nil
	} else if err != nil {
		httpErr(w, 500, err)
		return nil
	}
	return c
}

func (s *Server) getCloud(w http.ResponseWriter, r *http.Request) {
	if c := s.loadCloud(w, r); c != nil {
		writeJSON(w, cloudView(c))
	}
}

// hetznerErr turns a failed call with a stored or given token into an
// answer: the token refused is the caller's problem (422), anything else
// Hetzner's (502).
func hetznerErr(w http.ResponseWriter, err error) {
	var ae *autoscale.APIError
	if errors.As(err, &ae) && (ae.Status == 401 || ae.Status == 403) {
		httpErr(w, 422, fmt.Errorf("token: Hetzner Cloud did not accept it (%s)", ae.Message))
		return
	}
	httpErr(w, 502, err)
}

// putCloud: PUT /api/clouds/{name} {provider, token}. An empty token keeps
// the stored one; a new one must be accepted by Hetzner.
func (s *Server) putCloud(w http.ResponseWriter, r *http.Request) {
	var b store.CloudAccount
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&b); err != nil {
		httpErr(w, 400, err)
		return
	}
	name := r.PathValue("name")
	if err := app.ValidSegment("cloud account", name); err != nil {
		httpErr(w, 422, err)
		return
	}
	if b.Provider == "" {
		b.Provider = "hetzner"
	}
	if b.Provider != "hetzner" {
		httpErr(w, 422, errors.New("provider: hetzner"))
		return
	}
	if len(b.Token) > 256 {
		httpErr(w, 422, errors.New("token: too long"))
		return
	}
	old, err := s.store.GetCloud(name)
	switch {
	case err == nil:
		if b.Provider != old.Provider {
			httpErr(w, 422, errors.New("provider: cannot change; make a new account"))
			return
		}
		old.Updated = time.Now().UTC()
	case errors.Is(err, store.ErrNotFound):
		if b.Token == "" {
			httpErr(w, 422, errors.New("token: a Hetzner Cloud API token (read & write)"))
			return
		}
		old = &store.CloudAccount{Name: name, Provider: b.Provider, Created: time.Now().UTC(), CreatedBy: who(r).Name}
	default:
		httpErr(w, 500, err)
		return
	}
	if b.Token != "" {
		ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
		defer cancel()
		if err := (&autoscale.Hetzner{Token: b.Token}).Check(ctx); err != nil {
			hetznerErr(w, err)
			return
		}
		old.Token = b.Token
	}
	old.TokenSet = old.Token != ""
	if err := s.store.PutCloud(old); err != nil {
		httpErr(w, 409, errors.New("the cloud account changed meanwhile; try again"))
		return
	}
	writeJSON(w, cloudView(old))
}

// deleteCloud refuses while an autoscaling group uses the account.
func (s *Server) deleteCloud(w http.ResponseWriter, r *http.Request) {
	c := s.loadCloud(w, r)
	if c == nil {
		return
	}
	gs, err := s.store.ListGroups()
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	for _, g := range gs {
		if g.Cloud == c.Name {
			httpErr(w, 409, fmt.Errorf("autoscaling group %s uses this account", g.Name))
			return
		}
	}
	if e, err := s.store.GetEdgeEntry(); err == nil && e.Cloud == c.Name {
		httpErr(w, 409, errors.New("the edge entry (System page) uses this account"))
		return
	} else if err != nil && !errors.Is(err, store.ErrNotFound) {
		httpErr(w, 500, err)
		return
	}
	if err := s.store.DeleteCloud(c.Name); err != nil {
		httpErr(w, 500, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// cloudOptions: GET /api/clouds/{name}/options lists what the project
// offers for new servers.
func (s *Server) cloudOptions(w http.ResponseWriter, r *http.Request) {
	c := s.loadCloud(w, r)
	if c == nil {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	o, err := (&autoscale.Hetzner{Token: c.Token}).Options(ctx)
	if err != nil {
		hetznerErr(w, err)
		return
	}
	writeJSON(w, o)
}

// errCloud stands in for a group's cloud that cannot be used (its account
// is gone): every call fails with why, so the group's status says it.
type errCloud struct{ err error }

func (e errCloud) List(context.Context, string) ([]autoscale.Server, error) { return nil, e.err }
func (e errCloud) Create(context.Context, string, string, string, autoscale.Template) (*autoscale.Server, error) {
	return nil, e.err
}
func (e errCloud) Delete(context.Context, string) error { return e.err }

func (s *Server) cloudFor(g *store.ScalingGroup) cloud {
	c, err := s.store.GetCloud(g.Cloud)
	if errors.Is(err, store.ErrNotFound) {
		return errCloud{fmt.Errorf("cloud account %q does not exist", g.Cloud)}
	} else if err != nil {
		return errCloud{err}
	}
	return &autoscale.Hetzner{Token: c.Token}
}
