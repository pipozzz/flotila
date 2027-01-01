package server

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"log/slog"
	"net"
	"net/http"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	_ "embed"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/store"
)

// Status pages: a public page per project showing chosen uptime checks
// (90 days of daily uptime) and the incidents written in the UI. Served by
// the control plane at /status/<name>; a page's own domain goes through
// the edge (edge variable item STATUS_DOMAINS: a site that rewrites every
// path to /status/_domain/... and proxies it here, where the Host picks
// the page). Public views are cached for statusTTL.

const (
	statusDomainsItem = "STATUS_DOMAINS"
	statusTTL         = 15 * time.Second
	statusPageMax     = 56 << 10 // a variable holds at most 64 KiB
	incidentShowDays  = 14       // resolved incidents shown on the page
	titleMax          = 100
	messageMax        = 2000
	componentsMax     = 30
)

var (
	incidentStatuses = []string{"investigating", "identified", "monitoring", "resolved"}
	incidentImpacts  = []string{"minor", "major", "maintenance"}
)

func (s *Server) listStatusPages(w http.ResponseWriter, r *http.Request) {
	ps, err := s.store.ListStatusPages()
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	out := []*store.StatusPage{}
	for _, p := range ps {
		if who(r).sees(p.Project) {
			out = append(out, p)
		}
	}
	writeJSON(w, out)
}

func (s *Server) loadStatusPage(w http.ResponseWriter, r *http.Request) *store.StatusPage {
	p, err := s.store.GetStatusPage(r.PathValue("name"))
	if errors.Is(err, store.ErrNotFound) || (err == nil && !who(r).sees(p.Project)) {
		httpErr(w, 404, store.ErrNotFound)
		return nil
	} else if err != nil {
		httpErr(w, 500, err)
		return nil
	}
	return p
}

func (s *Server) getStatusPage(w http.ResponseWriter, r *http.Request) {
	if p := s.loadStatusPage(w, r); p != nil {
		writeJSON(w, p)
	}
}

// putStatusPage creates or changes a page (title, description, domain,
// components); its incidents are kept.
func (s *Server) putStatusPage(w http.ResponseWriter, r *http.Request) {
	var b store.StatusPage
	// Room for two uploaded images (statusbrand.go).
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10+2*brandImageMax)).Decode(&b); err != nil {
		httpErr(w, 400, err)
		return
	}
	name := r.PathValue("name")
	if err := app.ValidSegment("status page", name); err != nil || name == "_domain" {
		httpErr(w, 422, fmt.Errorf("status page name %q: lowercase letters, digits and single dashes, at most 30 characters", name))
		return
	}
	id := who(r)
	if !id.sees(b.Project) {
		httpErr(w, 403, errors.New("project: not in your projects"))
		return
	}
	if err := s.validStatusPage(&b, name); err != nil {
		httpErr(w, 422, err)
		return
	}
	if err := s.validSubscriptions(&b); err != nil {
		httpErr(w, 422, err)
		return
	}
	if err := validStatusAccess(&b); err != nil {
		httpErr(w, 422, err)
		return
	}
	if old, err := s.store.GetStatusPage(name); err == nil && !id.sees(old.Project) {
		httpErr(w, 404, store.ErrNotFound)
		return
	} else if err != nil && !errors.Is(err, store.ErrNotFound) {
		httpErr(w, 500, err)
		return
	}
	// The secrets first: a record naming a private access never goes
	// without them (statusaccess.go).
	if code, err := s.saveStatusAccess(name, &b); err != nil {
		httpErr(w, code, err)
		return
	}
	uploads, keep, err := validBranding(b.Branding)
	if err == nil {
		err = s.checkKeptImages(name, b.Branding, keep)
	}
	if err != nil {
		httpErr(w, 422, err)
		return
	}
	if bb := b.Branding; bb != nil && defaultLook(bb) {
		b.Branding = nil // the default look
	}
	for range 5 {
		old, err := s.store.GetStatusPage(name)
		switch {
		case err == nil:
			if !id.sees(old.Project) {
				httpErr(w, 404, store.ErrNotFound)
				return
			}
			b.Index, b.Incidents, b.Maintenance = old.Index, old.Incidents, old.Maintenance
		case errors.Is(err, store.ErrNotFound):
			b.Index, b.Incidents, b.Maintenance = 0, []store.Incident{}, nil
		default:
			httpErr(w, 500, err)
			return
		}
		b.Name = name
		for kind, a := range uploads { // before the record that names them
			if err := s.store.PutStatusAsset(name, kind, a); err != nil {
				httpErr(w, 500, err)
				return
			}
		}
		uploads = nil
		if err := s.store.PutStatusPage(&b); err == nil {
			if b.Access == accessPublic {
				s.dropStatusAccess(name)
			}
			s.dropUnusedImages(&b)
			s.statusPages.forget()
			if err := s.syncStatusDomains(); err != nil {
				slog.Warn("status pages: edge domains", "err", err)
			}
			writeJSON(w, &b)
			return
		}
	}
	httpErr(w, 409, errors.New("status page keeps changing; try again"))
}

func (s *Server) validStatusPage(p *store.StatusPage, name string) error {
	p.Title = strings.TrimSpace(p.Title)
	p.Domain = strings.ToLower(strings.TrimSpace(p.Domain))
	switch {
	case p.Title == "" || len(p.Title) > titleMax:
		return fmt.Errorf("title: 1 to %d characters", titleMax)
	case len(p.Description) > messageMax:
		return fmt.Errorf("description: at most %d characters", messageMax)
	case len(p.Components) > componentsMax:
		return fmt.Errorf("components: at most %d", componentsMax)
	case p.Domain != "" && !app.ValidDomain(p.Domain):
		return fmt.Errorf("domain %q is not a valid domain", p.Domain)
	}
	origins, err := validEmbedOrigins(p.EmbedOrigins)
	if err != nil {
		return err
	}
	p.EmbedOrigins = origins
	if _, err := s.store.GetProject(p.Project); errors.Is(err, store.ErrNotFound) {
		return fmt.Errorf("project %q does not exist", p.Project)
	} else if err != nil {
		return err
	}
	seen := map[string]bool{}
	for i := range p.Components {
		c := &p.Components[i]
		c.Name = strings.TrimSpace(c.Name)
		if c.Name == "" || len(c.Name) > titleMax {
			return fmt.Errorf("components[%d].name: 1 to %d characters", i, titleMax)
		}
		if seen[c.Name] {
			return fmt.Errorf("components: %q twice", c.Name)
		}
		seen[c.Name] = true
		chk, err := s.store.GetCheck(c.Check)
		if errors.Is(err, store.ErrNotFound) || (err == nil && chk.Project != p.Project) {
			return fmt.Errorf("components[%d].check: no check %q in project %s", i, c.Check, p.Project)
		} else if err != nil {
			return err
		}
	}
	if p.Components == nil {
		p.Components = []store.Component{}
	}
	if p.Domain == "" {
		return nil
	}
	if ad := s.appsDomain(); app.UnderAppsDomain(ad, p.Domain) {
		return fmt.Errorf("domain %s is under the apps domain %s, where any project may take a name: use another domain", p.Domain, ad)
	}
	// A domain the edge already serves would make two sites for one host.
	ids, err := s.store.List()
	if err != nil {
		return err
	}
	for _, aid := range ids {
		a, err := s.store.Get(aid)
		if err != nil {
			continue
		}
		for _, sv := range a.Services {
			if slices.Contains(sv.Domains, p.Domain) || slices.Contains(sv.RedirectFrom, p.Domain) {
				return fmt.Errorf("domain %s belongs to app %s", p.Domain, a.ID)
			}
		}
	}
	pages, err := s.store.ListStatusPages()
	if err != nil {
		return err
	}
	for _, o := range pages {
		if o.Name != name && o.Domain == p.Domain {
			return fmt.Errorf("domain %s belongs to status page %s", p.Domain, o.Name)
		}
	}
	return nil
}

// syncStatusDomains writes the pages' domains to the edge variable.
func (s *Server) syncStatusDomains() error {
	pages, err := s.store.ListStatusPages()
	if err != nil {
		return err
	}
	var ds []string
	for _, p := range pages {
		if p.Domain != "" {
			ds = append(ds, p.Domain)
		}
	}
	sort.Strings(ds)
	return s.store.SetEdgeVar(statusDomainsItem, strings.Join(slices.Compact(ds), " "))
}

func (s *Server) deleteStatusPage(w http.ResponseWriter, r *http.Request) {
	p := s.loadStatusPage(w, r)
	if p == nil {
		return
	}
	if err := s.removeStatusPage(p); err != nil {
		httpErr(w, 500, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// removeStatusPage deletes a page with what belongs to it.
func (s *Server) removeStatusPage(p *store.StatusPage) error {
	if err := s.store.DeleteStatusPage(p.Name); err != nil {
		return err
	}
	s.store.DeleteStatusPageData(p.Name)
	p.Branding = nil
	s.dropUnusedImages(p)
	s.deleteBadgesOf(p.Project, store.BadgePage, p.Name)
	s.statusPages.forget()
	if err := s.syncStatusDomains(); err != nil {
		slog.Warn("status pages: edge domains", "err", err)
	}
	return nil
}

// incidentBody opens an incident or adds an update to one.
type incidentBody struct {
	Title      string   `json:"title"`
	Impact     string   `json:"impact"`
	Components []string `json:"components"`
	Status     string   `json:"status"`
	Message    string   `json:"message"`
}

// changeIncidents loads the page, applies f and writes it (check-and-set,
// retried), dropping the oldest resolved incidents to stay in size. It
// tells whether the page was written.
func (s *Server) changeIncidents(w http.ResponseWriter, r *http.Request, f func(p *store.StatusPage) (int, error)) bool {
	for range 5 {
		p := s.loadStatusPage(w, r)
		if p == nil {
			return false
		}
		if code, err := f(p); err != nil {
			httpErr(w, code, err)
			return false
		}
		if err := fitIncidents(p); err != nil {
			httpErr(w, 422, err)
			return false
		}
		if err := s.store.PutStatusPage(p); err == nil {
			s.statusPages.forget()
			writeJSON(w, p)
			return true
		}
	}
	httpErr(w, 409, errors.New("status page keeps changing; try again"))
	return false
}

// fitIncidents drops the oldest resolved incidents until the page is in
// size.
func fitIncidents(p *store.StatusPage) error {
	for len(p.Incidents) > store.IncidentsMax || pageSize(p) > statusPageMax {
		oldest := -1 // newest first: the last resolved one
		for i, in := range p.Incidents {
			if in.Status == "resolved" {
				oldest = i
			}
		}
		if oldest < 0 {
			return errors.New("too many open incidents on this page; resolve some first")
		}
		p.Incidents = slices.Delete(p.Incidents, oldest, oldest+1)
	}
	return nil
}

func pageSize(p *store.StatusPage) int {
	b, _ := json.Marshal(p)
	return len(b)
}

func validIncidentUpdate(b *incidentBody) error {
	b.Message = strings.TrimSpace(b.Message)
	switch {
	case !slices.Contains(incidentStatuses, b.Status):
		return fmt.Errorf("status: one of %s", strings.Join(incidentStatuses, ", "))
	case b.Message == "" || len(b.Message) > messageMax:
		return fmt.Errorf("message: 1 to %d characters", messageMax)
	}
	return nil
}

// createIncident: POST /api/status-pages/{name}/incidents
func (s *Server) createIncident(w http.ResponseWriter, r *http.Request) {
	var b incidentBody
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&b); err != nil {
		httpErr(w, 400, err)
		return
	}
	if b.Status == "" {
		b.Status = "investigating"
	}
	if b.Impact == "" {
		b.Impact = "minor"
	}
	b.Title = strings.TrimSpace(b.Title)
	if err := validIncidentUpdate(&b); err != nil {
		httpErr(w, 422, err)
		return
	}
	switch {
	case b.Title == "" || len(b.Title) > titleMax:
		httpErr(w, 422, fmt.Errorf("title: 1 to %d characters", titleMax))
		return
	case !slices.Contains(incidentImpacts, b.Impact):
		httpErr(w, 422, fmt.Errorf("impact: one of %s", strings.Join(incidentImpacts, ", ")))
		return
	}
	now := time.Now().UTC()
	var in store.Incident
	ok := s.changeIncidents(w, r, func(p *store.StatusPage) (int, error) {
		for _, c := range b.Components {
			if !slices.ContainsFunc(p.Components, func(x store.Component) bool { return x.Name == c }) {
				return 422, fmt.Errorf("components: no component %q on this page", c)
			}
		}
		in = store.Incident{ID: newIncidentID(), Title: b.Title, Impact: b.Impact, Components: b.Components, Status: b.Status, Created: now,
			Updates: []store.IncidentUpdate{{Time: now, Status: b.Status, Message: b.Message, By: who(r).Name}}}
		if b.Status == "resolved" {
			in.Resolved = now
		}
		p.Incidents = append([]store.Incident{in}, p.Incidents...)
		return 0, nil
	})
	if ok {
		s.queueStatus(r.PathValue("name"), incidentMessage(&in, true))
	}
}

// updateIncident: POST /api/status-pages/{name}/incidents/{id} adds an
// update (status and message); "resolved" closes it.
func (s *Server) updateIncident(w http.ResponseWriter, r *http.Request) {
	var b incidentBody
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&b); err != nil {
		httpErr(w, 400, err)
		return
	}
	if err := validIncidentUpdate(&b); err != nil {
		httpErr(w, 422, err)
		return
	}
	now := time.Now().UTC()
	var changed store.Incident
	ok := s.changeIncidents(w, r, func(p *store.StatusPage) (int, error) {
		i := slices.IndexFunc(p.Incidents, func(in store.Incident) bool { return in.ID == r.PathValue("id") })
		if i < 0 {
			return 404, store.ErrNotFound
		}
		in := &p.Incidents[i]
		defer func() { changed = *in }()
		in.Status = b.Status
		in.Updates = append([]store.IncidentUpdate{{Time: now, Status: b.Status, Message: b.Message, By: who(r).Name}}, in.Updates...)
		if b.Status == "resolved" {
			in.Resolved = now
		} else {
			in.Resolved = time.Time{}
		}
		return 0, nil
	})
	if ok {
		s.queueStatus(r.PathValue("name"), incidentMessage(&changed, false))
	}
}

// deleteIncident: DELETE /api/status-pages/{name}/incidents/{id}
func (s *Server) deleteIncident(w http.ResponseWriter, r *http.Request) {
	s.changeIncidents(w, r, func(p *store.StatusPage) (int, error) {
		i := slices.IndexFunc(p.Incidents, func(in store.Incident) bool { return in.ID == r.PathValue("id") })
		if i < 0 {
			return 404, store.ErrNotFound
		}
		p.Incidents = slices.Delete(p.Incidents, i, i+1)
		return 0, nil
	})
}

func newIncidentID() string {
	b := make([]byte, 6)
	rand.Read(b)
	return hex.EncodeToString(b)
}

// publicStatus is what a status page shows; nothing else leaves (no check
// targets, no authors).
type publicStatus struct {
	// Version of this shape (status.json): fields are only ever added.
	Version     int               `json:"version"`
	Page        string            `json:"page"`
	Title       string            `json:"title"`
	Description string            `json:"description,omitempty"`
	Status      string            `json:"status"` // operational | degraded | outage | maintenance
	Components  []publicComponent `json:"components"`
	Incidents   []publicIncident  `json:"incidents"`
	// Maintenance windows in progress or ahead.
	Maintenance []publicMaintenance `json:"maintenance"`
	Updated     time.Time           `json:"updated"`
	// Subscribe: visitors can subscribe by email (the page's form).
	Subscribe bool `json:"subscribe,omitempty"`
	// Branding of the HTML page (statusbrand.go).
	Branding *store.StatusBranding `json:"-"`
	// Feed entries (statusfeeds.go) and the origins that may embed the
	// widget.
	feed         []feedEntry
	embedOrigins []string
	// gate: who may see it (statusaccess.go).
	gate statusGate
}

type publicMaintenance struct {
	ID         string    `json:"id"`
	Title      string    `json:"title"`
	Message    string    `json:"message,omitempty"`
	Components []string  `json:"components,omitempty"`
	From       time.Time `json:"from"`
	Until      time.Time `json:"until"`
	Active     bool      `json:"active"`
}

type publicComponent struct {
	Name   string      `json:"name"`
	Status string      `json:"status"` // up | down | paused | pending | maintenance
	Uptime *float64    `json:"uptime_90d,omitempty"`
	Days   []publicDay `json:"days"` // oldest first, 90
}

type publicDay struct {
	Date   string   `json:"date"`
	Uptime *float64 `json:"uptime,omitempty"` // no runs: missing
}

type publicIncident struct {
	ID         string         `json:"id"`
	Title      string         `json:"title"`
	Impact     string         `json:"impact"`
	Status     string         `json:"status"`
	Components []string       `json:"components,omitempty"`
	Created    time.Time      `json:"created"`
	Resolved   time.Time      `json:"resolved,omitzero"`
	Updates    []publicUpdate `json:"updates"`
}

type publicUpdate struct {
	Time    time.Time `json:"time"`
	Status  string    `json:"status"`
	Message string    `json:"message"`
}

func (s *Server) publicView(p *store.StatusPage, now time.Time) *publicStatus {
	v := &publicStatus{Version: 1, Page: p.Name, Title: p.Title, Description: p.Description, Status: "operational", Components: []publicComponent{},
		Incidents: []publicIncident{}, Maintenance: []publicMaintenance{}, Updated: now,
		Subscribe: p.Subscriptions != nil && p.Subscriptions.Email, Branding: p.Branding,
		feed: feedEntries(p, now), embedOrigins: p.EmbedOrigins}
	inMaint, allMaint := activeMaintenance(p, now)
	for _, mt := range p.Maintenance {
		if !now.Before(mt.Until) {
			continue
		}
		v.Maintenance = append(v.Maintenance, publicMaintenance{ID: mt.ID, Title: mt.Title, Message: mt.Message, Components: mt.Components,
			From: mt.From, Until: mt.Until, Active: !now.Before(mt.From)})
	}
	y, m, d := now.UTC().Date()
	today := time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
	down := 0
	for _, comp := range p.Components {
		pc := publicComponent{Name: comp.Name, Status: "pending"}
		chk, err := s.store.GetCheck(comp.Check)
		var days []store.CheckBucket
		if err == nil {
			ls := s.locStatesOr(chk)
			pc.Status = newCheckView(chk, ls, now, false).Status
			_, _, days = mergeStates(ls)
		}
		if allMaint || inMaint[comp.Name] {
			pc.Status = "maintenance"
		}
		by := map[time.Time]store.CheckBucket{}
		up, total := 0, 0
		for _, b := range days {
			by[b.Start] = b
		}
		for i := 89; i >= 0; i-- {
			day := today.AddDate(0, 0, -i)
			pd := publicDay{Date: day.Format("2006-01-02")}
			if b, ok := by[day]; ok && b.Total > 0 {
				u := 100 * float64(b.Up) / float64(b.Total)
				pd.Uptime = &u
				up, total = up+b.Up, total+b.Total
			}
			pc.Days = append(pc.Days, pd)
		}
		if total > 0 {
			u := 100 * float64(up) / float64(total)
			pc.Uptime = &u
		}
		if pc.Status == "down" {
			down++
		}
		v.Components = append(v.Components, pc)
	}
	open := map[string]bool{}
	for _, in := range p.Incidents {
		if in.Status == "resolved" && now.Sub(in.Resolved) > incidentShowDays*24*time.Hour {
			continue
		}
		if in.Status != "resolved" {
			open[in.Impact] = true
		}
		pi := publicIncident{ID: in.ID, Title: in.Title, Impact: in.Impact, Status: in.Status, Components: in.Components, Created: in.Created, Resolved: in.Resolved}
		for _, u := range in.Updates {
			pi.Updates = append(pi.Updates, publicUpdate{Time: u.Time, Status: u.Status, Message: u.Message})
		}
		v.Incidents = append(v.Incidents, pi)
	}
	switch {
	case open["major"] || (down > 0 && down == len(p.Components)):
		v.Status = "outage"
	case open["minor"] || down > 0:
		v.Status = "degraded"
	case open["maintenance"] || allMaint || len(inMaint) > 0:
		v.Status = "maintenance"
	}
	return v
}

// statusCache keeps public views (and the domain → page map) for statusTTL:
// the public pages must not cost a variable read per check per visitor.
type statusCache struct {
	mu      sync.Mutex
	views   map[string]cachedView
	domains map[string]string
	domAt   time.Time
	assets  map[string]cachedAsset // page/kind → uploaded image
}

type cachedView struct {
	v  *publicStatus
	at time.Time
}

func (c *statusCache) forget() {
	c.mu.Lock()
	c.views, c.domains, c.assets = nil, nil, nil
	c.mu.Unlock()
}

// publicStatusFor returns the view of the page name ("" = not found).
func (s *Server) publicStatusFor(name string) (*publicStatus, error) {
	now := time.Now().UTC()
	s.statusPages.mu.Lock()
	cv, ok := s.statusPages.views[name]
	s.statusPages.mu.Unlock()
	if ok && now.Sub(cv.at) < statusTTL {
		return cv.v, nil
	}
	p, err := s.store.GetStatusPage(name)
	if errors.Is(err, store.ErrNotFound) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	v := s.publicView(p, now)
	if v.gate, err = s.pageGate(p); err != nil {
		return nil, err
	}
	s.statusPages.mu.Lock()
	if s.statusPages.views == nil {
		s.statusPages.views = map[string]cachedView{}
	}
	s.statusPages.views[name] = cachedView{v, now}
	s.statusPages.mu.Unlock()
	return v, nil
}

// pageForDomain finds the page whose domain is host.
func (s *Server) pageForDomain(host string) (string, error) {
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	host = strings.ToLower(host)
	now := time.Now()
	s.statusPages.mu.Lock()
	defer s.statusPages.mu.Unlock()
	if s.statusPages.domains == nil || now.Sub(s.statusPages.domAt) > statusTTL {
		pages, err := s.store.ListStatusPages()
		if err != nil {
			return "", err
		}
		s.statusPages.domains, s.statusPages.domAt = map[string]string{}, now
		for _, p := range pages {
			if p.Domain != "" {
				s.statusPages.domains[p.Domain] = p.Name
			}
		}
	}
	return s.statusPages.domains[host], nil
}

// statusPageData is what the page's template gets.
type statusPageData struct {
	*publicStatus
	Action   string
	Branding brandingView
	Base     string // "/status/<page>", or "" on the page's own domain
	// A private page's: the feeds' query (?token=…) and the sign-out link.
	FeedQuery string
	SignOut   string
	Private   bool
}

//go:embed statuspage.html
var statusPageHTML string

var statusTmpl = template.Must(template.New("status").Funcs(template.FuncMap{
	"pct": func(f *float64) string {
		if f == nil {
			return "no data"
		}
		return fmt.Sprintf("%.2f%%", *f)
	},
	"level": func(f *float64) string {
		switch {
		case f == nil:
			return "none"
		case *f >= 99.9:
			return "ok"
		case *f >= 99:
			return "warn"
		}
		return "bad"
	},
	"when": func(t time.Time) string { return t.UTC().Format("Jan 2, 15:04 UTC") },
	"title": func(s string) string {
		if s == "" {
			return s
		}
		return strings.ToUpper(s[:1]) + s[1:]
	},
}).Parse(statusPageHTML))

// publicStatusPage serves GET /status/{name} (HTML) and
// /status/{name}/status.json, without authentication. The name _domain
// picks the page by the request's host (its own domain, via the edge).
func (s *Server) publicStatusPage(w http.ResponseWriter, r *http.Request) {
	name, rest := r.PathValue("name"), r.PathValue("rest")
	if name == "_domain" {
		var err error
		if name, err = s.pageForDomain(r.Host); err != nil {
			httpErr(w, 503, err)
			return
		}
	}
	byDomain := r.PathValue("name") == "_domain"
	if strings.HasPrefix(rest, statusAuthPrefix) {
		s.statusAuth(w, r, name, strings.TrimPrefix(rest, statusAuthPrefix), byDomain)
		return
	}
	// Confirm and unsubscribe links show no status: open on private pages.
	if strings.HasPrefix(rest, "confirm/") || strings.HasPrefix(rest, "unsubscribe/") || (r.Method == http.MethodPost && rest != "subscribe") ||
		(rest == "subscribe" && r.Method != http.MethodPost) {
		s.publicSubscription(w, r, name, rest, byDomain)
		return
	}
	if rest != "" && rest != "status.json" && rest != "subscribe" && !slices.Contains(brandKinds, rest) && !slices.Contains(feedRoutes, rest) {
		http.NotFound(w, r)
		return
	}
	v, err := s.publicStatusFor(name)
	if err != nil {
		httpErr(w, 503, err)
		return
	}
	if v == nil {
		http.NotFound(w, r)
		return
	}
	if slices.Contains(brandKinds, rest) { // branding only: public on private pages too
		s.serveStatusAsset(w, r, name, rest)
		return
	}
	base := "/status/" + name
	if byDomain {
		base = ""
	}
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if v.gate.private() {
		// Never the shared cache's copy to someone the gate did not let in,
		// nor a copy kept by anyone on the way.
		privateHeaders(w)
		if !s.letIn(r, name, rest, v.gate, byDomain) {
			s.statusDenied(w, r, name, base, rest, v, byDomain)
			return
		}
	} else {
		w.Header().Set("Cache-Control", "public, max-age=15")
	}
	if rest == "subscribe" {
		s.publicSubscription(w, r, name, rest, byDomain)
		return
	}
	if rest == "status.json" {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		writeJSON(w, v)
		return
	}
	if slices.Contains(feedRoutes, rest) {
		s.serveStatusExtra(w, r, v, name, base, rest)
		return
	}
	bv := brandingFor(v.Branding, base)
	data := statusPageData{publicStatus: v, Action: base + "/subscribe", Branding: bv, Base: base, Private: v.gate.private()}
	if v.gate.private() {
		if v.gate.feedToken != "" {
			data.FeedQuery = "?" + statusTokenParam + "=" + v.gate.feedToken
		}
		if v.gate.access == accessPassword || byDomain { // on flotila's domain the session lets in
			data.SignOut = base + "/" + statusAuthPrefix + "logout"
		}
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Security-Policy", statusCSP(bv))
	if err := statusTmpl.Execute(w, data); err != nil {
		slog.Warn("status page", "err", err)
	}
}
