package server

// Cluster management (admin): the Nomad nodes with their roles, versions
// and load, the Raft servers' health, drain and scheduling eligibility, a
// join command for new client nodes, and removing nodes that are gone.

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/store"
)

var poolNameRe = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,128}$`)

type clusterNode struct {
	ID         string     `json:"id"`
	Name       string     `json:"name"`
	Address    string     `json:"address"` // private address (Nomad HTTP)
	PublicIP   string     `json:"public_ip,omitempty"`
	Datacenter string     `json:"datacenter"`
	Pool       string     `json:"pool"`
	Class      string     `json:"class,omitempty"`
	Status     string     `json:"status"` // initializing | ready | down | disconnected
	Eligible   bool       `json:"eligible"`
	Drain      *drainView `json:"drain,omitempty"`
	Server     bool       `json:"server"`
	Edge       bool       `json:"edge"`
	Nomad      string     `json:"nomad_version"`
	Consul     string     `json:"consul_version,omitempty"`
	Docker     string     `json:"docker_version,omitempty"`
	DockerOK   bool       `json:"docker_healthy"`
	OS         string     `json:"os,omitempty"`
	// Arch: the node's cpu.arch (Go's names: amd64, arm64; source.platforms).
	Arch       string `json:"arch,omitempty"`
	CPU        int64  `json:"cpu"` // MHz schedulable
	CPUUsed    int64  `json:"cpu_used"`
	Memory     int64  `json:"memory_mb"`
	MemoryUsed int64  `json:"memory_used_mb"`
	Allocs     int    `json:"allocs"` // running or pending
	// Devices: the node's fingerprinted devices (GPUs; gpu.go).
	Devices []deviceView `json:"devices,omitempty"`
	// The node agent (bootstrap.sh) that carries out upgrades; nil: none.
	Agent *store.Agent `json:"agent,omitempty"`
	// Meta: the node's merged meta (configuration + node meta API; Nomad
	// batches API changes, so a change shows here within about 10 s).
	Meta map[string]string `json:"meta,omitempty"`
	// Machine: the cloud server flotila made for it (cloudnodes.go); removing
	// the node deletes it.
	Machine *store.NodeMachine `json:"machine,omitempty"`
}

type drainView struct {
	Deadline time.Time `json:"deadline,omitzero"` // allocations are stopped by then
	Started  time.Time `json:"started,omitzero"`
}

type clusterServer struct {
	Name        string    `json:"name"`
	Address     string    `json:"address"`
	Node        string    `json:"node_id,omitempty"` // the client node on the same machine
	Version     string    `json:"version"`
	Leader      bool      `json:"leader"`
	Voter       bool      `json:"voter"`
	Healthy     bool      `json:"healthy"`
	SerfStatus  string    `json:"serf_status"`
	StableSince time.Time `json:"stable_since,omitzero"`
}

type clusterView struct {
	Nodes   []clusterNode   `json:"nodes"`
	Servers []clusterServer `json:"servers"`
	// Raft: servers needed for a majority and how many failures it survives.
	Quorum           int      `json:"quorum"`
	FailureTolerance int      `json:"failure_tolerance"`
	Healthy          bool     `json:"healthy"`
	ServersError     string   `json:"servers_error,omitempty"`
	JoinAvailable    bool     `json:"join_available"` // flotila can print a client join command
	Pools            []string `json:"pools"`
	// Machines: cloud servers flotila made that have not joined (yet).
	Machines []machineView `json:"machines,omitempty"`
	// Scheduler: Nomad's scheduler settings (memory oversubscription for
	// memory_max_mb; memorymax.go).
	Scheduler      *schedulerView `json:"scheduler,omitempty"`
	SchedulerError string         `json:"scheduler_error,omitempty"`
}

func hostOf(addr string) string {
	if h, _, err := net.SplitHostPort(addr); err == nil {
		return h
	}
	return addr
}

func (s *Server) cluster(w http.ResponseWriter, r *http.Request) {
	q := (&api.QueryOptions{Params: map[string]string{"resources": "true"}}).WithContext(r.Context())
	stubs, _, err := s.nomad.Nodes().List(q)
	if err != nil {
		httpErr(w, 502, err)
		return
	}
	// Every namespace: the platform's jobs in flotila-system use the nodes too.
	qa := (&api.QueryOptions{Namespace: "*", Params: map[string]string{"resources": "true"}}).WithContext(r.Context())
	allocs, _, err := s.nomad.Allocations().List(qa)
	if err != nil {
		httpErr(w, 502, err)
		return
	}
	usedCPU, usedMem, count := map[string]int64{}, map[string]int64{}, map[string]int{}
	for _, a := range allocs {
		if a.ClientStatus != "running" && a.ClientStatus != "pending" || a.DesiredStatus != "run" {
			continue
		}
		count[a.NodeID]++
		if a.AllocatedResources == nil {
			continue
		}
		for _, t := range heldTasks(a) {
			usedCPU[a.NodeID] += t.Cpu.CpuShares
			usedMem[a.NodeID] += t.Memory.MemoryMB
		}
	}
	devUsed := usedDevices(allocs)
	v := clusterView{Nodes: []clusterNode{}, Servers: []clusterServer{}, Pools: []string{}}
	pools := map[string]bool{"default": true}
	for _, st := range stubs {
		n := clusterNode{ID: st.ID, Name: st.Name, Address: hostOf(st.Address), Datacenter: st.Datacenter, Pool: st.NodePool,
			Class: st.NodeClass, Status: st.Status, Eligible: st.SchedulingEligibility == "eligible", Nomad: st.Version,
			CPUUsed: usedCPU[st.ID], MemoryUsed: usedMem[st.ID], Allocs: count[st.ID]}
		pools[st.NodePool] = true
		if d, ok := st.Drivers["docker"]; ok {
			n.DockerOK = d.Healthy
			n.Docker = d.Attributes["driver.docker.version"]
		}
		n.Devices = devicesOf(st.NodeResources)
		for i, d := range n.Devices {
			n.Devices[i].Used = devUsed[st.ID][d.Vendor+"/"+d.Type+"/"+d.Model]
		}
		if st.NodeResources != nil {
			n.CPU, n.Memory = st.NodeResources.Cpu.CpuShares, st.NodeResources.Memory.MemoryMB
			if rr := st.ReservedResources; rr != nil {
				n.CPU -= int64(rr.Cpu.CpuShares)
				n.Memory -= int64(rr.Memory.MemoryMB)
			}
		}
		if full, _, err := s.nomad.Nodes().Info(st.ID, (&api.QueryOptions{AllowStale: true}).WithContext(r.Context())); err == nil {
			n.Address = hostOf(full.HTTPAddr)
			n.Edge = full.Meta["flotila_edge"] == "true"
			n.PublicIP = full.Meta[publicIPMeta]
			n.Consul = full.Attributes["consul.version"]
			n.OS = strings.TrimSpace(full.Attributes["os.name"] + " " + full.Attributes["os.version"])
			n.Arch = full.Attributes["cpu.arch"]
			n.Meta = full.Meta
			if ds := full.DrainStrategy; ds != nil {
				n.Drain = &drainView{Deadline: ds.ForceDeadline, Started: ds.StartedAt}
			}
		} else if st.Drain {
			n.Drain = &drainView{}
		}
		v.Nodes = append(v.Nodes, n)
	}
	sort.Slice(v.Nodes, func(i, j int) bool { return v.Nodes[i].Name < v.Nodes[j].Name })
	if agents, err := s.store.ListAgents(); err == nil {
		for i := range v.Nodes {
			v.Nodes[i].Agent = agents[v.Nodes[i].ID]
		}
	}

	if gs, err := s.store.ListGroups(); err != nil {
		slog.Warn("cluster: autoscaling groups", "err", err)
	} else {
		for i := range v.Nodes {
			v.Nodes[i].Machine = groupMachineSeen(gs, v.Nodes[i].ID)
		}
	}
	if ms, err := s.store.ListMachines(); err != nil {
		slog.Warn("cluster: machines", "err", err)
	} else {
		for _, m := range ms {
			if i := slices.IndexFunc(v.Nodes, func(n clusterNode) bool { return n.Name == m.Name }); i >= 0 {
				v.Nodes[i].Machine = &m
			} else {
				v.Machines = append(v.Machines, machineView{m, time.Since(m.At) > joinTimeout})
			}
		}
	}

	if h, _, err := s.nomad.Operator().AutopilotServerHealth((&api.QueryOptions{}).WithContext(r.Context())); err != nil {
		v.ServersError = err.Error()
	} else {
		v.Healthy, v.FailureTolerance = h.Healthy, h.FailureTolerance
		voters := 0
		for _, sv := range h.Servers {
			cs := clusterServer{Name: sv.Name, Address: hostOf(sv.Address), Version: sv.Version, Leader: sv.Leader,
				Voter: sv.Voter, Healthy: sv.Healthy, SerfStatus: sv.SerfStatus, StableSince: sv.StableSince}
			if sv.Voter {
				voters++
			}
			for i := range v.Nodes {
				if v.Nodes[i].Address == cs.Address {
					v.Nodes[i].Server = true
					cs.Node = v.Nodes[i].ID
				}
			}
			v.Servers = append(v.Servers, cs)
		}
		v.Quorum = voters/2 + 1
		sort.Slice(v.Servers, func(i, j int) bool { return v.Servers[i].Name < v.Servers[j].Name })
	}
	if _, err := s.store.ClusterJoin(); err == nil {
		v.JoinAvailable = true
	}
	for p := range pools {
		v.Pools = append(v.Pools, p)
	}
	sort.Strings(v.Pools)
	if v.Scheduler, err = s.schedulerView(); err != nil {
		v.SchedulerError = err.Error()
	}
	writeJSON(w, v)
}

func (s *Server) nodeByID(w http.ResponseWriter, r *http.Request) *api.Node {
	n, _, err := s.nomad.Nodes().Info(r.PathValue("id"), nil)
	if err != nil {
		if isNotFound(err) {
			httpErr(w, 404, errors.New("node not found"))
		} else {
			httpErr(w, 502, err)
		}
		return nil
	}
	return n
}

// drainNode: {"deadline_seconds": 600} moves the node's allocations
// elsewhere (system jobs such as the edge keep running) and marks it
// ineligible; DELETE cancels the drain and makes it eligible again.
func (s *Server) drainNode(w http.ResponseWriter, r *http.Request) {
	n := s.nodeByID(w, r)
	if n == nil {
		return
	}
	var body struct {
		Deadline *int `json:"deadline_seconds"`
	}
	json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&body)
	deadline := 600
	if body.Deadline != nil {
		deadline = *body.Deadline
	}
	if deadline < 0 || deadline > 86400 {
		httpErr(w, 422, errors.New("deadline_seconds: 0 to 86400 (0: stop allocations now)"))
		return
	}
	spec := &api.DrainSpec{Deadline: time.Duration(deadline) * time.Second, IgnoreSystemJobs: true}
	if deadline == 0 {
		spec.Deadline = -1 // Nomad: force, now
	}
	if _, err := s.nomad.Nodes().UpdateDrainOpts(n.ID, &api.DrainOptions{DrainSpec: spec, Meta: map[string]string{"by": "flotila:" + who(r).Name}}, nil); err != nil {
		httpErr(w, 502, err)
		return
	}
	writeJSON(w, map[string]string{"node": n.Name, "status": "draining"})
}

func (s *Server) undrainNode(w http.ResponseWriter, r *http.Request) {
	n := s.nodeByID(w, r)
	if n == nil {
		return
	}
	if _, err := s.nomad.Nodes().UpdateDrainOpts(n.ID, &api.DrainOptions{DrainSpec: nil, MarkEligible: true}, nil); err != nil {
		httpErr(w, 502, err)
		return
	}
	writeJSON(w, map[string]string{"node": n.Name, "status": "eligible"})
}

// nodeEligibility: {"eligible": false} keeps new allocations off the node
// without moving the running ones.
func (s *Server) nodeEligibility(w http.ResponseWriter, r *http.Request) {
	n := s.nodeByID(w, r)
	if n == nil {
		return
	}
	var body struct {
		Eligible *bool `json:"eligible"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&body); err != nil || body.Eligible == nil {
		httpErr(w, 422, errors.New(`{"eligible": true|false}`))
		return
	}
	if n.DrainStrategy != nil && *body.Eligible {
		httpErr(w, 409, errors.New("the node is draining: cancel the drain instead"))
		return
	}
	if _, err := s.nomad.Nodes().ToggleEligibility(n.ID, *body.Eligible, nil); err != nil {
		httpErr(w, 502, err)
		return
	}
	writeJSON(w, map[string]any{"node": n.Name, "eligible": *body.Eligible})
}

// nodeDown: the node stopped answering. Nomad calls it "disconnected"
// while an instance there waits for its machine (a disconnect block: the
// build registry bound to one), else "down".
func nodeDown(status string) bool {
	return status == api.NodeStatusDown || status == api.NodeStatusDisconnected
}

// removeNode forgets a node that is down (its machine was shut down or
// lost). A running node would register again: drain it and shut it down
// first. Servers leave Raft with their own agent, not here. A node whose
// machine flotila made (also an autoscaling group) may be up and drained: the
// machine is deleted (?force=true: although volumes are on it).
func (s *Server) removeNode(w http.ResponseWriter, r *http.Request) {
	n := s.nodeByID(w, r)
	if n == nil {
		return
	}
	m, err := s.nodeMachine(n)
	if err == nil && m == nil {
		m, err = s.groupMachine(r.Context(), n)
	}
	if err != nil {
		httpErr(w, 502, err)
		return
	}
	if m != nil {
		if code, err := s.machineInUse(r.Context(), n, r.URL.Query().Get("force") == "true"); err != nil {
			httpErr(w, code, err)
			return
		}
	} else if !nodeDown(n.Status) {
		httpErr(w, 409, fmt.Errorf("node %s is %s: drain it, shut the machine down, then remove it once it is down", n.Name, n.Status))
		return
	}
	if h, _, err := s.nomad.Operator().AutopilotServerHealth(nil); err == nil {
		for _, sv := range h.Servers {
			if hostOf(sv.Address) == hostOf(n.HTTPAddr) && sv.SerfStatus != "left" {
				httpErr(w, 409, fmt.Errorf("node %s is also a Nomad server (%s): remove the server from Raft first (nomad server force-leave / operator raft remove-peer)", n.Name, sv.Name))
				return
			}
		}
	}
	if m != nil {
		del := s.deleteMachine
		if m.Group != "" {
			del = s.deleteGroupMachine
		}
		if err := del(r.Context(), m); err != nil {
			httpErr(w, 502, err)
			return
		}
		slog.Info("cluster: node's machine deleted", "node", n.Name, "cloud", m.Cloud, "by", who(r).Name)
	}
	if _, _, err := s.nomad.Nodes().Purge(n.ID, nil); err != nil {
		httpErr(w, 502, err)
		return
	}
	if m != nil && m.Group == "" {
		if err := s.store.DeleteMachine(m.Name); err != nil {
			httpErr(w, 502, err)
			return
		}
	}
	s.store.ForgetNode(n.ID)
	s.store.ForgetNetisoNode(n.ID)
	w.WriteHeader(http.StatusNoContent)
}

var errNoJoin = errors.New("no join settings (flotila/cluster/join): clusters made with bootstrap.sh v0.3.0 or newer (with TLS) have them; run bootstrap.sh again on the first node")

// joinCommand prints a command that joins a new machine as a client node:
// a 24 h join JWT (logs in as a token that reads only the client bundle),
// the servers' key pin and a 24 h introduction token for the pool. Clusters
// not migrated yet get their long-lived token instead (legacy_token).
func (s *Server) joinCommand(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Pool string `json:"pool"`
		Edge bool   `json:"edge"`
	}
	json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&body)
	if body.Pool == "" {
		body.Pool = "default"
	}
	if !poolNameRe.MatchString(body.Pool) {
		httpErr(w, 422, errors.New("pool: letters, digits, - and _"))
		return
	}
	js, err := s.store.ClusterJoin()
	if errors.Is(err, store.ErrNotFound) {
		httpErr(w, 409, errNoJoin)
		return
	} else if err != nil {
		httpErr(w, 500, err)
		return
	}
	leader, err := s.nomad.Status().Leader()
	if err != nil {
		httpErr(w, 502, fmt.Errorf("nomad leader: %w", err))
		return
	}
	ttl := 24 * time.Hour
	token, _, err := joinCredential(js, "join-command-"+body.Pool, ttl, time.Now())
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	intro, _, err := s.nomad.ACLIdentity().CreateClientIntroductionToken(&api.ACLIdentityClientIntroductionTokenRequest{TTL: ttl, NodePool: body.Pool}, nil)
	if err != nil {
		httpErr(w, 502, fmt.Errorf("introduction token: %w", err))
		return
	}
	q := func(v string) string { return "'" + strings.ReplaceAll(v, "'", `'\''`) + "'" }
	args := []string{"--join " + hostOf(leader), "--join-token " + q(token), "--pin " + q(js.Pin), "--intro-token " + q(intro.JWT), "--client"}
	if body.Pool != "default" {
		args = append(args, "--node-pool "+q(body.Pool))
	}
	if !body.Edge {
		args = append(args, "--no-edge")
	}
	cmd := "curl -fsSL " + q(js.Script) + " | sudo sh -s -- \\\n  " + strings.Join(args, " \\\n  ")
	writeJSON(w, map[string]any{"command": cmd, "pool": body.Pool, "edge": body.Edge, "expires": time.Now().Add(ttl).UTC(),
		// The token in the command never expires: bootstrap.sh on the first
		// node predates join JWTs (run it again there).
		"legacy_token": js.Key == ""})
}
