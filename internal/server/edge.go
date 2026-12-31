package server

import (
	"bufio"
	"cmp"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/mail"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
)

// The Edge page: the edge's nodes, what it routes, the certificates it
// serves and its settings. The control plane has no Consul access (the
// routes are what it registers, from its own records; certificates are
// checked from the outside with a TLS handshake per domain against an edge
// node, the way a browser sees them).

type edgeNodeView struct {
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	Address     string    `json:"address"`
	PublicIP    string    `json:"public_ip,omitempty"`
	Status      string    `json:"status"`
	Draining    bool      `json:"draining,omitempty"`
	Healthy     bool      `json:"healthy"`
	Reason      string    `json:"reason,omitempty"`
	Alloc       string    `json:"alloc,omitempty"`
	AllocStatus string    `json:"alloc_status,omitempty"`
	JobVersion  uint64    `json:"job_version"`
	Started     time.Time `json:"started,omitzero"`
	Restarts    uint64    `json:"restarts"`
	LastEvent   string    `json:"last_event,omitempty"`
	LastEventAt time.Time `json:"last_event_at,omitzero"`
}

type edgeSettings struct {
	ACMEEmail       string   `json:"acme_email"`
	ACMEStaging     bool     `json:"acme_staging"`
	ACMECA          string   `json:"acme_ca,omitempty"`
	DNSProvider     string   `json:"dns_provider,omitempty"` // provider names only (no credentials)
	DNSZones        []string `json:"dns_zones"`              // zone=provider
	Wildcards       []string `json:"wildcards"`
	TrustedProxies  string   `json:"trusted_proxies"`
	ClientIPHeaders string   `json:"client_ip_headers"`
	CustomStorage   bool     `json:"custom_storage"`
	UnknownAppPage  bool     `json:"unknown_app_page"`
	AccessLog       bool     `json:"access_log"` // ACCESS_LOG (traffic analytics)
	CrowdSec        bool     `json:"crowdsec"`
	StatusDomains   []string `json:"status_domains"`
	Secrets         []string `json:"secrets"` // names of the other items (credentials)
}

// edgeKnownItems are the edge variable's settings; everything else is a
// credential exported to Caddy as env (deploy/jobs/edge.nomad.hcl).
var edgeKnownItems = []string{"ACME_EMAIL", "ACME_CA", "ACME_DNS", "DNS_ZONES", "WILDCARDS", "STORAGE",
	"TRUSTED_PROXIES", "CLIENT_IP_HEADERS", "UNKNOWN_APP_PAGE", "STATUS_DOMAINS", accessLogItem, crowdsecEdgeItem, adminAllowItem}

func fields(s string) []string {
	return strings.FieldsFunc(s, func(r rune) bool { return r == ' ' || r == ',' || r == '\n' || r == '\t' })
}

func newEdgeSettings(items map[string]string) edgeSettings {
	st := edgeSettings{ACMEEmail: items["ACME_EMAIL"], ACMECA: items["ACME_CA"], TrustedProxies: items["TRUSTED_PROXIES"],
		ClientIPHeaders: items["CLIENT_IP_HEADERS"], CustomStorage: items["STORAGE"] != "", UnknownAppPage: items["UNKNOWN_APP_PAGE"] != "",
		CrowdSec: items[crowdsecEdgeItem] != "", AccessLog: items[accessLogItem] == "true", Wildcards: fields(items["WILDCARDS"]), StatusDomains: fields(items["STATUS_DOMAINS"]),
		DNSZones: []string{}, Secrets: []string{}}
	st.ACMEStaging = strings.Contains(st.ACMECA, "staging")
	if p := strings.Fields(items["ACME_DNS"]); len(p) > 0 {
		st.DNSProvider = p[0]
	} else if items["CF_API_TOKEN"] != "" {
		st.DNSProvider = "cloudflare"
	}
	for _, l := range strings.Split(items["DNS_ZONES"], "\n") {
		if zone, prov, ok := strings.Cut(strings.TrimSpace(l), "="); ok {
			st.DNSZones = append(st.DNSZones, strings.TrimSpace(zone)+"="+cmp.Or(strings.Fields(prov)...))
		}
	}
	for k := range items {
		if !slices.Contains(edgeKnownItems, k) {
			st.Secrets = append(st.Secrets, k)
		}
	}
	slices.Sort(st.Secrets)
	return st
}

// edgeHTTPSPort is the edge job's https port (443 unless changed).
func edgeHTTPSPort(job *api.Job) int {
	port := 443
	if job == nil {
		return port
	}
	for _, tg := range job.TaskGroups {
		for _, nw := range tg.Networks {
			for _, p := range nw.ReservedPorts {
				if p.Label == "https" && p.Value > 0 {
					port = p.Value
				}
			}
		}
	}
	return port
}

func (s *Server) edgeState(ctx context.Context) (nodes []edgeNodeView, job *api.Job, err error) {
	q := (&api.QueryOptions{AllowStale: true}).WithContext(ctx)
	health, err := s.edgeNodes(ctx)
	if err != nil {
		return nil, nil, err
	}
	stubs, _, err := s.nomad.Nodes().List(q)
	if err != nil {
		return nil, nil, err
	}
	addr := map[string]*api.NodeListStub{}
	for _, st := range stubs {
		addr[st.ID] = st
	}
	job, _, err = s.nomad.Jobs().Info(edgeJob, q)
	if err != nil && !isNotFound(err) {
		return nil, nil, err
	}
	allocs, _, err := s.nomad.Jobs().Allocations(edgeJob, false, q)
	if err != nil && !isNotFound(err) {
		return nil, nil, err
	}
	latest := map[string]*api.AllocationListStub{} // node -> its newest edge allocation
	for _, a := range allocs {
		if a.TaskGroup == edgeProbeGroup { // uptime checks (edgechecks.go)
			continue
		}
		if cur := latest[a.NodeID]; cur == nil || a.CreateTime > cur.CreateTime {
			latest[a.NodeID] = a
		}
	}
	nodes = []edgeNodeView{}
	for _, h := range health {
		v := edgeNodeView{ID: h.ID, Name: h.Name, PublicIP: h.PublicIP, Healthy: h.Healthy, Reason: h.Reason}
		if st := addr[h.ID]; st != nil {
			v.Address, v.Status, v.Draining = st.Address, st.Status, st.Drain
		}
		if a := latest[h.ID]; a != nil {
			v.Alloc, v.AllocStatus, v.JobVersion = a.ID, a.ClientStatus, a.JobVersion
			if ts := a.TaskStates["caddy"]; ts != nil {
				v.Started, v.Restarts = ts.StartedAt, ts.Restarts
				if n := len(ts.Events); n > 0 {
					e := ts.Events[n-1]
					v.LastEvent, v.LastEventAt = cmp.Or(e.DisplayMessage, e.Type), time.Unix(0, e.Time)
					if strings.HasPrefix(v.LastEvent, "Template successfully ran script") {
						v.LastEvent = "Configuration reloaded" // new routes, certificates or settings
					}
				}
			}
		}
		nodes = append(nodes, v)
	}
	slices.SortFunc(nodes, func(a, b edgeNodeView) int { return strings.Compare(a.Name, b.Name) })
	return nodes, job, nil
}

// getEdge: GET /api/edge.
func (s *Server) getEdge(w http.ResponseWriter, r *http.Request) {
	nodes, job, err := s.edgeState(r.Context())
	if err != nil {
		httpErr(w, 502, err)
		return
	}
	items, err := s.store.EdgeVarItems()
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	out := map[string]any{"nodes": nodes, "installed": job != nil, "https_port": edgeHTTPSPort(job),
		"settings": newEdgeSettings(items), "geo": jobGeo(job)}
	if job != nil {
		img := s.edgeImage(r.Context())
		out["image"], out["job_version"], out["status"] = img, job.Version, job.Status
		if m := edgeTagRe.FindStringSubmatch(img); m != nil {
			out["image_version"] = fmt.Sprintf("%s.%s-%s", m[1], m[2], m[3])
		}
	}
	writeJSON(w, out)
}

// ---------- routes ----------

type edgeRoute struct {
	Domain      string `json:"domain"`
	Path        string `json:"path,omitempty"` // the service's prefix of the domain (app.Service.Path)
	StripPrefix bool   `json:"strip_prefix,omitempty"`
	Kind        string `json:"kind"` // app | redirect | status
	App         string `json:"app,omitempty"`
	Project     string `json:"project,omitempty"`
	Environment string `json:"environment,omitempty"`
	Service     string `json:"service,omitempty"`
	Port        int    `json:"port,omitempty"`
	Target      string `json:"target,omitempty"` // redirect: the domain it goes to; status: the page
	AllowIPs    int    `json:"allow_ips,omitempty"`
	BasicAuth   int    `json:"basic_auth_users,omitempty"`
	SignIn      bool   `json:"sign_in,omitempty"` // flotila's sign-in in front
	Maintenance bool   `json:"maintenance,omitempty"`
	ErrorPages  int    `json:"error_pages,omitempty"`
	// RateLimit is "<requests>/<window>" (rate_limit); Limited the 429
	// answers for the domain in the last hour (edge metrics; also counts
	// 429s of the app itself), -1 when they cannot be read.
	RateLimit string `json:"rate_limit,omitempty"`
	Limited   int    `json:"rate_limited_1h,omitempty"`
	WAF       string `json:"waf,omitempty"` // "<mode>/<paranoia>" (waf)
	Running   int    `json:"running"`
	Count     int    `json:"count"`
	Wildcard  string `json:"wildcard,omitempty"` // served with this wildcard certificate
	Conflict  bool   `json:"conflict,omitempty"` // another route claims the domain (and path)
	// Headers counts the response headers the edge sets or removes
	// (headers, the security preset's included); Security: the preset.
	Headers  int  `json:"headers,omitempty"`
	Security bool `json:"security_headers,omitempty"`
	// CORS: the origins the edge answers cross-origin requests for (cors).
	CORS []string `json:"cors,omitempty"`
	// Redirects and Rewrites: the path rules at the edge (redirects,
	// rewrites), in the order they apply.
	Redirects []app.EdgeRedirect `json:"redirects,omitempty"`
	Rewrites  []app.EdgeRewrite  `json:"rewrites,omitempty"`
	// Limits: the request body limit and proxy timeouts (limits).
	Limits *app.Limits `json:"limits,omitempty"`
	// Cache: the HTTP cache at the edge, when on (cache).
	Cache *app.Cache `json:"cache,omitempty"`
	// ClientAuth: the client certificate mode (require, verify_if_given)
	// and ClientCAs the number of CA certificates (client_auth).
	ClientAuth string `json:"client_auth,omitempty"`
	ClientCAs  int    `json:"client_cas,omitempty"`
	// Geo: the country rule, "allow DE AT" or "deny RU" (geo).
	Geo string `json:"geo,omitempty"`
}

type tcpRoute struct {
	Port        int    `json:"port"`     // on every edge node
	Protocol    string `json:"protocol"` // tcp or udp
	App         string `json:"app"`
	Project     string `json:"project"`
	Environment string `json:"environment"`
	Service     string `json:"service"`
	Extra       string `json:"extra_port,omitempty"` // the extra port it publishes
	Target      int    `json:"target_port"`
	AllowIPs    int    `json:"allow_ips,omitempty"`
	Running     int    `json:"running"`
	Count       int    `json:"count"`
}

func wildcardFor(domain string, wilds []string) string {
	for _, w := range wilds {
		if base, ok := strings.CutPrefix(w, "*."); ok && strings.HasSuffix(domain, "."+base) &&
			!strings.Contains(strings.TrimSuffix(domain, "."+base), ".") {
			return w
		}
	}
	return ""
}

func (s *Server) edgeRoutes(ctx context.Context) ([]edgeRoute, []tcpRoute, error) {
	names, err := s.store.List()
	if err != nil {
		return nil, nil, err
	}
	items, _ := s.store.EdgeVarItems()
	wilds := fields(items["WILDCARDS"])
	routes, tcp := []edgeRoute{}, []tcpRoute{}
	q := (&api.QueryOptions{AllowStale: true}).WithContext(ctx)
	for _, n := range names {
		a, err := s.store.Get(n)
		if err != nil {
			continue
		}
		running := map[string]int{}
		if js, _, err := s.nomad.Jobs().Summary(n, q); err == nil {
			for g, sum := range js.Summary {
				running[g] = sum.Running
			}
		}
		for _, sv := range a.Services {
			for _, p := range sv.EdgePorts() {
				tcp = append(tcp, tcpRoute{Port: p.Port, Protocol: p.Proto, App: a.ID, Project: a.Project, Environment: a.Environment, Service: sv.Name,
					Extra: p.Extra, Target: p.Target, AllowIPs: len(sv.AllowIPs), Running: running[sv.Name], Count: sv.Count})
			}
			if sv.Layer4() {
				continue
			}
			for _, d := range sv.Domains {
				rt := edgeRoute{Domain: d, Path: sv.Path, StripPrefix: sv.StripPrefix, Kind: "app", App: a.ID, Project: a.Project, Environment: a.Environment, Service: sv.Name,
					Port: sv.Port, AllowIPs: len(sv.AllowIPs), BasicAuth: len(sv.BasicAuth), SignIn: sv.SignIn != nil, ErrorPages: len(sv.ErrorPages),
					Maintenance: sv.Maintenance != nil && sv.Maintenance.Enabled, Running: running[sv.Name], Count: sv.Count}
				if rl := sv.RateLimit; rl != nil {
					rt.RateLimit = fmt.Sprintf("%d/%s", rl.Requests, rl.Per)
				}
				if wf := sv.WAF; wf != nil {
					rt.WAF = fmt.Sprintf("%s/%d", wf.Mode, wf.Level())
				}
				if h := sv.Headers; h != nil {
					rt.Headers, rt.Security = len(h.Ops()), h.Security != nil
				}
				if c := sv.CORS; c != nil {
					rt.CORS = c.Origins
				}
				rt.Redirects, rt.Rewrites, rt.Limits = sv.Redirects, sv.Rewrites, sv.Limits
				if sv.Cache.On() {
					rt.Cache = sv.Cache
				}
				if ca := sv.ClientAuth; ca != nil {
					rt.ClientAuth, rt.ClientCAs = ca.Mode, len(ca.Certificates())
				}
				rt.Geo = sv.Geo.Edge()
				routes = append(routes, rt)
			}
			if len(sv.Domains) > 0 {
				for _, from := range sv.RedirectFrom {
					routes = append(routes, edgeRoute{Domain: from, Kind: "redirect", App: a.ID, Project: a.Project,
						Environment: a.Environment, Service: sv.Name, Target: sv.Domains[0], Running: running[sv.Name], Count: sv.Count})
				}
			}
		}
	}
	if pages, err := s.store.ListStatusPages(); err == nil {
		for _, p := range pages {
			if p.Domain != "" {
				routes = append(routes, edgeRoute{Domain: p.Domain, Kind: "status", Project: p.Project, Target: p.Name})
			}
		}
	}
	s.rateLimited(ctx, routes)
	// Services share a domain at distinct paths; a redirect takes a whole
	// domain. Status page domains yield to apps at the edge; anything else
	// twice is a mistake.
	seen, sites := map[string]int{}, map[string]map[string]bool{}
	for _, rt := range routes {
		key := app.Route{Domain: rt.Domain, Path: rt.Path}.Key()
		seen[key]++
		if sites[rt.Domain] == nil {
			sites[rt.Domain] = map[string]bool{}
		}
		sites[rt.Domain][rt.Kind] = true
	}
	for i := range routes {
		rt := &routes[i]
		rt.Wildcard = wildcardFor(rt.Domain, wilds)
		switch rt.Kind {
		case "app":
			rt.Conflict = seen[app.Route{Domain: rt.Domain, Path: rt.Path}.Key()] > 1 || sites[rt.Domain]["redirect"]
		case "redirect":
			rt.Conflict = seen[rt.Domain] > 1 || sites[rt.Domain]["app"]
		}
	}
	slices.SortFunc(routes, func(a, b edgeRoute) int {
		return cmp.Or(strings.Compare(a.Domain, b.Domain), strings.Compare(a.Kind, b.Kind), strings.Compare(a.Path, b.Path))
	})
	slices.SortFunc(tcp, func(a, b tcpRoute) int { return a.Port - b.Port })
	return routes, tcp, nil
}

// getEdgeRoutes: GET /api/edge/routes.
func (s *Server) getEdgeRoutes(w http.ResponseWriter, r *http.Request) {
	routes, tcp, err := s.edgeRoutes(r.Context())
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	writeJSON(w, map[string]any{"routes": routes, "tcp": tcp})
}

// ---------- certificates ----------

type certView struct {
	Domain      string    `json:"domain"`
	Status      string    `json:"status"`                   // ok | expiring | expired | untrusted | mismatch | missing | pending (an upload not served yet)
	Source      string    `json:"source"`                   // acme | uploaded (server/certs.go)
	CertID      string    `json:"certificate_id,omitempty"` // uploaded: which one
	Fingerprint string    `json:"fingerprint,omitempty"`    // SHA-256 of the served leaf, hex
	Issuer      string    `json:"issuer,omitempty"`
	Subject     string    `json:"subject,omitempty"`
	NotAfter    time.Time `json:"not_after,omitzero"`
	DaysLeft    int       `json:"days_left"`
	Error       string    `json:"error,omitempty"`
	ACMEError   string    `json:"acme_error,omitempty"` // the edge's last certificate error for the domain
	ACMEAt      time.Time `json:"acme_error_at,omitzero"`
}

const certExpiringDays = 14

// probeCert does a TLS handshake with addr for domain and judges the
// certificate the way a browser would (roots: the system's; nil = system).
func probeCert(ctx context.Context, addr, domain string, roots *x509.CertPool, now time.Time) certView {
	v := certView{Domain: domain}
	d := &tls.Dialer{NetDialer: &net.Dialer{Timeout: 4 * time.Second}, Config: &tls.Config{ServerName: domain, InsecureSkipVerify: true}}
	ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	c, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		v.Status, v.Error = "missing", err.Error()
		return v
	}
	defer c.Close()
	certs := c.(*tls.Conn).ConnectionState().PeerCertificates
	if len(certs) == 0 {
		v.Status, v.Error = "missing", "no certificate"
		return v
	}
	leaf := certs[0]
	sum := sha256.Sum256(leaf.Raw)
	v.Fingerprint = hex.EncodeToString(sum[:])
	v.Issuer = cmp.Or(leaf.Issuer.CommonName, strings.Join(leaf.Issuer.Organization, ", "))
	v.Subject, v.NotAfter = leaf.Subject.CommonName, leaf.NotAfter.UTC()
	v.DaysLeft = int(leaf.NotAfter.Sub(now).Hours() / 24)
	inter := x509.NewCertPool()
	for _, c := range certs[1:] {
		inter.AddCert(c)
	}
	switch _, verr := leaf.Verify(x509.VerifyOptions{DNSName: domain, Roots: roots, Intermediates: inter, CurrentTime: now}); {
	case leaf.VerifyHostname(domain) != nil:
		v.Status, v.Error = "mismatch", fmt.Sprintf("the certificate is for %s", strings.Join(leaf.DNSNames, ", "))
	case now.After(leaf.NotAfter):
		v.Status = "expired"
	case verr != nil:
		v.Status, v.Error = "untrusted", verr.Error()
	case v.DaysLeft < certExpiringDays:
		v.Status = "expiring"
	default:
		v.Status = "ok"
	}
	return v
}

// judgeUploaded judges a domain served with an uploaded certificate:
// trust is its uploader's business (a company CA), so only whether the
// edge serves it yet, and its expiry.
func judgeUploaded(v *certView, c *app.Certificate, now time.Time) {
	v.Source, v.CertID = "uploaded", c.ID
	switch {
	case v.Status == "missing":
	case v.Fingerprint != c.Fingerprint:
		v.Status, v.Error = "pending", "the edge does not serve the uploaded certificate yet (it reloads in moments; an edge job from before uploaded certificates needs an update on the Components page)"
	case now.After(c.NotAfter):
		v.Status, v.Error = "expired", ""
	case c.DaysLeft(now) < certExpiringDays:
		v.Status, v.Error = "expiring", ""
	default:
		v.Status, v.Error = "ok", ""
	}
}

type acmeErr struct {
	At  time.Time
	Msg string
}

// caddyCertErrors finds the newest certificate error per domain in Caddy's
// JSON log lines (loggers tls.obtain, tls.issuance.acme, ...).
func caddyCertErrors(log string) map[string]acmeErr {
	out := map[string]acmeErr{}
	sc := bufio.NewScanner(strings.NewReader(log))
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		line := sc.Bytes()
		if len(line) == 0 || line[0] != '{' {
			continue
		}
		var e struct {
			Level  string   `json:"level"`
			TS     float64  `json:"ts"`
			Logger string   `json:"logger"`
			Msg    string   `json:"msg"`
			ID     string   `json:"identifier"`
			IDs    []string `json:"identifiers"`
			Err    string   `json:"error"`
		}
		if json.Unmarshal(line, &e) != nil || e.Level != "error" || !strings.HasPrefix(e.Logger, "tls") {
			continue
		}
		msg := e.Msg
		if e.Err != "" {
			msg += ": " + e.Err
		}
		at := time.Unix(int64(e.TS), 0).UTC()
		for _, id := range append(e.IDs, e.ID) {
			if id != "" {
				out[id] = acmeErr{at, truncate(msg, 400)}
			}
		}
	}
	return out
}

// edgeLog reads the end of an edge allocation's stderr (Caddy's log).
func (s *Server) edgeLog(ctx context.Context, alloc string, n int64) string {
	al, _, err := s.nomad.Allocations().Info(alloc, (&api.QueryOptions{AllowStale: true}).WithContext(ctx))
	if err != nil {
		return ""
	}
	cancel := make(chan struct{})
	defer close(cancel)
	frames, errs := s.nomad.AllocFS().Logs(al, false, "caddy", "stderr", api.OriginEnd, n, cancel, nil)
	var b strings.Builder
	for {
		select {
		case f, ok := <-frames:
			if !ok {
				return b.String()
			}
			b.Write(f.Data)
		case <-errs:
			return b.String()
		case <-time.After(3 * time.Second): // an idle stream never closes
			return b.String()
		case <-ctx.Done():
			return b.String()
		}
	}
}

type certCache struct {
	certMu sync.Mutex
	certAt time.Time
	certs  map[string]any
}

const certCacheFor = 2 * time.Minute

// getEdgeCertificates: GET /api/edge/certificates[?refresh=true].
func (s *Server) getEdgeCertificates(w http.ResponseWriter, r *http.Request) {
	s.certMu.Lock()
	defer s.certMu.Unlock() // one check at a time; others wait for its result
	if s.certs != nil && time.Since(s.certAt) < certCacheFor && r.URL.Query().Get("refresh") != "true" {
		writeJSON(w, s.certs)
		return
	}
	ctx := r.Context()
	nodes, job, err := s.edgeState(ctx)
	if err != nil {
		httpErr(w, 502, err)
		return
	}
	routes, _, err := s.edgeRoutes(ctx)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	var domains []string
	for _, rt := range routes {
		if !slices.Contains(domains, rt.Domain) {
			domains = append(domains, rt.Domain)
		}
	}
	out := map[string]any{"checked": time.Now().UTC(), "certificates": []certView{}}
	i := slices.IndexFunc(nodes, func(n edgeNodeView) bool { return n.Healthy && n.Address != "" })
	if i < 0 {
		out["error"] = "no healthy edge node to ask"
		writeJSON(w, out)
		return
	}
	node := nodes[i]
	out["node"] = node.Name
	out["certificates"] = s.probeDomains(ctx, node, job, domains)
	s.certs, s.certAt = out, time.Now()
	writeJSON(w, out)
}

// probeDomains judges the certificates the edge node serves for domains:
// a handshake each (eight at a time), uploaded certificates by their own
// rules, and Caddy's newest ACME error for a domain that is not ok.
func (s *Server) probeDomains(ctx context.Context, node edgeNodeView, job *api.Job, domains []string) []certView {
	addr := net.JoinHostPort(node.Address, strconv.Itoa(edgeHTTPSPort(job)))
	errs := caddyCertErrors(s.edgeLog(ctx, node.Alloc, 512<<10))
	uploaded, _ := s.store.Certificates("")
	sites := app.CertSites(uploaded)
	certs := make([]certView, len(domains))
	sem := make(chan struct{}, 8)
	var wg sync.WaitGroup
	now := time.Now()
	for i, d := range domains {
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer func() { <-sem; wg.Done() }()
			v := probeCert(ctx, addr, d, nil, now)
			v.Source = "acme"
			if c := app.CertFor(sites, d); c != nil {
				judgeUploaded(&v, c, now)
			}
			if e, ok := errs[d]; ok && v.Status != "ok" && v.Source == "acme" {
				v.ACMEError, v.ACMEAt = e.Msg, e.At
			}
			certs[i] = v
		}()
	}
	wg.Wait()
	return certs
}

// ---------- settings ----------

var headerNameRe = regexp.MustCompile(`^[A-Za-z0-9-]{1,64}$`)

func validTrustedProxies(v string) error {
	for _, f := range fields(v) {
		if f == "private_ranges" {
			continue
		}
		if _, _, err := net.ParseCIDR(f); err != nil && net.ParseIP(f) == nil {
			return fmt.Errorf("trusted_proxies: %q is not an IP, CIDR range or private_ranges", f)
		}
	}
	return nil
}

// putEdgeSettings: PUT /api/edge/settings {"acme_email","trusted_proxies",
// "client_ip_headers","access_log","geo_db_url","geo_db_sha256"} (omitted =
// unchanged, "" = removed). The edge re-renders its configuration and
// reloads; a new country database re-registers the edge job.
func (s *Server) putEdgeSettings(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ACMEEmail       *string `json:"acme_email"`
		TrustedProxies  *string `json:"trusted_proxies"`
		ClientIPHeaders *string `json:"client_ip_headers"`
		AccessLog       *bool   `json:"access_log"`
		// The country database (edgegeo.go): both together, URL "" removes it.
		// geo_db "dbip" takes DB-IP's current file and keeps it current.
		GeoDB       string  `json:"geo_db"`
		GeoDBURL    *string `json:"geo_db_url"`
		GeoDBSHA256 *string `json:"geo_db_sha256"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&body); err != nil {
		httpErr(w, 400, err)
		return
	}
	set := map[string]string{}
	if body.ACMEEmail != nil {
		e := strings.TrimSpace(*body.ACMEEmail)
		if a, err := mail.ParseAddress(e); e != "" && (err != nil || a.Address != e) {
			httpErr(w, 422, errors.New("acme_email: an email address"))
			return
		}
		set["ACME_EMAIL"] = e
	}
	if body.TrustedProxies != nil {
		v := strings.Join(fields(*body.TrustedProxies), " ")
		if err := validTrustedProxies(v); err != nil {
			httpErr(w, 422, err)
			return
		}
		set["TRUSTED_PROXIES"] = v
	}
	if body.ClientIPHeaders != nil {
		hs := fields(*body.ClientIPHeaders)
		for _, h := range hs {
			if !headerNameRe.MatchString(h) {
				httpErr(w, 422, fmt.Errorf("client_ip_headers: %q is not a header name", h))
				return
			}
		}
		set["CLIENT_IP_HEADERS"] = strings.Join(hs, " ")
	}
	if body.AccessLog != nil {
		set[accessLogItem] = ""
		if *body.AccessLog {
			set[accessLogItem] = "true"
		}
		addAuditNote(r, fmt.Sprintf("access log %v", *body.AccessLog))
	}
	switch {
	case body.GeoDB == "":
	case body.GeoDB != "dbip" || body.GeoDBURL != nil:
		httpErr(w, 422, errors.New(`geo_db: "dbip" (without geo_db_url), or geo_db_url and geo_db_sha256 for another file`))
		return
	default:
		u, sum, err := latestDBIP(r.Context(), time.Now())
		if err != nil {
			httpErr(w, 502, err)
			return
		}
		body.GeoDBURL, body.GeoDBSHA256 = &u, &sum
	}
	if body.GeoDBURL != nil {
		code, err := s.setEdgeGeo(r.Context(), *body.GeoDBURL, deref(body.GeoDBSHA256), who(r).Name)
		if err != nil {
			httpErr(w, code, err)
			return
		}
		addAuditNote(r, "country database "+cmp.Or(strings.TrimSpace(*body.GeoDBURL), "removed"))
	}
	for _, k := range []string{"ACME_EMAIL", "TRUSTED_PROXIES", "CLIENT_IP_HEADERS", accessLogItem} {
		if v, ok := set[k]; ok {
			if err := s.store.SetEdgeVar(k, v); err != nil {
				httpErr(w, 500, err)
				return
			}
		}
	}
	items, err := s.store.EdgeVarItems()
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	writeJSON(w, newEdgeSettings(items))
}

// rateLimited fills in the 429 answers of the last hour for routes with
// a rate limit, from the edge's metrics in the autoscaler's Prometheus.
func (s *Server) rateLimited(ctx context.Context, routes []edgeRoute) {
	var has bool
	for _, rt := range routes {
		has = has || rt.RateLimit != ""
	}
	if !has {
		return
	}
	got := map[string]int{}
	prom, err := s.prometheus()
	var res []promSample
	if err == nil {
		res, err = promQuery(ctx, prom, `sum by (host) (increase(caddy_http_request_duration_seconds_count{handler="subroute",code="429"}[1h]))`)
	}
	for _, x := range res {
		got[strings.ToLower(x.Metric["host"])] = int(x.Value + 0.5)
	}
	for i := range routes {
		if routes[i].RateLimit == "" {
			continue
		}
		if err != nil {
			routes[i].Limited = -1
		} else {
			routes[i].Limited = got[strings.ToLower(routes[i].Domain)]
		}
	}
}
