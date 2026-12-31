package server

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/edgedns"
	"github.com/pipozzz/flotila/internal/store"
)

// Edge DNS: A records (one or more names) that list the public addresses of
// the healthy edge nodes, kept up to date through the DNS provider's API.
// Point app domains at such a name (CNAME, or use an apex name directly),
// and a dead edge node drops out of DNS without a floating IP.
//
// An edge node is healthy when Nomad has it ready, the edge (flotila-edge)
// runs on it and its HTTPS port answers from the control plane. Its public
// address is node meta flotila_public_ip (bootstrap.sh sets it).

const (
	edgeJob          = "flotila-edge"
	publicIPMeta     = "flotila_public_ip"
	edgeDNSLease     = 2 * time.Minute
	edgeDNSMaxNames  = 10
	edgeDNSDefaultTT = 60
)

var hostnameRe = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]{2,63}$`)

// edgeProbe checks that an address answers (a TCP connect); tests replace it.
var edgeProbe = func(ctx context.Context, addr string) error {
	d := net.Dialer{Timeout: 3 * time.Second}
	c, err := d.DialContext(ctx, "tcp", addr)
	if err == nil {
		c.Close()
	}
	return err
}

func edgeDNSView(d *store.EdgeDNS) *store.EdgeDNS {
	v := *d
	v.Token = ""
	if v.Status.Nodes == nil {
		v.Status.Nodes = []edgedns.Node{}
	}
	if v.Status.Records == nil {
		v.Status.Records = map[string][]string{}
	}
	return &v
}

func (s *Server) getEdgeDNS(w http.ResponseWriter, r *http.Request) {
	d, err := s.store.GetEdgeDNS()
	if errors.Is(err, store.ErrNotFound) {
		httpErr(w, 404, errors.New("edge DNS is not set up"))
		return
	} else if err != nil {
		httpErr(w, 500, err)
		return
	}
	writeJSON(w, edgeDNSView(d))
}

// dnsErr: credentials refused are the caller's problem (422), a missing
// zone too, anything else the provider's (502).
func dnsErr(w http.ResponseWriter, err error) {
	var nz *edgedns.NoZoneError
	switch {
	case edgedns.Unauthorized(err):
		httpErr(w, 422, fmt.Errorf("token: the provider did not accept the credentials (%v)", err))
	case errors.As(err, &nz):
		httpErr(w, 422, err)
	default:
		httpErr(w, 502, err)
	}
}

// tokenHelp says what credentials each provider needs.
var tokenHelp = map[string]string{
	"cloudflare":   "a Cloudflare API token with Zone:Read and DNS:Edit on the names' zones",
	"route53":      "an AWS secret access key (key_id: its access key ID) allowed route53:ListHostedZonesByName, ListResourceRecordSets and ChangeResourceRecordSets",
	"hetzner":      "a Hetzner Cloud API token (read and write) of the project with the zones",
	"digitalocean": "a DigitalOcean API token with domain read and update scopes",
}

// putEdgeDNS: PUT /api/edge/dns {provider, key_id, token, names, ttl,
// enabled}. An empty token keeps the stored one (same provider and key).
// The credentials must see a zone for every name.
func (s *Server) putEdgeDNS(w http.ResponseWriter, r *http.Request) {
	var b store.EdgeDNS
	b.Enabled = true
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&b); err != nil {
		httpErr(w, 400, err)
		return
	}
	if b.Provider == "" {
		b.Provider = "cloudflare"
	}
	if _, ok := edgedns.Providers[b.Provider]; !ok {
		httpErr(w, 422, errors.New("provider: cloudflare, route53, hetzner or digitalocean"))
		return
	}
	b.KeyID = strings.TrimSpace(b.KeyID)
	if b.Provider != "route53" {
		b.KeyID = ""
	} else if b.KeyID == "" || len(b.KeyID) > 128 || strings.ContainsAny(b.KeyID, " /") {
		httpErr(w, 422, errors.New("key_id: the AWS access key ID (AKIA…)"))
		return
	}
	if len(b.Token) > 256 {
		httpErr(w, 422, errors.New("token: too long"))
		return
	}
	if b.TTL == 0 {
		b.TTL = edgeDNSDefaultTT
	}
	if b.TTL < 30 || b.TTL > 86400 {
		httpErr(w, 422, errors.New("ttl: 30 to 86400 seconds (60 lets a dead node drop out within about two minutes)"))
		return
	}
	if len(b.Names) == 0 || len(b.Names) > edgeDNSMaxNames {
		httpErr(w, 422, fmt.Errorf("names: 1 to %d host names, e.g. edge.example.com", edgeDNSMaxNames))
		return
	}
	seen := map[string]bool{}
	for i, n := range b.Names {
		n = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(n)), ".")
		if !hostnameRe.MatchString(strings.TrimPrefix(n, "*.")) || len(n) > 253 { // *.<apps domain> too
			httpErr(w, 422, fmt.Errorf("names: %q is not a host name", b.Names[i]))
			return
		}
		if seen[n] {
			httpErr(w, 422, fmt.Errorf("names: %s twice", n))
			return
		}
		seen[n] = true
		b.Names[i] = n
	}
	old, err := s.store.GetEdgeDNS()
	switch {
	case err == nil:
	case errors.Is(err, store.ErrNotFound):
		old = &store.EdgeDNS{}
	default:
		httpErr(w, 500, err)
		return
	}
	// The stored token only for the same provider (and key).
	token := ""
	if old.Provider == b.Provider && old.KeyID == b.KeyID {
		token = old.Token
	}
	if b.Token != "" {
		token = b.Token
	}
	if token == "" {
		httpErr(w, 422, errors.New("token: "+tokenHelp[b.Provider]))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	p, err := edgedns.New(b.Provider, edgedns.Credentials{KeyID: b.KeyID, Token: token})
	if err != nil {
		httpErr(w, 422, err)
		return
	}
	for _, n := range b.Names {
		if _, err := p.Zone(ctx, n); err != nil {
			dnsErr(w, err)
			return
		}
	}
	old.Provider, old.KeyID, old.Token, old.TokenSet = b.Provider, b.KeyID, token, true
	old.Names, old.TTL, old.Enabled = b.Names, b.TTL, b.Enabled
	old.Updated, old.UpdatedBy = time.Now().UTC(), who(r).Name
	// Records of names no longer listed stay as they are (they may be in use).
	for n := range old.Status.Records {
		if !slices.Contains(old.Names, n) {
			delete(old.Status.Records, n)
		}
	}
	if err := s.store.PutEdgeDNS(old); err != nil {
		httpErr(w, 409, errors.New("edge DNS changed meanwhile; try again"))
		return
	}
	writeJSON(w, edgeDNSView(old))
}

// deleteEdgeDNS stops managing the records; they stay in DNS as they are.
func (s *Server) deleteEdgeDNS(w http.ResponseWriter, r *http.Request) {
	if _, err := s.store.GetEdgeDNS(); errors.Is(err, store.ErrNotFound) {
		httpErr(w, 404, errors.New("edge DNS is not set up"))
		return
	}
	if err := s.store.DeleteEdgeDNS(); err != nil {
		httpErr(w, 500, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// syncEdgeDNSNow: POST /api/edge/dns/sync checks the nodes and updates the
// records now (not waiting for the loop), and answers with the result.
func (s *Server) syncEdgeDNSNow(w http.ResponseWriter, r *http.Request) {
	d, err := s.store.GetEdgeDNS()
	if errors.Is(err, store.ErrNotFound) {
		httpErr(w, 404, errors.New("edge DNS is not set up"))
		return
	} else if err != nil {
		httpErr(w, 500, err)
		return
	}
	now := time.Now().UTC()
	if d.Owner != replicaID && now.Before(d.LeaseUntil) {
		httpErr(w, 409, errors.New("a sync is running; try again in a moment"))
		return
	}
	d.Owner, d.LeaseUntil = replicaID, now.Add(edgeDNSLease)
	if err := s.store.PutEdgeDNS(d); err != nil {
		httpErr(w, 409, errors.New("edge DNS changed meanwhile; try again"))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), time.Minute)
	defer cancel()
	s.syncEdgeDNS(ctx, d)
	d.LeaseUntil = time.Time{}
	if err := s.store.PutEdgeDNS(d); err != nil {
		httpErr(w, 409, errors.New("edge DNS changed meanwhile; try again"))
		return
	}
	writeJSON(w, edgeDNSView(d))
}

// EdgeDNS runs on every replica; the lease lets one at a time sync.
func (s *Server) EdgeDNS(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.loopRun("edge-dns", func() { s.edgeDNSOnce(ctx) })
		}
	}
}

func (s *Server) edgeDNSOnce(ctx context.Context) {
	if s.writable() != nil {
		return
	}
	d, err := s.store.GetEdgeDNS()
	if err != nil {
		if !errors.Is(err, store.ErrNotFound) {
			slog.Warn("edge dns: read", "err", err)
		}
		return
	}
	now := time.Now().UTC()
	if !d.Enabled || (d.Owner != replicaID && now.Before(d.LeaseUntil)) {
		return
	}
	d.Owner, d.LeaseUntil = replicaID, now.Add(edgeDNSLease)
	if err := s.store.PutEdgeDNS(d); err != nil {
		return // another replica took it, or it was just changed
	}
	sctx, cancel := context.WithTimeout(ctx, time.Minute)
	s.syncEdgeDNS(sctx, d)
	cancel()
	d.LeaseUntil = time.Time{}
	if err := s.store.PutEdgeDNS(d); err != nil {
		slog.Info("edge dns: result not stored (changed meanwhile)", "err", err)
	}
}

// edgeNodes looks at every edge node (meta flotila_edge=true).
func (s *Server) edgeNodes(ctx context.Context) ([]edgedns.Node, error) {
	q := (&api.QueryOptions{AllowStale: true}).WithContext(ctx)
	stubs, _, err := s.nomad.Nodes().List(q)
	if err != nil {
		return nil, err
	}
	running := map[string]bool{} // node ID -> the edge runs there
	allocs, _, err := s.nomad.Jobs().Allocations(edgeJob, false, q)
	if err != nil && !isNotFound(err) {
		return nil, err
	}
	for _, a := range allocs {
		if a.TaskGroup != edgeProbeGroup && a.ClientStatus == "running" && a.DesiredStatus == "run" {
			running[a.NodeID] = true
		}
	}
	port := 443
	if job, _, err := s.nomad.Jobs().Info(edgeJob, q); err == nil {
		for _, tg := range job.TaskGroups {
			for _, nw := range tg.Networks {
				for _, p := range nw.ReservedPorts {
					if p.Label == "https" && p.Value > 0 {
						port = p.Value
					}
				}
			}
		}
	}
	var out []edgedns.Node
	for _, st := range stubs {
		n, _, err := s.nomad.Nodes().Info(st.ID, q)
		if err != nil || n.Meta["flotila_edge"] != "true" {
			continue
		}
		en := edgedns.Node{ID: n.ID, Name: n.Name, PublicIP: n.Meta[publicIPMeta]}
		if ip := net.ParseIP(en.PublicIP); ip == nil || ip.To4() == nil {
			en.PublicIP = ""
		}
		switch {
		case n.Status != "ready":
			en.Reason = "node " + n.Status
		case n.DrainStrategy != nil:
			en.Reason = "node draining"
		case !running[n.ID]:
			en.Reason = "edge not running"
		default:
			addr := n.HTTPAddr
			if h, _, err := net.SplitHostPort(addr); err == nil {
				addr = h
			}
			if err := edgeProbe(ctx, net.JoinHostPort(addr, strconv.Itoa(port))); err != nil {
				en.Reason = fmt.Sprintf("port %d does not answer", port)
			} else {
				en.Healthy = true
			}
		}
		if en.PublicIP == "" && en.Reason == "" {
			en.Reason = "no public address (node meta " + publicIPMeta + ")"
		}
		out = append(out, en)
	}
	slices.SortFunc(out, func(a, b edgedns.Node) int { return strings.Compare(a.Name, b.Name) })
	return out, nil
}

// syncEdgeDNS checks the nodes and moves every name's records to the
// healthy nodes' addresses; the outcome goes to d.Status.
func (s *Server) syncEdgeDNS(ctx context.Context, d *store.EdgeDNS) {
	st := &d.Status
	st.Checked, st.Error, st.Kept = time.Now().UTC(), "", false
	failures := map[string]int{}
	for _, n := range st.Nodes {
		failures[n.ID] = n.Failures
	}
	nodes, err := s.edgeNodes(ctx)
	if err != nil {
		st.Error = "nodes: " + err.Error()
		return
	}
	for j := range nodes {
		if nodes[j].Healthy {
			nodes[j].Failures = 0
		} else {
			nodes[j].Failures = failures[nodes[j].ID] + 1
		}
	}
	p, err := edgedns.New(cmp.Or(d.Provider, "cloudflare"), edgedns.Credentials{KeyID: d.KeyID, Token: d.Token})
	if err != nil {
		st.Error = err.Error()
		return
	}
	if st.Records == nil {
		st.Records = map[string][]string{}
	}
	var errs []string
	inDNS := map[string]bool{}
	for _, name := range d.Names {
		zone, err := p.Zone(ctx, name)
		if err != nil {
			errs = append(errs, name+": "+err.Error())
			continue
		}
		recs, err := p.Records(ctx, zone, name)
		if err != nil {
			errs = append(errs, name+": "+err.Error())
			continue
		}
		ns := slices.Clone(nodes)
		want, kept := edgedns.Want(ns, failures, edgedns.Addresses(recs))
		st.Kept = st.Kept || kept
		for _, n := range ns {
			if n.InDNS {
				inDNS[n.ID] = true
			}
		}
		add, remove := edgedns.Diff(recs, want)
		changed := false
		for _, ip := range add {
			if err := p.Create(ctx, zone, name, ip, d.TTL); err != nil {
				errs = append(errs, name+": add "+ip+": "+err.Error())
				continue
			}
			changed = true
		}
		// Add before removing: the name is never left empty.
		for _, rec := range remove {
			if err := p.Delete(ctx, zone, name, rec); err != nil {
				errs = append(errs, name+": remove "+rec.Content+": "+err.Error())
				continue
			}
			changed = true
		}
		keep := slices.DeleteFunc(slices.Clone(recs), func(r edgedns.Record) bool { return !slices.Contains(want, r.Content) })
		adopted, err := edgedns.Adopt(ctx, p, zone, name, keep, d.TTL)
		if err != nil {
			errs = append(errs, name+": "+err.Error())
		}
		if changed || adopted {
			st.Changed = st.Checked
			slog.Info("edge dns: records changed", "name", name, "added", add, "removed", edgedns.Addresses(remove))
		}
		if recs, err := p.Records(ctx, zone, name); err == nil {
			st.Records[name] = edgedns.Addresses(recs)
		}
	}
	for i := range nodes {
		nodes[i].InDNS = inDNS[nodes[i].ID]
	}
	st.Nodes = nodes
	if st.Kept {
		errs = append(errs, "no healthy edge node: records left as they were")
	}
	st.Error = strings.Join(errs, "; ")
}
