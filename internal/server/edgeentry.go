package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/autoscale"
	"github.com/pipozzz/flotila/internal/edgedns"
	"github.com/pipozzz/flotila/internal/store"
)

// Edge entry: a Hetzner Cloud load balancer whose targets follow the
// healthy edge nodes, or a floating IP kept on a healthy edge node. Either
// gives the cluster one stable public address (the alternative to edge DNS,
// which lists every edge node's own address).
//
// Edge nodes are matched to the account's servers by public IPv4 (node
// meta flotila_public_ip). A node is a target while it is healthy (as for
// edge DNS: ready, not draining, the edge runs and its HTTPS port answers)
// and for edgedns.RemoveAfter failed checks after; with no healthy node
// nothing changes.
//
// Proxy protocol (load balancer only) passes the client address to the
// edge: the edge first learns to accept PROXY headers from the load
// balancer's addresses (item PROXY_PROTOCOL_FROM of its variable; it still
// accepts plain connections), and only on a later sync does the load
// balancer start sending them. Turning it off goes the other way round.

const (
	entryLB           = "load_balancer"
	entryFIP          = "floating_ip"
	edgeEntryLease    = 2 * time.Minute
	proxyProtocolItem = "PROXY_PROTOCOL_FROM"
)

var (
	hetznerIDRe = regexp.MustCompile(`^[0-9]{1,20}$`)
	lbNameRe    = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
	lbTypeRe    = regexp.MustCompile(`^lb[0-9]{2}$`)
	locationRe  = regexp.MustCompile(`^[a-z0-9-]{2,20}$`)
)

func edgeEntryView(e *store.EdgeEntry) *store.EdgeEntry {
	v := *e
	if v.Status.Nodes == nil {
		v.Status.Nodes = []store.EdgeEntryNode{}
	}
	return &v
}

func (s *Server) getEdgeEntry(w http.ResponseWriter, r *http.Request) {
	e, err := s.store.GetEdgeEntry()
	if errors.Is(err, store.ErrNotFound) {
		httpErr(w, 404, errors.New("edge entry is not set up"))
		return
	} else if err != nil {
		httpErr(w, 500, err)
		return
	}
	writeJSON(w, edgeEntryView(e))
}

// entryHetznerErr: a load balancer or floating IP the account does not
// have is the caller's problem (422).
func entryHetznerErr(w http.ResponseWriter, what string, err error) {
	var ae *autoscale.APIError
	if errors.As(err, &ae) && ae.Status == 404 {
		httpErr(w, 422, fmt.Errorf("%s: not found in this cloud account", what))
		return
	}
	hetznerErr(w, err)
}

// putEdgeEntry: PUT /api/edge/entry {kind, cloud, load_balancer |
// create {name, type, location, network} | floating_ip, proxy_protocol,
// enabled}. With create (and no load_balancer) a new load balancer is made
// in the account now.
func (s *Server) putEdgeEntry(w http.ResponseWriter, r *http.Request) {
	var b struct {
		Kind          string `json:"kind"`
		Cloud         string `json:"cloud"`
		LoadBalancer  string `json:"load_balancer"`
		FloatingIP    string `json:"floating_ip"`
		ProxyProtocol bool   `json:"proxy_protocol"`
		Enabled       *bool  `json:"enabled"`
		Create        *struct {
			Name     string `json:"name"`
			Type     string `json:"type"`
			Location string `json:"location"`
			Network  string `json:"network"`
		} `json:"create"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&b); err != nil {
		httpErr(w, 400, err)
		return
	}
	if b.Kind != entryLB && b.Kind != entryFIP {
		httpErr(w, 422, errors.New("kind: load_balancer or floating_ip"))
		return
	}
	c, err := s.store.GetCloud(b.Cloud)
	if errors.Is(err, store.ErrNotFound) || (err == nil && c.Provider != "hetzner") {
		httpErr(w, 422, errors.New("cloud: the name of a Hetzner cloud account (Autoscaling page, Cloud accounts)"))
		return
	} else if err != nil {
		httpErr(w, 500, err)
		return
	}
	h := &autoscale.Hetzner{Token: c.Token}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	switch b.Kind {
	case entryLB:
		b.FloatingIP = ""
		if b.LoadBalancer == "" && b.Create == nil {
			httpErr(w, 422, errors.New("load_balancer: the ID of a load balancer, or create {name, type, location, network} to make one"))
			return
		}
		if b.LoadBalancer != "" && !hetznerIDRe.MatchString(b.LoadBalancer) {
			httpErr(w, 422, errors.New("load_balancer: a Hetzner ID (a number)"))
			return
		}
		if b.LoadBalancer != "" {
			if _, err := h.GetLoadBalancer(ctx, b.LoadBalancer); err != nil {
				entryHetznerErr(w, "load_balancer", err)
				return
			}
			break
		}
		cr := b.Create
		if cr.Name == "" {
			cr.Name = "flotila-edge"
		}
		if cr.Type == "" {
			cr.Type = "lb11"
		}
		switch {
		case !lbNameRe.MatchString(cr.Name):
			httpErr(w, 422, errors.New("create.name: lowercase letters, digits and dashes"))
			return
		case !lbTypeRe.MatchString(cr.Type):
			httpErr(w, 422, errors.New("create.type: a load balancer type, e.g. lb11"))
			return
		case !locationRe.MatchString(cr.Location):
			httpErr(w, 422, errors.New("create.location: a Hetzner location, e.g. fsn1 (where the edge nodes are)"))
			return
		case cr.Network != "" && !hetznerIDRe.MatchString(cr.Network):
			httpErr(w, 422, errors.New("create.network: the ID of the cluster's private network, or empty"))
			return
		}
		lb, err := h.CreateLoadBalancer(ctx, cr.Name, cr.Type, cr.Location, cr.Network)
		if err != nil {
			hetznerErr(w, err)
			return
		}
		slog.Info("edge entry: load balancer created", "id", lb.ID, "name", lb.Name, "by", who(r).Name)
		b.LoadBalancer = lb.ID
	case entryFIP:
		b.LoadBalancer = ""
		if b.ProxyProtocol {
			httpErr(w, 422, errors.New("proxy_protocol: only with a load balancer"))
			return
		}
		if !hetznerIDRe.MatchString(b.FloatingIP) {
			httpErr(w, 422, errors.New("floating_ip: the ID of an IPv4 floating IP"))
			return
		}
		if _, err := h.GetFloatingIP(ctx, b.FloatingIP); err != nil {
			entryHetznerErr(w, "floating_ip", err)
			return
		}
	}
	old, err := s.store.GetEdgeEntry()
	switch {
	case err == nil:
	case errors.Is(err, store.ErrNotFound):
		old = &store.EdgeEntry{}
	default:
		httpErr(w, 500, err)
		return
	}
	if old.Kind != b.Kind || old.Cloud != b.Cloud || old.LoadBalancer != b.LoadBalancer || old.FloatingIP != b.FloatingIP {
		old.Status = store.EdgeEntryStatus{} // another thing to manage
	}
	old.Kind, old.Cloud, old.LoadBalancer, old.FloatingIP = b.Kind, b.Cloud, b.LoadBalancer, b.FloatingIP
	old.ProxyProtocol, old.Enabled = b.ProxyProtocol, b.Enabled == nil || *b.Enabled
	old.Updated, old.UpdatedBy = time.Now().UTC(), who(r).Name
	if err := s.store.PutEdgeEntry(old); err != nil {
		httpErr(w, 409, errors.New("edge entry changed meanwhile; try again"))
		return
	}
	writeJSON(w, edgeEntryView(old))
}

// deleteEdgeEntry stops managing it; the load balancer or floating IP stays
// as it is (and so does PROXY_PROTOCOL_FROM: the edge accepts plain
// connections from those addresses too).
func (s *Server) deleteEdgeEntry(w http.ResponseWriter, r *http.Request) {
	if _, err := s.store.GetEdgeEntry(); errors.Is(err, store.ErrNotFound) {
		httpErr(w, 404, errors.New("edge entry is not set up"))
		return
	}
	if err := s.store.DeleteEdgeEntry(); err != nil {
		httpErr(w, 500, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// syncEdgeEntryNow: POST /api/edge/entry/sync checks the nodes and updates
// the targets or the assignment now, and answers with the result.
func (s *Server) syncEdgeEntryNow(w http.ResponseWriter, r *http.Request) {
	e, err := s.store.GetEdgeEntry()
	if errors.Is(err, store.ErrNotFound) {
		httpErr(w, 404, errors.New("edge entry is not set up"))
		return
	} else if err != nil {
		httpErr(w, 500, err)
		return
	}
	now := time.Now().UTC()
	if e.Owner != replicaID && now.Before(e.LeaseUntil) {
		httpErr(w, 409, errors.New("a sync is running; try again in a moment"))
		return
	}
	e.Owner, e.LeaseUntil = replicaID, now.Add(edgeEntryLease)
	if err := s.store.PutEdgeEntry(e); err != nil {
		httpErr(w, 409, errors.New("edge entry changed meanwhile; try again"))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), time.Minute)
	defer cancel()
	s.syncEdgeEntry(ctx, e)
	e.LeaseUntil = time.Time{}
	if err := s.store.PutEdgeEntry(e); err != nil {
		httpErr(w, 409, errors.New("edge entry changed meanwhile; try again"))
		return
	}
	writeJSON(w, edgeEntryView(e))
}

// EdgeEntry runs on every replica; the lease lets one at a time sync.
func (s *Server) EdgeEntry(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.edgeEntryOnce(ctx)
		}
	}
}

func (s *Server) edgeEntryOnce(ctx context.Context) {
	if s.writable() != nil {
		return
	}
	e, err := s.store.GetEdgeEntry()
	if err != nil {
		if !errors.Is(err, store.ErrNotFound) {
			slog.Warn("edge entry: read", "err", err)
		}
		return
	}
	now := time.Now().UTC()
	if !e.Enabled || (e.Owner != replicaID && now.Before(e.LeaseUntil)) {
		return
	}
	e.Owner, e.LeaseUntil = replicaID, now.Add(edgeEntryLease)
	if err := s.store.PutEdgeEntry(e); err != nil {
		return // another replica took it, or it was just changed
	}
	sctx, cancel := context.WithTimeout(ctx, time.Minute)
	s.syncEdgeEntry(sctx, e)
	cancel()
	e.LeaseUntil = time.Time{}
	if err := s.store.PutEdgeEntry(e); err != nil {
		slog.Info("edge entry: result not stored (changed meanwhile)", "err", err)
	}
}

// entryNodes matches the edge nodes to servers (by public IP) and decides
// which should get traffic, given the public IPs that get it now. A node
// without a server in the account cannot.
func entryNodes(nodes []edgedns.Node, failures map[string]int, servers map[string]autoscale.CloudServer, current []string) ([]store.EdgeEntryNode, []string, bool) {
	for i := range nodes {
		if _, ok := servers[nodes[i].PublicIP]; nodes[i].PublicIP != "" && !ok && nodes[i].Healthy {
			nodes[i].Healthy = false
			nodes[i].Reason = "no server with address " + nodes[i].PublicIP + " in the cloud account"
		}
	}
	want, kept := edgedns.Want(nodes, failures, current)
	out := make([]store.EdgeEntryNode, len(nodes))
	for i, n := range nodes {
		out[i] = store.EdgeEntryNode{Node: n, ServerID: servers[n.PublicIP].ID}
	}
	return out, want, kept
}

// lbPlan: the servers to add as targets and the targets to remove.
func lbPlan(nodes []edgedns.Node, failures map[string]int, servers map[string]autoscale.CloudServer, lb *autoscale.LoadBalancer) (out []store.EdgeEntryNode, add, remove []string, kept bool) {
	ipOf := map[string]string{}
	for ip, sv := range servers {
		ipOf[sv.ID] = ip
	}
	var current []string
	targeted := map[string]autoscale.LBTarget{}
	for _, t := range lb.Targets {
		targeted[t.ServerID] = t
		if ip := ipOf[t.ServerID]; ip != "" {
			current = append(current, ip)
		}
	}
	out, want, kept := entryNodes(nodes, failures, servers, current)
	wanted := map[string]bool{}
	for _, ip := range want {
		id := servers[ip].ID
		wanted[id] = true
		if _, ok := targeted[id]; !ok && id != "" {
			add = append(add, id)
		}
	}
	if !kept {
		for _, t := range lb.Targets {
			if !wanted[t.ServerID] {
				remove = append(remove, t.ServerID)
			}
		}
	}
	for i := range out {
		t, ok := targeted[out[i].ServerID]
		out[i].Target = out[i].ServerID != "" && (wanted[out[i].ServerID] || (kept && ok))
		if ok {
			out[i].LBHealth = lbHealth(t.Health)
		}
	}
	slices.Sort(add)
	slices.Sort(remove)
	return out, add, remove, kept
}

func lbHealth(h map[string]string) string {
	if len(h) == 0 {
		return "unknown"
	}
	all := "healthy"
	for _, v := range h {
		switch v {
		case "unhealthy":
			return "unhealthy"
		case "healthy":
		default:
			all = "unknown"
		}
	}
	return all
}

// fipPlan: the server the floating IP should move to ("" to leave it). It
// stays where it is while that node is wanted, else goes to the first
// healthy node (by name).
func fipPlan(nodes []edgedns.Node, failures map[string]int, servers map[string]autoscale.CloudServer, fip *autoscale.FloatingIP) (out []store.EdgeEntryNode, assign string, kept bool) {
	holder := ""
	for ip, sv := range servers {
		if sv.ID == fip.ServerID && fip.ServerID != "" {
			holder = ip
		}
	}
	var current []string
	if holder != "" {
		current = []string{holder}
	}
	out, want, kept := entryNodes(nodes, failures, servers, current)
	to := holder
	if !kept && !slices.Contains(want, holder) {
		to = ""
		for _, n := range out {
			if n.Healthy && n.ServerID != "" {
				to = n.PublicIP
				assign = n.ServerID
				break
			}
		}
	}
	for i := range out {
		out[i].Target = to != "" && out[i].PublicIP == to
	}
	return out, assign, kept
}

// syncEdgeEntry checks the nodes and updates the load balancer or the
// floating IP; the outcome goes to e.Status.
func (s *Server) syncEdgeEntry(ctx context.Context, e *store.EdgeEntry) {
	st := &e.Status
	st.Checked, st.Error, st.Kept = time.Now().UTC(), "", false
	failures := map[string]int{}
	for _, n := range st.Nodes {
		failures[n.ID] = n.Failures
	}
	c, err := s.store.GetCloud(e.Cloud)
	if err != nil {
		st.Error = "cloud account " + e.Cloud + ": " + err.Error()
		return
	}
	h := &autoscale.Hetzner{Token: c.Token}
	nodes, err := s.edgeNodes(ctx)
	if err != nil {
		st.Error = "nodes: " + err.Error()
		return
	}
	servers, err := h.ServersByIP(ctx)
	if err != nil {
		st.Error = "servers: " + err.Error()
		return
	}
	var errs []string
	switch e.Kind {
	case entryLB:
		errs = s.syncLB(ctx, h, e, nodes, failures, servers)
	case entryFIP:
		errs = s.syncFIP(ctx, h, e, nodes, failures, servers)
	}
	if st.Kept {
		errs = append(errs, "no healthy edge node: left as it was")
	}
	st.Error = strings.Join(errs, "; ")
}

func (s *Server) syncLB(ctx context.Context, h *autoscale.Hetzner, e *store.EdgeEntry, nodes []edgedns.Node, failures map[string]int, servers map[string]autoscale.CloudServer) (errs []string) {
	st := &e.Status
	lb, err := h.GetLoadBalancer(ctx, e.LoadBalancer)
	if err != nil {
		return []string{"load balancer " + e.LoadBalancer + ": " + err.Error()}
	}
	st.Address, st.Name = lb.PublicIP, lb.Name
	changed := false

	// Proxy protocol: the edge accepts it before the load balancer sends it.
	from := lb.PublicIP + "/32"
	if lb.PrivateIP != "" {
		from += " " + lb.PrivateIP + "/32"
	}
	cur, err := s.store.EdgeVar(proxyProtocolItem)
	if err != nil {
		return []string{"edge variable: " + err.Error()}
	}
	sending := slices.ContainsFunc(lb.Services, func(sv autoscale.LBService) bool { return sv.ProxyProtocol })
	pp := false
	if e.ProxyProtocol {
		pp = cur == from || sending // the edge was told on an earlier sync
		if cur != from {
			if err := s.store.SetEdgeVar(proxyProtocolItem, from); err != nil {
				return []string{"edge variable: " + err.Error()}
			}
			cur = from
		}
	}

	httpPort, httpsPort := s.edgePorts((&api.QueryOptions{AllowStale: true}).WithContext(ctx))
	for _, want := range []autoscale.LBService{
		{Protocol: "tcp", ListenPort: 80, DestPort: httpPort, ProxyProtocol: pp},
		{Protocol: "tcp", ListenPort: 443, DestPort: httpsPort, ProxyProtocol: pp},
	} {
		i := slices.IndexFunc(lb.Services, func(sv autoscale.LBService) bool { return sv.ListenPort == want.ListenPort })
		switch {
		case i < 0:
			err = h.AddService(ctx, lb.ID, want)
		case lb.Services[i] != want:
			err = h.UpdateService(ctx, lb.ID, want)
		default:
			continue
		}
		if err != nil {
			errs = append(errs, fmt.Sprintf("port %d: %v", want.ListenPort, err))
			continue
		}
		changed = true
	}
	// Off: the edge forgets the load balancer once it no longer sends
	// (as of this sync's start, so the change above has taken effect).
	if !e.ProxyProtocol && !sending && cur != "" {
		if err := s.store.SetEdgeVar(proxyProtocolItem, ""); err != nil {
			errs = append(errs, "edge variable: "+err.Error())
		} else {
			cur = ""
		}
	}
	st.ProxyProtocolFrom = cur

	out, add, remove, kept := lbPlan(nodes, failures, servers, lb)
	st.Kept = kept
	private := lb.PrivateIP != ""
	for _, id := range add { // add before removing: never without targets
		if err := h.AddTarget(ctx, lb.ID, id, private); err != nil {
			errs = append(errs, "add target "+id+": "+err.Error())
			continue
		}
		changed = true
	}
	for _, id := range remove {
		if err := h.RemoveTarget(ctx, lb.ID, id); err != nil {
			errs = append(errs, "remove target "+id+": "+err.Error())
			continue
		}
		changed = true
	}
	st.Nodes = out
	if changed {
		st.Changed = st.Checked
		slog.Info("edge entry: load balancer changed", "id", lb.ID, "added", add, "removed", remove, "proxy_protocol", pp)
	}
	return errs
}

func (s *Server) syncFIP(ctx context.Context, h *autoscale.Hetzner, e *store.EdgeEntry, nodes []edgedns.Node, failures map[string]int, servers map[string]autoscale.CloudServer) []string {
	st := &e.Status
	st.Name = ""
	fip, err := h.GetFloatingIP(ctx, e.FloatingIP)
	if err != nil {
		return []string{"floating IP " + e.FloatingIP + ": " + err.Error()}
	}
	st.Address = fip.IP
	out, assign, kept := fipPlan(nodes, failures, servers, fip)
	st.Kept, st.Nodes = kept, out
	if assign == "" {
		return nil
	}
	if err := h.AssignFloatingIP(ctx, fip.ID, assign); err != nil {
		for i := range out {
			out[i].Target = out[i].ServerID == fip.ServerID && fip.ServerID != ""
		}
		return []string{"assign to server " + assign + ": " + err.Error()}
	}
	st.Changed = st.Checked
	slog.Info("edge entry: floating IP moved", "ip", fip.IP, "from", fip.ServerID, "to", assign)
	return nil
}
