package server

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/edgedns"
	"github.com/pipozzz/flotila/internal/store"
)

// Managed DNS records for app domains: with a project's opt-in
// (PUT /api/projects/{project}/dns {"manage": true}), the A records of its
// apps' domains point at the edge: the addresses edge DNS keeps on its own
// names (the healthy edge nodes'), through edge DNS's provider and
// credentials (nothing is stored twice).
//
// Safety rules:
//   - a name is managed only when the project proved it with a TXT record
//     (a verified, not grandfathered claim; app.DomainOwners must name this
//     project alone) and no app of another project serves it;
//   - flotila changes and deletes only the records it created, listed in
//     flotila/dns-records/<project>; a name with any other A record is left
//     alone (status conflict, the dns_record_failed alert);
//   - records go when the name is no longer wanted: the domain removed from
//     the app, the app purged, the claim removed, the opt-in turned off. A
//     trashed app keeps them: restoring it must bring the site back, and
//     its names stay reserved while it is in the trash. A name must be
//     unwanted on two passes in a row before its records are deleted (one
//     bad read deletes nothing).
//
// A loop under a lease reconciles every project's names: each at most every
// dnsRecheck (sooner when the edge's addresses change), errors backing off
// per name, a provider's 429 pausing the whole loop.

const (
	managedDNSEvery    = time.Minute
	managedDNSLease    = 3 * time.Minute
	dnsRecheck         = 15 * time.Minute // a name in sync is looked at again
	dnsNoZoneRecheck   = time.Hour
	dnsConflictRecheck = 5 * time.Minute
	dnsMaxBackoff      = 30 * time.Minute
	dnsPassBudget      = 40  // names looked up at the provider per pass
	dnsMaxNames        = 100 // managed names per project (one variable)
	dnsEdgeStale       = 10 * time.Minute
)

// Statuses of a name.
const (
	dnsOK       = "ok"
	dnsPending  = "pending"
	dnsWaiting  = "waiting"
	dnsConflict = "conflict"
	dnsNoZone   = "no_zone"
	dnsError    = "error"
	dnsRemoving = "removing"
)

// dnsReasons: why a name of the project is not managed.
var dnsReasons = map[string]string{
	"not_verified": "not proven by this project: add the domain (or a *. wildcard above it) on the Domains card and verify its TXT record",
	"grandfathered": "its claim was in use before verification was turned on, never proven with a TXT record: " +
		"remove the claim and add it again to prove it",
	"shared":    "an app of another project serves this name too",
	"wildcard":  "wildcard names are not managed (create a *. record at the provider yourself)",
	"edge_name": "an edge DNS name: edge DNS keeps its records",
	"invalid":   "not a host name",
	"limit":     fmt.Sprintf("over the limit of %d managed names per project", dnsMaxNames),
}

// dnsBackoff pauses the loop after a provider's 429 (per replica: another
// replica taking over backs off after its own first 429).
type dnsBackoff struct {
	mu    sync.Mutex
	until time.Time
	n     int
}

func (b *dnsBackoff) wait(now time.Time) (time.Time, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.until, now.Before(b.until)
}

func (b *dnsBackoff) hit(now time.Time) time.Time {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.n++
	b.until = now.Add(min(time.Minute<<min(b.n-1, 5), dnsMaxBackoff))
	return b.until
}

func (b *dnsBackoff) ok() {
	b.mu.Lock()
	b.n = 0
	b.mu.Unlock()
}

// nameBackoff is how long a name waits after failures in a row.
func nameBackoff(failures int) time.Duration {
	if failures < 1 {
		return 0
	}
	return min(time.Minute*time.Duration(math.Pow(2, float64(min(failures-1, 6)))), dnsMaxBackoff)
}

// dnsWant is a name of the project's apps and whether it is managed.
type dnsWant struct {
	Name   string
	Apps   []string
	Reason string // "": managed; else a key of dnsReasons
}

// managedDNSPlan decides which names of project's apps (live and in the
// trash) are managed. others are the names apps of other projects serve,
// edgeNames edge DNS's own names, have the names that already have records
// (they keep their place under the limit: a new name must not push one
// out and get its records deleted).
func managedDNSPlan(project string, apps []*app.App, others map[string]bool, claims map[string][]app.DomainClaim, edgeNames []string, have map[string]bool) map[string]*dnsWant {
	proven := map[string][]app.DomainClaim{}
	for p, cs := range claims {
		proven[p] = slices.DeleteFunc(slices.Clone(cs), func(c app.DomainClaim) bool { return c.Grandfathered })
	}
	out := map[string]*dnsWant{}
	for _, a := range apps {
		for _, d := range a.AppDomains() {
			w := out[d]
			if w == nil {
				w = &dnsWant{Name: d}
				out[d] = w
			}
			if !slices.Contains(w.Apps, a.ID) {
				w.Apps = append(w.Apps, a.ID)
				slices.Sort(w.Apps)
			}
		}
	}
	var managed []string
	for d, w := range out {
		switch {
		case strings.HasPrefix(d, "*."):
			w.Reason = "wildcard"
		case !hostnameRe.MatchString(d) || len(d) > 253:
			w.Reason = "invalid"
		case slices.Contains(edgeNames, d):
			w.Reason = "edge_name"
		case others[d]:
			w.Reason = "shared"
		case !slices.Equal(app.DomainOwners(claims, d), []string{project}):
			w.Reason = "not_verified"
		case !slices.Contains(app.DomainOwners(proven, d), project):
			w.Reason = "grandfathered"
		default:
			managed = append(managed, d)
		}
	}
	slices.SortFunc(managed, func(a, b string) int {
		if have[a] != have[b] {
			if have[a] {
				return -1
			}
			return 1
		}
		return strings.Compare(a, b)
	})
	for _, d := range managed[min(len(managed), dnsMaxNames):] {
		out[d].Reason = "limit"
	}
	return out
}

// edgeTargets are the addresses app domains point at: the edge nodes edge
// DNS has in DNS now. "" reason: usable.
func edgeTargets(d *store.EdgeDNS, now time.Time) (addrs []string, reason string) {
	switch {
	case d == nil:
		return nil, "edge DNS is not set up (Edge page → Edge DNS): its provider and credentials manage the records"
	case !d.Enabled:
		return nil, "edge DNS is turned off (Edge page → Edge DNS)"
	case d.Status.Checked.IsZero() || now.Sub(d.Status.Checked) > dnsEdgeStale:
		return nil, "edge DNS has not checked the edge nodes in the last 10 minutes"
	}
	for _, n := range d.Status.Nodes {
		if n.InDNS && n.PublicIP != "" && !slices.Contains(addrs, n.PublicIP) {
			addrs = append(addrs, n.PublicIP)
		}
	}
	slices.Sort(addrs)
	return addrs, ""
}

// dnsInputs is what a pass reads before it changes anything.
type dnsInputs struct {
	edge     *store.EdgeDNS
	targets  []string
	reason   string // edge DNS not usable
	apps     map[string][]*app.App
	names    map[string]map[string]bool // project -> names its live or trashed apps serve
	claims   map[string][]app.DomainClaim
	projects map[string]bool
	// unsure: projects with a trashed app that could not be read (its
	// names unknown): nothing of theirs is deleted.
	unsure map[string]bool
}

// readDNSInputs reads the edge, the apps (live and in the trash), the
// claims and the projects. Any error stops the pass: a partial read must
// not make names look unwanted.
func (s *Server) readDNSInputs(now time.Time, states []*store.ManagedDNS) (*dnsInputs, error) {
	in := &dnsInputs{apps: map[string][]*app.App{}, names: map[string]map[string]bool{}, projects: map[string]bool{}, unsure: map[string]bool{}}
	d, err := s.store.GetEdgeDNS()
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return nil, err
	}
	if err == nil {
		in.edge = d
	}
	in.targets, in.reason = edgeTargets(in.edge, now)
	add := func(a *app.App) {
		if a.Project == "" {
			return
		}
		in.apps[a.Project] = append(in.apps[a.Project], a)
		if in.names[a.Project] == nil {
			in.names[a.Project] = map[string]bool{}
		}
		for _, n := range a.AppDomains() {
			in.names[a.Project][n] = true
		}
	}
	ids, err := s.store.List()
	if err != nil {
		return nil, err
	}
	for _, id := range ids {
		a, err := s.store.Get(id)
		if errors.Is(err, store.ErrNotFound) {
			continue
		} else if err != nil {
			return nil, err
		}
		add(a)
	}
	ps, err := s.store.ListProjects()
	if err != nil {
		return nil, err
	}
	for _, p := range ps {
		in.projects[p.Name] = true
	}
	for _, st := range states {
		if !in.projects[st.Project] {
			continue
		}
		trash, err := s.store.ListTrash(st.Project)
		if err != nil {
			return nil, err
		}
		for _, e := range trash {
			if e.Kind != "app" {
				continue
			}
			if a, err := e.App(); err == nil {
				add(a)
			} else {
				in.unsure[st.Project] = true
				slog.Warn("managed dns: a trashed app cannot be read; the project's records are not deleted", "project", st.Project, "err", err)
			}
		}
	}
	if in.claims, err = s.store.AllDomainClaims(); err != nil {
		return nil, err
	}
	return in, nil
}

// plan is the project's names (nil: none wanted, the opt-in off or the
// project gone).
func (in *dnsInputs) plan(st *store.ManagedDNS) map[string]*dnsWant {
	if !st.Manage || !in.projects[st.Project] {
		return nil
	}
	others := map[string]bool{}
	for p, ns := range in.names {
		if p != st.Project {
			for n := range ns {
				others[n] = true
			}
		}
	}
	var edgeNames []string
	if in.edge != nil {
		edgeNames = in.edge.Names
	}
	have := map[string]bool{}
	for n, rec := range st.Records {
		if len(rec.Owned) > 0 {
			have[n] = true
		}
	}
	return managedDNSPlan(st.Project, in.apps[st.Project], others, in.claims, edgeNames, have)
}

// ManagedDNS runs on every replica; the lease lets one at a time work.
func (s *Server) ManagedDNS(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.loopRun("managed-dns", func() { s.managedDNSOnce(ctx) })
		}
	}
}

func (s *Server) managedDNSOnce(ctx context.Context) {
	if s.writable() != nil {
		return
	}
	// The lease is per replica: a sync running here holds it too.
	if !s.dnsPassMu.TryLock() {
		return
	}
	defer s.dnsPassMu.Unlock()
	now := time.Now().UTC()
	if ok, err := s.store.TakeManagedDNSLease(replicaID, now, now.Add(managedDNSLease)); err != nil || !ok {
		return
	}
	pctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	if err := s.managedDNSPass(pctx, "", false); err != nil {
		slog.Warn("managed dns", "err", err)
	}
}

// managedDNSPass reconciles every project's names (only: one project);
// force ignores the rechecks' timing and the backoff of names.
func (s *Server) managedDNSPass(ctx context.Context, only string, force bool) error {
	now := time.Now().UTC()
	states, err := s.store.ListManagedDNS()
	if err != nil {
		return err
	}
	if only != "" {
		states = slices.DeleteFunc(states, func(st *store.ManagedDNS) bool { return st.Project != only })
	}
	if len(states) == 0 {
		return nil // nothing managed: no reads at all
	}
	in, err := s.readDNSInputs(now, states)
	if err != nil {
		return fmt.Errorf("reading apps and claims: %w", err)
	}
	var p edgedns.Provider
	if in.edge != nil {
		if p, err = edgedns.New(cmp.Or(in.edge.Provider, "cloudflare"), edgedns.Credentials{KeyID: in.edge.KeyID, Token: in.edge.Token, Note: edgedns.AppNote}); err != nil {
			in.reason = err.Error()
		}
	}
	r := &dnsRun{ctx: ctx, s: s, p: p, in: in, now: now, force: force, budget: dnsPassBudget}
	if in.edge != nil {
		r.provider = cmp.Or(in.edge.Provider, "cloudflare")
	}
	if until, waiting := s.dnsBackoff.wait(now); waiting {
		r.limited = until
	}
	// Removals first: a name moving between projects is freed before the
	// other project's pass looks at it.
	plans := map[string]map[string]*dnsWant{}
	for _, st := range states {
		plans[st.Project] = in.plan(st)
	}
	results := map[string]map[string]*store.ManagedRecord{}
	for _, st := range states {
		results[st.Project] = r.removals(st, plans[st.Project])
	}
	for _, st := range states {
		r.manage(st, plans[st.Project], results[st.Project])
	}
	if r.limited.IsZero() {
		s.dnsBackoff.ok()
	}
	for _, st := range states {
		recs := results[st.Project]
		perr := in.reason
		if plans[st.Project] == nil {
			perr = ""
		}
		gone := !in.projects[st.Project]
		err := s.store.UpdateManagedDNS(st.Project, func(m *store.ManagedDNS) error {
			m.Records, m.Checked, m.Error = recs, now, perr
			if gone {
				m.Manage = false // the project was deleted: the variable goes with its last record
			}
			return nil
		})
		if err != nil {
			slog.Warn("managed dns: record", "project", st.Project, "err", err)
		}
	}
	return nil
}

// dnsRun is one pass.
type dnsRun struct {
	ctx      context.Context
	s        *Server
	p        edgedns.Provider
	provider string // edge DNS's provider key
	in       *dnsInputs
	now      time.Time
	force    bool
	budget   int
	limited  time.Time // set: a 429, no more provider calls this pass
}

// sameProvider: rec's zone and records are at the current provider. After
// edge DNS moved to another provider they are not (and flotila has no
// credentials for the old one): the records there are forgotten, left as
// they are.
func (r *dnsRun) sameProvider(rec *store.ManagedRecord) bool {
	if rec.Provider == r.provider {
		return true
	}
	if rec.Provider != "" && len(rec.Owned) > 0 {
		slog.Warn("managed dns: edge DNS moved to another provider; records at the old one left as they are",
			"name", rec.Name, "old", rec.Provider, "addresses", edgedns.Addresses(rec.Owned))
	}
	rec.Provider, rec.ZoneID, rec.Zone, rec.Owned, rec.Addresses = r.provider, "", "", nil, nil
	return false
}

func (r *dnsRun) canCall() bool {
	return r.p != nil && r.in.reason == "" && r.limited.IsZero() && r.budget > 0
}

// zone looks a record's zone up (once per pass and name).
func (r *dnsRun) zone(ctx context.Context, rec *store.ManagedRecord) (edgedns.Zone, error) {
	if rec.ZoneID != "" {
		return edgedns.Zone{ID: rec.ZoneID, Name: rec.Zone}, nil
	}
	z, err := r.p.Zone(ctx, rec.Name)
	if err == nil {
		rec.ZoneID, rec.Zone = z.ID, z.Name
	}
	return z, err
}

// failed records a provider error on rec.
func (r *dnsRun) failed(rec *store.ManagedRecord, status string, err error) {
	if edgedns.RateLimited(err) {
		r.limited = r.s.dnsBackoff.hit(r.now)
		rec.Error = fmt.Sprintf("the DNS provider limits requests: retrying after %s (%v)", r.limited.Format(time.RFC3339), err)
		return
	}
	rec.Status, rec.Error = status, truncate(err.Error(), 500)
	rec.Failures++
	rec.Next = r.now.Add(nameBackoff(rec.Failures))
	rec.ZoneID = "" // looked up again next time (new credentials, a zone made again)
}

// removals deletes flotila's records of the names no longer wanted (on the
// second pass that finds them unwanted) and answers the records kept.
func (r *dnsRun) removals(st *store.ManagedDNS, plan map[string]*dnsWant) map[string]*store.ManagedRecord {
	out := map[string]*store.ManagedRecord{}
	for name, rec := range st.Records {
		if w := plan[name]; w != nil && w.Reason == "" {
			out[name] = rec
			continue
		}
		if w := plan[name]; w != nil && w.Reason == "edge_name" {
			continue // edge DNS keeps it now: forgotten, not deleted
		}
		if w := plan[name]; w != nil && w.Reason == "shared" && len(rec.Owned) > 0 {
			// Another project's app took the name too (possible where
			// verification is not required): that must not delete this
			// project's records. Held as they are, changed by nobody.
			rec.Apps, rec.Unwanted = w.Apps, time.Time{}
			rec.Status, rec.Error, rec.Failures = dnsConflict, "an app of another project serves this name too: flotila keeps the records it made as they are and changes nothing until only this project's apps serve it", 0
			out[name] = rec
			continue
		}
		if r.provider != "" && !r.sameProvider(rec) {
			continue // flotila's records are at another provider
		}
		if len(rec.Owned) == 0 {
			continue // nothing of flotila's there
		}
		out[name] = rec
		if r.in.unsure[st.Project] {
			continue // a trashed app's names are unknown: it may still want the name
		}
		if rec.Unwanted.IsZero() {
			rec.Unwanted, rec.Status, rec.Error = r.now, dnsRemoving, ""
			continue
		}
		rec.Status = dnsRemoving
		if !r.canCall() || (!r.force && r.now.Before(rec.Next)) {
			continue
		}
		r.budget--
		cctx, cancel := context.WithTimeout(r.ctx, 30*time.Second)
		z, err := r.zone(cctx, rec)
		var left []edgedns.Record
		if err == nil {
			left, err = edgedns.RemoveOwned(cctx, r.p, z, name, rec.Owned)
		}
		cancel()
		var nz *edgedns.NoZoneError
		if errors.As(err, &nz) {
			left, err = nil, nil // the zone is gone, and the records with it
		}
		if err != nil {
			rec.Owned = left
			r.failed(rec, dnsRemoving, err)
			continue
		}
		removed := edgedns.Addresses(rec.Owned)
		delete(out, name)
		slog.Info("managed dns: records removed", "project", st.Project, "name", name, "addresses", removed)
		r.s.emit(store.Event{Type: "dns_records_changed", Project: st.Project, Name: name,
			Detail: fmt.Sprintf("removed the A records of %s that flotila made (%s): the name is no longer served by an app of the project with managed DNS", name, strings.Join(removed, ", "))})
	}
	return out
}

// manage reconciles the wanted names into out.
func (r *dnsRun) manage(st *store.ManagedDNS, plan map[string]*dnsWant, out map[string]*store.ManagedRecord) {
	names := make([]string, 0, len(plan))
	for n, w := range plan {
		if w.Reason == "" {
			names = append(names, n)
		}
	}
	slices.Sort(names)
	for _, name := range names {
		w := plan[name]
		rec := out[name]
		if rec == nil {
			rec = &store.ManagedRecord{Name: name, Status: dnsPending}
			out[name] = rec
		}
		rec.Apps, rec.Unwanted = w.Apps, time.Time{}
		if rec.Status == dnsRemoving {
			rec.Status, rec.Error = dnsPending, ""
		}
		if r.in.reason != "" || r.p == nil {
			continue // the project's error says why
		}
		if len(r.in.targets) == 0 {
			rec.Status, rec.Error = dnsWaiting, "no edge node is in edge DNS yet: nothing to point the name at"
			continue
		}
		due := r.force || (!r.now.Before(rec.Next) &&
			(rec.Status != dnsOK || !slices.Equal(rec.Addresses, r.in.targets) || r.now.Sub(rec.Checked) >= dnsRecheck))
		if !due || !r.canCall() {
			continue
		}
		r.budget--
		r.reconcile(st.Project, rec)
	}
}

// reconcile looks one name up and moves flotila's records to the targets.
func (r *dnsRun) reconcile(project string, rec *store.ManagedRecord) {
	ctx, cancel := context.WithTimeout(r.ctx, 30*time.Second)
	defer cancel()
	rec.Checked = r.now
	r.sameProvider(rec)
	z, err := r.zone(ctx, rec)
	var nz *edgedns.NoZoneError
	if errors.As(err, &nz) {
		rec.Status, rec.Error, rec.Failures = dnsNoZone, fmt.Sprintf("not in a zone the edge DNS credentials can manage (%s)", r.in.edge.Provider), 0
		rec.Next = r.now.Add(dnsNoZoneRecheck)
		return
	} else if err != nil {
		r.failed(rec, dnsError, err)
		return
	}
	res, err := edgedns.Reconcile(ctx, r.p, z, rec.Name, rec.Owned, r.in.targets, cmp.Or(r.in.edge.TTL, edgeDNSDefaultTT))
	rec.Owned = res.Owned
	rec.Addresses = edgedns.Addresses(res.Owned)
	if len(res.Added)+len(res.Removed) > 0 {
		rec.Changed = r.now
		var parts []string
		if len(res.Added) > 0 {
			parts = append(parts, "added "+strings.Join(res.Added, ", "))
		}
		if len(res.Removed) > 0 {
			parts = append(parts, "removed "+strings.Join(res.Removed, ", "))
		}
		slog.Info("managed dns: records changed", "project", project, "name", rec.Name, "added", res.Added, "removed", res.Removed)
		r.s.emit(store.Event{Type: "dns_records_changed", Project: project, Name: rec.Name,
			Detail: fmt.Sprintf("A records of %s: %s", rec.Name, strings.Join(parts, "; "))})
	}
	var fe *edgedns.ForeignError
	switch {
	case errors.As(err, &fe):
		rec.Status, rec.Error, rec.Foreign, rec.Failures = dnsConflict, fe.Error(), fe.Addresses, 0
		rec.Next = r.now.Add(dnsConflictRecheck)
	case err != nil:
		r.failed(rec, dnsError, err)
	default:
		rec.Status, rec.Error, rec.Foreign, rec.Failures, rec.Next = dnsOK, "", nil, 0, time.Time{}
	}
}

// ---------- API ----------

// managedDNSName is one name in GET /api/projects/{project}/dns.
type managedDNSName struct {
	Name      string    `json:"name"`
	Apps      []string  `json:"apps"`
	Managed   bool      `json:"managed"`
	Status    string    `json:"status"` // the record's status, or "unmanaged"
	Reason    string    `json:"reason,omitempty"`
	Message   string    `json:"message,omitempty"` // what the reason or error means
	Zone      string    `json:"zone,omitempty"`
	Addresses []string  `json:"addresses"` // flotila's records in DNS
	Foreign   []string  `json:"foreign,omitempty"`
	Checked   time.Time `json:"checked,omitzero"`
	Changed   time.Time `json:"changed,omitzero"`
	Next      time.Time `json:"next,omitzero"`
}

type managedDNSView struct {
	Manage       bool             `json:"manage"`
	Updated      time.Time        `json:"updated,omitzero"`
	UpdatedBy    string           `json:"updated_by,omitempty"`
	Available    bool             `json:"available"` // edge DNS can manage records
	Unavailable  string           `json:"unavailable,omitempty"`
	Provider     string           `json:"provider,omitempty"`
	ProviderName string           `json:"provider_name,omitempty"`
	Targets      []string         `json:"targets"` // the edge addresses names point at
	Checked      time.Time        `json:"checked,omitzero"`
	Error        string           `json:"error,omitempty"`
	Names        []managedDNSName `json:"names"`
}

func (s *Server) managedDNSView(project string) (*managedDNSView, error) {
	st, err := s.store.GetManagedDNS(project)
	if err != nil {
		return nil, err
	}
	in, err := s.readDNSInputs(time.Now().UTC(), []*store.ManagedDNS{st})
	if err != nil {
		return nil, err
	}
	v := &managedDNSView{Manage: st.Manage, Updated: st.Updated, UpdatedBy: st.UpdatedBy, Targets: in.targets,
		Available: in.reason == "", Unavailable: in.reason, Checked: st.Checked, Error: st.Error, Names: []managedDNSName{}}
	if v.Targets == nil {
		v.Targets = []string{}
	}
	if in.edge != nil {
		v.Provider = cmp.Or(in.edge.Provider, "cloudflare")
		v.ProviderName = edgedns.Providers[v.Provider]
	}
	in.projects[project] = true // the handler checked it (the list may be stale)
	on := *st
	on.Manage = true // the names it would manage, also while off
	plan := in.plan(&on)
	seen := map[string]bool{}
	for name, w := range plan {
		seen[name] = true
		n := managedDNSName{Name: name, Apps: w.Apps, Addresses: []string{}}
		rec := st.Records[name]
		switch {
		case w.Reason != "":
			n.Status, n.Reason, n.Message = "unmanaged", w.Reason, dnsReasons[w.Reason]
		case !st.Manage:
			n.Status = "off"
		case rec == nil:
			n.Status, n.Managed = dnsPending, true
		default:
			n.Status, n.Managed, n.Message = rec.Status, true, rec.Error
		}
		if rec != nil {
			switch {
			case len(rec.Owned) > 0 && w.Reason == "shared" && st.Manage:
				n.Status, n.Message = rec.Status, rec.Error // held (removals)
			case len(rec.Owned) > 0 && (rec.Status == dnsRemoving || !st.Manage || w.Reason != ""):
				n.Status, n.Message = dnsRemoving, rec.Error
			}
			n.Zone, n.Foreign, n.Checked, n.Changed, n.Next = rec.Zone, rec.Foreign, rec.Checked, rec.Changed, rec.Next
			n.Addresses = append(n.Addresses, rec.Addresses...)
		}
		v.Names = append(v.Names, n)
	}
	for name, rec := range st.Records { // being removed
		if seen[name] {
			continue
		}
		v.Names = append(v.Names, managedDNSName{Name: name, Apps: append([]string{}, rec.Apps...), Status: dnsRemoving, Message: rec.Error,
			Zone: rec.Zone, Addresses: append([]string{}, rec.Addresses...), Checked: rec.Checked, Changed: rec.Changed, Next: rec.Next})
	}
	slices.SortFunc(v.Names, func(a, b managedDNSName) int { return strings.Compare(a.Name, b.Name) })
	return v, nil
}

// GET /api/projects/{project}/dns
func (s *Server) getManagedDNS(w http.ResponseWriter, r *http.Request) {
	project := r.PathValue("project")
	if _, err := s.store.GetProject(project); err != nil {
		httpErr(w, 404, fmt.Errorf("project %s not found", project))
		return
	}
	v, err := s.managedDNSView(project)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	writeJSON(w, v)
}

// PUT /api/projects/{project}/dns {"manage": bool}: turning it off makes
// the loop delete the records flotila created for the project.
func (s *Server) putManagedDNS(w http.ResponseWriter, r *http.Request) {
	project := r.PathValue("project")
	var body struct {
		Manage *bool `json:"manage"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&body); err != nil {
		httpErr(w, 400, err)
		return
	}
	if body.Manage == nil {
		httpErr(w, 422, errors.New("manage: true or false"))
		return
	}
	if _, err := s.store.GetProject(project); err != nil {
		httpErr(w, 404, fmt.Errorf("project %s not found", project))
		return
	}
	if *body.Manage {
		d, err := s.store.GetEdgeDNS()
		if errors.Is(err, store.ErrNotFound) {
			httpErr(w, 422, errors.New("manage: set up edge DNS first (Edge page → Edge DNS): its DNS provider and credentials manage the records"))
			return
		} else if err != nil {
			httpErr(w, 500, err)
			return
		}
		if !d.Enabled {
			httpErr(w, 422, errors.New("manage: edge DNS is turned off (Edge page → Edge DNS)"))
			return
		}
	}
	err := s.store.UpdateManagedDNS(project, func(m *store.ManagedDNS) error {
		if m.Manage != *body.Manage {
			m.Updated, m.UpdatedBy = time.Now().UTC(), who(r).Name
		}
		m.Manage = *body.Manage
		return nil
	})
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	v, err := s.managedDNSView(project)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	writeJSON(w, v)
}

// POST /api/projects/{project}/dns/sync: the project's names now, not
// waiting for the loop (the loop's lease, 409 while another replica
// works).
func (s *Server) syncManagedDNS(w http.ResponseWriter, r *http.Request) {
	project := r.PathValue("project")
	if _, err := s.store.GetProject(project); err != nil {
		httpErr(w, 404, fmt.Errorf("project %s not found", project))
		return
	}
	if err := s.writable(); err != nil {
		httpErr(w, 503, err)
		return
	}
	// The lease is per replica (the loop here takes it again while it
	// runs): the mutex keeps a sync from running beside this replica's
	// pass, which would write the records' state over each other.
	if !s.dnsPassMu.TryLock() {
		httpErr(w, 409, errors.New("a sync is running; try again in a moment"))
		return
	}
	defer s.dnsPassMu.Unlock()
	now := time.Now().UTC()
	ok, err := s.store.TakeManagedDNSLease(replicaID, now, now.Add(managedDNSLease))
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	if !ok {
		httpErr(w, 409, errors.New("a sync is running; try again in a moment"))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
	err = s.managedDNSPass(ctx, project, true)
	cancel()
	s.store.TakeManagedDNSLease(replicaID, time.Now().UTC(), time.Now().UTC()) // released
	if err != nil {
		httpErr(w, 502, err)
		return
	}
	v, err := s.managedDNSView(project)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	writeJSON(w, v)
}

// managedDNSObservations: dns_record_failed per managed name in error or
// conflict.
func (s *Server) managedDNSObservations() ([]observation, error) {
	states, err := s.store.ListManagedDNS()
	if err != nil {
		return nil, err
	}
	var out []observation
	for _, st := range states {
		for name, rec := range st.Records {
			if rec.Status != dnsError && rec.Status != dnsConflict && !(rec.Status == dnsRemoving && rec.Failures > 0) {
				continue
			}
			o := observation{kind: "dns_record_failed", target: st.Project + "/" + name, name: name, project: st.Project}
			if len(rec.Apps) > 0 {
				_, o.env, o.ws = splitID(rec.Apps[0])
			}
			d := fmt.Sprintf("the A records of %s could not be managed: %s", name, rec.Error)
			o.detail = func(float64) string { return d }
			out = append(out, o)
		}
	}
	return out, nil
}
