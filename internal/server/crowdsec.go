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
	"net/netip"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/crowdsec"
	"github.com/pipozzz/flotila/internal/render"
	"github.com/pipozzz/flotila/internal/store"
)

// CrowdSec at the edge: a Local API job (decisions) and an agent on every
// edge node reading the edge's access logs; the edge's Caddy has a bouncer
// that blocks the addresses decided on. Turning it on writes the jobs'
// secrets, runs the jobs and gives the edge the bouncer key
// (CROWDSEC_API_KEY in its variable); the edge enables the bouncer and its
// access log once the LAPI is healthy in Consul, so the edge never waits on
// it. Turning it off goes the other way round.

var (
	// CrowdSecImage is the CrowdSec image of both jobs.
	CrowdSecImage = "crowdsecurity/crowdsec:v1.8.2"
	// CrowdSecAddr overrides the LAPI address (tests).
	CrowdSecAddr = ""
)

const crowdsecEdgeItem = "CROWDSEC_API_KEY"

// minEdgeImage is the first edge image with the bouncer (deploy/caddy/VERSION).
var (
	edgeTagRe    = regexp.MustCompile(`:(\d+)\.(\d+)-(\d+)$`)
	minEdgeImage = [3]int{2, 11, 3}
)

// edgeImageOK: false (with the image) when the edge runs a versioned image
// older than the first with the bouncer; custom tags are trusted.
func edgeImageOK(image string) bool {
	m := edgeTagRe.FindStringSubmatch(image)
	if m == nil {
		return true
	}
	for i := range 3 {
		n, _ := strconv.Atoi(m[i+1])
		if n != minEdgeImage[i] {
			return n > minEdgeImage[i]
		}
	}
	return true
}

func (s *Server) edgeImage(ctx context.Context) string {
	job, _, err := s.nomad.Jobs().Info(edgeJob, (&api.QueryOptions{AllowStale: true}).WithContext(ctx))
	if err != nil {
		return ""
	}
	for _, tg := range job.TaskGroups {
		for _, t := range tg.Tasks {
			if img, ok := t.Config["image"].(string); ok {
				return img
			}
		}
	}
	return ""
}

func secret() string {
	b := make([]byte, 24)
	rand.Read(b)
	return hex.EncodeToString(b)
}

var sysNS = &api.WriteOptions{Namespace: render.SystemNamespace}

// lapiAddr finds the running LAPI allocation's address.
func (s *Server) lapiAddr(ctx context.Context) (string, error) {
	if CrowdSecAddr != "" {
		return CrowdSecAddr, nil
	}
	q := (&api.QueryOptions{Namespace: render.SystemNamespace, AllowStale: true}).WithContext(ctx)
	allocs, _, err := s.nomad.Jobs().Allocations(render.CrowdSecLAPIJob, false, q)
	if err != nil {
		if isNotFound(err) {
			return "", errors.New("CrowdSec is not running")
		}
		return "", err
	}
	for _, st := range allocs {
		if st.ClientStatus != "running" {
			continue
		}
		a, _, err := s.nomad.Allocations().Info(st.ID, q)
		if err != nil || a.AllocatedResources == nil {
			continue
		}
		for _, p := range a.AllocatedResources.Shared.Ports {
			if p.Label == "lapi" {
				return net.JoinHostPort(p.HostIP, strconv.Itoa(p.Value)), nil
			}
		}
	}
	return "", errors.New("CrowdSec's Local API is not running yet")
}

// lapi is a client for the running LAPI.
func (s *Server) lapi(ctx context.Context) (*crowdsec.Client, error) {
	c, err := s.store.GetCrowdSec()
	if errors.Is(err, store.ErrNotFound) || (err == nil && !c.Enabled) {
		return nil, errors.New("CrowdSec is off")
	} else if err != nil {
		return nil, err
	}
	addr, err := s.lapiAddr(ctx)
	if err != nil {
		return nil, err
	}
	return &crowdsec.Client{URL: "http://" + addr, Password: c.Password}, nil
}

type crowdsecView struct {
	*store.CrowdSec
	EdgeImage   string   `json:"edge_image,omitempty"`
	EdgeImageOK bool     `json:"edge_image_ok"`
	YourAddress string   `json:"your_address,omitempty"`
	LAPI        string   `json:"lapi,omitempty"` // address, when running
	Healthy     bool     `json:"healthy"`
	Error       string   `json:"error,omitempty"`
	Agents      int      `json:"agents"`      // running
	EdgeNodes   int      `json:"edge_nodes"`  // agents wanted
	Collections []string `json:"collections"` // what the agents install
	Decisions   int      `json:"decisions"`
	Scenarios   []struct {
		Name   string `json:"name"`
		Alerts int    `json:"alerts"`
	} `json:"scenarios"` // alerts of the last 24 h by scenario
}

// getCrowdSec: GET /api/crowdsec, the setting and how it runs.
func (s *Server) getCrowdSec(w http.ResponseWriter, r *http.Request) {
	c, err := s.store.GetCrowdSec()
	if errors.Is(err, store.ErrNotFound) {
		c, err = &store.CrowdSec{Community: true, Allow: []string{}}, nil
	}
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	v := crowdsecView{CrowdSec: c, Collections: strings.Fields(render.CrowdSecCollections)}
	v.Scenarios = []struct {
		Name   string `json:"name"`
		Alerts int    `json:"alerts"`
	}{}
	if a := s.requestAddr(r); a.IsValid() {
		v.YourAddress = a.String()
	}
	v.EdgeImage = s.edgeImage(ctx)
	v.EdgeImageOK = edgeImageOK(v.EdgeImage)
	if !c.Enabled {
		writeJSON(w, v)
		return
	}
	q := (&api.QueryOptions{Namespace: render.SystemNamespace, AllowStale: true}).WithContext(ctx)
	if js, _, err := s.nomad.Jobs().Summary(render.CrowdSecAgentJob, q); err == nil {
		for _, tg := range js.Summary {
			v.Agents += tg.Running
		}
	}
	if nodes, err := s.edgeNodes(ctx); err == nil {
		v.EdgeNodes = len(nodes)
	}
	addr, err := s.lapiAddr(ctx)
	if err != nil {
		v.Error = err.Error()
		writeJSON(w, v)
		return
	}
	v.LAPI = addr
	cl := &crowdsec.Client{URL: "http://" + addr, Password: c.Password}
	ds, err := cl.Decisions(ctx)
	if err != nil {
		v.Error = "local API: " + err.Error()
		writeJSON(w, v)
		return
	}
	v.Healthy, v.Decisions = true, len(ds)
	if alerts, err := cl.Alerts(ctx, 24*time.Hour, 1000); err == nil {
		count := map[string]int{}
		for _, a := range alerts {
			count[a.Scenario]++
		}
		for n, k := range count {
			v.Scenarios = append(v.Scenarios, struct {
				Name   string `json:"name"`
				Alerts int    `json:"alerts"`
			}{n, k})
		}
		sort.Slice(v.Scenarios, func(i, j int) bool {
			if v.Scenarios[i].Alerts != v.Scenarios[j].Alerts {
				return v.Scenarios[i].Alerts > v.Scenarios[j].Alerts
			}
			return v.Scenarios[i].Name < v.Scenarios[j].Name
		})
	}
	writeJSON(w, v)
}

// normalizeCrowdSecAllow checks the addresses never blocked.
func normalizeCrowdSecAllow(in []string) ([]string, error) {
	list, err := normalizeAllowIPs(in)
	if err != nil {
		return nil, errors.New("allow" + strings.TrimPrefix(err.Error(), "allow_ips"))
	}
	out := []string{}
	for _, v := range list {
		p := netip.MustParsePrefix(v)
		if p.Bits() == 0 {
			return nil, fmt.Errorf("allow: %s is every address; turn CrowdSec off instead", v)
		}
		if p.IsSingleIP() {
			v = p.Addr().String()
		}
		out = append(out, v)
	}
	return out, nil
}

// allowOverlap is the entry of the never blocked list that v, an address or
// a range, shares addresses with ("": none).
func allowOverlap(allow []string, v string) string {
	p, err := parseAllowIP(v)
	if err != nil {
		return ""
	}
	for _, a := range allow {
		if q, err := parseAllowIP(a); err == nil && q.Overlaps(p) {
			return a
		}
	}
	return ""
}

// putCrowdSec: PUT /api/crowdsec {enabled, community, enroll_key, allow}.
// Omitted ones keep what is stored; an empty enroll_key does too, "-"
// removes it.
func (s *Server) putCrowdSec(w http.ResponseWriter, r *http.Request) {
	var b struct {
		Enabled   *bool     `json:"enabled"`
		Community *bool     `json:"community"`
		EnrollKey string    `json:"enroll_key"`
		Allow     *[]string `json:"allow"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&b); err != nil {
		httpErr(w, 400, err)
		return
	}
	if b.EnrollKey != "" && b.EnrollKey != "-" && !regexp.MustCompile(`^[A-Za-z0-9]{10,64}$`).MatchString(b.EnrollKey) {
		httpErr(w, 422, errors.New("enroll_key: the key from the CrowdSec console (app.crowdsec.net, Security Engines, Enroll)"))
		return
	}
	var allow []string
	if b.Allow != nil {
		var err error
		if allow, err = normalizeCrowdSecAllow(*b.Allow); err != nil {
			httpErr(w, 422, err)
			return
		}
	}
	c, err := s.store.GetCrowdSec()
	switch {
	case errors.Is(err, store.ErrNotFound):
		c = &store.CrowdSec{Community: true, Allow: []string{}}
	case err != nil:
		httpErr(w, 500, err)
		return
	}
	if b.Enabled != nil {
		c.Enabled = *b.Enabled
	}
	if b.Community != nil {
		c.Community = *b.Community
	}
	if b.Allow != nil {
		c.Allow = allow
	}
	switch b.EnrollKey {
	case "":
	case "-":
		c.EnrollKey = ""
	default:
		c.EnrollKey = b.EnrollKey
	}
	if c.EnrollKey != "" && !c.Community {
		httpErr(w, 422, errors.New("enroll_key: the console needs community (the Central API) on"))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), time.Minute)
	defer cancel()
	if c.Enabled {
		if img := s.edgeImage(ctx); !edgeImageOK(img) {
			httpErr(w, 422, fmt.Errorf("the edge runs %s, which has no CrowdSec bouncer: update the edge first (deploy/install.sh, edge image 2.11-3 or newer)", img))
			return
		}
	}
	if c.BouncerKey == "" {
		c.BouncerKey, c.Password = secret(), secret()
	}
	c.Updated, c.UpdatedBy = time.Now().UTC(), who(r).Name
	c.EnrollKeySet = c.EnrollKey != ""
	if err := s.store.PutCrowdSec(c); err != nil {
		httpErr(w, 409, errors.New("the CrowdSec setting changed meanwhile; try again"))
		return
	}
	if err := s.applyCrowdSec(c); err != nil {
		httpErr(w, 502, err)
		return
	}
	slog.Info("crowdsec", "enabled", c.Enabled, "community", c.Community, "allow", len(c.Allow), "by", who(r).Name)
	s.getCrowdSec(w, r)
}

// crowdsecJobs renders the Local API and agent jobs of the setting,
// stamped with their spec hash: after an upgrade the re-render
// (rerender.go) registers them again when this release renders them
// otherwise (the agents' groups per node since #589, a new image).
func crowdsecJobs(c *store.CrowdSec) []*api.Job {
	o := render.CrowdSecOpts{Image: CrowdSecImage, Community: c.Community}
	return []*api.Job{render.Stamp(render.CrowdSecLAPI(o)), render.Stamp(render.CrowdSecAgent(o))}
}

// applyCrowdSec makes the jobs and the edge match the setting.
func (s *Server) applyCrowdSec(c *store.CrowdSec) error {
	if !c.Enabled {
		// The edge drops the bouncer first, then the LAPI goes.
		if err := s.store.SetEdgeVar(crowdsecEdgeItem, ""); err != nil {
			return fmt.Errorf("edge variable: %w", err)
		}
		for _, id := range []string{render.CrowdSecAgentJob, render.CrowdSecLAPIJob} {
			if err := s.purgeJob(id, sysNS); err != nil {
				return fmt.Errorf("stop %s: %w", id, err)
			}
		}
		return nil
	}
	lapi := map[string]string{"BOUNCER_KEY_edge": c.BouncerKey, "AGENT_PASSWORD": c.Password}
	if c.EnrollKey != "" {
		lapi["ENROLL_KEY"] = c.EnrollKey
	}
	if err := s.store.PutJobVar(render.SystemNamespace, render.CrowdSecLAPIJob, lapi); err != nil {
		return fmt.Errorf("LAPI variable: %w", err)
	}
	if err := s.store.PutJobVar(render.SystemNamespace, render.CrowdSecAllowVar, map[string]string{"allow": strings.Join(c.Allow, "\n")}); err != nil {
		return fmt.Errorf("allowlist variable: %w", err)
	}
	if err := s.store.PutJobVar(render.SystemNamespace, render.CrowdSecAgentJob, map[string]string{"AGENT_PASSWORD": c.Password}); err != nil {
		return fmt.Errorf("agent variable: %w", err)
	}
	for _, j := range crowdsecJobs(c) {
		if _, _, err := s.nomad.Jobs().Register(j, sysNS); err != nil {
			return fmt.Errorf("run %s: %w", *j.ID, err)
		}
		s.noteJob(render.SystemNamespace, *j.ID, "platform", "crowdsec")
	}
	// The edge uses the bouncer once the LAPI is healthy (Consul).
	if err := s.store.SetEdgeVar(crowdsecEdgeItem, c.BouncerKey); err != nil {
		return fmt.Errorf("edge variable: %w", err)
	}
	return nil
}

func crowdsecErr(w http.ResponseWriter, err error) {
	var ae *crowdsec.APIError
	if errors.As(err, &ae) {
		httpErr(w, 502, err)
		return
	}
	httpErr(w, 503, err)
}

// crowdsecDecisions: GET /api/crowdsec/decisions, the addresses blocked
// now (by the agents and admins; not the community blocklist).
func (s *Server) crowdsecDecisions(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	cl, err := s.lapi(ctx)
	if err != nil {
		crowdsecErr(w, err)
		return
	}
	ds, err := cl.Decisions(ctx)
	if err != nil {
		crowdsecErr(w, err)
		return
	}
	writeJSON(w, ds)
}

// crowdsecAlerts: GET /api/crowdsec/alerts?since=24h (up to 7d).
func (s *Server) crowdsecAlerts(w http.ResponseWriter, r *http.Request) {
	since := 24 * time.Hour
	if v := r.URL.Query().Get("since"); v != "" {
		d, ok := logRanges[v]
		if !ok {
			httpErr(w, 400, errors.New("since: 15m, 1h, 6h, 24h or 7d"))
			return
		}
		since = d
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	cl, err := s.lapi(ctx)
	if err != nil {
		crowdsecErr(w, err)
		return
	}
	as, err := cl.Alerts(ctx, since, 200)
	if err != nil {
		crowdsecErr(w, err)
		return
	}
	writeJSON(w, as)
}

// crowdsecBan: POST /api/crowdsec/decisions {value, duration, reason}
// blocks an address or range by hand.
func (s *Server) crowdsecBan(w http.ResponseWriter, r *http.Request) {
	var b struct {
		Value    string `json:"value"`
		Duration string `json:"duration"`
		Reason   string `json:"reason"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&b); err != nil {
		httpErr(w, 400, err)
		return
	}
	scope := "Ip"
	if p, err := netip.ParsePrefix(b.Value); err == nil {
		scope, b.Value = "Range", p.Masked().String()
	} else if a, err := netip.ParseAddr(b.Value); err == nil {
		b.Value = a.String()
	} else {
		httpErr(w, 422, errors.New("value: an IP address or a range (CIDR)"))
		return
	}
	// The Local API would answer 201 and drop the decision.
	if c, err := s.store.GetCrowdSec(); err == nil {
		if a := allowOverlap(c.Allow, b.Value); a != "" {
			httpErr(w, 422, fmt.Errorf("value: %s is on the never blocked list (%s); take it off first", b.Value, a))
			return
		}
	}
	if b.Duration == "" {
		b.Duration = "24h"
	}
	d, err := time.ParseDuration(b.Duration)
	if err != nil || d < time.Minute || d > 365*24*time.Hour {
		httpErr(w, 422, errors.New("duration: e.g. 4h or 720h (1 minute to a year)"))
		return
	}
	b.Reason = strings.TrimSpace(b.Reason)
	if b.Reason == "" {
		b.Reason = "blocked by " + who(r).Name
	}
	if len(b.Reason) > 200 {
		httpErr(w, 422, errors.New("reason: at most 200 characters"))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	cl, err := s.lapi(ctx)
	if err != nil {
		crowdsecErr(w, err)
		return
	}
	if err := cl.Ban(ctx, scope, b.Value, d, b.Reason); err != nil {
		crowdsecErr(w, err)
		return
	}
	slog.Info("crowdsec: blocked", "value", b.Value, "for", d, "by", who(r).Name)
	w.WriteHeader(http.StatusCreated)
}

// crowdsecUnblock: DELETE /api/crowdsec/decisions/{id} unblocks that
// decision's address (every decision on it).
func (s *Server) crowdsecUnblock(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		httpErr(w, 400, errors.New("id: a decision ID"))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	cl, err := s.lapi(ctx)
	if err != nil {
		crowdsecErr(w, err)
		return
	}
	// The LAPI answers a delete of a decision already gone as done too.
	ds, err := cl.Decisions(ctx)
	if err != nil {
		crowdsecErr(w, err)
		return
	}
	i := slices.IndexFunc(ds, func(d crowdsec.Decision) bool { return d.ID == id })
	if i < 0 {
		httpErr(w, 404, errors.New("no such decision (expired or removed)"))
		return
	}
	// Unblock the address: several scenarios may have banned it.
	target := ds[i]
	for _, d := range ds {
		if d.Value == target.Value && d.Scope == target.Scope {
			if _, err := cl.Delete(ctx, d.ID); err != nil {
				crowdsecErr(w, err)
				return
			}
		}
	}
	slog.Info("crowdsec: unblocked", "value", target.Value, "by", who(r).Name)
	w.WriteHeader(http.StatusNoContent)
}
