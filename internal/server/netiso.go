package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/netiso"
	"github.com/pipozzz/flotila/internal/store"
)

// Network isolation between projects (DESIGN.md): an opt-in cluster
// setting (off, audit, enforce). A loop under a lease computes one rules
// document for the cluster from Nomad's jobs and allocations
// (internal/netiso) and writes it to flotila/cluster/netiso/rules when it
// changes; the node agents (bootstrap.sh) apply it with iptables and
// report in flotila/cluster/netiso/nodes/<node>. GET answers the dry run:
// what the rules protect and what they would block, computed from the
// catalog whatever the mode, with the agents' state and counters.

const (
	netisoLease       = 20 * time.Second
	netisoMaxTrusted  = 20
	netisoAgentMin    = 2 // the agent version that applies the rules
	netisoStaleReport = 10 * time.Minute
)

// netisoInput reads the cluster as the rules see it.
func (s *Server) netisoInput(ctx context.Context, mode string, trusted []string) (netiso.Input, []*api.NodeListStub, error) {
	in := netiso.Input{Mode: mode, Trusted: trusted, NodeAddrs: map[string]string{}}
	q := (&api.QueryOptions{Namespace: "*", AllowStale: true}).WithContext(ctx)
	jobs, _, err := s.nomad.Jobs().ListOptions(&api.JobListOptions{Fields: &api.JobListFields{Meta: true}}, q)
	if err != nil {
		return in, nil, fmt.Errorf("jobs: %w", err)
	}
	for _, j := range jobs {
		in.Jobs = append(in.Jobs, netiso.Job{Namespace: j.Namespace, ID: j.ID, Name: j.Name, ParentID: j.ParentID, Meta: j.Meta})
	}
	qa := (&api.QueryOptions{Namespace: "*", AllowStale: true, Params: map[string]string{"resources": "true"}}).WithContext(ctx)
	allocs, _, err := s.nomad.Allocations().List(qa)
	if err != nil {
		return in, nil, fmt.Errorf("allocations: %w", err)
	}
	for _, a := range allocs {
		if a.DesiredStatus != "run" || a.ClientStatus != "running" && a.ClientStatus != "pending" {
			continue
		}
		al := netiso.Alloc{ID: a.ID, Namespace: a.Namespace, JobID: a.JobID, NodeID: a.NodeID}
		if a.AllocatedResources != nil {
			for _, p := range a.AllocatedResources.Shared.Ports {
				al.Ports = append(al.Ports, netiso.Port{Label: p.Label, HostIP: p.HostIP, Value: p.Value})
			}
			for _, n := range a.AllocatedResources.Shared.Networks {
				for _, p := range append(slices.Clone(n.DynamicPorts), n.ReservedPorts...) {
					al.Ports = append(al.Ports, netiso.Port{Label: p.Label, HostIP: n.IP, Value: p.Value})
				}
			}
		}
		in.Allocs = append(in.Allocs, al)
	}
	nodes, _, err := s.nomad.Nodes().List((&api.QueryOptions{AllowStale: true}).WithContext(ctx))
	if err != nil {
		return in, nil, fmt.Errorf("nodes: %w", err)
	}
	for _, n := range nodes {
		in.NodeAddrs[n.ID] = hostOf(n.Address)
	}
	ps, err := s.store.ListProjects()
	if err != nil {
		return in, nil, fmt.Errorf("projects: %w", err)
	}
	for _, p := range ps {
		in.Projects = append(in.Projects, p.Name)
	}
	return in, nodes, nil
}

// NetworkIsolation keeps the rules document in line with the cluster
// every interval until ctx ends.
func (s *Server) NetworkIsolation(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.loopRun("network-isolation", func() { s.netisoOnce(ctx, time.Now().UTC()) })
		}
	}
}

func (s *Server) netisoOnce(ctx context.Context, now time.Time) {
	if s.writable() != nil {
		return
	}
	st, err := s.store.GetNetisoSettings()
	if err != nil {
		slog.Warn("network isolation: settings", "err", err)
		return
	}
	cur, err := s.store.GetNetisoRules()
	if err != nil {
		slog.Warn("network isolation: rules", "err", err)
		return
	}
	if st.Mode == netiso.ModeOff && (cur == nil || cur.Mode == netiso.ModeOff) {
		return // never on, or the agents were told
	}
	if ok, err := s.store.TakeNetisoLease(replicaID, now, now.Add(netisoLease)); err != nil || !ok {
		return
	}
	next := &store.NetisoRules{Mode: netiso.ModeOff, Generated: now}
	if cur != nil {
		next.Index = cur.Index
	}
	if st.Mode != netiso.ModeOff {
		in, _, err := s.netisoInput(ctx, st.Mode, st.TrustedJobs)
		if err != nil {
			slog.Warn("network isolation: reading the cluster", "err", err)
			return
		}
		rs := netiso.Build(in)
		text := rs.Text()
		next.Mode, next.Hash, next.Endpoints, next.Groups = rs.Mode, netiso.Hash(text), len(rs.Endpoints), len(rs.Groups)
		if err := netiso.Validate(text); err != nil {
			next.Error = "internal: " + err.Error()
		} else if next.Rules, err = netiso.Pack(text); err != nil {
			next.Error = err.Error()
		}
		if next.Error != "" {
			// The agents keep the rules they have: write only the error.
			if cur == nil || cur.Error == next.Error {
				return
			}
			slog.Warn("network isolation: " + next.Error)
			next.Mode, next.Hash, next.Rules = cur.Mode, cur.Hash, cur.Rules
		}
	}
	if cur != nil && cur.Mode == next.Mode && cur.Hash == next.Hash && cur.Error == next.Error {
		return
	}
	if err := s.store.PutNetisoRules(next); err != nil && !errors.As(err, new(api.ErrCASConflict)) {
		slog.Warn("network isolation: writing the rules", "err", err)
	}
}

// ---------- API ----------

type netisoNodeView struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Address string `json:"address"`
	Status  string `json:"status"`
	// Agent: the node agent's version ("" none: the node does not enforce).
	Agent string `json:"agent"`
	// State: applied, off, error, or "" (no report yet).
	State      string           `json:"state"`
	Mode       string           `json:"mode,omitempty"`
	InSync     bool             `json:"in_sync"`
	Error      string           `json:"error,omitempty"`
	Containers int              `json:"containers"`
	Unknown    int              `json:"unknown"`
	Blocked    map[string]int64 `json:"blocked"` // by project ("" = apps from before projects)
	Time       time.Time        `json:"time,omitzero"`
	Problem    string           `json:"problem,omitempty"`
}

type netisoProjectView struct {
	Project     string   `json:"project"` // "" = apps and databases from before projects
	Allocations int      `json:"allocations"`
	Endpoints   int      `json:"endpoints"`
	Nodes       []string `json:"nodes"`
	Blocked     int64    `json:"blocked"`
	// CrossLinks: links from apps of other projects to this project's
	// databases, which the rules would cut.
	CrossLinks []string `json:"cross_links"`
}

type netisoView struct {
	Mode        string              `json:"mode"`
	TrustedJobs []string            `json:"trusted_jobs"`
	ChangedBy   string              `json:"changed_by,omitempty"`
	ChangedAt   time.Time           `json:"changed_at,omitzero"`
	Rules       *store.NetisoRules  `json:"rules"`
	Projects    []netisoProjectView `json:"projects"`
	// Unknown: jobs with running allocations in no group: their
	// containers lose access to every project's ports.
	Unknown  []string         `json:"unknown_jobs"`
	Nodes    []netisoNodeView `json:"nodes"`
	Warnings []string         `json:"warnings"`
}

func (s *Server) netisoState(ctx context.Context) (*netisoView, error) {
	st, err := s.store.GetNetisoSettings()
	if err != nil {
		return nil, err
	}
	cur, err := s.store.GetNetisoRules()
	if err != nil {
		return nil, err
	}
	mode := st.Mode
	if mode == netiso.ModeOff {
		mode = netiso.ModeEnforce // the dry run: what enforce would do
	}
	in, nodes, err := s.netisoInput(ctx, mode, st.TrustedJobs)
	if err != nil {
		return nil, err
	}
	rs := netiso.Build(in)
	v := &netisoView{Mode: st.Mode, TrustedJobs: st.TrustedJobs, ChangedBy: st.By, ChangedAt: st.At, Rules: cur,
		Projects: []netisoProjectView{}, Unknown: rs.Unknown, Nodes: []netisoNodeView{}, Warnings: []string{}}
	if v.Unknown == nil {
		v.Unknown = []string{}
	}
	names := map[string]string{}
	for _, n := range nodes {
		names[n.ID] = n.Name
	}
	reports, err := s.store.ListNetisoNodes()
	if err != nil {
		return nil, err
	}
	agents, err := s.store.ListAgents()
	if err != nil {
		return nil, err
	}
	byChain := rs.GroupOfChain()
	blocked := map[string]int64{}
	missing := 0
	for _, n := range nodes {
		nv := netisoNodeView{ID: n.ID, Name: n.Name, Address: hostOf(n.Address), Status: n.Status, Blocked: map[string]int64{}}
		if a := agents[n.ID]; a != nil {
			nv.Agent = a.Version
		}
		if rep := reports[n.ID]; rep != nil {
			nv.State, nv.Mode, nv.Error, nv.Containers, nv.Unknown, nv.Time = rep.State, rep.Mode, rep.Error, rep.Containers, rep.Unknown, rep.Time
			if rep.Agent != "" {
				nv.Agent = rep.Agent
			}
			for c, k := range rep.BlockedByChain() {
				g, ok := byChain[c]
				if !ok {
					continue // a chain of a project with nothing running now
				}
				p := netiso.ProjectOf(g)
				nv.Blocked[p] += k
				blocked[g] += k
			}
			switch {
			case cur == nil || cur.Mode == netiso.ModeOff:
				nv.InSync = rep.State == netiso.ModeOff || rep.State == ""
			default:
				nv.InSync = rep.State == "applied" && rep.Hash == cur.Hash
			}
		}
		if nv.Status == "ready" {
			nv.Problem = netisoNodeProblem(nv, st.Mode, cur)
			if nv.Problem != "" && st.Mode != netiso.ModeOff {
				missing++
			}
		}
		v.Nodes = append(v.Nodes, nv)
	}
	sort.Slice(v.Nodes, func(i, j int) bool { return v.Nodes[i].Name < v.Nodes[j].Name })
	// Per project.
	allocs := map[string]int{}
	for _, a := range in.Allocs {
		if g := rs.Allocs[a.ID]; g != "" && g != netiso.Platform {
			allocs[g]++
		}
	}
	eps := map[string]int{}
	for _, e := range rs.Endpoints {
		eps[e.Group]++
	}
	cross, err := s.netisoCrossLinks()
	if err != nil {
		return nil, err
	}
	for _, g := range rs.Groups {
		pv := netisoProjectView{Project: netiso.ProjectOf(g), Allocations: allocs[g], Endpoints: eps[g], Nodes: []string{},
			Blocked: blocked[g], CrossLinks: cross[netiso.ProjectOf(g)]}
		for _, id := range rs.Nodes(g) {
			pv.Nodes = append(pv.Nodes, cmpOr(names[id], id))
		}
		if pv.CrossLinks == nil {
			pv.CrossLinks = []string{}
		}
		v.Projects = append(v.Projects, pv)
	}
	if n := countLinks(cross); n > 0 {
		v.Warnings = append(v.Warnings, fmt.Sprintf("%d link(s) from apps of one project to a database of another would be cut (listed per project): move the database or the app", n))
	}
	if len(v.Unknown) > 0 {
		v.Warnings = append(v.Warnings, fmt.Sprintf("%d job(s) outside flotila's projects would lose access to the projects' ports: add the ones that need it to trusted jobs", len(v.Unknown)))
	}
	if missing > 0 {
		v.Warnings = append(v.Warnings, fmt.Sprintf("%d ready node(s) do not apply the rules (see Nodes): traffic their containers start is not checked", missing))
	}
	if cur != nil && cur.Error != "" {
		v.Warnings = append(v.Warnings, "the rules could not be published: "+cur.Error)
	}
	return v, nil
}

// netisoNodeProblem says why a ready node does not enforce ("" fine).
func netisoNodeProblem(n netisoNodeView, mode string, cur *store.NetisoRules) string {
	ver, _ := strconv.Atoi(n.Agent)
	switch {
	case n.Agent == "":
		return "no node agent (bootstrap.sh installs it on clusters with TLS)"
	case ver < netisoAgentMin:
		return "the node agent is too old: run bootstrap.sh of this release on the node (an upgrade does)"
	case mode == netiso.ModeOff:
		return ""
	case n.State == "":
		return "no report from the node agent yet (the agents' ACL policy is updated by bootstrap.sh on the first node)"
	case n.State == "error":
		return n.Error
	case !n.InSync:
		return "applying the latest rules"
	case time.Since(n.Time) > netisoStaleReport && cur != nil && n.Time.Before(cur.Generated):
		return "the node agent has not reported for a while"
	}
	return ""
}

// netisoCrossLinks lists the links between projects by the database's
// project: "<app's project>/<env>/<app> -> <db name>".
func (s *Server) netisoCrossLinks() (map[string][]string, error) {
	ids, err := s.store.List()
	if err != nil {
		return nil, err
	}
	out := map[string][]string{}
	for _, a := range s.store.GetSpecs(ids) {
		if a == nil {
			continue
		}
		for _, l := range a.Databases {
			dp, _, ok := strings.Cut(l.DB, app.Sep)
			if !ok {
				dp = ""
			}
			if dp == a.Project {
				continue
			}
			from := a.Project + "/" + a.Environment + "/" + a.Name
			if a.Project == "" {
				from = a.Name
			}
			out[dp] = append(out[dp], from+" -> "+l.DB)
		}
	}
	for k := range out {
		sort.Strings(out[k])
	}
	return out, nil
}

func countLinks(m map[string][]string) int {
	n := 0
	for _, l := range m {
		n += len(l)
	}
	return n
}

// GET /api/cluster/network-isolation (admin): the settings, the dry run
// per project and each node's state.
func (s *Server) getNetiso(w http.ResponseWriter, r *http.Request) {
	v, err := s.netisoState(r.Context())
	if err != nil {
		httpErr(w, 502, err)
		return
	}
	writeJSON(w, v)
}

type netisoPut struct {
	Mode        *string   `json:"mode"`
	TrustedJobs *[]string `json:"trusted_jobs"`
}

// normalizeTrusted checks trusted_jobs: namespace/job, a * suffix
// matches a prefix.
func normalizeTrusted(in []string) ([]string, error) {
	out := []string{}
	for _, v := range in {
		v = strings.TrimSpace(v)
		if v == "" || slices.Contains(out, v) {
			continue
		}
		if !netiso.TrustedRe.MatchString(v) {
			return nil, fmt.Errorf("trusted_jobs: %q is not namespace/job (letters, digits, . _ - @, a * at the end for a prefix)", v)
		}
		ns, job, _ := strings.Cut(v, "/")
		if job == "*" || strings.HasPrefix(job, "*") {
			return nil, fmt.Errorf("trusted_jobs: %q: give at least the start of the job's name", v)
		}
		if ns == "default" && strings.Contains(job, app.Sep) {
			return nil, fmt.Errorf("trusted_jobs: %q looks like a project's job: projects never trust each other", v)
		}
		out = append(out, v)
	}
	if len(out) > netisoMaxTrusted {
		return nil, fmt.Errorf("trusted_jobs: at most %d", netisoMaxTrusted)
	}
	sort.Strings(out)
	return out, nil
}

// PUT /api/cluster/network-isolation {"mode","trusted_jobs"} (admin; an
// omitted field stays as it is)
func (s *Server) putNetiso(w http.ResponseWriter, r *http.Request) {
	var b netisoPut
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&b); err != nil {
		httpErr(w, 400, err)
		return
	}
	st, err := s.store.GetNetisoSettings()
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	var notes []string
	if b.Mode != nil {
		if !netiso.ValidMode(*b.Mode) {
			httpErr(w, 422, errors.New(`mode: "off", "audit" or "enforce"`))
			return
		}
		if *b.Mode != st.Mode {
			notes = append(notes, "mode "+*b.Mode)
		}
		st.Mode = *b.Mode
	}
	if b.TrustedJobs != nil {
		list, err := normalizeTrusted(*b.TrustedJobs)
		if err != nil {
			httpErr(w, 422, err)
			return
		}
		if !slices.Equal(list, st.TrustedJobs) {
			notes = append(notes, "trusted jobs "+cmpOr(strings.Join(list, " "), "none"))
		}
		st.TrustedJobs = list
	}
	if len(notes) > 0 {
		st.By, st.At = who(r).Name, time.Now().UTC()
		if err := s.store.PutNetisoSettings(st); err != nil {
			httpErr(w, 500, err)
			return
		}
		note := "network isolation: " + strings.Join(notes, ", ")
		addAuditNote(r, note)
		s.emit(store.Event{Time: time.Now().UTC(), Type: "network_isolation_changed", Name: "network-isolation", User: who(r).Name, Detail: note})
		// Publish at once rather than at the loop's next turn.
		go s.loopRun("network-isolation", func() { s.netisoOnce(context.Background(), time.Now().UTC()) })
	}
	s.getNetiso(w, r)
}
