package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"net/url"
	"os"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/netguard"
	"github.com/pipozzz/flotila/internal/rdap"
	"github.com/pipozzz/flotila/internal/store"
)

// Domain registration expiry: certificates renew themselves, the domain
// registration does not, and an expired domain takes every site under it
// down. A loop under a lease looks up the registrable domain (one label
// below its public suffix, rdap.Registrable) of every name flotila serves
// over RDAP: app domains and redirect_from names, status page domains, the
// apps domain and flotila's own domain. Each is looked up once a day (an
// error again after an hour) and kept in flotila/domain-expiry/<domain>:
// registrar, expiry, status codes and name servers. TLDs without an RDAP
// server are recorded as unknown, never as a failure.
//
// Alerts: domain_expiring once at each of the warning days (30, 14, 7 and
// 1 by default, the cluster's setting) the expiry crosses, the earlier
// steps kept firing until the registration is renewed; domain_status
// while the registry shows a hold or redemption status. A domain used by
// several projects alerts each of them; the apps domain and flotila's own
// domain alert the cluster.

const (
	domainExpiryEvery  = 10 * time.Minute
	domainExpiryLease  = 15 * time.Minute
	domainRecheck      = 24 * time.Hour
	domainErrorRecheck = time.Hour
	domainPassBudget   = 30 // lookups per pass
	domainLookupTime   = 20 * time.Second
	domainRefreshMax   = 50
	domainRefreshAgain = 5 * time.Minute // a refresh skips names looked up since
	domainWarnMax      = 6
)

// domainWarnDefault are the default warning days, largest first.
var domainWarnDefault = []int{30, 14, 7, 1}

// domainUse is a registrable domain and who serves names under it.
type domainUse struct {
	Domain   string
	Names    []string        // the host names flotila serves under it
	Projects map[string]bool // projects whose apps or status pages use it
	Cluster  bool            // the apps domain or flotila's own domain
	byProj   map[string][]string
}

// rdapClient is the RDAP client (tests set s.rdap first): public
// addresses only, through netguard.
func (s *Server) rdapClient() *rdap.Client {
	s.rdapOnce.Do(func() {
		if s.rdap == nil {
			s.rdap = &rdap.Client{HTTP: netguard.Public.Client(domainLookupTime)}
		}
	})
	return s.rdap
}

// ownDomain is flotila's own domain: FLOTILA_PUBLIC_URL's host, else the
// flotila job's flotila.domain tag ("" when neither; an error when the
// job could not be read, so a Nomad hiccup does not drop the domain).
func (s *Server) ownDomain() (string, error) {
	if u, err := url.Parse(os.Getenv("FLOTILA_PUBLIC_URL")); err == nil && u.Hostname() != "" {
		return strings.ToLower(u.Hostname()), nil
	}
	job, _, err := s.nomad.Jobs().Info("flotila", &api.QueryOptions{AllowStale: true})
	if err != nil {
		if strings.Contains(err.Error(), "404") || strings.Contains(err.Error(), "not found") {
			return "", nil
		}
		return "", err
	}
	if job == nil {
		return "", nil
	}
	for _, tg := range job.TaskGroups {
		for _, sv := range tg.Services {
			for _, tag := range sv.Tags {
				if d, ok := strings.CutPrefix(tag, "flotila.domain="); ok {
					return strings.ToLower(strings.TrimSpace(d)), nil
				}
			}
		}
	}
	return "", nil
}

// domainUses gathers the registrable domains flotila serves, by domain.
// Archived projects are left out (nothing of theirs runs).
func (s *Server) domainUses() (map[string]*domainUse, error) {
	out := map[string]*domainUse{}
	ad := s.appsDomain()
	add := func(host, project string, cluster bool) {
		host = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
		host = strings.TrimPrefix(host, "*.")
		if host == "" || host == "auto" {
			return
		}
		if ad != "" && !cluster && app.UnderAppsDomain(ad, host) { // the cluster's names
			project, cluster = "", true
		}
		reg := rdap.Registrable(host)
		if reg == "" || len(reg) > 100 {
			return
		}
		u := out[reg]
		if u == nil {
			u = &domainUse{Domain: reg, Projects: map[string]bool{}, byProj: map[string][]string{}}
			out[reg] = u
		}
		if !slices.Contains(u.Names, host) {
			u.Names = append(u.Names, host)
		}
		if cluster {
			u.Cluster = true
		} else if project != "" {
			u.Projects[project] = true
			if !slices.Contains(u.byProj[project], host) {
				u.byProj[project] = append(u.byProj[project], host)
			}
		}
	}
	projects, err := s.store.ListProjects()
	if err != nil {
		return nil, err
	}
	archived := map[string]bool{}
	for _, p := range projects {
		if p.IsArchived() {
			archived[p.Name] = true
		}
	}
	ids, err := s.store.List()
	if err != nil {
		return nil, err
	}
	for _, a := range s.store.GetSpecs(ids) {
		if a == nil || archived[a.Project] {
			continue
		}
		for _, sv := range a.Services {
			for _, d := range sv.Domains {
				add(d, a.Project, false)
			}
			for _, d := range sv.RedirectFrom {
				add(d, a.Project, false)
			}
		}
	}
	pages, err := s.store.ListStatusPages()
	if err != nil {
		return nil, err
	}
	for _, p := range pages {
		if p.Domain != "" && !archived[p.Project] {
			add(p.Domain, p.Project, false)
		}
	}
	if ad != "" {
		add(ad, "", true)
	}
	own, err := s.ownDomain()
	if err != nil {
		return nil, err
	}
	if own != "" {
		add(own, "", true)
	}
	for _, u := range out {
		slices.Sort(u.Names)
	}
	return out, nil
}

// domainWarnDays are the warning days in force, largest first.
func (s *Server) domainWarnDays() []int {
	st, err := s.store.GetDomainExpirySettings()
	if err != nil || len(st.WarnDays) == 0 {
		return domainWarnDefault
	}
	return st.WarnDays
}

// normalizeWarnDays checks warning days: 1-6 values of 1-365, sorted
// largest first, each once (none: the defaults, stored as nil).
func normalizeWarnDays(in []int) ([]int, error) {
	if len(in) == 0 {
		return nil, nil
	}
	var out []int
	for _, d := range in {
		if d < 1 || d > 365 {
			return nil, errors.New("warn_days: each 1 to 365")
		}
		if !slices.Contains(out, d) {
			out = append(out, d)
		}
	}
	if len(out) > domainWarnMax {
		return nil, fmt.Errorf("warn_days: at most %d values", domainWarnMax)
	}
	sort.Sort(sort.Reverse(sort.IntSlice(out)))
	return out, nil
}

// daysLeft is the whole days until t, rounded up (negative: expired).
func daysLeft(t, now time.Time) int {
	return int(math.Ceil(t.Sub(now).Hours() / 24))
}

// domainHolds are the record's hold or redemption statuses.
func domainHolds(r *store.DomainExpiry) []string {
	var out []string
	for _, st := range r.Status {
		if slices.Contains(rdap.HoldStatuses, st) {
			out = append(out, st)
		}
	}
	return out
}

// domainDue: the record should be looked up again.
func domainDue(r *store.DomainExpiry, now time.Time) bool {
	if r == nil {
		return true
	}
	if r.State == store.DomainError {
		return now.Sub(r.Checked) >= domainErrorRecheck
	}
	return now.Sub(r.Checked) >= domainRecheck
}

// lookupDomain asks RDAP about u and returns the new record (old: the
// previous one, whose answer an error keeps).
func (s *Server) lookupDomain(ctx context.Context, u *domainUse, old *store.DomainExpiry, now time.Time) *store.DomainExpiry {
	ctx, cancel := context.WithTimeout(ctx, domainLookupTime)
	defer cancel()
	c := s.rdapClient()
	d, err := c.Lookup(ctx, u.Domain)
	if errors.Is(err, rdap.ErrNotFound) { // a public suffix with more labels than we know
		tried := map[string]bool{}
		for _, h := range u.Names {
			if l := rdap.Longer(h, u.Domain); l != "" && !tried[l] && len(tried) < 3 {
				tried[l] = true
				if d2, err2 := c.Lookup(ctx, l); err2 == nil {
					d, err = d2, nil
					break
				}
			}
		}
	}
	r := &store.DomainExpiry{Domain: u.Domain, Checked: now}
	switch {
	case err == nil:
		r.State, r.LastOK = store.DomainOK, now
		r.Registrar, r.Registered, r.Expires, r.Status, r.Nameservers, r.Server = d.Registrar, d.Registered, d.Expires, d.Status, d.Nameservers, d.Server
		if d.Name != "" && d.Name != u.Domain {
			r.LookedUp = d.Name
		}
	case errors.Is(err, rdap.ErrNoRDAP):
		r.State = store.DomainUnknown
	default:
		r.State, r.Error = store.DomainError, err.Error()
		if errors.Is(err, rdap.ErrNotFound) {
			r.State = store.DomainNotFound
		}
		if len(r.Error) > 300 {
			r.Error = r.Error[:300]
		}
		// Keep the last answer: a deleted (expired) domain answers 404 and
		// must keep alerting.
		if old != nil {
			r.LastOK, r.Registrar, r.Registered, r.Expires, r.Status, r.Nameservers, r.Server, r.LookedUp =
				old.LastOK, old.Registrar, old.Registered, old.Expires, old.Status, old.Nameservers, old.Server, old.LookedUp
		}
	}
	return r
}

// ---------- loop ----------

// DomainExpiry looks the served domains up under a lease (domainexpiry.go).
func (s *Server) DomainExpiry(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.loopRun("domain-expiry", func() { s.domainExpiryOnce(ctx, time.Now().UTC()) })
		}
	}
}

func (s *Server) domainExpiryOnce(ctx context.Context, now time.Time) {
	if s.writable() != nil {
		return
	}
	if ok, err := s.store.TakeDomainExpiryLease(replicaID, now, now.Add(domainExpiryLease)); err != nil || !ok {
		return
	}
	uses, err := s.domainUses()
	if err != nil {
		slog.Warn("domain expiry", "err", err)
		return
	}
	recs, err := s.store.ListDomainExpiry()
	if err != nil {
		slog.Warn("domain expiry", "err", err)
		return
	}
	for d := range recs {
		if uses[d] == nil {
			if err := s.store.DeleteDomainExpiry(d); err != nil {
				slog.Warn("domain expiry", "domain", d, "err", err)
			}
		}
	}
	names := make([]string, 0, len(uses))
	for d := range uses {
		names = append(names, d)
	}
	slices.Sort(names)
	budget := domainPassBudget
	for _, d := range names {
		if ctx.Err() != nil || budget == 0 {
			return
		}
		if !domainDue(recs[d], now) {
			continue
		}
		budget--
		r := s.lookupDomain(ctx, uses[d], recs[d], now)
		if ctx.Err() != nil { // shutting down: not a failed lookup
			return
		}
		if err := s.store.PutDomainExpiry(r); err != nil {
			slog.Warn("domain expiry", "domain", d, "err", err)
		}
	}
}

// ---------- API ----------

// domainExpiryView is a domain in the API.
type domainExpiryView struct {
	Domain      string    `json:"domain"`
	Names       []string  `json:"names"`
	Projects    []string  `json:"projects,omitempty"` // cluster admins only
	Cluster     bool      `json:"cluster,omitempty"`  // the apps domain or flotila's own
	State       string    `json:"state"`              // ok, unknown, not_found, error, pending (never looked up)
	Level       string    `json:"level"`              // ok, warn, critical, unknown
	DaysLeft    *int      `json:"days_left,omitempty"`
	Registrar   string    `json:"registrar,omitempty"`
	Expires     time.Time `json:"expires,omitzero"`
	Status      []string  `json:"status,omitempty"`
	Holds       []string  `json:"holds,omitempty"`
	Nameservers []string  `json:"nameservers,omitempty"`
	LookedUp    string    `json:"looked_up,omitempty"`
	Error       string    `json:"error,omitempty"`
	Checked     time.Time `json:"checked,omitzero"`
}

type domainExpiryList struct {
	WarnDays []int              `json:"warn_days"`
	Domains  []domainExpiryView `json:"domains"`
}

// domainView is u's record as shown (project "": the cluster's view).
func domainView(u *domainUse, r *store.DomainExpiry, project string, warn []int, now time.Time) domainExpiryView {
	v := domainExpiryView{Domain: u.Domain, Names: u.Names, Cluster: u.Cluster, State: "pending", Level: "unknown"}
	if project != "" {
		v.Names, v.Cluster = u.byProj[project], false
	} else {
		for p := range u.Projects {
			v.Projects = append(v.Projects, p)
		}
		slices.Sort(v.Projects)
	}
	if r == nil {
		return v
	}
	v.State, v.Registrar, v.Expires, v.Status, v.Nameservers, v.LookedUp, v.Error, v.Checked =
		r.State, r.Registrar, r.Expires, r.Status, r.Nameservers, r.LookedUp, r.Error, r.Checked
	v.Holds = domainHolds(r)
	v.Level = domainLevel(r, warn, now)
	if !r.Expires.IsZero() {
		n := daysLeft(r.Expires, now)
		v.DaysLeft = &n
	}
	return v
}

// domainLevel: critical when expired, on hold or within the smallest
// warning day; warn within the largest one, or when the registry could
// not be read; unknown without RDAP or an expiry.
func domainLevel(r *store.DomainExpiry, warn []int, now time.Time) string {
	if len(domainHolds(r)) > 0 {
		return "critical"
	}
	if !r.Expires.IsZero() {
		n := daysLeft(r.Expires, now)
		switch {
		case n <= 0 || n <= warn[len(warn)-1]:
			return "critical"
		case n <= warn[0]:
			return "warn"
		}
		if r.State == store.DomainNotFound || (r.State == store.DomainError && now.Sub(r.LastOK) > 2*domainRecheck) {
			return "warn"
		}
		return "ok"
	}
	switch r.State {
	case store.DomainError, store.DomainNotFound:
		return "warn"
	}
	return "unknown"
}

// domainList lists the domains for project ("": all, for cluster admins).
func (s *Server) domainList(project string, now time.Time) (*domainExpiryList, map[string]*domainUse, error) {
	uses, err := s.domainUses()
	if err != nil {
		return nil, nil, err
	}
	recs, err := s.store.ListDomainExpiry()
	if err != nil {
		return nil, nil, err
	}
	warn := s.domainWarnDays()
	out := &domainExpiryList{WarnDays: warn, Domains: []domainExpiryView{}}
	mine := map[string]*domainUse{}
	for d, u := range uses {
		if project != "" && !u.Projects[project] {
			continue
		}
		mine[d] = u
		out.Domains = append(out.Domains, domainView(u, recs[d], project, warn, now))
	}
	slices.SortFunc(out.Domains, func(a, b domainExpiryView) int { return strings.Compare(a.Domain, b.Domain) })
	return out, mine, nil
}

// GET /api/domains/expiry (admin): every served domain.
func (s *Server) getDomainExpiry(w http.ResponseWriter, r *http.Request) {
	l, _, err := s.domainList("", time.Now().UTC())
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	writeJSON(w, l)
}

// GET /api/projects/{project}/domains/expiry (project admin): the
// project's domains.
func (s *Server) getProjectDomainExpiry(w http.ResponseWriter, r *http.Request) {
	project := r.PathValue("project")
	if _, err := s.store.GetProject(project); err != nil {
		httpErr(w, 404, fmt.Errorf("project %s not found", project))
		return
	}
	l, _, err := s.domainList(project, time.Now().UTC())
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	writeJSON(w, l)
}

// POST /api/domains/expiry/refresh and
// POST /api/projects/{project}/domains/expiry/refresh {domain?}: look the
// caller's domains (or one of them) up now; names looked up within
// domainRefreshAgain are not asked again.
func (s *Server) refreshDomainExpiry(w http.ResponseWriter, r *http.Request) {
	project := r.PathValue("project")
	if project != "" {
		if _, err := s.store.GetProject(project); err != nil {
			httpErr(w, 404, fmt.Errorf("project %s not found", project))
			return
		}
	}
	var b struct {
		Domain string `json:"domain"`
	}
	if r.ContentLength != 0 {
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&b); err != nil {
			httpErr(w, 400, err)
			return
		}
	}
	if err := s.writable(); err != nil {
		httpErr(w, 503, err)
		return
	}
	if !s.domainRefreshMu.TryLock() {
		httpErr(w, 409, errors.New("a refresh is running; try again in a moment"))
		return
	}
	defer s.domainRefreshMu.Unlock()
	now := time.Now().UTC()
	_, mine, err := s.domainList(project, now)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	var todo []*domainUse
	if b.Domain != "" {
		reg := rdap.Registrable(b.Domain)
		if reg == "" {
			reg = strings.ToLower(strings.TrimSpace(b.Domain))
		}
		u := mine[reg]
		if u == nil {
			httpErr(w, 404, fmt.Errorf("%s is not a domain served here", b.Domain))
			return
		}
		todo = append(todo, u)
	} else {
		for _, u := range mine {
			todo = append(todo, u)
		}
		slices.SortFunc(todo, func(a, b *domainUse) int { return strings.Compare(a.Domain, b.Domain) })
		if len(todo) > domainRefreshMax {
			todo = todo[:domainRefreshMax]
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), time.Minute)
	defer cancel()
	sem := make(chan struct{}, 4)
	var wg sync.WaitGroup
	for _, u := range todo {
		if ctx.Err() != nil {
			break
		}
		old, _ := s.store.GetDomainExpiry(u.Domain)
		if old != nil && now.Sub(old.Checked) < domainRefreshAgain && old.State != store.DomainError {
			continue
		}
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer func() { <-sem; wg.Done() }()
			rec := s.lookupDomain(ctx, u, old, now)
			if ctx.Err() != nil { // out of time: keep what was there
				return
			}
			if err := s.store.PutDomainExpiry(rec); err != nil {
				slog.Warn("domain expiry", "domain", u.Domain, "err", err)
			}
		}()
	}
	wg.Wait()
	l, _, err := s.domainList(project, time.Now().UTC())
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	writeJSON(w, l)
}

// PUT /api/domains/expiry/settings (admin) {warn_days}
func (s *Server) putDomainExpirySettings(w http.ResponseWriter, r *http.Request) {
	var b struct {
		WarnDays []int `json:"warn_days"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&b); err != nil {
		httpErr(w, 400, err)
		return
	}
	days, err := normalizeWarnDays(b.WarnDays)
	if err != nil {
		httpErr(w, 422, err)
		return
	}
	if err := s.store.PutDomainExpirySettings(&store.DomainExpirySettings{WarnDays: days}); err != nil {
		httpErr(w, 500, err)
		return
	}
	if days == nil {
		days = domainWarnDefault
	}
	writeJSON(w, map[string]any{"warn_days": days})
}

// ---------- alerts ----------

// domainObservations are domain_expiring and domain_status, per owner (a
// project, or "" for the cluster's domains), and the key prefixes of
// earlier warning steps that stay firing.
func (s *Server) domainObservations(now time.Time) (out []observation, keep []string, err error) {
	uses, err := s.cachedDomainUses(now)
	if err != nil {
		return nil, nil, err
	}
	recs, err := s.store.ListDomainExpiry()
	if err != nil {
		return nil, nil, err
	}
	o, k := domainAlertObservations(uses, recs, s.domainWarnDays(), now)
	return o, k, nil
}

// cachedDomainUses is domainUses at most a minute old (the notify loop
// asks every 20 s).
func (s *Server) cachedDomainUses(now time.Time) (map[string]*domainUse, error) {
	s.domainUsesMu.Lock()
	defer s.domainUsesMu.Unlock()
	if s.domainUsesV != nil && now.Sub(s.domainUsesAt) >= 0 && now.Sub(s.domainUsesAt) < time.Minute {
		return s.domainUsesV, nil
	}
	uses, err := s.domainUses()
	if err != nil {
		return nil, err
	}
	s.domainUsesV, s.domainUsesAt = uses, now
	return uses, nil
}

func domainAlertObservations(uses map[string]*domainUse, recs map[string]*store.DomainExpiry, warn []int, now time.Time) (out []observation, keep []string) {
	for d, u := range uses {
		r := recs[d]
		if r == nil {
			continue
		}
		owners := []string{}
		for p := range u.Projects {
			owners = append(owners, p)
		}
		slices.Sort(owners)
		if u.Cluster {
			owners = append(owners, "")
		}
		holds := domainHolds(r)
		for _, owner := range owners {
			who := owner
			if who == "" {
				who = "_"
			}
			if !r.Expires.IsZero() {
				n := daysLeft(r.Expires, now)
				step := 0
				for _, w := range warn { // the smallest warning day not passed
					if n <= w {
						step = w
					}
				}
				if n <= 0 {
					step = 0
				}
				if n <= warn[0] {
					prefix := fmt.Sprintf("%s/%s/%s@", d, who, r.Expires.Format("2006-01-02"))
					keep = append(keep, "domain_expiring/"+prefix)
					detail := fmt.Sprintf("domain %s expires on %s (in %d days)", d, r.Expires.Format("2006-01-02"), n)
					if n <= 0 {
						detail = fmt.Sprintf("domain %s expired on %s", d, r.Expires.Format("2006-01-02"))
					}
					if r.Registrar != "" {
						detail += " at " + r.Registrar
					}
					detail += "; renew it at the registrar (names: " + strings.Join(namesFor(u, owner), ", ") + ")"
					out = append(out, observation{kind: "domain_expiring", target: fmt.Sprintf("%s%d", prefix, step), name: "domain " + d,
						project: owner, value: float64(n), detail: func(float64) string { return detail }})
				}
			}
			if len(holds) > 0 {
				detail := fmt.Sprintf("domain %s has the registry status %s: its sites may not resolve; contact the registrar (names: %s)",
					d, strings.Join(holds, ", "), strings.Join(namesFor(u, owner), ", "))
				out = append(out, observation{kind: "domain_status", target: d + "/" + who + "/" + strings.Join(holds, "+"), name: "domain " + d,
					project: owner, detail: func(float64) string { return detail }})
			}
		}
	}
	return out, keep
}

func namesFor(u *domainUse, owner string) []string {
	if owner != "" {
		return u.byProj[owner]
	}
	var out []string
	for _, n := range u.Names {
		owned := false
		for _, hs := range u.byProj {
			if slices.Contains(hs, n) {
				owned = true
			}
		}
		if !owned {
			out = append(out, n)
		}
	}
	if len(out) == 0 {
		return u.Names
	}
	return out
}

// ---------- health ----------

// checkDomainExpiry: fail for an expired domain, one on hold or within the
// smallest warning day; warn within the largest one or when a registry
// could not be read for two days. TLDs without RDAP never fail.
func (s *Server) checkDomainExpiry() healthCheck {
	const id, cat, title = "domains", "edge", "Domain registrations"
	c := healthCheck{ID: id, Category: cat, Title: title, Status: "ok", Docs: "/guide/domains#registration-expiry"}
	l, _, err := s.domainList("", time.Now().UTC())
	if err != nil {
		return unknownCheck(id, cat, title, err)
	}
	if len(l.Domains) == 0 {
		c.Finding = "no domains served"
		return c
	}
	var crit, warn []string
	unknown, pending := 0, 0
	for _, d := range l.Domains {
		switch d.Level {
		case "critical":
			crit = append(crit, d.Domain)
		case "warn":
			warn = append(warn, d.Domain)
		default:
			if d.State == "pending" {
				pending++
			} else if d.Level == "unknown" {
				unknown++
			}
		}
	}
	switch {
	case len(crit) > 0:
		c.Status, c.Items = "fail", crit
		c.Finding = fmt.Sprintf("%d domain(s) expired, on hold or expiring within %d days", len(crit), l.WarnDays[len(l.WarnDays)-1])
		c.Hint = "renew the registration at the registrar; the Edge page's Domain registrations card has the details"
	case len(warn) > 0:
		c.Status, c.Items = "warn", warn
		c.Finding = fmt.Sprintf("%d domain(s) expiring within %d days or not readable at their registry", len(warn), l.WarnDays[0])
		c.Hint = "renew the registration (or turn on auto-renew) at the registrar"
	default:
		c.Finding = fmt.Sprintf("%d domain(s) registered beyond %d days", len(l.Domains)-unknown-pending, l.WarnDays[0])
	}
	if unknown > 0 {
		c.Finding += fmt.Sprintf("; %d without RDAP at their registry (not checked)", unknown)
	}
	if pending > 0 {
		c.Finding += fmt.Sprintf("; %d not looked up yet", pending)
	}
	return c
}
