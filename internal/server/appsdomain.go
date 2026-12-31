package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/edgedns"
	"github.com/pipozzz/flotila/internal/store"
)

// The apps domain (app.AppsDomain): every web service without a domain
// can get <name>-<env>-<project>.<apps domain>. The names belong to the
// cluster: checkDomainNames lets any project use them without a TXT claim,
// checkRoutes gives each to the first app (and only apps of its project
// share it at other paths), and addDomainClaim refuses claims on them.

// appsDNSCheckLabel is the name the DNS check resolves under the apps
// domain: any name is covered by the wildcard record.
const appsDNSCheckLabel = "flotila-dns-check"

// appsDomain is the setting's domain ("" when off or unreadable).
func (s *Server) appsDomain() string {
	d, err := s.store.GetAppsDomain()
	if err != nil {
		return ""
	}
	return d.Domain
}

// hostLookup resolves A/AAAA records (s.lookupHost, tests replace it).
func (s *Server) hostLookup(ctx context.Context, name string) ([]string, error) {
	if s.lookupHost != nil {
		return s.lookupHost(ctx, name)
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	return net.DefaultResolver.LookupHost(ctx, name)
}

// appsDomainName is the name a's service svc gets under the apps domain
// ad: the generated label, or (taken by another app) the label with a
// hash of the app. A name the service already had under ad is kept.
func (s *Server) appsDomainName(a, old *app.App, svc, ad string, others []*app.App) string {
	if old != nil {
		if osv := old.Service(svc); osv != nil {
			for _, d := range osv.Domains {
				if app.UnderAppsDomain(ad, d) && app.AppsDomainName(ad, d) == nil {
					return d
				}
			}
		}
	}
	label := app.AppsDomainLabel(a.Project, a.Environment, a.Name, svc)
	name := label + "." + ad
	if !appsNameTaken(name, a, others) {
		return name
	}
	return app.AppsDomainAlt(label, a.ID, svc) + "." + ad
}

// appsNameTaken: another app has a route or a redirect on name.
func appsNameTaken(name string, a *app.App, others []*app.App) bool {
	for _, o := range others {
		if o.ID == a.ID {
			continue
		}
		if slices.Contains(o.AppDomains(), name) {
			return true
		}
	}
	return false
}

// otherApps reads every app but id.
func (s *Server) otherApps(id string) ([]*app.App, error) {
	ids, err := s.store.List()
	if err != nil {
		return nil, err
	}
	var out []*app.App
	for _, x := range ids {
		if x == id {
			continue
		}
		if o, err := s.store.Get(x); err == nil {
			out = append(out, o)
		}
	}
	return out, nil
}

// resolveAutoDomains replaces "auto" in a's services' domains with the
// generated name (putApp, before Validate).
func (s *Server) resolveAutoDomains(a, old *app.App) error {
	if !a.HasAutoDomain() {
		return nil
	}
	ad := s.appsDomain()
	if ad == "" {
		return app.ErrNoAppsDomain
	}
	others, err := s.otherApps(a.ID)
	if err != nil {
		return err
	}
	for i := range a.Services {
		sv := &a.Services[i]
		var out []string
		for _, d := range sv.Domains {
			if strings.EqualFold(strings.TrimSpace(d), app.AutoDomain) {
				d = s.appsDomainName(a, old, sv.Name, ad, others)
			}
			if !slices.Contains(out, d) {
				out = append(out, d)
			}
		}
		sv.Domains = out
	}
	return nil
}

// checkAppsDomainNames refuses names under the apps domain that are not
// one label below it (the wildcard record covers only those); names kept
// from had stay. It returns want without the apps domain's names, which
// need no claim.
func checkAppsDomainNames(ad string, want, had []string) ([]string, error) {
	if ad == "" {
		return want, nil
	}
	var rest []string
	for _, d := range want {
		if !app.UnderAppsDomain(ad, d) {
			rest = append(rest, d)
			continue
		}
		if slices.Contains(had, d) {
			continue
		}
		if err := app.AppsDomainName(ad, d); err != nil {
			return nil, err
		}
	}
	return rest, nil
}

// appsDomainView is GET /api/cluster/apps-domain.
type appsDomainView struct {
	app.AppsDomain
	Wildcard string          `json:"wildcard,omitempty"` // the DNS record to create
	Example  string          `json:"example,omitempty"`  // a name an app would get
	DNS      *appsDomainDNS  `json:"dns,omitempty"`
	EdgeDNS  *appsDomainEdge `json:"edge_dns,omitempty"`
}

// appsDomainDNS: does <anything>.<apps domain> resolve to an edge node?
type appsDomainDNS struct {
	Name      string   `json:"name"`      // the name looked up
	Addresses []string `json:"addresses"` // what it resolves to
	EdgeIPs   []string `json:"edge_ips"`  // the edge nodes' public addresses
	// Status: ok (an edge node's address), missing (no record), elsewhere
	// (addresses, none an edge node's) or unknown (no edge node has a
	// public address to compare with).
	Status  string    `json:"status"`
	Finding string    `json:"finding"`
	Checked time.Time `json:"checked"`
}

// appsDomainEdge: edge DNS is set up and whether it keeps the wildcard.
type appsDomainEdge struct {
	Configured bool `json:"configured"`
	Wildcard   bool `json:"wildcard"` // *.<apps domain> is one of its names
}

// appsDomainDNSCheck looks the wildcard up and compares with the edge.
func (s *Server) appsDomainDNSCheck(ctx context.Context, ad string) *appsDomainDNS {
	c := &appsDomainDNS{Name: appsDNSCheckLabel + "." + ad, Addresses: []string{}, EdgeIPs: []string{}, Checked: time.Now().UTC()}
	addrs, lerr := s.hostLookup(ctx, c.Name)
	slices.Sort(addrs)
	if addrs != nil {
		c.Addresses = addrs
	}
	if nodes, err := s.edgeNodes(ctx); err == nil {
		for _, n := range nodes {
			if n.PublicIP != "" && !slices.Contains(c.EdgeIPs, n.PublicIP) {
				c.EdgeIPs = append(c.EdgeIPs, n.PublicIP)
			}
		}
		slices.Sort(c.EdgeIPs)
	}
	c.Status, c.Finding = appsDNSVerdict(ad, addrs, lerr, c.EdgeIPs)
	return c
}

// appsDNSVerdict sorts the lookup into a status and a sentence.
func appsDNSVerdict(ad string, addrs []string, lerr error, edgeIPs []string) (string, string) {
	return dnsVerdict(appsDNSCheckLabel+"."+ad, "*."+ad, addrs, lerr, edgeIPs)
}

// dnsVerdict judges the lookup of name (addrs, lerr) against the edge
// nodes' public addresses; wild is the record to create (name itself, or
// the wildcard name stands for): missing, unknown, ok or elsewhere.
func dnsVerdict(name, wild string, addrs []string, lerr error, edgeIPs []string) (string, string) {
	if len(addrs) == 0 {
		why := "no record"
		var de *net.DNSError
		if lerr != nil && !(errors.As(lerr, &de) && de.IsNotFound) {
			why = lerr.Error()
		}
		return "missing", fmt.Sprintf("%s does not resolve (%s): create an A record %s pointing at the edge", name, why, wild)
	}
	if len(edgeIPs) == 0 {
		return "unknown", fmt.Sprintf("%s resolves to %s; no edge node has a public address recorded (bootstrap.sh --public-ip) to compare with", wild, strings.Join(addrs, ", "))
	}
	for _, a := range addrs {
		if slices.Contains(edgeIPs, a) {
			return "ok", fmt.Sprintf("%s resolves to %s (the edge)", wild, strings.Join(addrs, ", "))
		}
	}
	return "elsewhere", fmt.Sprintf("%s resolves to %s, not to an edge node (%s)", wild, strings.Join(addrs, ", "), strings.Join(edgeIPs, ", "))
}

func (s *Server) appsDomainEdgeDNS(ad string) *appsDomainEdge {
	d, err := s.store.GetEdgeDNS()
	if err != nil {
		return &appsDomainEdge{}
	}
	return &appsDomainEdge{Configured: true, Wildcard: slices.Contains(d.Names, "*."+ad)}
}

// GET /api/cluster/apps-domain (admin): the setting, the record to create
// and the DNS check (?check=false skips it).
func (s *Server) getAppsDomain(w http.ResponseWriter, r *http.Request) {
	d, err := s.store.GetAppsDomain()
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	writeJSON(w, s.appsDomainOut(r.Context(), d, r.URL.Query().Get("check") != "false"))
}

func (s *Server) appsDomainOut(ctx context.Context, d *app.AppsDomain, check bool) appsDomainView {
	v := appsDomainView{AppsDomain: *d}
	if d.Domain == "" {
		return v
	}
	v.Wildcard = "*." + d.Domain
	v.Example = app.AppsDomainLabel("shop", "production", "web", "web") + "." + d.Domain
	v.EdgeDNS = s.appsDomainEdgeDNS(d.Domain)
	if check {
		v.DNS = s.appsDomainDNSCheck(ctx, d.Domain)
	}
	return v
}

// PUT /api/cluster/apps-domain (admin) {domain, edge_dns}: "" turns it
// off (names in use stay with their apps). edge_dns adds *.<domain> to
// edge DNS's names, so it keeps the wildcard at the healthy edge nodes.
func (s *Server) putAppsDomain(w http.ResponseWriter, r *http.Request) {
	var b struct {
		Domain  string `json:"domain"`
		EdgeDNS bool   `json:"edge_dns"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&b); err != nil {
		httpErr(w, 400, err)
		return
	}
	dom := app.NormalizeAppsDomain(b.Domain)
	if err := app.ValidateAppsDomain(dom); err != nil {
		httpErr(w, 422, err)
		return
	}
	old, err := s.store.GetAppsDomain()
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	// The domain that is set already may cover flotila's own (bootstrap.sh
	// allows admin.<domain>): saving it again, to give edge DNS its
	// wildcard, takes no name from anybody.
	if dom != "" && dom != old.Domain {
		if err := s.appsDomainClaimConflict(dom); err != nil {
			httpErr(w, 409, err)
			return
		}
		if err := s.appsDomainReserved(r.Context(), dom); err != nil {
			httpErr(w, 409, err)
			return
		}
	}
	d := &app.AppsDomain{Domain: dom, Since: old.Since, By: old.By}
	if dom != old.Domain {
		d.Since, d.By = time.Now().UTC(), who(r).Name
	}
	if dom == "" {
		d.Since, d.By = time.Time{}, ""
	}
	if b.EdgeDNS {
		if dom == "" {
			httpErr(w, 422, errors.New("edge_dns: needs a domain"))
			return
		}
		if err := s.addEdgeDNSWildcard(r.Context(), dom, who(r).Name); err != nil {
			code := 502
			if errors.Is(err, store.ErrNotFound) {
				code, err = 422, errors.New("edge_dns: edge DNS is not set up (Edge page → Edge DNS)")
			}
			httpErr(w, code, err)
			return
		}
	}
	if err := s.store.PutAppsDomain(d); err != nil {
		httpErr(w, 500, err)
		return
	}
	s.emit(store.Event{Time: time.Now().UTC(), Type: "apps_domain_changed", Name: "apps-domain", User: who(r).Name, Detail: cond(dom == "", "apps domain off", "apps domain "+dom)})
	writeJSON(w, s.appsDomainOut(r.Context(), d, false))
}

// appsDomainReserved: flotila's own domain (the control plane job's
// flotila.domain tag) and status pages' domains must stay outside the
// apps domain, where any project may take a free name without a claim.
func (s *Server) appsDomainReserved(ctx context.Context, ad string) error {
	q := (&api.QueryOptions{AllowStale: true}).WithContext(ctx)
	if job, _, err := s.nomad.Jobs().Info("flotila", q); err == nil && job != nil {
		for _, tg := range job.TaskGroups {
			for _, sv := range tg.Services {
				for _, tag := range sv.Tags {
					if d, ok := strings.CutPrefix(tag, "flotila.domain="); ok && app.UnderAppsDomain(ad, strings.ToLower(d)) {
						return fmt.Errorf("flotila's own domain %s is under %s: pick an apps domain that covers nothing else", d, ad)
					}
				}
			}
		}
	}
	pages, err := s.store.ListStatusPages()
	if err != nil {
		return err
	}
	for _, p := range pages {
		if p.Domain != "" && app.UnderAppsDomain(ad, p.Domain) {
			return fmt.Errorf("status page %s uses %s under %s: move it first", p.Name, p.Domain, ad)
		}
	}
	return nil
}

// appsDomainClaimConflict: a project's claim (not grandfathered) on the
// apps domain or a name below it would contradict the cluster owning
// them; it must go first.
func (s *Server) appsDomainClaimConflict(ad string) error {
	all, err := s.store.AllDomainClaims()
	if err != nil {
		return err
	}
	for p, cs := range all {
		for _, c := range cs {
			if app.UnderAppsDomain(ad, c.Domain) && !c.Grandfathered {
				return fmt.Errorf("project %s claims %s: remove the claim first (names under the apps domain belong to the cluster)", p, c.Domain)
			}
		}
	}
	return nil
}

// addEdgeDNSWildcard adds *.<ad> to edge DNS's names (its credentials
// must see the zone).
func (s *Server) addEdgeDNSWildcard(ctx context.Context, ad, by string) error {
	d, err := s.store.GetEdgeDNS()
	if err != nil {
		return err
	}
	name := "*." + ad
	if slices.Contains(d.Names, name) {
		return nil
	}
	if len(d.Names) >= edgeDNSMaxNames {
		return fmt.Errorf("edge DNS keeps at most %d names", edgeDNSMaxNames)
	}
	p, err := edgedns.New(d.Provider, edgedns.Credentials{KeyID: d.KeyID, Token: d.Token})
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if _, err := p.Zone(ctx, name); err != nil {
		return fmt.Errorf("edge DNS: %w", err)
	}
	d.Names = append(d.Names, name)
	d.Updated, d.UpdatedBy = time.Now().UTC(), by
	if err := s.store.PutEdgeDNS(d); err != nil {
		return errors.New("edge DNS changed meanwhile; try again")
	}
	return nil
}

// GET /api/projects/{project}/apps-domain?environment=&name=&service=
// (viewer): the name a new or existing app's service would get, for the
// forms to fill in. {"domain": ""} when the cluster has no apps domain.
func (s *Server) suggestAppsDomain(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	project, env, name := r.PathValue("project"), q.Get("environment"), q.Get("name")
	svc := cmpOrStr(q.Get("service"), "web")
	ad := s.appsDomain()
	if ad == "" {
		writeJSON(w, map[string]string{"domain": "", "apps_domain": ""})
		return
	}
	for _, x := range [][2]string{{"environment", env}, {"app", name}} {
		if err := app.ValidSegment(x[0], x[1]); err != nil {
			httpErr(w, 422, err)
			return
		}
	}
	id := app.MakeID(project, env, name)
	old, err := s.store.Get(id)
	if err != nil {
		old = nil
	}
	others, err := s.otherApps(id)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	a := &app.App{ID: id, Project: project, Environment: env, Name: name}
	writeJSON(w, map[string]string{"domain": s.appsDomainName(a, old, svc, ad, others), "apps_domain": ad})
}

// checkAppsDomainHealth: the health check of the wildcard record.
func (s *Server) checkAppsDomainHealth(ctx context.Context) healthCheck {
	c := healthCheck{ID: "apps_domain", Category: "edge", Title: "Apps domain", Status: "ok", Docs: "/guide/domains#the-apps-domain"}
	d, err := s.store.GetAppsDomain()
	if err != nil {
		return unknownCheck(c.ID, c.Category, c.Title, err)
	}
	if d.Domain == "" {
		c.Finding = "not set: every web app needs a domain of its own"
		c.Hint = "set an apps domain on the Edge page so new apps get a URL at once"
		return c
	}
	dns := s.appsDomainDNSCheck(ctx, d.Domain)
	c.Finding = dns.Finding
	switch dns.Status {
	case "missing", "elsewhere":
		c.Status = "fail"
		c.Hint = "create the DNS record *." + d.Domain + " (A) with the edge nodes' public addresses, or let edge DNS keep it (Edge page)"
	case "unknown":
		c.Status = "warn"
	}
	return c
}
