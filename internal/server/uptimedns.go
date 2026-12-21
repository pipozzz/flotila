package server

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/pipozzz/flotila/internal/store"
)

// DNS checks (type dns): the control plane looks up a record of the
// check's target name, through the system's resolver or the check's own
// (host:port), and compares the answer with the expected values. The edge
// probe is curl in a shell loop and cannot run them: they run from the
// control plane only.

const (
	dnsValuesMax  = 20
	dnsValueMax   = 255
	dnsDefaultRec = "A"
)

var (
	dnsRecords = []string{"A", "AAAA", "CNAME", "MX", "TXT", "NS"}
	// Labels of letters, digits, dashes and underscores (_dmarc), an
	// optional final dot.
	dnsNameRe = regexp.MustCompile(`^([A-Za-z0-9_]([A-Za-z0-9_-]{0,61}[A-Za-z0-9_])?\.)*[A-Za-z0-9_]([A-Za-z0-9_-]{0,61}[A-Za-z0-9_])?\.?$`)
	dnsHostRe = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9.-]{0,251}[A-Za-z0-9])?$`)
)

// dnsLookup answers a lookup of the record of name, through resolver
// (host:port, empty: the system's). A variable so tests need no network.
var dnsLookup = lookupDNS

// validDNSCheck checks a dns check's name and its dns settings.
func validDNSCheck(c *store.Check) error {
	if c.Expect != "" || c.Keyword != "" || len(c.JSON) > 0 {
		return errors.New("expect_status, keyword and json are for http checks")
	}
	c.Target = strings.TrimSpace(c.Target)
	if len(c.Target) > 253 || !dnsNameRe.MatchString(c.Target) {
		return errors.New("target: a DNS name, e.g. example.com")
	}
	if c.DNS == nil {
		c.DNS = &store.DNSCheck{}
	}
	d := c.DNS
	d.Record = strings.ToUpper(strings.TrimSpace(d.Record))
	if d.Record == "" {
		d.Record = dnsDefaultRec
	}
	if !slices.Contains(dnsRecords, d.Record) {
		return errors.New("dns.record: " + strings.Join(dnsRecords, ", "))
	}
	r, err := normResolver(d.Resolver)
	if err != nil {
		return err
	}
	d.Resolver = r
	switch d.Match {
	case "":
		d.Match = "any"
	case "any", "all":
	default:
		return errors.New("dns.match: any or all")
	}
	if len(d.Values) > dnsValuesMax {
		return fmt.Errorf("dns.values: at most %d", dnsValuesMax)
	}
	var vals []string
	for _, v := range d.Values {
		v = strings.TrimSpace(v)
		if v == "" {
			continue
		}
		if len(v) > dnsValueMax {
			return fmt.Errorf("dns.values: at most %d characters each", dnsValueMax)
		}
		switch d.Record {
		case "A", "AAAA":
			a, err := netip.ParseAddr(v)
			if err != nil || (d.Record == "A") != a.Unmap().Is4() {
				return fmt.Errorf("dns.values: %q is not an IPv%s address", v, map[bool]string{true: "4", false: "6"}[d.Record == "A"])
			}
		case "CNAME", "MX", "NS":
			if !dnsNameRe.MatchString(v) {
				return fmt.Errorf("dns.values: %q is not a DNS name", v)
			}
		}
		vals = append(vals, v)
	}
	d.Values = vals
	return nil
}

// normResolver makes host, host:port or an IPv6 address host:port (port 53).
func normResolver(s string) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", nil
	}
	bad := fmt.Errorf("dns.resolver %q: host:port, e.g. 1.1.1.1:53", s)
	host, port := s, "53"
	if a, err := netip.ParseAddr(s); err == nil {
		host = a.String()
	} else if h, p, err := net.SplitHostPort(s); err == nil {
		host, port = h, p
	}
	var n int
	if _, err := fmt.Sscanf(port, "%d", &n); err != nil || fmt.Sprint(n) != port || n < 1 || n > 65535 {
		return "", bad
	}
	if _, err := netip.ParseAddr(host); err != nil && !dnsHostRe.MatchString(host) {
		return "", bad
	}
	return net.JoinHostPort(host, port), nil
}

// lookupDNS asks the system's resolver or the given one.
func lookupDNS(ctx context.Context, resolver, record, name string) ([]string, error) {
	r := net.DefaultResolver
	if resolver != "" {
		r = &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, network, resolver)
		}}
	}
	var out []string
	switch record {
	case "A", "AAAA":
		nw := "ip4"
		if record == "AAAA" {
			nw = "ip6"
		}
		ips, err := r.LookupNetIP(ctx, nw, name)
		if err != nil {
			return nil, err
		}
		for _, ip := range ips {
			out = append(out, ip.Unmap().String())
		}
	case "CNAME":
		cn, err := r.LookupCNAME(ctx, name)
		if err != nil {
			return nil, err
		}
		// Go answers the name itself when there is no CNAME.
		if !strings.EqualFold(strings.TrimSuffix(cn, "."), strings.TrimSuffix(name, ".")) {
			out = append(out, cn)
		}
	case "MX":
		mxs, err := r.LookupMX(ctx, name)
		if err != nil {
			return nil, err
		}
		for _, m := range mxs {
			out = append(out, m.Host)
		}
	case "TXT":
		txts, err := r.LookupTXT(ctx, name)
		if err != nil {
			return nil, err
		}
		out = txts
	case "NS":
		nss, err := r.LookupNS(ctx, name)
		if err != nil {
			return nil, err
		}
		for _, n := range nss {
			out = append(out, n.Host)
		}
	default:
		return nil, fmt.Errorf("record type %s", record)
	}
	return out, nil
}

// dnsNorm makes values comparable: addresses in their short form, names
// in lower case without the final dot, TXT as it is.
func dnsNorm(record, v string) string {
	switch record {
	case "A", "AAAA":
		if a, err := netip.ParseAddr(v); err == nil {
			return a.Unmap().String()
		}
	case "CNAME", "MX", "NS":
		return strings.ToLower(strings.TrimSuffix(v, "."))
	}
	return v
}

// judgeDNS: whether the answer has the expected values, else why not.
func judgeDNS(d *store.DNSCheck, answer []string) (bool, string) {
	got := make([]string, len(answer))
	for i, a := range answer {
		got[i] = dnsNorm(d.Record, a)
	}
	if len(got) == 0 {
		return false, "no " + d.Record + " records"
	}
	if len(d.Values) == 0 {
		return true, ""
	}
	found := 0
	var missing []string
	for _, v := range d.Values {
		if slices.Contains(got, dnsNorm(d.Record, v)) {
			found++
		} else {
			missing = append(missing, v)
		}
	}
	if (d.Match == "all" && len(missing) == 0) || (d.Match != "all" && found > 0) {
		return true, ""
	}
	if d.Match == "all" {
		return false, fmt.Sprintf("answer %s; missing %s", strings.Join(got, ", "), strings.Join(missing, ", "))
	}
	return false, fmt.Sprintf("answer %s; expected any of %s", strings.Join(got, ", "), strings.Join(d.Values, ", "))
}

// runDNS runs a dns check once (ctx carries its timeout).
func runDNS(ctx context.Context, c *store.Check, start time.Time) store.CheckResult {
	res := store.CheckResult{Time: start}
	d := c.DNS
	if d == nil {
		d = &store.DNSCheck{Record: dnsDefaultRec, Match: "any"}
	}
	answer, err := dnsLookup(ctx, d.Resolver, d.Record, c.Target)
	res.MS = int(time.Since(start).Milliseconds())
	if err != nil {
		res.Error = truncate(err.Error(), checkErrMax)
		return res
	}
	ok, why := judgeDNS(d, answer)
	res.OK, res.Error = ok, truncate(why, checkErrMax)
	return res
}
