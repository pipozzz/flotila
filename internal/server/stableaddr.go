package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/render"
	"github.com/pipozzz/flotila/internal/store"
)

// Stable addresses of databases with replicas (app/stableaddr.go): who gets
// one, and the links that use it.

// setStableAddress gives a saved database with replicas its fixed port,
// and takes it away without replicas or when two members share a node (they
// cannot listen on one port there). A database that runs already gets it only with a change that
// restarts its members anyway. Its volumes exist by now. It reports
// whether the port changed.
func (s *Server) setStableAddress(d, old *app.Database) (bool, error) {
	if !slices.Contains(app.FailoverKinds, d.Kind) || d.Move != nil {
		return false, nil
	}
	apart, err := s.membersApart(d)
	if err != nil {
		return false, err
	}
	port := d.MemberPort
	switch {
	case !d.HA() || !apart:
		port = 0
	case port == 0 && (old == nil || membersRestart(old, d)):
		if no, err := s.nodesWithoutDNS(); err != nil {
			slog.Warn("stable address: nodes", "db", d.ID, "err", err) // as before, then
			return false, nil
		} else if len(no) > 0 {
			return false, nil
		}
		if port, err = s.freeMemberPort(); err != nil {
			slog.Warn("stable address", "db", d.ID, "err", err)
			return false, nil
		}
	}
	if port == d.MemberPort {
		return false, nil
	}
	if _, err := s.store.UpdateDB(d.ID, func(cur *app.Database) error {
		cur.MemberPort = port
		return nil
	}); err != nil {
		return false, err
	}
	d.MemberPort = port
	return true, nil
}

// membersApart: every member's volume is on a node of its own.
func (s *Server) membersApart(d *app.Database) (bool, error) {
	seen := map[string]bool{}
	for i := range d.Members() {
		v, err := s.findVolume(d.MemberVolume(i))
		if err != nil {
			return false, err
		}
		if v == nil || seen[v.NodeID] {
			return false, nil
		}
		seen[v.NodeID] = true
	}
	return true, nil
}

// membersRestart: the servers of old run differently in d.
func membersRestart(old, d *app.Database) bool {
	groups := map[string]string{}
	for _, tg := range render.DBJob(d).TaskGroups {
		b, _ := json.Marshal(tg)
		groups[*tg.Name] = string(b)
	}
	for _, tg := range render.DBJob(old).TaskGroups {
		b, _ := json.Marshal(tg)
		if n, ok := groups[*tg.Name]; ok && *tg.Name != render.PoolGroup && n != string(b) {
			return true
		}
	}
	return false
}

// nodesWithoutDNS are the ready Docker nodes whose containers cannot
// resolve a stable address (app.DNSNodeMeta).
func (s *Server) nodesWithoutDNS() ([]string, error) {
	stubs, _, err := s.nomad.Nodes().List(&api.QueryOptions{AllowStale: true})
	if err != nil {
		return nil, err
	}
	var out []string
	for _, st := range stubs {
		if st.Status != api.NodeStatusReady || st.Drivers["docker"] == nil || !st.Drivers["docker"].Detected {
			continue
		}
		n, _, err := s.nomad.Nodes().Info(st.ID, &api.QueryOptions{AllowStale: true})
		if err != nil {
			return nil, err
		}
		if n.Meta[app.DNSNodeMeta] != "true" {
			out = append(out, st.Name)
		}
	}
	sort.Strings(out)
	return out, nil
}

// setLinkPorts fills in the fixed ports of the app's links to databases
// with a stable address. Call it before rendering a job of the app.
func (s *Server) setLinkPorts(a *app.App) error {
	ports := map[string]int{}
	set := func(l *app.DBLink) error {
		if l.DB == "" || !slices.Contains(app.FailoverKinds, l.Kind) {
			return nil
		}
		p, ok := ports[l.DB]
		if !ok {
			d, err := s.store.GetDB(l.DB)
			if err != nil && !errors.Is(err, store.ErrNotFound) {
				return fmt.Errorf("add-on %s: %w", l.DB, err)
			}
			if err == nil && d.Stable() {
				p = d.MemberPort
			}
			ports[l.DB] = p
		}
		l.Port = p
		return nil
	}
	var errs []error
	each := func(ls []app.DBLink) {
		for i := range ls {
			errs = append(errs, set(&ls[i]))
		}
	}
	each(a.Databases)
	if a.Resolved != nil {
		each(a.Resolved.Links)
		for _, sv := range a.Resolved.Services {
			each(sv.Links)
		}
	}
	if a.FilesResolved != nil {
		for _, fs := range a.FilesResolved.Services {
			for _, f := range fs {
				for i := range f.DBs {
					errs = append(errs, set(&f.DBs[i].Link))
				}
			}
		}
	}
	return errors.Join(errs...)
}

// moveLinks redeploys the running apps that use d after its address
// changed kind, one at a time.
func (s *Server) moveLinks(id identity, d *app.Database) {
	ids, err := s.linkedApps(d.ID)
	if err != nil || len(ids) == 0 {
		if err != nil {
			slog.Warn("stable address: linked apps", "db", d.ID, "err", err)
		}
		return
	}
	ro, _, _, err := s.newRollout(id, rolloutBody{
		Selector: store.Selector{Project: d.Project, Apps: ids},
		Wait:     new(int), Reason: "the address of " + d.Name + " changed",
	})
	if err != nil {
		slog.Warn("stable address: redeploy the linked apps", "db", d.ID, "err", err)
		return
	}
	slog.Info("stable address", "db", d.ID, "port", d.MemberPort, "rollout", ro.ID, "apps", len(ids))
}

// cutOldPrimary restarts the apps of a database with a stable address
// after a failover when the old primary still answers: its Nomad agent
// died and Docker kept the server running, so nothing fenced it. Apps
// follow the address on new connections only; the open ones would keep
// writing to it.
func (s *Server) cutOldPrimary(d *app.Database, oldAddr string) {
	if !d.Stable() || oldAddr == "" {
		return
	}
	c, err := net.DialTimeout("tcp", net.JoinHostPort(oldAddr, fmt.Sprint(d.MemberPort)), 3*time.Second)
	if err != nil {
		return
	}
	c.Close()
	ids, err := s.linkedApps(d.ID)
	if err != nil {
		slog.Warn("failover: linked apps", "db", d.ID, "err", err)
		return
	}
	slog.Warn("failover: the old primary still answers; restarting the apps that use the database", "db", d.ID, "apps", len(ids))
	if d.Pooler != nil {
		if _, err := s.restartGroup(d.ID, render.PoolGroup); err != nil && !errors.Is(err, errNotRunning) {
			slog.Warn("failover: restart the pooler", "db", d.ID, "err", err)
		}
	}
	for _, id := range ids {
		if _, err := s.restartAllocs(id); err != nil && !errors.Is(err, errNotRunning) {
			slog.Warn("failover: restart", "db", d.ID, "app", id, "err", err)
		}
	}
}

// checkStableAddresses: databases with replicas whose address still
// changes with the primary, and nodes that cannot resolve stable ones.
func (s *Server) checkStableAddresses() healthCheck {
	const id, cat, title = "database_addresses", "cluster", "Database addresses"
	c := healthCheck{ID: id, Category: cat, Title: title, Status: "ok", Docs: "/guide/database-replicas#stable-address"}
	names, err := s.store.ListDBs()
	if err != nil {
		return unknownCheck(id, cat, title, err)
	}
	stable, replicated := 0, 0
	for _, n := range names {
		d, err := s.store.GetDB(n)
		if err != nil {
			continue
		}
		if d.Stable() {
			stable++
		} else if d.HA() && slices.Contains(app.FailoverKinds, d.Kind) {
			replicated++
		}
	}
	if stable+replicated == 0 {
		c.Finding = "no PostgreSQL, MySQL or MariaDB database has replicas"
		return c
	}
	no, err := s.nodesWithoutDNS()
	if err != nil {
		return unknownCheck(id, cat, title, err)
	}
	c.Finding = fmt.Sprintf("%d of %d databases with replicas keep one address when the primary changes", stable, stable+replicated)
	if len(no) > 0 {
		c.Status, c.Items = "warn", no
		c.Finding += "; these nodes cannot resolve it: " + strings.Join(no, ", ")
		c.Hint = "Upgrade the nodes on the Cluster page (or run bootstrap.sh again there). A node needs systemd-resolved. Apps that use such an address do not run on these nodes."
	} else if replicated > 0 {
		c.Hint = "The others get theirs with the next change that restarts them, when each member is on a node of its own."
	}
	return c
}
