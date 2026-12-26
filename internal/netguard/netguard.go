// Package netguard guards the control plane's outbound connections to
// addresses that users give (webhooks, notification channels, uptime
// checks, registries, secret stores, SSO and Git servers, ...).
//
// A Policy decides which IP addresses a connection may reach. The check
// runs on the address a connection is actually made to, after name
// resolution (DialContext resolves, checks every address and dials the
// checked one; the net.Dialer's Control checks the socket address again),
// so a name that resolves to a public address when it is saved and to a
// private one later (DNS rebinding) is refused at connect time. Every hop
// of a redirect dials again and is checked the same way.
//
// Always refused: loopback, unspecified, link-local (169.254.0.0/16 with
// the cloud metadata service 169.254.169.254, fe80::/10), multicast, the
// cloud metadata addresses outside link-local (fd00:ec2::254,
// 100.100.100.200, 168.63.129.16), and the cluster's control ports
// (Nomad 4646-4648, Consul 8300-8302/8500-8503/8600) on private
// addresses, plus any address registered with SetCluster. Private ranges
// (RFC 1918, 100.64.0.0/10, fc00::/7) only with a policy that allows them.
//
// Tests reach their fakes on 127.0.0.1: AllowLoopbackForTests, called only
// from _test.go files, lets loopback through (never the rest).
package netguard

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/pipozzz/flotila/internal/cptrace"
)

// Policy says which addresses an outbound connection may reach.
type Policy struct {
	// Private allows private networks (RFC 1918, 100.64.0.0/10, ULA).
	Private bool
	// PrivateIf, when set, is asked at each connection (an admin's
	// opt-in that may change while the process runs); Private wins.
	PrivateIf func() bool
}

var (
	// Public refuses private networks too.
	Public = Policy{}
	// Private reaches private networks (never loopback, link-local,
	// metadata or the cluster's control ports).
	Private = Policy{Private: true}
)

// OptIn is a policy that reaches private networks while on() says so.
func OptIn(on func() bool) Policy { return Policy{PrivateIf: on} }

func (p Policy) private() bool { return p.Private || (p.PrivateIf != nil && p.PrivateIf()) }

// Error is a refused address.
type Error struct {
	Addr   string
	Reason string
}

func (e *Error) Error() string { return fmt.Sprintf("refused address %s (%s)", e.Addr, e.Reason) }

// Refused reports whether err is (or wraps) a refusal of this package.
func Refused(err error) bool {
	var e *Error
	return errors.As(err, &e)
}

var (
	metadataAddrs = []netip.Addr{
		netip.MustParseAddr("fd00:ec2::254"),   // AWS over IPv6
		netip.MustParseAddr("100.100.100.200"), // Alibaba Cloud
		netip.MustParseAddr("168.63.129.16"),   // Azure's wire server
	}
	privatePrefixes = []netip.Prefix{
		netip.MustParsePrefix("10.0.0.0/8"),
		netip.MustParsePrefix("172.16.0.0/12"),
		netip.MustParsePrefix("192.168.0.0/16"),
		netip.MustParsePrefix("100.64.0.0/10"), // CGNAT, Tailscale
		netip.MustParsePrefix("fc00::/7"),
	}
	// controlPorts: Nomad's and Consul's default ports, refused on
	// private and loopback addresses (the cluster's own nodes).
	controlPorts = []uint16{4646, 4647, 4648, 8300, 8301, 8302, 8500, 8501, 8502, 8503, 8600}

	clusterMu    sync.RWMutex
	clusterAddrs []netip.AddrPort

	allowLoopback atomic.Bool
)

// SetCluster registers the cluster's own API addresses (NOMAD_ADDR,
// CONSUL_HTTP_ADDR on non-default ports): refused for every policy.
func SetCluster(addrs ...netip.AddrPort) {
	clusterMu.Lock()
	defer clusterMu.Unlock()
	clusterAddrs = nil
	for _, a := range addrs {
		if a.IsValid() {
			clusterAddrs = append(clusterAddrs, netip.AddrPortFrom(a.Addr().Unmap(), a.Port()))
		}
	}
}

// ClusterFromURLs registers the host:port of each URL or address that
// names an IP literal (names are left out: their address may change).
func ClusterFromURLs(raws ...string) {
	var out []netip.AddrPort
	for _, raw := range raws {
		raw = strings.TrimSpace(raw)
		if raw == "" || strings.HasPrefix(raw, "unix:") {
			continue
		}
		host := raw
		if u, err := url.Parse(raw); err == nil && u.Host != "" {
			host = u.Host
		}
		if ap, err := netip.ParseAddrPort(host); err == nil {
			out = append(out, ap)
		}
	}
	SetCluster(out...)
}

// AllowLoopbackForTests lets loopback addresses through (tests' fakes
// listen on 127.0.0.1) and returns the previous setting. Never call it
// outside tests.
func AllowLoopbackForTests(on bool) (prev bool) { return allowLoopback.Swap(on) }

// CheckAddr checks an address and port a connection would be made to.
func (p Policy) CheckAddr(ap netip.AddrPort) error {
	a := ap.Addr().Unmap()
	refuse := func(why string) error { return &Error{Addr: ap.String(), Reason: why} }
	if !a.IsValid() {
		return refuse("not an IP address")
	}
	clusterMu.RLock()
	own := slices.Contains(clusterAddrs, netip.AddrPortFrom(a, ap.Port()))
	clusterMu.RUnlock()
	if own {
		return refuse("the cluster's own API")
	}
	internal := a.IsLoopback() || a.IsPrivate() || inPrivate(a)
	if internal && ap.Port() != 0 && slices.Contains(controlPorts, ap.Port()) {
		return refuse("a Nomad or Consul port")
	}
	switch {
	case a.IsLoopback():
		if allowLoopback.Load() {
			return nil
		}
		return refuse("loopback")
	case a.IsUnspecified():
		return refuse("unspecified")
	case slices.Contains(metadataAddrs, a):
		return refuse("cloud metadata")
	case a.IsLinkLocalUnicast() || a.IsLinkLocalMulticast():
		return refuse("link-local, e.g. cloud metadata")
	case a.IsMulticast() || a.IsInterfaceLocalMulticast():
		return refuse("multicast")
	case a.Is4() && (a.As4()[0] == 0 || a.As4()[0] >= 240):
		return refuse("reserved")
	case inPrivate(a) && !p.private():
		return refuse("a private network; an admin can allow it for this kind of request under Hardening")
	}
	return nil
}

func inPrivate(a netip.Addr) bool {
	for _, pf := range privatePrefixes {
		if pf.Contains(a) {
			return true
		}
	}
	return false
}

// CheckHost checks a host that is an IP literal or "localhost" before a
// URL is saved (names are checked when connecting). Ports are not known
// here: control ports are checked at connect time.
func (p Policy) CheckHost(host string) error {
	h := strings.ToLower(strings.TrimSuffix(strings.Trim(host, "[]"), "."))
	if h == "localhost" || strings.HasSuffix(h, ".localhost") {
		if allowLoopback.Load() {
			return nil
		}
		return &Error{Addr: host, Reason: "loopback"}
	}
	if i := strings.IndexByte(h, '%'); i >= 0 { // a zone
		h = h[:i]
	}
	a, err := netip.ParseAddr(h)
	if err != nil {
		return nil
	}
	return p.CheckAddr(netip.AddrPortFrom(a, 0))
}

// CheckURL checks the host of a URL (see CheckHost) and, when it has an
// explicit port, the control ports of an IP literal.
func (p Policy) CheckURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil {
		return err
	}
	if err := p.CheckHost(u.Hostname()); err != nil {
		return err
	}
	if a, err := netip.ParseAddr(u.Hostname()); err == nil && u.Port() != "" {
		if n, err := strconv.Atoi(u.Port()); err == nil && n > 0 && n < 65536 {
			return p.CheckAddr(netip.AddrPortFrom(a, uint16(n)))
		}
	}
	return nil
}

// lookup resolves a name; tests replace it (SetLookupForTests).
var lookup = func(ctx context.Context, host string) ([]netip.Addr, error) {
	return net.DefaultResolver.LookupNetIP(ctx, "ip", host)
}

// Resolve resolves a name like the guarded dialers do (an IP literal is
// itself).
func Resolve(ctx context.Context, host string) ([]netip.Addr, error) {
	if a, err := netip.ParseAddr(strings.Trim(host, "[]")); err == nil {
		return []netip.Addr{a.Unmap()}, nil
	}
	return lookup(ctx, host)
}

// NeedsPrivate: the address is one only a policy with private networks
// reaches (never what every policy refuses: loopback, metadata, ...).
func NeedsPrivate(a netip.Addr) bool {
	ap := netip.AddrPortFrom(a.Unmap(), 0)
	return Public.CheckAddr(ap) != nil && Private.CheckAddr(ap) == nil
}

// SetLookupForTests replaces name resolution (a fake rebinding DNS) and
// returns a function that restores it. Tests only.
func SetLookupForTests(f func(ctx context.Context, host string) ([]netip.Addr, error)) (restore func()) {
	old := lookup
	lookup = f
	return func() { lookup = old }
}

// NetDialer is a net.Dialer whose Control refuses what the policy refuses
// (the socket address after resolution).
func (p Policy) NetDialer(timeout time.Duration) *net.Dialer {
	return &net.Dialer{Timeout: timeout, KeepAlive: 30 * time.Second, Control: func(_, address string, _ syscall.RawConn) error {
		ap, err := netip.ParseAddrPort(address)
		if err != nil {
			return &Error{Addr: address, Reason: "not an IP address"}
		}
		return p.CheckAddr(ap)
	}}
}

// DialContext resolves addr's host with the package's resolver, checks
// every address and dials the allowed ones in order (the checked address
// itself, so a second resolution cannot swap it).
func (p Policy) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	return p.dial(ctx, p.NetDialer(10*time.Second), network, addr)
}

// Dialer returns a DialContext function with its own connect timeout.
func (p Policy) Dialer(timeout time.Duration) func(ctx context.Context, network, addr string) (net.Conn, error) {
	d := p.NetDialer(timeout)
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		return p.dial(ctx, d, network, addr)
	}
}

func (p Policy) dial(ctx context.Context, d *net.Dialer, network, addr string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	var ips []netip.Addr
	if a, err := netip.ParseAddr(strings.Trim(host, "[]")); err == nil {
		ips = []netip.Addr{a}
	} else {
		if strings.EqualFold(strings.TrimSuffix(host, "."), "localhost") && !allowLoopback.Load() {
			return nil, &Error{Addr: addr, Reason: "loopback"}
		}
		if ips, err = lookup(ctx, host); err != nil {
			return nil, err
		}
	}
	pn, err := strconv.Atoi(port)
	if err != nil || pn < 0 || pn > 65535 {
		return nil, fmt.Errorf("bad port in %s", addr)
	}
	var first error
	for _, ip := range ips {
		if strings.HasSuffix(network, "4") && !ip.Unmap().Is4() || strings.HasSuffix(network, "6") && ip.Unmap().Is4() {
			continue
		}
		ap := netip.AddrPortFrom(ip.Unmap(), uint16(pn))
		if err := p.CheckAddr(ap); err != nil {
			if first == nil {
				first = fmt.Errorf("%s: %w", host, err)
			}
			continue
		}
		c, err := d.DialContext(ctx, network, ap.String())
		if err == nil {
			return c, nil
		}
		if first == nil || Refused(first) {
			first = err
		}
	}
	if first == nil {
		first = fmt.Errorf("%s: no address", host)
	}
	return nil, first
}

// MaxRedirects is how many redirects a guarded client follows.
const MaxRedirects = 5

// Transport is an HTTP transport that dials through the policy. It never
// uses HTTP(S)_PROXY from the environment: a proxy would make the
// address checks moot.
func (p Policy) Transport() *http.Transport {
	return &http.Transport{
		DialContext:           p.DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          50,
		IdleConnTimeout:       60 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: time.Second,
		ResponseHeaderTimeout: 30 * time.Second,
	}
}

// Client is an HTTP client through the policy with a total timeout per
// request; redirects are followed at most MaxRedirects times, never from
// https to http (each hop is checked when it dials).
func (p Policy) Client(timeout time.Duration) *http.Client {
	return &http.Client{Timeout: timeout, Transport: Traced(p.Transport()), CheckRedirect: CheckRedirect}
}

// Traced wraps a transport with the control plane's client spans (host
// only; cptrace).
func Traced(t http.RoundTripper) http.RoundTripper { return cptrace.Default.Outbound(t) }

// NoRedirects is a client that returns a redirect as the answer.
func (p Policy) NoRedirects(timeout time.Duration) *http.Client {
	c := p.Client(timeout)
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return c
}

// CheckRedirect caps redirects and refuses a downgrade to plain http.
func CheckRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= MaxRedirects {
		return fmt.Errorf("stopped after %d redirects", MaxRedirects)
	}
	if len(via) > 0 && via[0].URL.Scheme == "https" && req.URL.Scheme != "https" {
		return errors.New("refused a redirect from https to http")
	}
	return nil
}

// ErrTooLarge: a body over ReadAll's limit.
var ErrTooLarge = errors.New("response too large")

// ReadAll reads at most max bytes; more is ErrTooLarge.
func ReadAll(r io.Reader, max int64) ([]byte, error) {
	b, err := io.ReadAll(io.LimitReader(r, max+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > max {
		return nil, fmt.Errorf("%w (over %d bytes)", ErrTooLarge, max)
	}
	return b, nil
}
