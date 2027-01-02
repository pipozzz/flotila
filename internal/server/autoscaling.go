package server

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/autoscale"
	"github.com/pipozzz/flotila/internal/render"
	"github.com/pipozzz/flotila/internal/store"
)

// Cluster autoscaling: an autoscaling group is a Nomad node pool whose node
// count flotila keeps between min and max. Every 30 s one replica (lease in
// the group's record) looks at the pool: ready nodes, nodes still joining,
// CPU and memory the allocations reserve, evaluations blocked for room.
// autoscale.Decide says whether to add a node (a cloud server whose user
// data runs bootstrap.sh --join) or to remove one this group made (drain,
// then delete the server and purge the node). Nodes it did not make are
// never removed.

const (
	joinTimeout = 20 * time.Minute // a server that has not joined by then is deleted
	groupLease  = 2 * time.Minute
)

var (
	poolRe      = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)
	hetznerName = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,62}$`)
	numericRe   = regexp.MustCompile(`^[0-9]{1,12}$`)
	extraArgsRe = regexp.MustCompile(`^[A-Za-z0-9 ._=/:,-]{0,512}$`)
)

// cloud is what a group needs from its provider (Hetzner or DigitalOcean
// with the group's template; a fake API in tests).
type cloud interface {
	List(ctx context.Context, group string) ([]autoscale.Server, error)
	Create(ctx context.Context, group, name, userData string) (*autoscale.Server, error)
	Delete(ctx context.Context, group, id string) error
}

func groupView(g *store.ScalingGroup) *store.ScalingGroup {
	v := *g
	v.Owner, v.LeaseUntil = "", time.Time{}
	return &v
}

func (s *Server) listGroups(w http.ResponseWriter, r *http.Request) {
	gs, err := s.store.ListGroups()
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	out := []*store.ScalingGroup{}
	for _, g := range gs {
		out = append(out, groupView(g))
	}
	writeJSON(w, out)
}

func (s *Server) loadGroup(w http.ResponseWriter, r *http.Request) *store.ScalingGroup {
	g, err := s.store.GetGroup(r.PathValue("name"))
	if errors.Is(err, store.ErrNotFound) {
		httpErr(w, 404, err)
		return nil
	} else if err != nil {
		httpErr(w, 500, err)
		return nil
	}
	return g
}

func (s *Server) getGroup(w http.ResponseWriter, r *http.Request) {
	if g := s.loadGroup(w, r); g != nil {
		writeJSON(w, groupView(g))
	}
}

// groupBody is a PUT: a missing desired keeps the current one (min for a
// new group).
type groupBody struct {
	store.ScalingGroup
	Desired *int `json:"desired"`
}

func (s *Server) putGroup(w http.ResponseWriter, r *http.Request) {
	var b groupBody
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&b); err != nil {
		httpErr(w, 400, err)
		return
	}
	name := r.PathValue("name")
	g := b.ScalingGroup
	if err := app.ValidSegment("autoscaling group", name); err != nil {
		httpErr(w, 422, err)
		return
	}
	if name == storageCloudGroup || name == nodeCloudGroup {
		httpErr(w, 422, fmt.Errorf("autoscaling group: %s is the label of servers flotila makes outside of groups", name))
		return
	}
	g.Name, g.CountsOwn = name, true
	if err := groupDefaults(&g); err != nil {
		httpErr(w, 422, err)
		return
	}
	for range 5 {
		old, err := s.store.GetGroup(name)
		if err != nil {
			old = nil
		}
		switch {
		case err == nil:
			if b.Desired == nil {
				g.Desired = old.Desired
			}
			g.Index, g.Status, g.LastScale, g.Removing, g.Events = old.Index, old.Status, old.LastScale, old.Removing, old.Events
			g.Owner, g.LeaseUntil = old.Owner, old.LeaseUntil
		case errors.Is(err, store.ErrNotFound):
			g.Index, g.Status, g.LastScale, g.Removing, g.Events = 0, store.GroupStatus{}, time.Time{}, nil, nil
			g.Owner, g.LeaseUntil = "", time.Time{}
			if b.Desired == nil {
				g.Desired = g.Min
			}
		default:
			httpErr(w, 500, err)
			return
		}
		if b.Desired != nil {
			g.Desired = *b.Desired
			if g.Desired < g.Min || g.Desired > g.Max {
				httpErr(w, 422, fmt.Errorf("desired: between min (%d) and max (%d)", g.Min, g.Max))
				return
			}
		}
		g.Desired = max(g.Min, min(g.Desired, g.Max)) // a new range moves the kept one
		// Another provider while the group still has servers it made would
		// orphan them (the loop lists and deletes only in the new one) or
		// send the old provider's IDs to the new one.
		if old != nil && old.Provider() != g.Provider() {
			has := groupHasServers(old)
			if !has { // one made since the last check is only in the provider's list
				ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
				servers, err := s.cloudFor(old).List(ctx, old.Name)
				cancel()
				if err != nil {
					httpErr(w, 502, fmt.Errorf("listing the group's servers in %s before changing the provider: %w", cloudProviders[old.Provider()], err))
					return
				}
				has = len(servers) > 0
			}
			if has {
				httpErr(w, 409, fmt.Errorf("the group still has servers in %s: set min and max to 0 and wait until they are removed, or make a new group", cloudProviders[old.Provider()]))
				return
			}
		}
		// Check the servers' settings against the project when they change
		// (not on every PUT: turning a group off must work while the
		// provider's API is down).
		if old == nil || old.Cloud != g.Cloud || !reflect.DeepEqual(old.Hetzner, g.Hetzner) || !reflect.DeepEqual(old.DigitalOcean, g.DigitalOcean) {
			if !s.groupCloudOK(w, r, &g) {
				return
			}
		}
		state := "disabled"
		if g.Enabled {
			state = "enabled"
		}
		g.Event("config", "%s by %s: %d–%d servers, desired %d", state, who(r).Name, g.Min, g.Max, g.Desired)
		if err := s.store.PutGroup(&g); err == nil {
			writeJSON(w, groupView(&g))
			return
		}
		g.Events = nil
	}
	httpErr(w, 409, errors.New("autoscaling group keeps changing; try again"))
}

// groupHasServers: the last check saw servers the group made, or some are
// being removed.
func groupHasServers(g *store.ScalingGroup) bool {
	return len(g.Removing) > 0 || slices.ContainsFunc(g.Status.Nodes, func(n store.GroupNode) bool { return n.ServerID != "" })
}

// groupCloudOK checks that the group's cloud account exists, is of the
// provider the group's template is for, and has what the template names
// (Hetzner: location, server types, image, network, firewalls, SSH keys;
// DigitalOcean: region, sizes, image, VPC, SSH keys); otherwise it answers.
func (s *Server) groupCloudOK(w http.ResponseWriter, r *http.Request, g *store.ScalingGroup) bool {
	c, err := s.store.GetCloud(g.Cloud)
	if errors.Is(err, store.ErrNotFound) {
		httpErr(w, 422, fmt.Errorf("cloud: no cloud account %q (add one first)", g.Cloud))
		return false
	} else if err != nil {
		httpErr(w, 500, err)
		return false
	}
	if c.Provider != g.Provider() {
		httpErr(w, 422, fmt.Errorf("cloud: %s is a %s account; describe the servers under %q, not %q", g.Cloud, cloudProviders[c.Provider], c.Provider, g.Provider()))
		return false
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	o, err := cloudOptionsOf(ctx, c)
	if err != nil {
		cloudErr(w, c.Provider, fmt.Errorf("checking against %s: %w", cloudProviders[c.Provider], err))
		return false
	}
	var p []string
	switch o := o.(type) {
	case *autoscale.Options:
		p = o.Problems(g.Hetzner)
	case *autoscale.DOOptions:
		p = o.Problems(*g.DigitalOcean)
	}
	if len(p) > 0 {
		httpErr(w, 422, errors.New(strings.Join(p, "; ")))
		return false
	}
	return true
}

func groupDefaults(g *store.ScalingGroup) error {
	if g.NodePool == "" {
		g.NodePool = "default"
	}
	var errs []error
	if d := g.DigitalOcean; d != nil {
		g.Hetzner = autoscale.Template{} // one provider per group
		if d.Image == "" {
			d.Image = "ubuntu-24-04-x64"
		}
		if err := d.Validate(); err != nil {
			errs = append(errs, err)
		}
	}
	t := &g.Hetzner
	if g.DigitalOcean == nil && t.Image == "" {
		t.Image = "ubuntu-24.04"
	}
	def := func(p *int, v int) {
		if *p == 0 {
			*p = v
		}
	}
	def(&g.ScaleUpCPU, 80)
	def(&g.ScaleUpMemory, 75)
	def(&g.ScaleDownCPU, 25)
	def(&g.ScaleDownMemory, 25)
	def(&g.Cooldown, 300)
	def(&g.DrainDeadline, 600)
	bad := func(cond bool, format string, args ...any) {
		if cond {
			errs = append(errs, fmt.Errorf(format, args...))
		}
	}
	bad(app.ValidSegment("cloud", g.Cloud) != nil, "cloud: the name of a cloud account")
	bad(!poolRe.MatchString(g.NodePool), "node_pool: letters, digits, - and _")
	bad(g.Min < 0 || g.Max < g.Min || g.Max > 100, "min, max: 0 <= min <= max <= 100")
	if g.DigitalOcean == nil {
		bad(len(t.ServerTypes) == 0, "hetzner.server_types: at least one (e.g. cpx32)")
		for _, st := range t.ServerTypes {
			bad(!hetznerName.MatchString(st), "hetzner.server_types: %q", st)
		}
		bad(!hetznerName.MatchString(t.Location), "hetzner.location: e.g. nbg1, fsn1, hel1")
		bad(!hetznerName.MatchString(t.Image), "hetzner.image: e.g. ubuntu-24.04")
		bad(!numericRe.MatchString(t.Network), "hetzner.network: the ID of the cluster's private network")
		for _, f := range t.Firewalls {
			bad(!numericRe.MatchString(f), "hetzner.firewalls: IDs, got %q", f)
		}
		for _, k := range t.SSHKeys {
			bad(!hetznerName.MatchString(strings.ToLower(k)), "hetzner.ssh_keys: names or IDs, got %q", k)
		}
	}
	for _, p := range []struct {
		n string
		v int
	}{{"scale_up_cpu", g.ScaleUpCPU}, {"scale_up_memory", g.ScaleUpMemory}, {"scale_down_cpu", g.ScaleDownCPU}, {"scale_down_memory", g.ScaleDownMemory}} {
		bad(p.v < 1 || p.v > 100, "%s: 1 to 100 (percent)", p.n)
	}
	bad(g.ScaleDownCPU >= g.ScaleUpCPU || g.ScaleDownMemory >= g.ScaleUpMemory, "scale_down_*: below scale_up_*")
	bad(g.Cooldown < 60 || g.Cooldown > 86400, "cooldown_seconds: 60 to 86400")
	bad(g.DrainDeadline < 0 || g.DrainDeadline > 86400, "drain_deadline_seconds: 0 to 86400")
	bad(!extraArgsRe.MatchString(g.ExtraArgs), "bootstrap_args: flags of bootstrap.sh (letters, digits, space and ._=/:,-)")
	return errors.Join(errs...)
}

// deleteGroup refuses while the group still has servers: set max 0 first.
func (s *Server) deleteGroup(w http.ResponseWriter, r *http.Request) {
	g := s.loadGroup(w, r)
	if g == nil {
		return
	}
	servers, err := s.cloudFor(g).List(r.Context(), g.Name)
	if err != nil {
		httpErr(w, 502, err)
		return
	}
	if len(servers) > 0 {
		httpErr(w, 409, fmt.Errorf("the group still has %d server(s): set min and max to 0 and wait until they are removed", len(servers)))
		return
	}
	if err := s.store.DeleteGroup(g.Name); err != nil {
		httpErr(w, 500, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// checkGroup: POST /api/autoscaling/{name}/check[?dry_run=true] looks at the
// pool now (and acts, unless a dry run).
func (s *Server) checkGroup(w http.ResponseWriter, r *http.Request) {
	g := s.loadGroup(w, r)
	if g == nil {
		return
	}
	dry := r.URL.Query().Get("dry_run") == "true"
	now := time.Now().UTC()
	if !dry {
		if g.Owner != "" && g.Owner != replicaID && now.Before(g.LeaseUntil) {
			httpErr(w, 409, errors.New("the group is being checked right now; try again"))
			return
		}
		g.Owner, g.LeaseUntil = replicaID, now.Add(groupLease)
		if err := s.store.PutGroup(g); err != nil {
			httpErr(w, 409, errors.New("the group changed meanwhile; try again"))
			return
		}
	}
	s.runGroup(r.Context(), g, s.cloudFor(g), !dry)
	if !dry {
		g.Owner, g.LeaseUntil = "", time.Time{}
		if err := s.store.PutGroup(g); err != nil {
			slog.Info("autoscaling: result not stored (changed meanwhile)", "group", g.Name, "err", err)
		}
	}
	writeJSON(w, groupView(g))
}

// Autoscaling runs on every replica; the lease lets one at a time work on a
// group.
func (s *Server) Autoscaling(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.loopRun("autoscaling", func() { s.autoscalingOnce(ctx) })
		}
	}
}

func (s *Server) autoscalingOnce(ctx context.Context) {
	if s.writable() != nil {
		return
	}
	gs, err := s.store.ListGroups()
	if err != nil {
		slog.Warn("autoscaling: list", "err", err)
		return
	}
	now := time.Now().UTC()
	for _, g := range gs {
		if g.Owner != replicaID && now.Before(g.LeaseUntil) {
			continue
		}
		g.Owner, g.LeaseUntil = replicaID, now.Add(groupLease)
		if err := s.store.PutGroup(g); err != nil {
			continue // another replica took it, or it was just changed
		}
		s.runGroup(ctx, g, s.cloudFor(g), true)
		g.LeaseUntil = time.Time{}
		if err := s.store.PutGroup(g); err != nil {
			slog.Info("autoscaling: result not stored (changed meanwhile)", "group", g.Name, "err", err)
		}
	}
}

// poolState is one look at a group's pool.
type poolState struct {
	nodes   map[string]*api.NodeListStub // by name, in the pool
	allocs  map[string]int               // node ID -> running allocations
	volumes map[string]int               // node ID -> volumes with data on it
	obs     autoscale.Observed
	servers []autoscale.Server
}

// runGroup looks at the pool, records it in g.Status and, if act and the
// group is enabled, moves it one step toward what autoscale.Decide wants.
func (s *Server) runGroup(ctx context.Context, g *store.ScalingGroup, c cloud, act bool) {
	now := time.Now().UTC()
	g.Status = store.GroupStatus{Checked: now}
	fail := func(err error) {
		g.Status.Error = err.Error()
		slog.Warn("autoscaling", "group", g.Name, "err", err)
	}
	ps, err := s.observePool(ctx, g, c)
	if err != nil {
		fail(err)
		return
	}
	act = act && g.Enabled

	// Removals in progress: once the drain is done (or overdue), delete the
	// server and purge the node.
	var removing []store.Removal
	for _, rm := range g.Removing {
		n := ps.nodes[rm.Name]
		if act && ps.volumes[rm.NodeID] > 0 {
			// Data came to the node meanwhile (or an older flotila picked
			// it): it stays.
			if n != nil && n.Drain {
				if _, err := s.nomad.Nodes().UpdateDrainOpts(rm.NodeID, &api.DrainOptions{MarkEligible: true}, nil); err != nil {
					g.Event("error", "keeping server %s: %v", rm.Name, err)
					removing = append(removing, rm)
					continue
				}
				n.Drain, n.SchedulingEligibility = false, api.NodeSchedulingEligible
			}
			g.Event("kept", "server %s stays: it holds the data of %d volume(s)", rm.Name, ps.volumes[rm.NodeID])
			continue
		}
		overdue := now.After(rm.Since.Add(time.Duration(g.DrainDeadline)*time.Second + 5*time.Minute))
		if act && (n == nil || !n.Drain || overdue) {
			if err := c.Delete(ctx, g.Name, rm.ServerID); err != nil {
				g.Event("error", "deleting server %s: %v", rm.Name, err)
				removing = append(removing, rm)
				continue
			}
			if rm.NodeID != "" {
				s.nomad.Nodes().Purge(rm.NodeID, nil)
			}
			g.Event("removed", "server %s deleted", rm.Name)
			continue
		}
		removing = append(removing, rm)
	}
	g.Removing = removing
	isRemoving := func(name string) bool {
		return slices.ContainsFunc(g.Removing, func(r store.Removal) bool { return r.Name == name })
	}

	// Servers of the group: joining, joined, or stuck / dead (deleted).
	made := map[string]autoscale.Server{}
	for _, sv := range ps.servers {
		made[sv.Name] = sv
		if isRemoving(sv.Name) {
			continue
		}
		n := ps.nodes[sv.Name]
		switch {
		case n != nil && n.Status == "ready":
		case now.Sub(sv.Created) < joinTimeout:
			ps.obs.Joining++
		case n != nil && ps.volumes[n.ID] > 0: // down, but its disk has data: only a person may delete it
		case act:
			why := "did not join within 20 minutes"
			if n != nil {
				why = "its node is " + n.Status
			}
			if err := c.Delete(ctx, g.Name, sv.ID); err != nil {
				g.Event("error", "deleting server %s (%s): %v", sv.Name, why, err)
				continue
			}
			if n != nil {
				s.nomad.Nodes().Purge(n.ID, nil)
			}
			g.Event("removed", "server %s deleted: %s", sv.Name, why)
		}
	}

	var victim *api.NodeListStub
	for name, n := range ps.nodes {
		st := nodeStatus(n)
		gn := store.GroupNode{Name: name, NodeID: n.ID, Status: st, Allocs: ps.allocs[n.ID], Volumes: ps.volumes[n.ID]}
		if sv, ok := made[name]; ok {
			gn.ServerID, gn.ServerType = sv.ID, sv.Type
		}
		g.Status.Nodes = append(g.Status.Nodes, gn)
		if st != "ready" {
			continue
		}
		ps.obs.Ready++
		if gn.ServerID != "" {
			ps.obs.Made++
		}
		// Volumes live on their node's disk: deleting the server would delete
		// the data, so a node with any is never removed.
		if gn.ServerID != "" && gn.Volumes == 0 && !isRemoving(name) {
			ps.obs.Removable++
			if victim == nil || ps.allocs[n.ID] < ps.allocs[victim.ID] || (ps.allocs[n.ID] == ps.allocs[victim.ID] && n.Name < victim.Name) {
				victim = n
			}
		}
	}
	for _, sv := range ps.servers {
		if _, ok := ps.nodes[sv.Name]; !ok {
			g.Status.Nodes = append(g.Status.Nodes, store.GroupNode{Name: sv.Name, ServerID: sv.ID, ServerType: sv.Type, Status: "joining"})
		}
	}
	slices.SortFunc(g.Status.Nodes, func(a, b store.GroupNode) int { return strings.Compare(a.Name, b.Name) })

	o := ps.obs
	g.Status.Ready, g.Status.Made, g.Status.Joining, g.Status.CPU, g.Status.Memory, g.Status.Blocked = o.Ready, o.Made, o.Joining, o.CPU, o.Memory, o.Blocked
	desired, action, why := autoscale.Decide(autoscale.Limits{
		Min: g.Min, Max: g.Max, Desired: g.Desired,
		UpCPU: g.ScaleUpCPU, UpMemory: g.ScaleUpMemory, DownCPU: g.ScaleDownCPU, DownMemory: g.ScaleDownMemory,
		CooldownOK: now.Sub(g.LastScale) >= time.Duration(g.Cooldown)*time.Second,
		Enabled:    g.Enabled,
	}, o)
	g.Status.Decision = string(action) + ": " + why
	if !act {
		return
	}
	g.Desired = desired
	switch action {
	case autoscale.Up:
		if len(g.Events) > 0 && g.Events[0].Type == "error" && now.Sub(g.Events[0].Time) < 2*time.Minute {
			return // the last try failed a moment ago
		}
		name, err := s.addNode(ctx, g, c)
		if err != nil {
			g.Event("error", "adding a node: %v", err)
			fail(err)
			g.LastScale = now // back off a cooldown before trying again
			return
		}
		g.LastScale = now
		g.Event("scale_up", "server %s created (%s)", name, why)
	case autoscale.Down:
		deadline := time.Duration(g.DrainDeadline) * time.Second
		_, err := s.nomad.Nodes().UpdateDrainOpts(victim.ID, &api.DrainOptions{
			DrainSpec: &api.DrainSpec{Deadline: deadline, IgnoreSystemJobs: true},
		}, nil)
		if err != nil {
			fail(fmt.Errorf("draining %s: %w", victim.Name, err))
			return
		}
		g.Removing = append(g.Removing, store.Removal{Name: victim.Name, NodeID: victim.ID, ServerID: made[victim.Name].ID, Since: now})
		g.LastScale = now
		g.Event("scale_down", "draining %s (%s)", victim.Name, why)
	}
}

func nodeStatus(n *api.NodeListStub) string {
	switch {
	case n.Status != "ready":
		return n.Status
	case n.Drain:
		return "draining"
	case n.SchedulingEligibility != api.NodeSchedulingEligible:
		return "ineligible"
	}
	return "ready"
}

// nodeVolumes counts the volumes with data per node ID. The aliases of the
// platform's own jobs hold none.
func (s *Server) nodeVolumes(ctx context.Context) (map[string]int, error) {
	out := map[string]int{}
	for _, ns := range []string{"default", render.SystemNamespace} {
		vols, _, err := s.nomad.HostVolumes().List(&api.HostVolumeListRequest{}, (&api.QueryOptions{Namespace: ns}).WithContext(ctx))
		if err != nil {
			return nil, fmt.Errorf("volumes: %w", err)
		}
		for _, v := range vols {
			if v.PluginID != render.AliasPlugin {
				out[v.NodeID]++
			}
		}
	}
	return out, nil
}

// madeNodes are the IDs of the nodes autoscaling groups made: all, and
// those of groups that keep no databases and volumes.
type madeNodes struct{ all, noVolumes map[string]bool }

// autoscaledNodes finds them by what the groups' last checks saw and, for
// one that joined since, by its name (addNode: <group>-<6 hex digits>).
func (s *Server) autoscaledNodes() madeNodes {
	out := madeNodes{map[string]bool{}, map[string]bool{}}
	if s.store == nil {
		return out
	}
	gs, err := s.store.ListGroups()
	if err != nil {
		slog.Warn("autoscaling: list", "err", err)
	}
	if len(gs) == 0 {
		return out
	}
	nodes, _, err := s.nomad.Nodes().List(&api.QueryOptions{AllowStale: true})
	if err != nil {
		slog.Warn("autoscaling: nodes", "err", err)
	}
	for _, g := range gs {
		add := func(id string) {
			out.all[id] = true
			if !g.AllowVolumes {
				out.noVolumes[id] = true
			}
		}
		for _, n := range g.Status.Nodes {
			if n.ServerID != "" && n.NodeID != "" {
				add(n.NodeID)
			}
		}
		for _, n := range nodes {
			if madeName(g.Name, n.Name) && cmp.Or(n.NodePool, app.DefaultPool) == g.NodePool {
				add(n.ID)
			}
		}
	}
	return out
}

// groupMachineSeen is the server of a node as the groups' last checks saw it.
func groupMachineSeen(gs []*store.ScalingGroup, nodeID string) *store.NodeMachine {
	for _, g := range gs {
		for _, n := range g.Status.Nodes {
			if n.NodeID == nodeID && n.ServerID != "" {
				return &store.NodeMachine{Name: n.Name, Cloud: g.Cloud, Provider: g.Provider(), ID: n.ServerID, Type: n.ServerType, Pool: g.NodePool, Group: g.Name}
			}
		}
	}
	return nil
}

// groupMachine is the server an autoscaling group made for a node, asked from
// its cloud account now; nil for any other node.
func (s *Server) groupMachine(ctx context.Context, n *api.Node) (*store.NodeMachine, error) {
	gs, err := s.store.ListGroups()
	if err != nil {
		return nil, err
	}
	for _, g := range gs {
		if !madeName(g.Name, n.Name) || cmp.Or(n.NodePool, app.DefaultPool) != g.NodePool {
			continue
		}
		servers, err := s.cloudFor(g).List(ctx, g.Name)
		if err != nil {
			return nil, fmt.Errorf("the servers of the autoscaling group %s: %w", g.Name, err)
		}
		for _, sv := range servers {
			if sv.Name == n.Name {
				return &store.NodeMachine{Name: sv.Name, Cloud: g.Cloud, Provider: g.Provider(), ID: sv.ID, Type: sv.Type, Pool: g.NodePool, Group: g.Name}, nil
			}
		}
	}
	return nil, nil
}

// deleteGroupMachine deletes a server of an autoscaling group by hand, also
// while the group is off. Desired stays: a group that is on already made a
// replacement when the node was drained, if it wants one.
func (s *Server) deleteGroupMachine(ctx context.Context, m *store.NodeMachine) error {
	g, err := s.store.GetGroup(m.Group)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
	defer cancel()
	if err := s.cloudFor(g).Delete(ctx, g.Name, m.ID); err != nil {
		return fmt.Errorf("deleting the server %s in %s: %w", m.Name, m.Cloud, err)
	}
	g.Removing = slices.DeleteFunc(g.Removing, func(r store.Removal) bool { return r.Name == m.Name })
	g.Status.Nodes = slices.DeleteFunc(g.Status.Nodes, func(n store.GroupNode) bool { return n.Name == m.Name })
	g.Event("removed", "server %s deleted by hand", m.Name)
	if err := s.store.PutGroup(g); err != nil { // its next check sees the server is gone
		slog.Info("autoscaling: removal not noted (changed meanwhile)", "group", g.Name, "err", err)
	}
	return nil
}

// madeName: node is a name addNode gives a server of group.
func madeName(group, node string) bool {
	h, ok := strings.CutPrefix(node, group+"-")
	b, err := hex.DecodeString(h)
	return ok && err == nil && len(b) == 3
}

// migrateGroupCounts: min, max and desired of a group counted every node of
// its pool, also those people added; now they count the servers it made. The
// range is lowered by the other nodes, so the pool keeps the size it could
// have and an upgrade never buys servers.
func (s *Server) migrateGroupCounts() error {
	gs, err := s.store.ListGroups()
	if err != nil {
		return err
	}
	gs = slices.DeleteFunc(gs, func(g *store.ScalingGroup) bool { return g.CountsOwn })
	if len(gs) == 0 {
		return nil
	}
	nodes, _, err := s.nomad.Nodes().List(nil)
	if err != nil {
		return fmt.Errorf("nodes: %w", err)
	}
	for _, g := range gs {
		made, others := 0, 0
		for _, n := range nodes {
			switch {
			case cmp.Or(n.NodePool, app.DefaultPool) != g.NodePool || nodeDown(n.Status):
			case madeName(g.Name, n.Name):
				made++
			default:
				others++
			}
		}
		was := fmt.Sprintf("%d–%d", g.Min, g.Max)
		g.Min, g.Max = max(0, g.Min-others), max(0, g.Max-others)
		g.Desired = max(g.Min, min(made, g.Max))
		g.CountsOwn = true
		g.Event("config", "the range counts only this group's servers now: %s nodes became %d–%d servers beside %d other node(s)", was, g.Min, g.Max, others)
		if err := s.store.PutGroup(g); err != nil {
			return fmt.Errorf("group %s: %w", g.Name, err)
		}
	}
	return nil
}

// observePool reads the pool's nodes, what their allocations reserve, the
// evaluations blocked for room in it, and the group's servers.
func (s *Server) observePool(ctx context.Context, g *store.ScalingGroup, c cloud) (*poolState, error) {
	ps := &poolState{nodes: map[string]*api.NodeListStub{}, allocs: map[string]int{}}
	q := &api.QueryOptions{Params: map[string]string{"resources": "true"}, Filter: fmt.Sprintf("NodePool == %q", g.NodePool)}
	nodes, _, err := s.nomad.Nodes().List(q.WithContext(ctx))
	if err != nil {
		return nil, fmt.Errorf("nodes: %w", err)
	}
	for _, n := range nodes {
		if old, ok := ps.nodes[n.Name]; !ok || n.CreateIndex > old.CreateIndex { // a name reused: the newest
			ps.nodes[n.Name] = n
		}
	}
	allocs, _, err := s.nomad.Allocations().List((&api.QueryOptions{
		Namespace: "*", Params: map[string]string{"resources": "true"},
		Filter: `DesiredStatus == "run" and (ClientStatus == "pending" or ClientStatus == "running")`,
	}).WithContext(ctx))
	if err != nil {
		return nil, fmt.Errorf("allocations: %w", err)
	}
	if ps.volumes, err = s.nodeVolumes(ctx); err != nil {
		return nil, err
	}
	used := map[string][2]int64{}
	for _, a := range allocs {
		ps.allocs[a.NodeID]++
		if a.AllocatedResources == nil {
			continue
		}
		u := used[a.NodeID]
		for _, t := range heldTasks(a) {
			u[0] += t.Cpu.CpuShares
			u[1] += t.Memory.MemoryMB
		}
		used[a.NodeID] = u
	}
	var capCPU, capMem, useCPU, useMem int64
	for _, n := range ps.nodes {
		if nodeStatus(n) != "ready" || n.NodeResources == nil {
			continue
		}
		cpu, mem := n.NodeResources.Cpu.CpuShares, n.NodeResources.Memory.MemoryMB
		if r := n.ReservedResources; r != nil {
			cpu -= int64(r.Cpu.CpuShares)
			mem -= int64(r.Memory.MemoryMB)
		}
		capCPU += cpu
		capMem += mem
		useCPU += used[n.ID][0]
		useMem += used[n.ID][1]
	}
	if capCPU > 0 {
		ps.obs.CPU = 100 * float64(useCPU) / float64(capCPU)
	}
	if capMem > 0 {
		ps.obs.Memory = 100 * float64(useMem) / float64(capMem)
	}
	evals, _, err := s.nomad.Evaluations().List((&api.QueryOptions{Namespace: "*", Filter: `Status == "blocked"`}).WithContext(ctx))
	if err != nil {
		return nil, fmt.Errorf("evaluations: %w", err)
	}
	pools := map[string]string{}
	for _, e := range evals {
		// A system job runs once on each node it fits: another node gives a
		// blocked one no room (the edge waits for port 80 on a node that has
		// just come back).
		if e.Type == api.JobTypeSystem || e.Type == api.JobTypeSysbatch {
			continue
		}
		k := e.Namespace + "/" + e.JobID
		p, ok := pools[k]
		if !ok {
			if job, _, err := s.nomad.Jobs().Info(e.JobID, &api.QueryOptions{Namespace: e.Namespace}); err == nil {
				p = "default"
				if job.NodePool != nil && *job.NodePool != "" {
					p = *job.NodePool
				}
				if p == "all" { // placement per group: the pools it names
					p = "all:" + job.Meta["flotila.pools"]
				}
			}
			pools[k] = p
		}
		if p == g.NodePool || strings.HasPrefix(p, "all:") && slices.Contains(strings.Split(p[4:], ","), g.NodePool) {
			ps.obs.Blocked++
		}
	}
	ps.obs.Blocked += s.buildsWaitingForNode(g.NodePool) // flotila's own queue (buildqueue.go)
	if ps.servers, err = c.List(ctx, g.Name); err != nil {
		return nil, err
	}
	return ps, nil
}

// addNode creates a server whose user data joins it to the cluster as a
// client of the group's pool, with a join JWT and an introduction token for
// its name only, both valid until the server is deleted for not joining.
func (s *Server) addNode(ctx context.Context, g *store.ScalingGroup, c cloud) (string, error) {
	js, err := s.store.ClusterJoin()
	if errors.Is(err, store.ErrNotFound) {
		return "", errors.New("no join settings (flotila/cluster/join): run bootstrap.sh v0.3.0 or newer on the first node again (clusters with TLS only)")
	} else if err != nil {
		return "", err
	}
	leader, err := s.nomad.Status().Leader()
	if err != nil {
		return "", fmt.Errorf("nomad leader: %w", err)
	}
	joinIP, _, err := net.SplitHostPort(leader)
	if err != nil {
		return "", fmt.Errorf("nomad leader %q: %w", leader, err)
	}
	b := make([]byte, 3)
	rand.Read(b)
	name := g.Name + "-" + hex.EncodeToString(b)
	// Both credentials in the user data live only as long as a server may
	// take to join: a join JWT for this server (logged in as a 10-minute
	// token that reads the client bundle) and an introduction token bound
	// to its name.
	ttl := joinTimeout + 10*time.Minute
	token, _, err := joinCredential(js, name, ttl, time.Now())
	if err != nil {
		return "", err
	}
	intro, _, err := s.nomad.ACLIdentity().CreateClientIntroductionToken(&api.ACLIdentityClientIntroductionTokenRequest{
		TTL: ttl, NodeName: name, NodePool: g.NodePool,
	}, nil)
	if err != nil {
		return "", fmt.Errorf("introduction token: %w", err)
	}
	ud := userData(js.Script, joinIP, token, js.Pin, intro.JWT, g.NodePool, g.ExtraArgs)
	if _, err := c.Create(ctx, g.Name, name, ud); err != nil {
		// The error goes into the group's events and status: never with
		// the join secrets, should a provider echo the user data back.
		return "", redactSecrets(err, ud, token, intro.JWT)
	}
	return name, nil
}

// redactSecrets returns err with every non-empty secret replaced.
func redactSecrets(err error, secrets ...string) error {
	msg := err.Error()
	for _, s := range secrets {
		if len(s) >= 8 && strings.Contains(msg, s) {
			msg = strings.ReplaceAll(msg, s, "[redacted]")
		}
	}
	if msg == err.Error() {
		return err
	}
	return errors.New(msg)
}

// userData is the shell script cloud-init runs on a new server.
func userData(script, joinIP, token, pin, intro, pool, extra string) string {
	q := func(v string) string { return "'" + strings.ReplaceAll(v, "'", `'\''`) + "'" }
	args := []string{"--join", joinIP, "--join-token", q(token), "--pin", q(pin), "--intro-token", q(intro),
		"--client", "--node-pool", q(pool), "--no-edge"}
	if extra != "" {
		args = append(args, extra)
	}
	return "#!/bin/sh\n# flotila cluster autoscaling: join this server to the cluster.\nset -e\n" +
		"curl -fsSL --retry 5 " + q(script) + " | sh -s -- " + strings.Join(args, " ") + "\n"
}
