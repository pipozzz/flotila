package server

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/pipozzz/flotila/internal/app"
)

// Custom domains with ownership verification (app.DomainSettings,
// app.DomainClaim). With the cluster's settings on, putApp and putProject
// refuse domains the project has not proven with a TXT record
// _flotila-challenge.<domain>, so the edge never serves (or asks a
// certificate for) a name its project does not control. The domains in
// use when it is turned on become grandfathered claims.

// maxClaims bounds one project's claims (one variable).
const maxClaims = 200

// txtLookup resolves TXT records (s.lookupTXT, tests replace it).
func (s *Server) txtLookup(ctx context.Context, name string) ([]string, error) {
	if s.lookupTXT != nil {
		return s.lookupTXT(ctx, name)
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	return net.DefaultResolver.LookupTXT(ctx, name)
}

// GET /api/domain-settings (any user: forms say what a save needs).
func (s *Server) getDomainSettings(w http.ResponseWriter, r *http.Request) {
	d, err := s.store.GetDomainSettings()
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	writeJSON(w, d)
}

// PUT /api/domain-settings (admin): {require, free_suffixes}. Turning
// require on records every domain in use as a grandfathered claim of its
// project first.
func (s *Server) putDomainSettings(w http.ResponseWriter, r *http.Request) {
	var body app.DomainSettings
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&body); err != nil {
		httpErr(w, 400, err)
		return
	}
	body.Normalize()
	if err := body.Validate(); err != nil {
		httpErr(w, 422, err)
		return
	}
	old, err := s.store.GetDomainSettings()
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	body.Since, body.By = old.Since, old.By
	if body.Require && !old.Require {
		n, err := s.grandfatherDomains(&body)
		if err != nil {
			httpErr(w, 500, fmt.Errorf("grandfathering the domains in use: %w", err))
			return
		}
		body.Since, body.By = time.Now().UTC(), who(r).Name
		slog.Info("domain verification on", "grandfathered", n)
	} else if !body.Require {
		body.Since, body.By = time.Time{}, ""
	}
	if err := s.store.PutDomainSettings(&body); err != nil {
		httpErr(w, 500, err)
		return
	}
	writeJSON(w, body)
}

// grandfatherDomains adds a verified, grandfathered claim for every
// domain an app serves (and *.<previews.domain> of every project) that
// no claim of its project covers yet. Idempotent.
func (s *Server) grandfatherDomains(set *app.DomainSettings) (int, error) {
	inUse := map[string][]string{}
	ids, err := s.store.List()
	if err != nil {
		return 0, err
	}
	for _, id := range ids {
		a, err := s.store.Get(id)
		if err != nil || a.Project == "" {
			continue
		}
		inUse[a.Project] = append(inUse[a.Project], a.AppDomains()...)
	}
	ps, err := s.store.ListProjects()
	if err != nil {
		return 0, err
	}
	for _, p := range ps {
		if p.Previews != nil && p.Previews.Domain != "" {
			inUse[p.Name] = append(inUse[p.Name], "*."+p.Previews.Domain)
		}
	}
	n := 0
	now := time.Now().UTC()
	for project, ds := range inUse {
		err := s.store.UpdateDomainClaims(project, func(cs []app.DomainClaim) ([]app.DomainClaim, error) {
			mine := map[string][]app.DomainClaim{project: cs}
			for _, d := range ds {
				if set.Free(d) || slices.Contains(app.DomainOwners(mine, d), project) {
					continue
				}
				cs = slices.DeleteFunc(cs, func(c app.DomainClaim) bool { return c.Domain == d }) // a pending one
				cs = append(cs, app.DomainClaim{Domain: d, Status: app.ClaimVerified, Grandfathered: true, Created: now, Verified: now})
				mine[project] = cs
				n++
			}
			return cs, nil
		})
		if err != nil {
			return n, err
		}
	}
	return n, nil
}

// checkDomains is putApp's check: the domains a save adds must be free
// or owned by the app's project.
func (s *Server) checkDomains(a, old *app.App) error {
	var had []string
	if old != nil {
		had = old.AppDomains()
	}
	return s.checkDomainNames(a.Project, a.AppDomains(), had)
}

func (s *Server) checkDomainNames(project string, want, had []string) error {
	if len(want) == 0 {
		return nil
	}
	// Names under the apps domain: one label, no claim (appsdomain.go).
	want, err := checkAppsDomainNames(s.appsDomain(), want, had)
	if err != nil {
		return err
	}
	if len(want) == 0 {
		return nil
	}
	set, err := s.store.GetDomainSettings()
	if err != nil {
		return err
	}
	if !set.Require {
		return nil
	}
	// Only new names need the claims.
	if app.UnverifiedDomains(set, nil, "", want, had) == nil {
		return nil
	}
	claims, err := s.store.AllDomainClaims()
	if err != nil {
		return err
	}
	bad := app.UnverifiedDomains(set, claims, project, want, had)
	if len(bad) == 0 {
		return nil
	}
	if project == "" {
		return fmt.Errorf("domains need a verified claim, and an app outside a project cannot have one: %s", strings.Join(bad, ", "))
	}
	return fmt.Errorf("domains not verified for project %s: %s (add each on the project's Domains card and create the TXT record %s<domain>)",
		project, strings.Join(bad, ", "), app.ChallengePrefix)
}

// domainClaimView is a claim as the API shows it.
type domainClaimView struct {
	app.DomainClaim
	Record *txtRecord `json:"record,omitempty"` // pending: what to create
	UsedBy []string   `json:"used_by"`          // apps of the project whose names it covers
	Shared []string   `json:"shared_with,omitempty"`
}

type txtRecord struct {
	Type  string `json:"type"`
	Name  string `json:"name"`
	Value string `json:"value"`
}

// GET /api/projects/{project}/domains
func (s *Server) listDomainClaims(w http.ResponseWriter, r *http.Request) {
	project := r.PathValue("project")
	set, err := s.store.GetDomainSettings()
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	all, err := s.store.AllDomainClaims()
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	use, err := s.projectDomains(project)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	out := []domainClaimView{}
	for _, c := range all[project] {
		v := domainClaimView{DomainClaim: c, UsedBy: []string{}}
		if c.Status != app.ClaimVerified {
			v.Record = &txtRecord{Type: "TXT", Name: app.ChallengeName(c.Domain), Value: c.ChallengeValue()}
		}
		for id, ds := range use {
			for _, d := range ds {
				if c.Covers(d) && !slices.Contains(v.UsedBy, id) {
					v.UsedBy = append(v.UsedBy, id)
				}
			}
		}
		slices.Sort(v.UsedBy)
		if c.Status == app.ClaimVerified {
			for _, o := range app.DomainOwners(all, c.Domain) {
				if o != project {
					v.Shared = append(v.Shared, o)
				}
			}
		}
		out = append(out, v)
	}
	slices.SortFunc(out, func(a, b domainClaimView) int { return strings.Compare(a.Domain, b.Domain) })
	// Names in use that no claim covers (kept from before, or free).
	var uncovered []string
	for _, ds := range use {
		for _, d := range ds {
			if !set.Free(d) && !slices.Contains(app.DomainOwners(all, d), project) && !slices.Contains(uncovered, d) {
				uncovered = append(uncovered, d)
			}
		}
	}
	slices.Sort(uncovered)
	writeJSON(w, map[string]any{"settings": set, "claims": out, "unverified_in_use": uncovered})
}

// projectDomains maps the project's apps (and "previews") to their names.
func (s *Server) projectDomains(project string) (map[string][]string, error) {
	out := map[string][]string{}
	ids, err := s.store.List()
	if err != nil {
		return nil, err
	}
	for _, id := range ids {
		if a, err := s.store.Get(id); err == nil && a.Project == project {
			if ds := a.AppDomains(); len(ds) > 0 {
				out[a.ID] = ds
			}
		}
	}
	if p, err := s.store.GetProject(project); err == nil && p.Previews != nil && p.Previews.Domain != "" {
		out["previews"] = []string{"*." + p.Previews.Domain}
	}
	return out, nil
}

// POST /api/projects/{project}/domains {domain}: a pending claim with the
// TXT record to create.
func (s *Server) addDomainClaim(w http.ResponseWriter, r *http.Request) {
	project := r.PathValue("project")
	var body struct {
		Domain string `json:"domain"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&body); err != nil {
		httpErr(w, 400, err)
		return
	}
	d := app.NormalizeClaimDomain(body.Domain)
	if !app.ValidClaimDomain(d) {
		httpErr(w, 422, fmt.Errorf("invalid domain %q (a name like example.com or *.example.com)", body.Domain))
		return
	}
	if _, err := s.store.GetProject(project); err != nil {
		httpErr(w, 404, fmt.Errorf("project %s: %w", project, err))
		return
	}
	if ad := s.appsDomain(); app.UnderAppsDomain(ad, d) {
		httpErr(w, 409, fmt.Errorf("%s is under the cluster's apps domain %s: its names need no claim and belong to the first app that uses them", d, ad))
		return
	}
	all, err := s.store.AllDomainClaims()
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	if err := claimedElsewhere(all, project, d); err != nil {
		httpErr(w, 409, err)
		return
	}
	tok := make([]byte, 16)
	rand.Read(tok)
	c := app.DomainClaim{Domain: d, Token: hex.EncodeToString(tok), Status: app.ClaimPending, Created: time.Now().UTC(), CreatedBy: who(r).Name}
	err = s.store.UpdateDomainClaims(project, func(cs []app.DomainClaim) ([]app.DomainClaim, error) {
		for _, x := range cs {
			if x.Domain == d {
				return nil, errDomainExists
			}
		}
		if len(cs) >= maxClaims {
			return nil, fmt.Errorf("a project has at most %d domains", maxClaims)
		}
		return append(cs, c), nil
	})
	if errors.Is(err, errDomainExists) {
		httpErr(w, 409, fmt.Errorf("%s is already on this project's list", d))
		return
	} else if err != nil {
		httpErr(w, 422, err)
		return
	}
	w.WriteHeader(http.StatusCreated)
	writeJSON(w, domainClaimView{DomainClaim: c, UsedBy: []string{},
		Record: &txtRecord{Type: "TXT", Name: app.ChallengeName(d), Value: c.ChallengeValue()}})
}

var errDomainExists = errors.New("exists")

// claimedElsewhere: another project verified exactly d (grandfathered
// duplicates aside, a name has one owner).
func claimedElsewhere(all map[string][]app.DomainClaim, project, d string) error {
	for p, cs := range all {
		if p == project {
			continue
		}
		for _, c := range cs {
			if c.Domain == d && c.Status == app.ClaimVerified {
				return fmt.Errorf("%s is verified by another project", d)
			}
		}
	}
	return nil
}

// POST /api/projects/{project}/domains/{domain}/verify: looks the TXT
// record up; the claim comes back verified or with what was found.
func (s *Server) verifyDomainClaim(w http.ResponseWriter, r *http.Request) {
	project, d := r.PathValue("project"), app.NormalizeClaimDomain(r.PathValue("domain"))
	cs, err := s.store.DomainClaims(project)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	i := slices.IndexFunc(cs, func(c app.DomainClaim) bool { return c.Domain == d })
	if i < 0 {
		httpErr(w, 404, fmt.Errorf("no claim on %s in this project", d))
		return
	}
	c := cs[i]
	if c.Status == app.ClaimVerified {
		writeJSON(w, domainClaimView{DomainClaim: c, UsedBy: []string{}})
		return
	}
	name, want := app.ChallengeName(d), c.ChallengeValue()
	vals, lerr := s.txtLookup(r.Context(), name)
	ok := slices.ContainsFunc(vals, func(v string) bool { return strings.TrimSpace(v) == want })
	now := time.Now().UTC()
	if ok {
		all, err := s.store.AllDomainClaims()
		if err != nil {
			httpErr(w, 500, err)
			return
		}
		if err := claimedElsewhere(all, project, d); err != nil {
			httpErr(w, 409, err)
			return
		}
	}
	var res app.DomainClaim
	err = s.store.UpdateDomainClaims(project, func(cs []app.DomainClaim) ([]app.DomainClaim, error) {
		i := slices.IndexFunc(cs, func(c app.DomainClaim) bool { return c.Domain == d })
		if i < 0 {
			return nil, errors.New("the claim was removed meanwhile")
		}
		c := &cs[i]
		c.Checked = now
		switch {
		case c.Status == app.ClaimVerified:
		case ok:
			c.Status, c.Verified, c.Error = app.ClaimVerified, now, ""
		case lerr != nil:
			c.Error = fmt.Sprintf("looking up TXT %s: %v", name, lerr)
		case len(vals) == 0:
			c.Error = fmt.Sprintf("no TXT record at %s yet", name)
		default:
			c.Error = fmt.Sprintf("TXT %s has %s, not %s", name, strings.Join(vals, ", "), want)
		}
		if len(c.Error) > 500 {
			c.Error = c.Error[:500]
		}
		res = *c
		return cs, nil
	})
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	v := domainClaimView{DomainClaim: res, UsedBy: []string{}}
	if res.Status != app.ClaimVerified {
		v.Record = &txtRecord{Type: "TXT", Name: name, Value: want}
	}
	writeJSON(w, v)
}

// DELETE /api/projects/{project}/domains/{domain}: refused (409) while
// a name in use needs it.
func (s *Server) deleteDomainClaim(w http.ResponseWriter, r *http.Request) {
	project, d := r.PathValue("project"), app.NormalizeClaimDomain(r.PathValue("domain"))
	set, err := s.store.GetDomainSettings()
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	all, err := s.store.AllDomainClaims()
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	if !slices.ContainsFunc(all[project], func(c app.DomainClaim) bool { return c.Domain == d }) {
		httpErr(w, 404, fmt.Errorf("no claim on %s in this project", d))
		return
	}
	if set.Require {
		use, err := s.projectDomains(project)
		if err != nil {
			httpErr(w, 500, err)
			return
		}
		after := map[string][]app.DomainClaim{}
		for p, cs := range all {
			after[p] = cs
		}
		after[project] = slices.DeleteFunc(slices.Clone(all[project]), func(c app.DomainClaim) bool { return c.Domain == d })
		var used []string
		for id, ds := range use {
			for _, n := range ds {
				if !set.Free(n) && slices.Contains(app.DomainOwners(all, n), project) && !slices.Contains(app.DomainOwners(after, n), project) {
					used = append(used, id+" ("+n+")")
				}
			}
		}
		if len(used) > 0 {
			slices.Sort(used)
			httpErr(w, 409, fmt.Errorf("used by %s: remove those domains first", strings.Join(used, ", ")))
			return
		}
	}
	err = s.store.UpdateDomainClaims(project, func(cs []app.DomainClaim) ([]app.DomainClaim, error) {
		return slices.DeleteFunc(cs, func(c app.DomainClaim) bool { return c.Domain == d }), nil
	})
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
