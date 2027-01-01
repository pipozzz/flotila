package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/autoscale"
	"github.com/pipozzz/flotila/internal/store"
)

// Cloud accounts: a provider API token (one Hetzner Cloud project or one
// DigitalOcean team) stored once. Autoscaling groups name the account they
// make servers in, and the group form lists what the account offers
// (Hetzner: locations, server types, images, networks, firewalls, SSH
// keys; DigitalOcean: regions, sizes, images, VPCs, SSH keys, tags)
// through it. The token is write-only: never in an answer, an event or a
// log line.

// cloudProviders are the providers an account can be of, with their names
// for messages.
var cloudProviders = map[string]string{"hetzner": "Hetzner Cloud", "digitalocean": "DigitalOcean"}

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

// cloudErr turns a failed call with a stored or given token into an
// answer: the token refused is the caller's problem (422), anything else
// the provider's (502).
func cloudErr(w http.ResponseWriter, provider string, err error) {
	var ae *autoscale.APIError
	if errors.As(err, &ae) && (ae.Status == 401 || ae.Status == 403) {
		httpErr(w, 422, fmt.Errorf("token: %s did not accept it (%s)", cloudProviders[provider], ae.Message))
		return
	}
	httpErr(w, 502, err)
}

// checkCloudToken makes one cheap read with the token.
func checkCloudToken(ctx context.Context, provider, token string) error {
	if provider == "digitalocean" {
		return (&autoscale.DigitalOcean{Token: token}).Check(ctx)
	}
	return (&autoscale.Hetzner{Token: token}).Check(ctx)
}

// cloudOptionsOf reads what the account offers for new servers.
func cloudOptionsOf(ctx context.Context, c *store.CloudAccount) (any, error) {
	if c.Provider == "digitalocean" {
		return (&autoscale.DigitalOcean{Token: c.Token}).Options(ctx)
	}
	return (&autoscale.Hetzner{Token: c.Token}).Options(ctx)
}

// putCloud: PUT /api/clouds/{name} {provider, token}. An empty token keeps
// the stored one; a new one must be accepted by the provider.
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
	old, err := s.store.GetCloud(name)
	if b.Provider == "" {
		b.Provider = "hetzner"
		if err == nil { // replacing a token: the stored provider
			b.Provider = old.Provider
		}
	}
	if cloudProviders[b.Provider] == "" {
		httpErr(w, 422, errors.New("provider: hetzner or digitalocean"))
		return
	}
	if len(b.Token) > 256 || strings.ContainsFunc(b.Token, func(r rune) bool { return r <= ' ' || r == 0x7f }) {
		httpErr(w, 422, errors.New("token: at most 256 characters, no spaces or control characters"))
		return
	}
	switch {
	case err == nil:
		if b.Provider != old.Provider {
			httpErr(w, 422, errors.New("provider: cannot change; make a new account"))
			return
		}
		old.Updated = time.Now().UTC()
	case errors.Is(err, store.ErrNotFound):
		if b.Token == "" {
			msg := "token: a Hetzner Cloud API token (read & write)"
			if b.Provider == "digitalocean" {
				msg = "token: a DigitalOcean personal access token (read & write, or the droplet, VPC, SSH key, tag, region, size and image scopes)"
			}
			httpErr(w, 422, errors.New(msg))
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
		if err := checkCloudToken(ctx, b.Provider, b.Token); err != nil {
			cloudErr(w, b.Provider, err)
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
	ms, err := s.store.ListMachines()
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	for _, m := range ms {
		if m.Cloud == c.Name {
			httpErr(w, 409, fmt.Errorf("node %s runs on a server of this account: remove the node first", m.Name))
			return
		}
	}
	if err := s.store.DeleteCloud(c.Name); err != nil {
		httpErr(w, 500, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// cloudOptions: GET /api/clouds/{name}/options lists what the project
// (Hetzner) or team (DigitalOcean) offers for new servers.
func (s *Server) cloudOptions(w http.ResponseWriter, r *http.Request) {
	c := s.loadCloud(w, r)
	if c == nil {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	o, err := cloudOptionsOf(ctx, c)
	if err != nil {
		cloudErr(w, c.Provider, err)
		return
	}
	writeJSON(w, o)
}

// errCloud stands in for a group's cloud that cannot be used (its account
// is gone): every call fails with why, so the group's status says it.
type errCloud struct{ err error }

func (e errCloud) List(context.Context, string) ([]autoscale.Server, error) { return nil, e.err }
func (e errCloud) Create(context.Context, string, string, string) (*autoscale.Server, error) {
	return nil, e.err
}
func (e errCloud) Delete(context.Context, string, string) error { return e.err }

// hetznerCloud and doCloud are a group's provider with its template.
type hetznerCloud struct {
	c *autoscale.Hetzner
	t autoscale.Template
}

func (h hetznerCloud) List(ctx context.Context, group string) ([]autoscale.Server, error) {
	return h.c.List(ctx, group)
}
func (h hetznerCloud) Create(ctx context.Context, group, name, userData string) (*autoscale.Server, error) {
	return h.c.Create(ctx, group, name, userData, h.t)
}
func (h hetznerCloud) Delete(ctx context.Context, _, id string) error { return h.c.Delete(ctx, id) }

type doCloud struct {
	c *autoscale.DigitalOcean
	t autoscale.DOTemplate
}

func (d doCloud) List(ctx context.Context, group string) ([]autoscale.Server, error) {
	return d.c.List(ctx, group)
}
func (d doCloud) Create(ctx context.Context, group, name, userData string) (*autoscale.Server, error) {
	return d.c.Create(ctx, group, name, userData, d.t)
}
func (d doCloud) Delete(ctx context.Context, group, id string) error {
	return d.c.Delete(ctx, group, id)
}

func (s *Server) cloudFor(g *store.ScalingGroup) cloud {
	c, err := s.store.GetCloud(g.Cloud)
	if errors.Is(err, store.ErrNotFound) {
		return errCloud{fmt.Errorf("cloud account %q does not exist", g.Cloud)}
	} else if err != nil {
		return errCloud{err}
	}
	if c.Provider != g.Provider() {
		return errCloud{fmt.Errorf("cloud account %q is a %s account, the group's servers are set for %s", g.Cloud, cloudProviders[c.Provider], cloudProviders[g.Provider()])}
	}
	if g.DigitalOcean != nil {
		return doCloud{&autoscale.DigitalOcean{Token: c.Token}, *g.DigitalOcean}
	}
	return hetznerCloud{&autoscale.Hetzner{Token: c.Token}, g.Hetzner}
}
