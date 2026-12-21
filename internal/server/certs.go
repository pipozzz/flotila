package server

// Own TLS certificates per domain: a project's admin uploads a PEM chain
// and key for names the project may use (domain verification's rules);
// the edge serves them with Caddy's `tls <file> <file>` instead of ACME.
// They live in the edge's caddy group variable (store/certs.go), rendered
// into the task's secrets dir by a fixed set of templates
// (deploy/jobs/edge.nomad.hcl); the key never leaves it through the API.
// They do not renew: the cert_expiring alert, the certificates health
// check and the Edge page's list say when one runs out.

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/store"
)

// GET /api/certificates (admin): every project's.
func (s *Server) listAllCertificates(w http.ResponseWriter, r *http.Request) {
	cs, err := s.store.Certificates("")
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	writeJSON(w, s.certViews(cs))
}

// GET /api/projects/{project}/certificates (the project's admin).
func (s *Server) listCertificates(w http.ResponseWriter, r *http.Request) {
	cs, err := s.store.Certificates(r.PathValue("project"))
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	writeJSON(w, s.certViews(cs))
}

// uploadedCertView is a certificate with what it serves now.
type uploadedCertView struct {
	*app.Certificate
	DaysLeft int      `json:"days_left"`
	Status   string   `json:"status"`             // ok | expiring | expired
	Serves   []string `json:"serves"`             // sites the edge serves it for now
	Shadowed []string `json:"shadowed,omitempty"` // its names another certificate serves (one that expires later)
}

func (s *Server) certViews(cs []*app.Certificate) []uploadedCertView {
	all, _ := s.store.Certificates("")
	sites := app.CertSites(all)
	served := s.servedDomains()
	now := time.Now()
	out := []uploadedCertView{}
	for _, c := range cs {
		v := uploadedCertView{Certificate: c, DaysLeft: c.DaysLeft(now), Status: uploadedCertStatus(c, now), Serves: []string{}}
		for _, d := range c.Domains {
			if o := sites[d]; o != nil && o.ID != c.ID {
				v.Shadowed = append(v.Shadowed, d)
			}
		}
		for d := range served {
			if o := app.CertFor(sites, d); o != nil && o.ID == c.ID {
				v.Serves = append(v.Serves, d)
			}
		}
		slices.Sort(v.Serves)
		out = append(out, v)
	}
	return out
}

func uploadedCertStatus(c *app.Certificate, now time.Time) string {
	switch {
	case now.After(c.NotAfter):
		return "expired"
	case c.DaysLeft(now) < certExpiringDays:
		return "expiring"
	}
	return "ok"
}

// servedDomains maps the names the edge serves (apps' domains and
// redirects, status pages' domains, previews' wildcards) to the projects
// serving them.
func (s *Server) servedDomains() map[string][]string {
	out := map[string][]string{}
	add := func(d, p string) {
		if !slices.Contains(out[d], p) {
			out[d] = append(out[d], p)
		}
	}
	if ids, err := s.store.List(); err == nil {
		for _, id := range ids {
			if a, err := s.store.Get(id); err == nil {
				for _, d := range a.AppDomains() {
					add(d, a.Project)
				}
			}
		}
	}
	if pages, err := s.store.ListStatusPages(); err == nil {
		for _, p := range pages {
			if p.Domain != "" {
				add(p.Domain, p.Project)
			}
		}
	}
	if ps, err := s.store.ListProjects(); err == nil {
		for _, p := range ps {
			if p.Previews != nil && p.Previews.Domain != "" {
				add("*."+p.Previews.Domain, p.Name)
			}
		}
	}
	return out
}

// POST /api/projects/{project}/certificates {certificate, key, domains}:
// checked, then stored for the edge. domains defaults to the
// certificate's own names.
func (s *Server) createCertificate(w http.ResponseWriter, r *http.Request) {
	project := r.PathValue("project")
	var body struct {
		Certificate string   `json:"certificate"`
		Key         string   `json:"key"`
		Domains     []string `json:"domains"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2*app.CertMaxBytes)).Decode(&body); err != nil {
		httpErr(w, 400, err)
		return
	}
	if _, err := s.store.GetProject(project); errors.Is(err, store.ErrNotFound) {
		httpErr(w, 404, fmt.Errorf("project %s: %w", project, err))
		return
	} else if err != nil {
		httpErr(w, 500, err)
		return
	}
	now := time.Now()
	c, bundle, err := app.ParseCertificate(body.Certificate, body.Key, body.Domains, nil, now)
	if err != nil {
		httpErr(w, 422, err)
		return
	}
	if err := s.certDomainsAllowed(project, c.Domains); err != nil {
		httpErr(w, 422, err)
		return
	}
	c.ID, c.Project, c.Created, c.By = randomHex(6), project, now.UTC(), who(r).Name
	conflict := false
	err = s.store.UpdateCertificates(func(cs []*app.Certificate, size int) ([]*app.Certificate, map[int][]byte, error) {
		used := map[int]bool{}
		for _, o := range cs {
			used[o.Slot] = true
			if o.Project != project {
				for _, d := range c.Domains {
					if slices.Contains(o.Domains, d) {
						conflict = true
						return nil, nil, fmt.Errorf("%s has a certificate of project %s", d, o.Project)
					}
				}
			}
		}
		if size+len(bundle) > app.CertsMaxBytes {
			return nil, nil, fmt.Errorf("no room: the cluster's certificates take %d KiB of %d KiB (one Nomad variable); remove one first",
				size>>10, app.CertsMaxBytes>>10)
		}
		c.Slot = -1
		for i := range store.EdgeCertSlots {
			if !used[i] {
				c.Slot = i
				break
			}
		}
		if c.Slot < 0 {
			return nil, nil, fmt.Errorf("no room: the edge takes %d uploaded certificates; remove one first", store.EdgeCertSlots)
		}
		return append(cs, c), map[int][]byte{c.Slot: bundle}, nil
	})
	if err != nil {
		code := 500
		if conflict {
			code = 409
		} else if strings.HasPrefix(err.Error(), "no room") {
			code = 422
		}
		httpErr(w, code, err)
		return
	}
	s.certMu.Lock()
	s.certs = nil // the Edge page's list checks again
	s.certMu.Unlock()
	addAuditNote(r, fmt.Sprintf("certificate %s for %s, %s", c.ID, strings.Join(c.Domains, " "), c.Fingerprint[:16]))
	writeJSON(w, s.certViews([]*app.Certificate{c})[0])
}

// certDomainsAllowed: the project may use every name (with domain
// verification on, a claim of its own covers it, or it serves it
// already), and none covers a site of another project.
func (s *Server) certDomainsAllowed(project string, domains []string) error {
	served := s.servedDomains()
	var mine []string
	for d, ps := range served {
		if slices.Contains(ps, project) {
			mine = append(mine, d)
		}
	}
	set, err := s.store.GetDomainSettings()
	if err != nil {
		return err
	}
	if set.Require {
		claims, err := s.store.AllDomainClaims()
		if err != nil {
			return err
		}
		if bad := app.UnverifiedDomains(set, claims, project, domains, mine); len(bad) > 0 {
			return fmt.Errorf("domains not verified for project %s: %s (add each on the project's Domains card first)", project, strings.Join(bad, ", "))
		}
	}
	for _, d := range domains {
		var others []string
		for site, ps := range served {
			if site == d || (strings.HasPrefix(d, "*.") && !strings.HasPrefix(site, "*.") && app.SANCovers([]string{d}, site)) {
				for _, p := range ps {
					if p != project {
						others = append(others, site+" ("+cmp.Or(p, "no project")+")")
					}
				}
			}
		}
		if len(others) > 0 {
			slices.Sort(others)
			return fmt.Errorf("%s: other projects serve %s", d, strings.Join(slices.Compact(others), ", "))
		}
	}
	return nil
}

// DELETE /api/projects/{project}/certificates/{id}: its sites go back to
// ACME (or another certificate of theirs).
func (s *Server) deleteCertificate(w http.ResponseWriter, r *http.Request) {
	project, id := r.PathValue("project"), r.PathValue("id")
	var gone *app.Certificate
	err := s.store.UpdateCertificates(func(cs []*app.Certificate, _ int) ([]*app.Certificate, map[int][]byte, error) {
		i := slices.IndexFunc(cs, func(c *app.Certificate) bool { return c.ID == id && c.Project == project })
		if i < 0 {
			return nil, nil, store.ErrNotFound
		}
		gone = cs[i]
		return slices.Delete(cs, i, i+1), nil, nil
	})
	if errors.Is(err, store.ErrNotFound) {
		httpErr(w, 404, fmt.Errorf("certificate %s: %w", id, err))
		return
	} else if err != nil {
		httpErr(w, 500, err)
		return
	}
	s.certMu.Lock()
	s.certs = nil
	s.certMu.Unlock()
	addAuditNote(r, fmt.Sprintf("certificate %s for %s", gone.ID, strings.Join(gone.Domains, " ")))
	w.WriteHeader(http.StatusNoContent)
}

// deleteProjectCertificates removes a deleted project's certificates.
func (s *Server) deleteProjectCertificates(project string) error {
	return s.store.UpdateCertificates(func(cs []*app.Certificate, _ int) ([]*app.Certificate, map[int][]byte, error) {
		return slices.DeleteFunc(cs, func(c *app.Certificate) bool { return c.Project == project }), nil, nil
	})
}

// certObservations: uploaded certificates within certExpiringDays of
// their end, or past it (cert_expiring; ACME renews its own).
func (s *Server) certObservations(now time.Time) ([]observation, error) {
	cs, err := s.store.Certificates("")
	if err != nil {
		return nil, err
	}
	var out []observation
	for _, c := range cs {
		days := c.DaysLeft(now)
		if days >= certExpiringDays {
			continue
		}
		d := fmt.Sprintf("the uploaded certificate for %s (project %s) expires on %s, in %d days; upload a renewed one",
			strings.Join(c.Domains, ", "), c.Project, c.NotAfter.Format(time.DateOnly), days)
		if now.After(c.NotAfter) {
			d = fmt.Sprintf("the uploaded certificate for %s (project %s) expired on %s; browsers refuse it: upload a renewed one or remove it (ACME takes over)",
				strings.Join(c.Domains, ", "), c.Project, c.NotAfter.Format(time.DateOnly))
		}
		out = append(out, observation{kind: "cert_expiring", target: c.Project + "/" + c.ID, name: "certificate " + strings.Join(c.Domains, " "),
			project: c.Project, value: float64(days), detail: func(float64) string { return d }})
	}
	return out, nil
}
