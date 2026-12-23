package server

import (
	"fmt"
	"log/slog"
	"net"
	"net/netip"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/pipozzz/flotila/internal/netguard"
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
	var items map[string]string // none: the variable is removed
	if len(classes) > 0 {
		items = map[string]string{"private": strings.Join(classes, " ")}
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
