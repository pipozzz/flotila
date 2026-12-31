package server

// Platform health checks (admin): one place that looks at the parts of
// the platform that can be quietly misconfigured (Raft, versions, nodes,
// clocks, the edge and its certificates, backups, drills, volumes' disk
// space, components, the build registry, the control plane's token, 2FA
// of admins, the schema)
// and says what to do. GET /api/health/checks, `flotila doctor`, the
// Cluster → Health page; an hourly run under a lease records the statuses
// and reports checks that turn to fail (health_check_failed).

import (
	"cmp"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/auth"
	"github.com/pipozzz/flotila/internal/netguard"
	"github.com/pipozzz/flotila/internal/render"
	"github.com/pipozzz/flotila/internal/store"
)

const (
	healthCacheFor  = 30 * time.Second
	healthTimeout   = 20 * time.Second
	healthEvery     = time.Hour
	healthNotifyGap = 24 * time.Hour
	// Thresholds.
	healthDiskWarn, healthDiskFail = 85.0, 95.0
	healthMemWarn                  = 90.0
	healthSkewWarn, healthSkewFail = 2 * time.Second, 30 * time.Second
	healthCertWarnDays             = 14
	healthBackupStale              = 48 * time.Hour
	healthDrillStale               = 45 * 24 * time.Hour
	healthTokenWarn                = 14 * 24 * time.Hour
)

// healthCache keeps the last report for 30 s.
type healthCache struct {
	healthMu sync.Mutex
	health   *healthReport
}

// healthCheck is one finding.
type healthCheck struct {
	ID       string   `json:"id"`
	Category string   `json:"category"` // cluster, edge, data, platform, security
	Title    string   `json:"title"`
	Status   string   `json:"status"` // ok | warn | fail
	Finding  string   `json:"finding"`
	Hint     string   `json:"hint,omitempty"`
	Docs     string   `json:"docs,omitempty"`
	Items    []string `json:"items,omitempty"` // the nodes, databases, users concerned
}

type healthReport struct {
	Checked time.Time      `json:"checked"`
	Status  string         `json:"status"` // the worst
	Counts  map[string]int `json:"counts"`
	Checks  []healthCheck  `json:"checks"`
}

var healthRank = map[string]int{"ok": 0, "warn": 1, "fail": 2}

func worse(a, b string) string {
	if healthRank[b] > healthRank[a] {
		return b
	}
	return a
}

// unknownCheck: the check could not look (a warning, not a failure).
func unknownCheck(id, cat, title string, err error) healthCheck {
	return healthCheck{ID: id, Category: cat, Title: title, Status: "warn", Finding: "could not check: " + err.Error()}
}

// callJSON runs one of the API's own GET handlers in-process and decodes
// its answer (the checks reuse what the pages show).
func callJSON(ctx context.Context, h http.HandlerFunc, target string, out any) error {
	req := httptest.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	rec := httptest.NewRecorder()
	h(rec, req)
	if rec.Code >= 300 {
		var e struct {
			Error string `json:"error"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &e)
		return fmt.Errorf("%d %s", rec.Code, strings.TrimSpace(cmpOrStr(e.Error, rec.Body.String())))
	}
	return json.Unmarshal(rec.Body.Bytes(), out)
}

func cmpOrStr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// GET /api/health/checks (admin; ?refresh=true skips the 30 s cache)
func (s *Server) getHealthChecks(w http.ResponseWriter, r *http.Request) {
	s.healthMu.Lock()
	defer s.healthMu.Unlock()
	if s.health != nil && time.Since(s.health.Checked) < healthCacheFor && r.URL.Query().Get("refresh") != "true" {
		writeJSON(w, s.health)
		return
	}
	rep := s.runHealthChecks(context.WithoutCancel(r.Context()))
	s.health = rep
	writeJSON(w, rep)
}

func (s *Server) runHealthChecks(parent context.Context) *healthReport {
	ctx, cancel := context.WithTimeout(parent, healthTimeout)
	defer cancel()
	var cl clusterView
	clErr := callJSON(ctx, s.cluster, "/api/cluster", &cl)
	groups := []func() []healthCheck{
		func() []healthCheck { return s.checkRaft(cl, clErr) },
		func() []healthCheck { return []healthCheck{checkVersions(cl, clErr)} },
		func() []healthCheck { return []healthCheck{checkNodes(cl, clErr)} },
		func() []healthCheck { return checkMovesData(cl, clErr) },
		func() []healthCheck { return s.checkNodeResources(ctx, cl, clErr) },
		func() []healthCheck { return s.checkEdge(ctx) },
		func() []healthCheck { return []healthCheck{s.checkAppsDomainHealth(ctx)} },
		func() []healthCheck { return []healthCheck{s.checkDomainExpiry()} },
		func() []healthCheck { return s.checkBackups(ctx) },
		func() []healthCheck { return []healthCheck{s.checkSnapshots()} },
		func() []healthCheck { return []healthCheck{s.checkDrills()} },
		func() []healthCheck { return []healthCheck{s.checkVolumes()} },
		func() []healthCheck { return []healthCheck{s.checkCapacity(ctx)} },
		func() []healthCheck { return s.checkSharedStorageHealth(ctx) },
		func() []healthCheck { return []healthCheck{s.checkWraparound()} },
		func() []healthCheck { return []healthCheck{s.checkComponents(ctx)} },
		func() []healthCheck { return []healthCheck{s.checkRerender()} },
		func() []healthCheck { return []healthCheck{s.checkJobDrift()} },
		func() []healthCheck { return []healthCheck{s.checkRegistry(ctx)} },
		func() []healthCheck { return []healthCheck{s.checkToken(ctx)} },
		func() []healthCheck { return []healthCheck{s.checkTwoFactor()} },
		func() []healthCheck { return []healthCheck{s.checkLockdown()} },
		func() []healthCheck { return []healthCheck{s.checkDormancy()} },
		func() []healthCheck { return []healthCheck{s.checkHostBinds()} },
		func() []healthCheck { return []healthCheck{s.checkStableAddresses()} },
		func() []healthCheck { return []healthCheck{s.checkSchema()} },
		func() []healthCheck { return []healthCheck{s.checkVersion()} },
	}
	results := make([][]healthCheck, len(groups))
	var wg sync.WaitGroup
	for i, g := range groups {
		wg.Add(1)
		go func() {
			defer wg.Done()
			results[i] = g()
		}()
	}
	wg.Wait()
	rep := &healthReport{Checked: time.Now().UTC(), Status: "ok", Counts: map[string]int{"ok": 0, "warn": 0, "fail": 0}, Checks: []healthCheck{}}
	for _, cs := range results {
		for _, c := range cs {
			rep.Checks = append(rep.Checks, c)
			rep.Status = worse(rep.Status, c.Status)
			rep.Counts[c.Status]++
		}
	}
	return rep
}

// ---------- cluster ----------

func (s *Server) checkRaft(cl clusterView, err error) []healthCheck {
	const id, cat, title = "raft", "cluster", "Raft quorum"
	c := healthCheck{ID: id, Category: cat, Title: title, Docs: "/guide/cluster"}
	switch {
	case err != nil:
		return []healthCheck{unknownCheck(id, cat, title, err)}
	case cl.ServersError != "":
		c.Status, c.Finding = "fail", "the servers' health is unknown: "+cl.ServersError
		c.Hint = "check that a majority of the Nomad servers run and reach each other"
	case !cl.Healthy:
		c.Status = "fail"
		var bad []string
		for _, sv := range cl.Servers {
			if !sv.Healthy {
				bad = append(bad, sv.Name)
			}
		}
		c.Items = bad
		c.Finding = fmt.Sprintf("Raft is not healthy: %d of %d servers unhealthy", len(bad), len(cl.Servers))
		c.Hint = "bring the servers back or remove the ones that are gone (Cluster page)"
	case len(cl.Servers) < 3:
		c.Status = "warn"
		c.Finding = fmt.Sprintf("%d server(s): losing one stops all changes", len(cl.Servers))
		c.Hint = "run three servers (or five) for a quorum that survives a failure"
	case cl.FailureTolerance < 1:
		c.Status, c.Finding = "warn", fmt.Sprintf("%d servers, but the quorum tolerates no failure now", len(cl.Servers))
		c.Hint = "a server is missing or not stable yet; see the Cluster page"
	default:
		c.Status, c.Finding = "ok", fmt.Sprintf("%d servers, tolerates %d failure(s)", len(cl.Servers), cl.FailureTolerance)
	}
	return []healthCheck{c}
}

func checkVersions(cl clusterView, err error) healthCheck {
	const id, cat, title = "versions", "cluster", "Nomad and Consul versions"
	if err != nil {
		return unknownCheck(id, cat, title, err)
	}
	nomad, consul := map[string][]string{}, map[string][]string{}
	for _, sv := range cl.Servers {
		nomad[sv.Version] = append(nomad[sv.Version], "server "+sv.Name)
	}
	for _, n := range cl.Nodes {
		if nodeDown(n.Status) {
			continue
		}
		nomad[n.Nomad] = append(nomad[n.Nomad], n.Name)
		if n.Consul != "" {
			consul[n.Consul] = append(consul[n.Consul], n.Name)
		}
	}
	c := healthCheck{ID: id, Category: cat, Title: title, Status: "ok", Docs: "/guide/upgrading"}
	describe := func(name string, m map[string][]string) string {
		var vs []string
		for v, who := range m {
			vs = append(vs, fmt.Sprintf("%s %s (%d)", name, v, len(who)))
		}
		sort.Strings(vs)
		return strings.Join(vs, ", ")
	}
	if len(nomad) > 1 || len(consul) > 1 {
		c.Status = "warn"
		var parts []string
		if len(nomad) > 1 {
			parts = append(parts, describe("Nomad", nomad))
		}
		if len(consul) > 1 {
			parts = append(parts, describe("Consul", consul))
		}
		c.Finding = "mixed versions: " + strings.Join(parts, "; ")
		c.Hint = "finish the rolling upgrade (Cluster page, Upgrades)"
		return c
	}
	c.Finding = strings.TrimPrefix(describe("Nomad", nomad)+", "+describe("Consul", consul), ", ")
	c.Finding = strings.TrimSuffix(c.Finding, ", ")
	if c.Finding == "" {
		c.Finding = "no nodes"
	}
	return c
}

// checkMovesData: nodes whose instances leave their local disk behind when
// they move (Nomad's certificate there lacks a name; bootstrap.sh
// server_cert). Silent while all is well.
func checkMovesData(cl clusterView, err error) []healthCheck {
	if err != nil {
		return nil // the nodes' check says so
	}
	var bad []string
	for _, n := range cl.Nodes {
		if n.Agent != nil && n.Agent.MovesData == "no" && !nodeDown(n.Status) {
			bad = append(bad, n.Name)
		}
	}
	if len(bad) == 0 {
		return nil
	}
	return []healthCheck{{ID: "moves_data", Category: "cluster", Title: "Data of moved instances", Status: "warn", Docs: "/guide/cluster#rebalance", Items: bad,
		Finding: "logs, metrics and other data on a node's local disk are lost when their service leaves " + strings.Join(bad, ", "),
		Hint:    "upgrade flotila on every node (Cluster page, Upgrades), or run bootstrap.sh there after the first node"}}
}

func checkNodes(cl clusterView, err error) healthCheck {
	const id, cat, title = "nodes", "cluster", "Nodes"
	if err != nil {
		return unknownCheck(id, cat, title, err)
	}
	c := healthCheck{ID: id, Category: cat, Title: title, Status: "ok", Docs: "/guide/cluster"}
	var down, docker []string
	ready := 0
	for _, n := range cl.Nodes {
		switch {
		case nodeDown(n.Status):
			down = append(down, n.Name)
		case !n.DockerOK:
			docker = append(docker, n.Name)
		case n.Status == "ready":
			ready++
		}
	}
	switch {
	case len(docker) > 0:
		c.Status, c.Items = "fail", append(docker, down...)
		c.Finding = fmt.Sprintf("Docker is unhealthy on %s", strings.Join(docker, ", "))
		c.Hint = "check the Docker daemon on the node (systemctl status docker); its tasks cannot start"
	case len(down) > 0:
		c.Status, c.Items = "warn", down
		c.Finding = fmt.Sprintf("%d node(s) down: %s", len(down), strings.Join(down, ", "))
		c.Hint = "bring them back, or remove nodes that are gone on the Cluster page"
	default:
		c.Finding = fmt.Sprintf("%d node(s) ready", ready)
	}
	return c
}

// checkNodeResources reads each ready node's host stats: disk, memory and
// its clock against this replica's.
func (s *Server) checkNodeResources(ctx context.Context, cl clusterView, err error) []healthCheck {
	if err != nil {
		return []healthCheck{unknownCheck("disk", "cluster", "Disk and memory", err), unknownCheck("clock", "cluster", "Clocks", err)}
	}
	type stat struct {
		name      string
		disk, mem float64
		diskOn    string
		skew      time.Duration
		err       error
	}
	var nodes []clusterNode
	for _, n := range cl.Nodes {
		if n.Status == "ready" {
			nodes = append(nodes, n)
		}
	}
	stats := make([]stat, len(nodes))
	var wg sync.WaitGroup
	for i, n := range nodes {
		wg.Add(1)
		go func() {
			defer wg.Done()
			st := stat{name: n.Name}
			before := time.Now()
			var hs struct {
				api.HostStats
				Timestamp int64 // the node's clock, ns (not in api.HostStats)
			}
			_, err := s.nomad.Raw().Query("/v1/client/stats?node_id="+n.ID, &hs, (&api.QueryOptions{}).WithContext(ctx))
			after := time.Now()
			if err != nil {
				st.err = err
				stats[i] = st
				return
			}
			if hs.Memory != nil && hs.Memory.Total > 0 {
				st.mem = 100 * float64(hs.Memory.Total-hs.Memory.Available) / float64(hs.Memory.Total)
			}
			for _, d := range hs.DiskStats {
				if d != nil && d.UsedPercent > st.disk && !strings.HasPrefix(d.Mountpoint, "/snap") {
					st.disk, st.diskOn = d.UsedPercent, d.Mountpoint
				}
			}
			if hs.Timestamp > 0 {
				mid := before.Add(after.Sub(before) / 2)
				st.skew = time.Unix(0, hs.Timestamp).Sub(mid)
				if st.skew < 0 {
					st.skew = -st.skew
				}
				// The round trip bounds what can be told apart.
				if slack := after.Sub(before) / 2; st.skew > slack {
					st.skew -= slack
				} else {
					st.skew = 0
				}
			}
			stats[i] = st
		}()
	}
	wg.Wait()

	disk := healthCheck{ID: "disk", Category: "cluster", Title: "Disk and memory", Status: "ok", Docs: "/guide/cluster"}
	clock := healthCheck{ID: "clock", Category: "cluster", Title: "Clocks", Status: "ok", Docs: "/guide/cluster",
		Hint: "run time synchronisation (chrony or systemd-timesyncd) on every node; TLS, tokens and schedules depend on the time"}
	var full, failed, skewed []string
	maxDisk, maxSkew, maxSkewOn, checked := 0.0, time.Duration(0), "", 0
	for _, st := range stats {
		if st.err != nil {
			failed = append(failed, st.name)
			continue
		}
		checked++
		if st.disk > maxDisk {
			maxDisk = st.disk
		}
		switch {
		case st.disk >= healthDiskFail:
			disk.Status = "fail"
			full = append(full, fmt.Sprintf("%s: disk %s %.0f%%", st.name, st.diskOn, st.disk))
		case st.disk >= healthDiskWarn:
			disk.Status = worse(disk.Status, "warn")
			full = append(full, fmt.Sprintf("%s: disk %s %.0f%%", st.name, st.diskOn, st.disk))
		}
		if st.mem >= healthMemWarn {
			disk.Status = worse(disk.Status, "warn")
			full = append(full, fmt.Sprintf("%s: memory %.0f%%", st.name, st.mem))
		}
		if st.skew > maxSkew {
			maxSkew, maxSkewOn = st.skew, st.name
		}
		switch {
		case st.skew >= healthSkewFail:
			clock.Status = "fail"
			skewed = append(skewed, fmt.Sprintf("%s: %s", st.name, st.skew.Round(time.Second)))
		case st.skew >= healthSkewWarn:
			clock.Status = worse(clock.Status, "warn")
			skewed = append(skewed, fmt.Sprintf("%s: %s", st.name, st.skew.Round(100*time.Millisecond)))
		}
	}
	switch {
	case len(full) > 0:
		disk.Items = full
		disk.Finding = strings.Join(full, "; ")
		disk.Hint = "free space (docker system prune on the node, old volumes) or add a disk; at 100% databases stop"
	case checked == 0 && len(failed) > 0:
		disk.Status, disk.Finding = "warn", "could not read the nodes' stats: "+strings.Join(failed, ", ")
	default:
		disk.Finding = fmt.Sprintf("%d node(s) checked, fullest disk %.0f%%", checked, maxDisk)
	}
	switch {
	case len(skewed) > 0:
		clock.Items = skewed
		clock.Finding = "clocks differ from the control plane's: " + strings.Join(skewed, "; ")
	case checked == 0:
		clock.Status, clock.Finding, clock.Hint = "warn", "could not read the nodes' clocks", ""
	default:
		clock.Hint = ""
		clock.Finding = fmt.Sprintf("%d node(s) within %s of the control plane", checked, healthSkewWarn)
		if maxSkewOn != "" && maxSkew > 0 {
			clock.Finding += fmt.Sprintf(" (largest %s on %s)", maxSkew.Round(10*time.Millisecond), maxSkewOn)
		}
	}
	return []healthCheck{disk, clock}
}

// ---------- edge ----------

// checkEdge: the edge nodes, and the certificates of the edge's domains
// and of the https uptime checks' targets.
func (s *Server) checkEdge(ctx context.Context) []healthCheck {
	out := s.checkEdgeDomains(ctx)
	st, items, n := s.uptimeCertProblems(time.Now().UTC())
	for i := range out {
		if c := &out[i]; c.ID == "certificates" {
			mergeUptimeCerts(c, st, items, n)
		}
	}
	return append(out, s.checkGeoDB(time.Now())...)
}

// mergeUptimeCerts adds the uptime checks' certificates (n seen, items
// that need attention) to the certificates health check.
func mergeUptimeCerts(c *healthCheck, st string, items []string, n int) {
	if n == 0 {
		return
	}
	c.Status = worse(c.Status, st)
	c.Items = append(c.Items, items...)
	if len(items) > 0 {
		c.Finding += fmt.Sprintf("; %d of %d uptime check certificates need attention", len(items), n)
		c.Hint = cmp.Or(c.Hint, "renew the certificate of the checked site (see the uptime check)")
	} else {
		c.Finding += fmt.Sprintf("; %d uptime check certificates valid", n)
	}
}

// edgeDNSOn: whether flotila keeps the edge's DNS records; also when that
// cannot be read, so that nobody is sent to set up what is there.
func (s *Server) edgeDNSOn() bool {
	d, err := s.store.GetEdgeDNS()
	if errors.Is(err, store.ErrNotFound) {
		return false
	}
	return err != nil || d.Enabled
}

func (s *Server) checkEdgeDomains(ctx context.Context) []healthCheck {
	edge := healthCheck{ID: "edge", Category: "edge", Title: "Edge nodes", Status: "ok", Docs: "/guide/edge"}
	certs := healthCheck{ID: "certificates", Category: "edge", Title: "Certificates", Status: "ok", Docs: "/guide/edge"}
	nodes, job, err := s.edgeState(ctx)
	if err != nil {
		return []healthCheck{unknownCheck(edge.ID, edge.Category, edge.Title, err), unknownCheck(certs.ID, certs.Category, certs.Title, err)}
	}
	routes, _, _ := s.edgeRoutes(ctx)
	var bad []string
	healthy := 0
	for _, n := range nodes {
		if n.Healthy {
			healthy++
		} else {
			bad = append(bad, n.Name+cond(n.Reason != "", " ("+n.Reason+")", ""))
		}
	}
	switch {
	case job == nil && len(routes) == 0:
		edge.Finding = "no edge job and no domains (nothing to serve)"
		certs.Finding = "no domains"
		return []healthCheck{edge, certs}
	case job == nil:
		edge.Status, edge.Finding = "fail", fmt.Sprintf("%d domain(s) but no edge job", len(routes))
		edge.Hint = "install the edge (Components page)"
	case len(nodes) == 0:
		edge.Status, edge.Finding = "fail", "no node has meta flotila_edge=true"
		edge.Hint = "mark one or more nodes as edge nodes (bootstrap.sh --edge, or node meta flotila_edge=true)"
	case healthy == 0:
		edge.Status, edge.Items = "fail", bad
		edge.Finding = "no edge node is healthy: " + strings.Join(bad, ", ")
		edge.Hint = "see the Edge page; without one no domain is served"
	case len(bad) > 0:
		edge.Status, edge.Items = "warn", bad
		edge.Finding = fmt.Sprintf("%d of %d edge nodes unhealthy: %s", len(bad), len(nodes), strings.Join(bad, ", "))
		edge.Hint = "see the Edge page"
		if !s.edgeDNSOn() {
			edge.Hint += "; DNS may still send visitors to them: remove their addresses there, or set up Edge DNS, which does it by itself"
		}
	case healthy < 2:
		edge.Status, edge.Finding = "warn", "one edge node: it is a single point of failure for every domain"
		edge.Hint = "mark a second node as an edge node and point DNS (or Edge DNS) at both"
	default:
		edge.Finding = fmt.Sprintf("%d edge nodes healthy", healthy)
		if !s.edgeDNSOn() {
			edge.Finding += "; without Edge DNS a node that dies stays in DNS (fine behind a floating IP or a load balancer)"
		}
	}
	if len(routes) == 0 {
		certs.Finding = "no domains"
		return []healthCheck{edge, certs}
	}
	var out struct {
		Error        string     `json:"error"`
		Certificates []certView `json:"certificates"`
	}
	if err := callJSON(ctx, s.getEdgeCertificates, "/api/edge/certificates", &out); err != nil {
		return []healthCheck{edge, unknownCheck(certs.ID, certs.Category, certs.Title, err)}
	}
	if out.Error != "" {
		certs.Status, certs.Finding = "warn", "could not check: "+out.Error
		return []healthCheck{edge, certs}
	}
	var problems []string
	minDays := -1
	for _, c := range out.Certificates {
		switch c.Status {
		case "ok":
			if c.DaysLeft < healthCertWarnDays {
				certs.Status = worse(certs.Status, "warn")
				problems = append(problems, fmt.Sprintf("%s: expires in %d days", c.Domain, c.DaysLeft))
			}
		case "expiring":
			certs.Status = worse(certs.Status, "warn")
			problems = append(problems, fmt.Sprintf("%s: expires in %d days%s", c.Domain, c.DaysLeft, cond(c.Source == "uploaded", " (uploaded: renew it by hand)", "")))
		case "pending":
			certs.Status = worse(certs.Status, "warn")
			problems = append(problems, c.Domain+": the uploaded certificate is not served yet")
		case "untrusted":
			if stagingIssuer(c.Issuer) { // chosen with --acme-staging: browsers warn, nothing is broken
				certs.Status = worse(certs.Status, "warn")
				problems = append(problems, c.Domain+": Let's Encrypt staging certificate (bootstrap.sh --acme-production switches)")
				break
			}
			certs.Status = "fail"
			problems = append(problems, c.Domain+": untrusted"+cond(c.ACMEError != "", " ("+firstLine(c.ACMEError)+")", ""))
		case "missing":
			if c.ACMEError == "" { // new, or its app does not run yet: nothing went wrong
				certs.Status = worse(certs.Status, "warn")
				problems = append(problems, c.Domain+": no certificate yet (the edge gets one once the app runs)")
				break
			}
			certs.Status = "fail"
			problems = append(problems, c.Domain+": missing ("+firstLine(c.ACMEError)+")")
		default:
			certs.Status = "fail"
			problems = append(problems, c.Domain+": "+c.Status+cond(c.ACMEError != "", " ("+firstLine(c.ACMEError)+")", ""))
		}
		if c.Status == "ok" && (minDays < 0 || c.DaysLeft < minDays) {
			minDays = c.DaysLeft
		}
	}
	if len(problems) > 0 {
		certs.Items = problems
		certs.Finding = fmt.Sprintf("%d of %d certificates need attention", len(problems), len(out.Certificates))
		certs.Hint = "check the domain's DNS points at the edge; the Edge page shows the ACME error (uploaded certificates: upload a renewed one on the project's Certificates card)"
	} else {
		certs.Finding = fmt.Sprintf("%d certificates valid", len(out.Certificates))
		if minDays >= 0 {
			certs.Finding += fmt.Sprintf(", the soonest expires in %d days", minDays)
		}
	}
	return []healthCheck{edge, certs}
}

// stagingIssuer: a certificate from Let's Encrypt's staging CA ("(STAGING)
// Counterfeit Cashew R10" and the like).
func stagingIssuer(issuer string) bool {
	return strings.Contains(strings.ToUpper(issuer), "(STAGING)")
}

func cond(c bool, a, b string) string {
	if c {
		return a
	}
	return b
}

// ---------- data ----------

// temporaryEnvs are environments that need no backups: previews and
// environment copies with a TTL.
func (s *Server) temporaryEnvs() map[string]bool {
	out := map[string]bool{}
	if es, err := s.store.ListEphemeral(""); err == nil {
		for _, e := range es {
			out[e.Project+"/"+e.Environment] = true
		}
	}
	return out
}

// lastBackups is the newest finished child of each backup job: its time
// and whether it completed.
func (s *Server) lastBackups(ctx context.Context) (map[string]lastRun, error) {
	kids, _, err := s.nomad.Jobs().List((&api.QueryOptions{Namespace: render.SystemNamespace, Prefix: "flotila-backup-", AllowStale: true}).WithContext(ctx))
	if err != nil {
		return nil, err
	}
	type found struct {
		run lastRun
		at  int64
	}
	ok, any := map[string]found{}, map[string]found{}
	for _, k := range kids {
		if k.ParentID == "" || k.Status != "dead" || k.JobSummary == nil {
			continue
		}
		done := 0
		for _, tg := range k.JobSummary.Summary {
			done += tg.Complete
		}
		r := found{run: lastRun{Job: k.ID, Status: cond(done > 0, "succeeded", "failed"), Time: time.Unix(0, k.SubmitTime).UTC().Format(time.RFC3339)}, at: k.SubmitTime}
		if cur, seen := any[k.ParentID]; !seen || r.at > cur.at {
			any[k.ParentID] = r
		}
		if cur, seen := ok[k.ParentID]; done > 0 && (!seen || r.at > cur.at) {
			ok[k.ParentID] = r
		}
	}
	out := map[string]lastRun{}
	for parent, r := range any {
		// The newest run's status, the newest success's time.
		run := r.run
		if s, has := ok[parent]; has {
			run.Time = s.run.Time
		} else {
			run.Time = ""
		}
		out[parent] = run
	}
	return out, nil
}

// succeededSince: a backup started after t succeeded, so the repository
// works again whatever a test said at t.
func succeededSince(runs map[string]lastRun, t time.Time) bool {
	for _, r := range runs {
		if at, err := time.Parse(time.RFC3339, r.Time); err == nil && at.After(t) {
			return true
		}
	}
	return false
}

func (s *Server) checkBackups(ctx context.Context) []healthCheck {
	const id, cat, title = "backups", "data", "Backups"
	c := healthCheck{ID: id, Category: cat, Title: title, Status: "ok", Docs: "/guide/database-backups#backup-retention-and-a-second-repository"}
	runs, err := s.lastBackups(ctx)
	if err != nil {
		return []healthCheck{unknownCheck(id, cat, title, err)}
	}
	temp := s.temporaryEnvs()
	isTemp := func(project, env string) bool { return app.IsPreviewEnv(env) || temp[project+"/"+env] }
	var none, failed, stale []string
	covered := 0
	judge := func(name, job string, schedule string) {
		r, seen := runs[job]
		covered++
		switch {
		case !seen:
			// Not run yet: fine for something created since its schedule.
		case r.Status == "failed":
			failed = append(failed, name)
		case r.Time == "":
			failed = append(failed, name)
		default:
			if t, err := time.Parse(time.RFC3339, r.Time); err == nil && time.Since(t) > healthBackupStale && dailyOrMore(schedule) {
				stale = append(stale, fmt.Sprintf("%s (last %s ago)", name, time.Since(t).Round(time.Hour)))
			}
		}
	}
	names, err := s.store.ListDBs()
	if err != nil {
		return []healthCheck{unknownCheck(id, cat, title, err)}
	}
	for _, n := range names {
		d, err := s.store.GetDB(n)
		if err != nil || isTemp(d.Project, d.Environment) || s.dbArchived(d) {
			continue // a database its project's archive stopped has no backups to run
		}
		k, known := app.Kinds[d.Kind]
		if known && k.NoBackup {
			continue
		}
		if d.Backup == nil || d.Backup.Schedule == "" {
			none = append(none, d.ID)
			continue
		}
		judge(d.ID, render.BackupJobID(d.ID), d.Backup.Schedule)
	}
	apps, err := s.store.List()
	if err == nil {
		for _, n := range apps {
			a, err := s.store.Get(n)
			if err != nil || a.Backup == nil || a.Backup.Schedule == "" || isTemp(a.Project, a.Environment) {
				continue
			}
			judge("app "+a.ID, render.BackupJobID(a.ID), a.Backup.Schedule)
		}
	}
	sort.Strings(none)
	// Backups that shrank, slowed down or keep failing (backupstats.go);
	// unreadable: left out, the other findings stand.
	var anomalies []string
	if found, owners, err := s.backupAnomalies(); err == nil {
		for _, o := range owners {
			if isTemp(o.project, o.env) {
				continue
			}
			for _, f := range found[o.id] {
				anomalies = append(anomalies, o.label+": "+f.Message)
			}
		}
	}
	repoFails, err := s.repoCheckFailures()
	if err != nil {
		return []healthCheck{unknownCheck(id, cat, title, err)}
	}
	var repos []string
	for _, repo := range render.Repos {
		if run, ok := repoFails[repo]; ok {
			repos = append(repos, fmt.Sprintf("repository %s: %s", repo, errSummary(run.Error)))
		}
	}
	primary, err := s.repoConfig(render.RepoPrimary)
	if err != nil {
		return []healthCheck{unknownCheck(id, cat, title, err)}
	}
	if t, err := s.store.GetRepoTest(); err == nil && t != nil && t.Status == "failed" && primary.repository != "" && !succeededSince(runs, t.Finished) {
		repos = append(repos, "repository primary: the last test failed: "+errSummary(t.Error))
	}
	switch {
	case primary.repository == "":
		// Backups are off: nothing scheduled has anywhere to go.
		c.Status = "fail"
		c.Finding = "no backup repository is configured: no database or volume is backed up"
		if covered > 0 {
			c.Finding = fmt.Sprintf("no backup repository is configured: %d scheduled backup(s) fail every run", covered)
		}
		c.Hint = "set the backup repository on the System page (PUT /api/backups/repository) or with bootstrap.sh --backup-repo"
		repos = append([]string{"no backup repository"}, repos...)
	case len(repos) > 0:
		c.Status = "fail"
		c.Finding = "the last check of a backup repository failed: " + strings.Join(repos, "; ")
		c.Hint = "open Backup repositories on the Components page for the check's output; a repository with damaged data does not restore everything"
	case len(failed) > 0:
		c.Status = "fail"
		c.Finding = fmt.Sprintf("the last backup failed: %s", strings.Join(failed, ", "))
		c.Hint = "open the database's Backups tab for the job's log; the backup repository's credentials or space are the usual cause"
	case len(anomalies) > 0:
		c.Status = "warn"
		c.Finding = "backup anomaly: " + strings.Join(anomalies, "; ")
		c.Hint = "open the Backups tab: a backup much smaller than usual can mean lost data or the wrong database (docs: backup anomalies)"
	case len(stale) > 0:
		c.Status = "warn"
		c.Finding = "no successful backup in 48 hours: " + strings.Join(stale, ", ")
		c.Hint = "check the backup job in the flotila-system namespace"
	case len(none) > 0:
		c.Status = "warn"
		c.Finding = fmt.Sprintf("%d database(s) without backups", len(none))
		c.Hint = "set backup.schedule on each database that holds data you need"
	default:
		c.Finding = fmt.Sprintf("%d backup(s) scheduled, the last runs succeeded", covered)
	}
	c.Items = slices.Concat(repos, failed, anomalies, stale, none)
	return []healthCheck{c}
}

// checkSnapshots: the Raft snapshot job (installed by bootstrap.sh in
// flotila-ops) runs and encrypts its snapshots: they hold Nomad's ACL
// tokens, and the backup repository's password alone, which the control
// plane holds, opens a plain one.
func (s *Server) checkSnapshots() healthCheck {
	const id, cat, title = "snapshots", "security", "Raft snapshots"
	c := healthCheck{ID: id, Category: cat, Title: title, Status: "ok", Docs: "/guide/disaster-recovery#the-snapshot-key"}
	j, ns, err := s.snapshotJob()
	primary, perr := s.repoConfig(render.RepoPrimary)
	switch {
	case isNotFound(err) && perr == nil && primary.repository == "":
		c.Finding = "no backup repository: no snapshots to take"
		return c
	case isNotFound(err):
		c.Status = "warn"
		c.Finding = "the Raft snapshot job is not installed: flotila's own state is not backed up"
		c.Hint = "run bootstrap.sh again on the first server: it installs the job and makes the key its snapshots are encrypted to"
		return c
	case err != nil:
		return unknownCheck(id, cat, title, err)
	}
	if j.Stop != nil && *j.Stop {
		c.Status = "warn"
		c.Finding = "the Raft snapshot job is stopped"
		c.Hint = "run bootstrap.sh again on the first server"
		return c
	}
	enc, rcpt := snapshotEncryption(j)
	if enc != "age" || ns != render.OpsNamespace {
		c.Status = "warn"
		c.Finding = "Raft snapshots are stored unencrypted: they hold Nomad's ACL tokens, and the backup repository's password (which the control plane holds) opens them"
		c.Hint = "run bootstrap.sh of this release again on the first server: it encrypts them to a new key pair and prints the private key once (or --snapshot-recipient age1... for your own key)"
		return c
	}
	c.Finding = "encrypted to " + shortRecipient(rcpt)
	return c
}

// shortRecipient: an age public key shortened for a finding.
func shortRecipient(r string) string {
	if len(r) <= 20 {
		return r
	}
	return r[:12] + "…" + r[len(r)-6:]
}

// dailyOrMore: a schedule that runs at least once a day (so 48 h without
// a backup means something is wrong).
func dailyOrMore(schedule string) bool {
	switch schedule {
	case "@daily", "@midnight", "@hourly":
		return true
	case "@weekly", "@monthly", "@yearly", "@annually":
		return false
	}
	f := strings.Fields(schedule)
	if len(f) == 6 { // seconds
		f = f[1:]
	}
	return len(f) == 5 && f[2] == "*" && f[4] == "*"
}

// anyDB: the cluster has a database (true when the list cannot be read,
// so a check never turns quiet on an error).
func (s *Server) anyDB() bool {
	dbs, err := s.store.ListDBs()
	return err != nil || len(dbs) > 0
}

func (s *Server) checkDrills() healthCheck {
	const id, cat, title = "drills", "data", "Restore drills"
	c := healthCheck{ID: id, Category: cat, Title: title, Status: "ok", Docs: "/guide/database-backups#restore-drills"}
	all, err := s.store.ListDrills()
	if err != nil {
		return unknownCheck(id, cat, title, err)
	}
	if vols, err := s.store.ListVolumeDrills(); err == nil { // apps' volume backups (voldrills.go)
		all = append(all, vols...)
	}
	var failed, stale []string
	n := 0
	for _, d := range all {
		if len(d.Runs) == 0 {
			continue
		}
		n++
		last := d.Runs[0]
		switch {
		case last.Status == "failed":
			failed = append(failed, d.DB)
		case time.Since(last.Finished) > healthDrillStale:
			stale = append(stale, fmt.Sprintf("%s (last %d days ago)", d.DB, int(time.Since(last.Finished).Hours()/24)))
		}
	}
	switch {
	case len(failed) > 0:
		c.Status, c.Items = "fail", failed
		c.Finding = "the last restore drill failed: " + strings.Join(failed, ", ")
		c.Hint = "a backup that does not restore is not a backup; open the database's (or the app's Backups) drills for the error"
	case len(stale) > 0:
		c.Status, c.Items = "warn", stale
		c.Finding = "no restore drill in 45 days: " + strings.Join(stale, ", ")
		c.Hint = "run one from the Backups tab of the database (or of the app with volume backups), or schedule it: Edit, Backups, Restore drill"
	case n == 0 && !s.anyDB():
		c.Finding = "no databases yet"
	case n == 0:
		c.Status = "warn"
		c.Finding = "no database has run a restore drill"
		c.Hint = "turn on Restore drill under Backups in the settings of the databases that matter: it restores the latest backup into a throwaway database and checks it"
	default:
		c.Finding = fmt.Sprintf("%d database(s) drilled, the last drills passed", n)
	}
	return c
}

// ---------- platform ----------

func (s *Server) checkComponents(ctx context.Context) healthCheck {
	const id, cat, title = "components", "platform", "Components"
	c := healthCheck{ID: id, Category: cat, Title: title, Status: "ok", Docs: "/guide/components"}
	var views []componentView
	if err := callJSON(ctx, s.listComponents, "/api/components", &views); err != nil {
		return unknownCheck(id, cat, title, err)
	}
	var down, degraded, outdated []string
	installed := 0
	for _, v := range views {
		if !v.Installed {
			continue
		}
		installed++
		switch v.Health {
		case "down":
			down = append(down, v.Title)
		case "degraded":
			degraded = append(degraded, v.Title)
		}
		if v.Update != nil {
			outdated = append(outdated, v.Title)
		}
	}
	switch {
	case len(down) > 0:
		c.Status = "fail"
		c.Finding = "down: " + strings.Join(down, ", ")
		c.Hint = "open the Components page for the job's allocations and logs"
	case len(degraded) > 0:
		c.Status = "warn"
		c.Finding = "degraded: " + strings.Join(degraded, ", ")
		c.Hint = "open the Components page"
	case len(outdated) > 0:
		c.Status = "warn"
		c.Finding = "older than this release: " + strings.Join(outdated, ", ")
		c.Hint = "update them on the Components page (a plan shows what changes)"
	default:
		c.Finding = fmt.Sprintf("%d installed, healthy and current", installed)
	}
	c.Items = slices.Concat(down, degraded, outdated)
	return c
}

// checkRegistry asks the build registry's /v2/ (any HTTP answer, 401
// included, means it is up).
func (s *Server) checkRegistry(ctx context.Context) healthCheck {
	const id, cat, title = "registry", "platform", "Build registry"
	c := healthCheck{ID: id, Category: cat, Title: title, Status: "ok", Docs: "/guide/builds"}
	o := s.buildOpts()
	if o.Registry == "" {
		c.Finding = "no build registry (git builds are off)"
		return c
	}
	host, _, _ := strings.Cut(o.Registry, "/")
	scheme := cond(o.Insecure, "http", "https")
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, scheme+"://"+host+"/v2/", nil)
	t := netguard.Private.Transport()
	t.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12}
	client := &http.Client{Transport: t}
	resp, err := client.Do(req)
	if err != nil {
		c.Status = "fail"
		c.Finding = fmt.Sprintf("%s is not reachable: %v", host, err)
		c.Hint = "builds cannot push; check the registry component and its domain"
		return c
	}
	resp.Body.Close()
	if resp.StatusCode >= 500 {
		c.Status = "fail"
		c.Finding = fmt.Sprintf("%s answers %d", host, resp.StatusCode)
		c.Hint = "check the registry component and its storage"
		return c
	}
	c.Finding = fmt.Sprintf("%s answers (%d)", host, resp.StatusCode)
	if m, err := s.managedRegistry(); err == nil && m != nil && m.addr() != "" && s.build.Registry == "" {
		if nodes, _, err := s.nomad.Nodes().List(&api.QueryOptions{AllowStale: true}); err == nil && len(nodes) > 1 {
			c.Status = "warn"
			c.Finding += "; it runs on one machine only: while that is down nothing builds, and apps built here cannot start on another machine"
			c.Hint = "turn on Survive a machine failure in the build registry's settings (Components page)"
		}
	}
	return c
}

// checkToken: the control plane's own Nomad token (an expiring token
// stops flotila when it expires).
func (s *Server) checkToken(ctx context.Context) healthCheck {
	const id, cat, title = "token", "security", "Control plane token"
	c := healthCheck{ID: id, Category: cat, Title: title, Status: "ok", Docs: "/guide/install"}
	t, _, err := s.nomad.ACLTokens().Self((&api.QueryOptions{}).WithContext(ctx))
	switch {
	case err != nil && (strings.Contains(err.Error(), "ACL support disabled") || strings.Contains(err.Error(), "ACL disabled")):
		c.Status, c.Finding = "warn", "Nomad runs without ACLs: anyone who reaches its API controls the cluster"
		c.Hint = "enable ACLs (bootstrap.sh does) and give flotila the policy in deploy/acl/flotila-cp.hcl"
	case err != nil:
		// A workload identity token cannot always read itself.
		c.Finding = "workload identity (the task's own token)"
	case t.ExpirationTime != nil && !t.ExpirationTime.IsZero():
		left := time.Until(*t.ExpirationTime)
		switch {
		case left <= 0:
			c.Status, c.Finding = "fail", "the token has expired"
		case left < healthTokenWarn:
			c.Status, c.Finding = "warn", fmt.Sprintf("the token expires in %s", left.Round(time.Hour))
		default:
			c.Finding = fmt.Sprintf("the token expires in %d days", int(left.Hours()/24))
		}
		if c.Status != "ok" {
			c.Hint = "give flotila a new token (or run it with the task API socket's workload identity, which renews itself)"
		}
	case t.Type == "management":
		c.Status, c.Finding = "warn", "flotila uses a management token"
		c.Hint = "use the narrow policy deploy/acl/flotila-cp.hcl"
	default:
		c.Finding = "a token without expiry, policies " + strings.Join(t.Policies, ", ")
	}
	return c
}

func (s *Server) checkTwoFactor() healthCheck {
	const id, cat, title = "two_factor", "security", "Two-factor sign-in of admins"
	c := healthCheck{ID: id, Category: cat, Title: title, Status: "ok", Docs: "/guide/sign-in"}
	users, err := s.store.ListUsers()
	if err != nil {
		return unknownCheck(id, cat, title, err)
	}
	teams, _ := s.store.ListTeams()
	pol, now := s.twoFactorPolicy(), time.Now()
	covers := pol.Enabled && (len(pol.Roles) == 0 || slices.Contains(pol.Roles, auth.Admin))
	var without, grace []string
	admins := 0
	for _, u := range users {
		if u.Disabled || u.Role != auth.Admin || u.Hash == "" {
			continue // no password sign-in: SSO or tokens only
		}
		admins++
		if u.TOTP != "" || len(u.Passkeys) > 0 {
			continue
		}
		without = append(without, u.Name)
		if covers && pol.state(u, topRole(u, teams), now).Status == "grace" {
			grace = append(grace, u.Name)
		}
	}
	sort.Strings(without)
	if len(without) > 0 {
		c.Status, c.Items = "warn", without
		c.Finding = fmt.Sprintf("%d of %d admins sign in with a password alone: %s", len(without), admins, strings.Join(without, ", "))
		switch {
		case covers && len(grace) == 0:
			c.Finding += "; the two-factor policy limits them to setting one up"
			c.Hint = "they can only enroll a second factor until they do (Account page)"
		case covers:
			c.Finding += fmt.Sprintf("; %d in the two-factor policy's grace period", len(grace))
			c.Hint = "the two-factor policy limits them to enrolling once the grace period ends"
		default:
			c.Hint = "turn on two-factor sign-in (Account page: an authenticator app or a passkey), or require it with the two-factor policy on the Users page"
		}
		return c
	}
	c.Finding = fmt.Sprintf("%d admin(s) with a password, all with a second factor", admins)
	if covers {
		c.Finding += "; required by the two-factor policy"
	}
	return c
}

func (s *Server) checkSchema() healthCheck {
	const id, cat, title = "schema", "platform", "Data schema"
	c := healthCheck{ID: id, Category: cat, Title: title, Status: "ok", Docs: "/guide/upgrading"}
	sc, err := s.store.GetSchema()
	if err != nil {
		return unknownCheck(id, cat, title, err)
	}
	if err := readOnlyReason(sc, replicaID); err != nil {
		c.Status, c.Finding = "fail", err.Error()
		c.Hint = "every replica must run the same release; finish the upgrade or restore the backup on the System page"
		return c
	}
	c.Finding = fmt.Sprintf("schema v%d, flotila %s, writable", sc.Version, Version)
	return c
}

// ---------- the hourly run ----------

// HealthChecks runs the checks every hour under a lease and records the
// statuses; checks that turn to fail are reported (health_check_failed),
// each at most once a day.
func (s *Server) HealthChecks(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.loopRun("health", func() { s.healthOnce(ctx, time.Now().UTC()) })
		}
	}
}

func (s *Server) healthOnce(ctx context.Context, now time.Time) {
	if s.writable() != nil {
		return
	}
	if ok, err := s.store.TakeHealthLease(replicaID, now, now.Add(10*time.Minute)); err != nil || !ok {
		return
	}
	rep := s.runHealthChecks(ctx)
	s.healthMu.Lock()
	s.health = rep
	s.healthMu.Unlock()
	st, err := s.store.GetHealth()
	if err != nil {
		slog.Warn("health: state", "err", err)
		return
	}
	recordHealth(st, rep, now)
	if err := s.store.PutHealth(st); err != nil {
		slog.Warn("health: save", "err", err)
	}
}

// recordHealth adds the checks that turned to fail since the last run
// (and were not reported in the last day) and stores the statuses.
func recordHealth(st *store.HealthState, rep *healthReport, now time.Time) {
	statuses := map[string]string{}
	for _, c := range rep.Checks {
		statuses[c.ID] = c.Status
		if c.Status != "fail" || st.Statuses[c.ID] == "fail" {
			continue
		}
		if last, ok := st.Notified[c.ID]; ok && now.Sub(last) < healthNotifyGap {
			continue
		}
		st.Notified[c.ID] = now
		st.Failures = append([]store.HealthFailure{{Check: c.ID, Title: c.Title, Finding: c.Finding, Time: now}}, st.Failures...)
	}
	st.Statuses, st.Checked = statuses, now
}

// healthEvents are the recorded failures since from (notifications).
func (s *Server) healthEvents(from time.Time) []event {
	st, err := s.store.GetHealth()
	if err != nil {
		return nil
	}
	var out []event
	for _, f := range st.Failures {
		if f.Time.Before(from) {
			continue
		}
		out = append(out, event{Key: fmt.Sprintf("health/%s/%d", f.Check, f.Time.Unix()), Event: "health_check_failed",
			Name: f.Title, Detail: f.Finding, Time: f.Time})
	}
	return out
}
