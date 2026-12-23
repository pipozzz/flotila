package server

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/netip"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/netguard"
	"github.com/pipozzz/flotila/internal/store"
)

// Outbound requests to addresses users give go through netguard
// (docs/guide/hardening.md#outbound-requests). Each caller has a policy:
//
//   - netguard.Private for what only admins configure and what lives on
//     the cluster's network by design: notification channels, audit sinks,
//     template registries, SSO providers, CI issuers, Git connections,
//     image registries, backup storage, and a project's secret stores
//     (Vault and friends sit on the private network).
//   - an opt-in class (outboundClasses) for what lower roles or a
//     project's admin point anywhere: refused on private networks unless
//     a cluster admin allows the class under Hardening
//     (flotila/outbound-policy, item "private").
//   - netguard.Public for what anyone on the internet gives (status page
//     subscribers' webhooks).
//
// Every policy refuses loopback, link-local and cloud metadata addresses
// and the cluster's Nomad/Consul ports.

const (
	outboundPath = "flotila/outbound-policy"
	outboundTTL  = 30 * time.Second

	outWebhooks  = "webhooks"   // a project's outgoing webhooks (events.go)
	outChecks    = "checks"     // uptime checks run by the control plane (uptime.go)
	outContacts  = "contacts"   // users' own contact methods (oncall.go)
	outGitOps    = "gitops"     // GitOps url sources (gitops.go)
	outLogDrains = "log_drains" // log drains' test sends (logdrains.go)
)

// outboundClasses: what an admin may let reach private networks.
var outboundClasses = []string{outWebhooks, outChecks, outContacts, outGitOps, outLogDrains}

// outboundState caches the classes allowed on private networks, per
// process (the package-level clients ask it at each connection).
type outboundState struct {
	mu      sync.Mutex
	at      time.Time
	known   bool
	classes []string
	read    func() ([]string, error)
}

var outbound = &outboundState{}

func (o *outboundState) allows(class string) bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.read == nil {
		return false
	}
	if !o.known || time.Since(o.at) >= outboundTTL {
		cl, err := o.read()
		o.at = time.Now()
		if err != nil {
			// Unread: what was known, else nothing (never looser).
			slog.Warn("outbound policy not read", "err", err)
		} else {
			o.classes, o.known = cl, true
		}
	}
	return slices.Contains(o.classes, class)
}

func (o *outboundState) forget() {
	o.mu.Lock()
	o.known = false
	o.mu.Unlock()
}

// optIn is the policy of an opt-in class.
func optIn(class string) netguard.Policy {
	return netguard.OptIn(func() bool { return outbound.allows(class) })
}

// readOutbound reads the classes an admin allowed.
func (s *Server) readOutbound() ([]string, error) {
	if s.store == nil {
		return nil, nil
	}
	v, err := s.store.GetVar("default", outboundPath)
	if err != nil {
		return nil, err
	}
	return parseOutbound(v["private"]), nil
}

func parseOutbound(item string) []string {
	out := []string{}
	for _, c := range strings.Fields(item) {
		if slices.Contains(outboundClasses, c) && !slices.Contains(out, c) {
			out = append(out, c)
		}
	}
	slices.Sort(out)
	return out
}

// normalizeOutbound checks a PUT's list.
func normalizeOutbound(in []string) ([]string, error) {
	out := []string{}
	for _, c := range in {
		c = strings.TrimSpace(c)
		if !slices.Contains(outboundClasses, c) {
			return nil, fmt.Errorf("outbound_private: %q is not one of %s", c, strings.Join(outboundClasses, ", "))
		}
		if !slices.Contains(out, c) {
			out = append(out, c)
		}
	}
	slices.Sort(out)
	return out, nil
}

func (s *Server) putOutbound(classes []string) error {
	// The record always exists once written (also with no kinds): the
	// upgrade migration only fills it while it is missing.
	items := map[string]string{"v": "1"}
	if len(classes) > 0 {
		items["private"] = strings.Join(classes, " ")
	}
	err := s.store.PutVar("default", outboundPath, items)
	outbound.forget()
	return err
}

// initOutbound wires the policy reader and the cluster's own API
// addresses (refused for every policy).
func (s *Server) initOutbound() {
	outbound.mu.Lock()
	outbound.read, outbound.known = s.readOutbound, false
	outbound.mu.Unlock()
	netguard.ClusterFromURLs(os.Getenv("NOMAD_ADDR"), os.Getenv("CONSUL_HTTP_ADDR"))
}

// checkHostPort refuses a host:port (an uptime check's tcp target, a DNS
// resolver) whose host is an IP literal or name the policy refuses.
func checkHostPort(p netguard.Policy, hostport string) error {
	host, _, err := net.SplitHostPort(hostport)
	if err != nil {
		return err
	}
	if ap, err := netip.ParseAddrPort(hostport); err == nil {
		return p.CheckAddr(ap)
	}
	return p.CheckHost(host)
}

// migrateOutbound (schema v3): the guard refuses private networks for the
// opt-in kinds, which worked before it. On an upgrade, while
// flotila/outbound-policy does not exist yet, each kind whose stored
// targets already reach a private network (an address, or a name that
// resolves to one now) is allowed, so nothing that worked stops; the
// record is written also with no kinds, so a rerun or a fresh cluster
// changes nothing. Names that do not resolve and addresses every policy
// refuses (loopback, metadata) allow nothing.
func (s *Server) migrateOutbound() error {
	v, err := s.store.GetVar("default", outboundPath)
	if err != nil {
		return err
	}
	if v != nil {
		return nil
	}
	targets, err := s.outboundTargets()
	if err != nil {
		return err
	}
	var kinds []string
	for _, class := range outboundClasses {
		for _, t := range targets[class] {
			if targetNeedsPrivate(t) {
				kinds = append(kinds, class)
				break
			}
		}
	}
	if err := s.putOutbound(kinds); err != nil {
		return err
	}
	if len(kinds) == 0 {
		slog.Info("outbound policy: no kind had private targets; none allowed")
		return nil
	}
	note := "upgrade: private networks for outbound " + strings.Join(kinds, " ") + " (they had private targets)"
	slog.Warn("outbound policy: "+note, "kinds", kinds)
	// Straight into the log (emit's queue waits for the migration to end).
	if _, err := s.store.AppendEvents([]store.Event{{Time: time.Now().UTC(), Type: "hardening_changed", Name: "hardening", User: "flotila", Detail: note}}); err != nil {
		slog.Warn("outbound policy: event not recorded", "err", err)
	}
	return nil
}

// outboundTargets lists the stored hosts (a URL or host:port) per opt-in
// kind.
func (s *Server) outboundTargets() (map[string][]string, error) {
	out := map[string][]string{}
	hooks, err := s.store.ListWebhooks()
	if err != nil {
		return nil, err
	}
	for _, h := range hooks {
		out[outWebhooks] = append(out[outWebhooks], h.URL)
	}
	pages, err := s.store.ListStatusPages()
	if err != nil {
		return nil, err
	}
	for _, p := range pages {
		subs, err := s.store.StatusSubscribers(p.Name)
		if err != nil {
			return nil, err
		}
		for _, sub := range subs {
			if sub.Kind == "webhook" {
				out[outWebhooks] = append(out[outWebhooks], sub.URL)
			}
		}
	}
	checks, err := s.store.ListChecks()
	if err != nil {
		return nil, err
	}
	for _, c := range checks {
		switch c.Type {
		case "", "http":
			out[outChecks] = append(out[outChecks], c.Target)
		case "tcp":
			out[outChecks] = append(out[outChecks], "tcp://"+c.Target)
		case "http-steps":
			for _, st := range c.Steps {
				out[outChecks] = append(out[outChecks], stepVarRe.ReplaceAllString(st.URL, "x"))
			}
		}
		if c.DNS != nil && c.DNS.Resolver != "" {
			out[outChecks] = append(out[outChecks], "dns://"+c.DNS.Resolver)
		}
	}
	users, err := s.store.ListUsers()
	if err != nil {
		return nil, err
	}
	for _, u := range users {
		cs, err := s.store.Contacts(u.Name)
		if err != nil {
			return nil, err
		}
		for _, c := range cs {
			if c.URL != "" {
				out[outContacts] = append(out[outContacts], c.URL)
			}
		}
	}
	projects, err := s.store.ListGitOps()
	if err != nil {
		return nil, err
	}
	for _, p := range projects {
		g, err := s.store.GetGitOps(p)
		if errors.Is(err, store.ErrNotFound) {
			continue
		} else if err != nil {
			return nil, err
		}
		if g.Config.URL != "" {
			out[outGitOps] = append(out[outGitOps], g.Config.URL)
		}
	}
	ps, err := s.store.ListProjects()
	if err != nil {
		return nil, err
	}
	for _, p := range ps {
		ds, err := s.store.ListLogDrains(p.Name)
		if err != nil {
			return nil, err
		}
		for _, d := range ds {
			if d.Kind == app.DrainSyslog {
				if _, addr, err := d.SyslogAddr(); err == nil {
					out[outLogDrains] = append(out[outLogDrains], "tcp://"+addr)
				}
			} else if d.URL != "" {
				out[outLogDrains] = append(out[outLogDrains], d.URL)
			}
		}
	}
	return out, nil
}

// targetNeedsPrivate: the target's host is a private address, or a name
// that resolves to one now (failures: no).
func targetNeedsPrivate(target string) bool {
	u, err := url.Parse(target)
	if err != nil || u.Hostname() == "" {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	addrs, err := netguard.Resolve(ctx, u.Hostname())
	if err != nil {
		return false
	}
	return slices.ContainsFunc(addrs, netguard.NeedsPrivate)
}
