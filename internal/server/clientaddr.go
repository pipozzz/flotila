package server

import (
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/hashicorp/nomad/api"
)

// Token IP allowlists (allow_ips on API tokens and CI trust rules) check
// the address a request comes from. Unlike clientIP (sign-in history and
// the login limiter, which take the first X-Forwarded-For entry), this
// address cannot be chosen by the client: X-Forwarded-For counts only when
// the peer is a trusted proxy, and then it is read from the right,
// skipping trusted proxies, so the first address no proxy of ours vouches
// for is the client. Trusted are loopback and private ranges (the edge
// reaches the control plane over the cluster's network), the cluster's
// Nomad nodes (an edge on a public address), the edge's TRUSTED_PROXIES
// (a CDN in front of it) and FLOTILA_TRUSTED_PROXIES.

// TrustedProxies (FLOTILA_TRUSTED_PROXIES): more CIDRs or addresses
// trusted to set X-Forwarded-For, space or comma separated.
var TrustedProxies string

const (
	maxAllowIPs       = 20
	proxyCacheFor     = time.Minute
	ipRefusalLogEvery = time.Minute
)

// privateRanges: what the edge's "private_ranges" means, plus CGNAT and
// link-local.
var privateRanges = []netip.Prefix{
	netip.MustParsePrefix("127.0.0.0/8"), netip.MustParsePrefix("::1/128"),
	netip.MustParsePrefix("10.0.0.0/8"), netip.MustParsePrefix("172.16.0.0/12"),
	netip.MustParsePrefix("192.168.0.0/16"), netip.MustParsePrefix("fc00::/7"),
	netip.MustParsePrefix("100.64.0.0/10"), netip.MustParsePrefix("169.254.0.0/16"),
	netip.MustParsePrefix("fe80::/10"),
}

type proxyCache struct {
	mu   sync.Mutex
	at   time.Time
	list []netip.Prefix
	// refused: when a token's refusal from an address was last audited.
	refused sync.Map
}

// parsePrefixes reads CIDRs and single addresses (space or comma
// separated); private_ranges expands. Bad entries are skipped.
func parsePrefixes(v string) []netip.Prefix {
	var out []netip.Prefix
	for _, f := range fields(v) {
		if f == "private_ranges" {
			out = append(out, privateRanges...)
			continue
		}
		if p, err := parseAllowIP(f); err == nil {
			out = append(out, p)
		}
	}
	return out
}

// trustedProxies: the prefixes trusted to set X-Forwarded-For, cached a
// minute per replica.
func (s *Server) trustedProxies() []netip.Prefix {
	c := &s.proxies
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.list != nil && time.Since(c.at) < proxyCacheFor {
		return c.list
	}
	list := slices.Clone(privateRanges)
	list = append(list, parsePrefixes(TrustedProxies)...)
	if s.store != nil {
		if items, err := s.store.EdgeVarItems(); err == nil {
			list = append(list, parsePrefixes(items["TRUSTED_PROXIES"])...)
		}
	}
	if s.nomad != nil {
		if nodes, _, err := s.nomad.Nodes().List(&api.QueryOptions{AllowStale: true}); err == nil {
			for _, n := range nodes {
				if a, err := netip.ParseAddr(n.Address); err == nil {
					a = a.Unmap()
					list = append(list, netip.PrefixFrom(a, a.BitLen()))
				}
			}
		} else {
			slog.Debug("trusted proxies: nodes not listed", "err", err)
		}
	}
	c.list, c.at = list, time.Now()
	return list
}

func inPrefixes(list []netip.Prefix, a netip.Addr) bool {
	a = a.Unmap()
	return slices.ContainsFunc(list, func(p netip.Prefix) bool { return p.Contains(a) })
}

// requestAddr is the client's address for allowlists (see above).
func (s *Server) requestAddr(r *http.Request) netip.Addr {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	peer, err := netip.ParseAddr(host)
	if err != nil {
		return netip.Addr{}
	}
	return resolveClient(peer.Unmap(), r.Header.Values("X-Forwarded-For"), s.trustedProxies)
}

// resolveClient: the peer unless it is trusted; then the right-most
// X-Forwarded-For entry that is not a trusted proxy (the left-most when
// all are). An unreadable entry stops the walk at what was vouched for.
func resolveClient(peer netip.Addr, xff []string, trusted func() []netip.Prefix) netip.Addr {
	if len(xff) == 0 || !peer.IsValid() {
		return peer
	}
	list := trusted()
	if !inPrefixes(list, peer) {
		return peer
	}
	var hops []string
	for _, h := range xff {
		hops = append(hops, strings.Split(h, ",")...)
	}
	addr := peer
	for i := len(hops) - 1; i >= 0; i-- {
		a, err := netip.ParseAddr(strings.TrimSpace(hops[i]))
		if err != nil {
			return addr
		}
		addr = a.Unmap()
		if !inPrefixes(list, addr) {
			return addr
		}
	}
	return addr
}

// parseAllowIP reads one allowlist entry: a CIDR or a single address.
func parseAllowIP(v string) (netip.Prefix, error) {
	v = strings.TrimSpace(v)
	if strings.Contains(v, "/") {
		p, err := netip.ParsePrefix(v)
		if err != nil {
			return netip.Prefix{}, err
		}
		if p.Addr().Is4In6() {
			if p.Bits() < 96 {
				return netip.Prefix{}, errors.New("an IPv4-mapped range wider than ::ffff:0:0/96")
			}
			p = netip.PrefixFrom(p.Addr().Unmap(), p.Bits()-96)
		}
		return p.Masked(), nil
	}
	a, err := netip.ParseAddr(v)
	if err != nil {
		return netip.Prefix{}, err
	}
	if a.Zone() != "" {
		return netip.Prefix{}, errors.New("an address with a zone")
	}
	a = a.Unmap()
	return netip.PrefixFrom(a, a.BitLen()), nil
}

// normalizeAllowIPs checks an allowlist and writes it canonically (CIDRs,
// sorted, without duplicates); empty means any address.
func normalizeAllowIPs(in []string) ([]string, error) {
	var out []string
	for _, v := range in {
		for _, f := range fields(v) {
			p, err := parseAllowIP(f)
			if err != nil {
				return nil, fmt.Errorf("allow_ips: %q is not an IPv4/IPv6 address or CIDR range", f)
			}
			out = append(out, p.String())
		}
	}
	slices.Sort(out)
	out = slices.Compact(out)
	if len(out) > maxAllowIPs {
		return nil, fmt.Errorf("allow_ips: at most %d ranges", maxAllowIPs)
	}
	return out, nil
}

// allowedFrom: the address is in the allowlist (an empty list allows all).
func allowedFrom(allow []string, a netip.Addr) bool {
	if len(allow) == 0 {
		return true
	}
	if !a.IsValid() {
		return false
	}
	return inPrefixes(parsePrefixes(strings.Join(allow, " ")), a)
}

// ipRefused: a credential used from outside its allowlist (403, not 401:
// the credential is good, the place is not).
type ipRefused struct{ msg string }

func (e ipRefused) Error() string { return e.msg }

func isIPRefused(err error) bool {
	var e ipRefused
	return errors.As(err, &e)
}

// checkAllowIPs refuses a request from outside a credential's allowlist,
// with an audit entry (once a minute per credential and address).
func (s *Server) checkAllowIPs(r *http.Request, user, what string, allow []string) error {
	if len(allow) == 0 {
		return nil
	}
	a := s.requestAddr(r)
	if allowedFrom(allow, a) {
		return nil
	}
	shown := a.String()
	if !a.IsValid() {
		shown = "an unknown address"
	}
	key := user + "/" + what + "/" + shown
	now := time.Now()
	if last, ok := s.proxies.refused.Load(key); !ok || now.Sub(last.(time.Time)) >= ipRefusalLogEvery {
		s.proxies.refused.Store(key, now)
		slog.Warn("audit", "user", user, "method", "DENY-IP", "credential", what, "ip", shown, "path", r.URL.Path)
		s.audit(user, "DENY-IP", r, http.StatusForbidden, fmt.Sprintf("%s used from %s, outside its allow_ips", what, shown))
	}
	return ipRefused{msg: fmt.Sprintf("%s is not allowed from %s (allow_ips)", what, shown)}
}
