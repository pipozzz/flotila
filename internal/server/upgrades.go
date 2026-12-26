package server

// Rolling upgrades of the cluster (admin), node by node. The control plane
// has no root on the machines: the node agent bootstrap.sh installs
// (flotila-agent, a systemd service) polls its operation in
// flotila/cluster/ops/<node id> and reports in flotila/cluster/agents/<node
// id>. Two kinds exist:
//
//   - hashicorp: install the given Nomad/Consul package versions, restart
//     the agents. Servers first (the leader last), then clients.
//   - flotila: run bootstrap.sh of a release, on the first node with
//     --version (ACL policies, edge, control plane, like a manual upgrade),
//     then on every other node without options.
//
// One node at a time: the next starts once the agent reported success, the
// node is ready and, after a server, Raft is healthy again. A failure stops
// the upgrade; resume retries that node.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/store"
)

var semverPat = regexp.MustCompile(`^[0-9]{1,4}\.[0-9]{1,4}\.[0-9]{1,4}$`)

func semverRe(v string) bool { return semverPat.MatchString(v) }

// versionLess compares x.y.z versions numerically.
func versionLess(a, b string) bool {
	pa, pb := strings.Split(a, "."), strings.Split(b, ".")
	for i := 0; i < len(pa) && i < len(pb); i++ {
		x, _ := strconv.Atoi(pa[i])
		y, _ := strconv.Atoi(pb[i])
		if x != y {
			return x < y
		}
	}
	return len(pa) < len(pb)
}

const (
	upgradeStepTimeoutHashicorp = 15 * time.Minute
	upgradeStepTimeoutFlotila   = 30 * time.Minute
)

type upgradeView struct {
	Upgrade *store.Upgrade `json:"upgrade"`
	Latest  latestVersions `json:"latest"`
	Flotila string         `json:"flotila_version"` // this build
}

func (s *Server) getUpgrade(w http.ResponseWriter, r *http.Request) {
	v := upgradeView{Latest: s.latest.get(), Flotila: Version}
	if u, err := s.store.GetUpgrade(); err == nil {
		v.Upgrade = u
	} else if !errors.Is(err, store.ErrNotFound) {
		httpErr(w, 502, err)
		return
	}
	writeJSON(w, v)
}

// startUpgrade: {"kind":"hashicorp","nomad":"2.1.2","consul":"2.1.2"} or
// {"kind":"flotila","version":"0.5.0"}.
func (s *Server) startUpgrade(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Kind    string `json:"kind"`
		Nomad   string `json:"nomad"`
		Consul  string `json:"consul"`
		Version string `json:"version"`
		// Announce: a banner to every user while it runs (announcements.go).
		Announce bool `json:"announce"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&body); err != nil {
		httpErr(w, 400, err)
		return
	}
	body.Version = strings.TrimPrefix(strings.TrimSpace(body.Version), "v")
	body.Nomad, body.Consul = strings.TrimSpace(body.Nomad), strings.TrimSpace(body.Consul)
	switch body.Kind {
	case "hashicorp":
		if body.Nomad == "" && body.Consul == "" {
			httpErr(w, 422, errors.New("nomad and/or consul: the versions to install"))
			return
		}
		for k, v := range map[string]string{"nomad": body.Nomad, "consul": body.Consul} {
			if v != "" && !semverRe(v) {
				httpErr(w, 422, fmt.Errorf("%s: a version like 2.1.1", k))
				return
			}
		}
		body.Version = ""
	case "flotila":
		if !semverRe(body.Version) {
			httpErr(w, 422, errors.New("version: a flotila release like 0.5.0"))
			return
		}
		body.Nomad, body.Consul = "", ""
	default:
		httpErr(w, 422, errors.New(`kind: "hashicorp" (Nomad and Consul) or "flotila"`))
		return
	}
	cur, err := s.store.GetUpgrade()
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		httpErr(w, 502, err)
		return
	}
	if cur != nil && cur.State == "running" {
		httpErr(w, 409, errors.New("an upgrade is running: wait for it, or cancel it"))
		return
	}

	health, _, err := s.nomad.Operator().AutopilotServerHealth(nil)
	if err != nil {
		httpErr(w, 502, err)
		return
	}
	if !health.Healthy {
		httpErr(w, 409, errors.New("Raft is not healthy: every server must be up before an upgrade"))
		return
	}
	stubs, _, err := s.nomad.Nodes().List(nil)
	if err != nil {
		httpErr(w, 502, err)
		return
	}
	agents, err := s.store.ListAgents()
	if err != nil {
		httpErr(w, 502, err)
		return
	}
	servers := map[string]bool{} // by address
	for _, sv := range health.Servers {
		servers[hostOf(sv.Address)] = true
	}
	// The leader goes last (one election). Autopilot's Leader flag can lag
	// behind a new cluster's first election: ask the status endpoint.
	leader, err := s.nomad.Status().Leader()
	if err != nil {
		httpErr(w, 502, err)
		return
	}
	leader = hostOf(leader)
	type cand struct {
		step   store.UpgradeStep
		leader bool
	}
	var cands []cand
	var noAgent, down []string
	firsts := 0
	for _, st := range stubs {
		if st.Status != "ready" {
			down = append(down, st.Name)
			continue
		}
		n, _, err := s.nomad.Nodes().Info(st.ID, nil)
		if err != nil {
			httpErr(w, 502, err)
			return
		}
		addr := hostOf(n.HTTPAddr)
		c := cand{step: store.UpgradeStep{Node: n.ID, Name: n.Name, Server: servers[addr], State: "pending"}, leader: addr == leader}
		a := agents[n.ID]
		if a != nil && a.Mode == "init" {
			c.step.First = true
			firsts++
		}
		if body.Kind == "hashicorp" {
			for _, p := range [][2]string{{body.Nomad, n.Attributes["nomad.version"]}, {body.Consul, n.Attributes["consul.version"]}} {
				if p[0] != "" && p[1] != "" && versionLess(p[0], p[1]) {
					httpErr(w, 422, fmt.Errorf("%s runs %s: Nomad and Consul do not support downgrades", n.Name, p[1]))
					return
				}
			}
			if (body.Nomad == "" || n.Attributes["nomad.version"] == body.Nomad) && (body.Consul == "" || n.Attributes["consul.version"] == body.Consul) {
				c.step.State, c.step.Message = "skipped", "already at these versions"
			}
		}
		if a == nil && c.step.State == "pending" {
			noAgent = append(noAgent, n.Name)
		}
		cands = append(cands, c)
	}
	if len(noAgent) > 0 {
		sort.Strings(noAgent)
		httpErr(w, 409, fmt.Errorf("no node agent on %s: run bootstrap.sh v0.4.0 or newer there (the join command again, or bootstrap.sh without options on the first node)", strings.Join(noAgent, ", ")))
		return
	}
	if body.Kind == "flotila" && firsts != 1 {
		httpErr(w, 409, errors.New("cannot tell the first node (where bootstrap.sh made the cluster) from the node agents' reports"))
		return
	}
	// flotila: the first node first (new policies, jobs, control plane);
	// then servers, the leader last; then clients.
	rank := func(c cand) int {
		switch {
		case body.Kind == "flotila" && c.step.First:
			return 0
		case c.step.Server && !c.leader:
			return 1
		case c.step.Server:
			return 2
		}
		return 3
	}
	sort.SliceStable(cands, func(i, j int) bool {
		if rank(cands[i]) != rank(cands[j]) {
			return rank(cands[i]) < rank(cands[j])
		}
		return cands[i].step.Name < cands[j].step.Name
	})
	now := time.Now().UTC()
	u := &store.Upgrade{ID: now.Format("20060102-150405"), Kind: body.Kind, Nomad: body.Nomad, Consul: body.Consul,
		Version: body.Version, State: "running", By: who(r).Name, Started: now, Steps: []store.UpgradeStep{}}
	for _, c := range cands {
		u.Steps = append(u.Steps, c.step)
	}
	if len(down) > 0 {
		sort.Strings(down)
		u.Error = "left out, not ready: " + strings.Join(down, ", ")
	}
	if cur != nil {
		u.Index = cur.Index
	}
	if err := s.store.PutUpgrade(u); err != nil {
		httpErr(w, 409, fmt.Errorf("another upgrade was started meanwhile: %w", err))
		return
	}
	if body.Announce {
		to := "flotila " + u.Version
		if u.Kind == "hashicorp" {
			var parts []string
			if u.Nomad != "" {
				parts = append(parts, "Nomad "+u.Nomad)
			}
			if u.Consul != "" {
				parts = append(parts, "Consul "+u.Consul)
			}
			to = strings.Join(parts, " and ")
		}
		s.announceFrom("upgrade:"+u.ID, "Rolling upgrade of the cluster to "+to,
			"Nodes are upgraded one at a time; apps keep running, changes may be slower and apps with a single instance can restart.",
			u.By, now.Add(24*time.Hour))
	}
	go s.upgradeOnce(context.Background())
	w.WriteHeader(http.StatusAccepted)
	writeJSON(w, u)
}

// cancelUpgrade stops after the node being upgraded now.
func (s *Server) cancelUpgrade(w http.ResponseWriter, r *http.Request) {
	u, err := s.store.GetUpgrade()
	if err != nil || u.State != "running" {
		httpErr(w, 409, errors.New("no upgrade is running"))
		return
	}
	u.Cancel = true
	if i := u.Current(); i < 0 || u.Steps[i].State == "pending" {
		s.cancelRest(u)
	}
	if err := s.store.PutUpgrade(u); err != nil {
		httpErr(w, 409, errors.New("the upgrade changed meanwhile; try again"))
		return
	}
	if u.State == "cancelled" {
		s.endAnnouncementsFrom("upgrade:" + u.ID)
	}
	writeJSON(w, u)
}

// resumeUpgrade retries the node that failed and goes on from there.
func (s *Server) resumeUpgrade(w http.ResponseWriter, r *http.Request) {
	u, err := s.store.GetUpgrade()
	if err != nil || u.State != "failed" {
		httpErr(w, 409, errors.New("no failed upgrade to resume"))
		return
	}
	for i := range u.Steps {
		if u.Steps[i].State == "failed" {
			u.Steps[i].State, u.Steps[i].Message = "pending", ""
		}
	}
	u.State, u.Error, u.Finished, u.Cancel = "running", "", time.Time{}, false
	if err := s.store.PutUpgrade(u); err != nil {
		httpErr(w, 409, errors.New("the upgrade changed meanwhile; try again"))
		return
	}
	go s.upgradeOnce(context.Background())
	writeJSON(w, u)
}

func (s *Server) cancelRest(u *store.Upgrade) {
	for j := range u.Steps {
		if u.Steps[j].State == "pending" {
			u.Steps[j].State, u.Steps[j].Message = "skipped", "cancelled"
		}
	}
	u.State, u.Finished = "cancelled", time.Now().UTC()
}

// Upgrades runs on every replica. Steps are idempotent (an operation's ID
// is derived from the step and attempt) and records are written with
// check-and-set, so replicas need no lease: a lost race is re-read.
func (s *Server) Upgrades(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.loopRun("upgrades", func() { s.upgradeOnce(ctx) })
		}
	}
}

func (s *Server) upgradeOnce(ctx context.Context) {
	if s.writable() != nil {
		return
	}
	s.upgradeMu.Lock()
	defer s.upgradeMu.Unlock()
	u, err := s.store.GetUpgrade()
	if err != nil || u.State != "running" {
		return
	}
	if s.advanceUpgrade(ctx, u) {
		if err := s.store.PutUpgrade(u); err != nil {
			slog.Debug("upgrade: write", "err", err)
		} else if u.State != "running" {
			s.endAnnouncementsFrom("upgrade:" + u.ID) // its banner, if one was made
		}
	}
}

// advanceUpgrade moves the current step on; true when u changed.
func (s *Server) advanceUpgrade(ctx context.Context, u *store.Upgrade) bool {
	now := time.Now().UTC()
	i := u.Current()
	if i < 0 {
		u.State, u.Finished = "done", now
		return true
	}
	st := &u.Steps[i]
	fail := func(msg string) bool {
		st.State, st.Message, st.Finished = "failed", msg, now
		u.State, u.Error, u.Finished = "failed", st.Name+": "+msg, now
		return true
	}
	note := func(msg string) bool {
		if st.Message == msg {
			return false
		}
		st.Message = msg
		return true
	}
	q := (&api.QueryOptions{}).WithContext(ctx)
	switch st.State {
	case "pending":
		if u.Cancel {
			s.cancelRest(u)
			return true
		}
		n, _, err := s.nomad.Nodes().Info(st.Node, q)
		if err != nil {
			if isNotFound(err) {
				st.State, st.Message, st.Finished = "skipped", "the node is gone", now
				return true
			}
			return false
		}
		if n.Status != "ready" {
			return fail("the node is " + n.Status)
		}
		if u.Kind == "hashicorp" && atVersions(u, n.Attributes["nomad.version"], n.Attributes["consul.version"]) {
			st.State, st.Message, st.Finished = "skipped", "already at these versions", now
			return true
		}
		if h, _, err := s.nomad.Operator().AutopilotServerHealth(q); err != nil || !h.Healthy {
			return note("waiting for Raft to be healthy")
		}
		st.Attempts++
		st.Op = fmt.Sprintf("%s-%d-%d", u.ID, i, st.Attempts)
		op := store.NodeOp{ID: st.Op, Kind: u.Kind, Nomad: u.Nomad, Consul: u.Consul, Version: u.Version}
		if err := s.store.PutNodeOp(st.Node, op); err != nil {
			slog.Warn("upgrade: send operation", "node", st.Name, "err", err)
			return false
		}
		st.State, st.Started, st.Finished, st.Message = "upgrading", now, time.Time{}, "sent to the node agent"
		return true

	case "upgrading":
		timeout := upgradeStepTimeoutHashicorp
		if u.Kind == "flotila" {
			timeout = upgradeStepTimeoutFlotila
		}
		changed := false
		if a, err := s.store.GetAgent(st.Node); err == nil && a.Op == st.Op {
			switch a.State {
			case "failed":
				msg := a.Message
				if msg == "" {
					msg = "the node agent reported a failure"
				}
				return fail(msg)
			case "running":
				changed = note(firstNonEmpty(a.Message, "upgrading"))
			case "done":
				if u.Kind == "hashicorp" && !atVersions(u, a.Nomad, a.Consul) {
					return fail(fmt.Sprintf("the node runs Nomad %s, Consul %s after the upgrade", a.Nomad, a.Consul))
				}
				n, _, err := s.nomad.Nodes().Info(st.Node, q)
				if err != nil || n.Status != "ready" {
					changed = note("waiting for the node to be ready")
					break
				}
				if h, _, err := s.nomad.Operator().AutopilotServerHealth(q); err != nil || !h.Healthy {
					changed = note("waiting for Raft to be healthy")
					break
				}
				st.State, st.Message, st.Finished = "done", "", now
				s.store.DeleteNodeOp(st.Node)
				return true
			}
		}
		if now.Sub(st.Started) > timeout {
			msg := fmt.Sprintf("not done after %s", timeout)
			if st.Message != "" && st.Message != "sent to the node agent" {
				msg += " (" + st.Message + ")"
			} else {
				msg += ": is the node agent running? (systemctl status flotila-agent)"
			}
			return fail(msg)
		}
		return changed
	}
	return false
}

func atVersions(u *store.Upgrade, nomad, consul string) bool {
	return (u.Nomad == "" || nomad == u.Nomad) && (u.Consul == "" || consul == u.Consul)
}

func firstNonEmpty(xs ...string) string {
	for _, x := range xs {
		if x != "" {
			return x
		}
	}
	return ""
}

// latestVersions are the newest releases, fetched at most hourly
// (FLOTILA_RELEASES_API: HashiCorp's releases API, FLOTILA_GITHUB_API and
// FLOTILA_REPO: flotila's releases; "off" turns a lookup off).
type latestVersions struct {
	Nomad   string `json:"nomad,omitempty"`
	Consul  string `json:"consul,omitempty"`
	Flotila string `json:"flotila,omitempty"`
}

type latestCache struct {
	mu      sync.Mutex
	v       latestVersions
	fetched time.Time
	busy    bool
}

// get returns what is cached and refreshes it in the background.
func (c *latestCache) get() latestVersions {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.busy && time.Since(c.fetched) > time.Hour {
		c.busy = true
		go c.refresh()
	}
	return c.v
}

func (c *latestCache) refresh() {
	var v latestVersions
	hc := &http.Client{Timeout: 10 * time.Second}
	getJSON := func(url string, out any) {
		resp, err := hc.Get(url)
		if err != nil {
			return
		}
		defer resp.Body.Close()
		if resp.StatusCode == 200 {
			json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(out)
		}
	}
	if base := envOr("FLOTILA_RELEASES_API", "https://api.releases.hashicorp.com"); base != "off" {
		for _, p := range []struct {
			name string
			dst  *string
		}{{"nomad", &v.Nomad}, {"consul", &v.Consul}} {
			var r struct {
				Version string `json:"version"`
			}
			getJSON(strings.TrimRight(base, "/")+"/v1/releases/"+p.name+"/latest", &r)
			if semverRe(r.Version) {
				*p.dst = r.Version
			}
		}
	}
	if base := envOr("FLOTILA_GITHUB_API", "https://api.github.com"); base != "off" {
		var r struct {
			Tag string `json:"tag_name"`
		}
		getJSON(strings.TrimRight(base, "/")+"/repos/"+envOr("FLOTILA_REPO", "pipozzz/flotila")+"/releases/latest", &r)
		if t := strings.TrimPrefix(r.Tag, "v"); semverRe(t) {
			v.Flotila = t
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.busy, c.fetched = false, time.Now()
	if v != (latestVersions{}) {
		c.v = v
	}
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}
