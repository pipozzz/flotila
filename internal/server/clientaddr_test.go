package server

import (
	"net/netip"
	"testing"
)

func TestResolveClient(t *testing.T) {
	trusted := func() []netip.Prefix {
		return append(append([]netip.Prefix{}, privateRanges...), netip.MustParsePrefix("198.51.100.0/24")) // a CDN
	}
	cases := []struct {
		peer string
		xff  []string
		want string
	}{
		{"203.0.113.9", nil, "203.0.113.9"},
		// An untrusted peer cannot choose its address.
		{"203.0.113.9", []string{"10.1.1.1"}, "203.0.113.9"},
		// The edge (private) forwards: the client is the last untrusted hop.
		{"10.0.0.5", []string{"203.0.113.7"}, "203.0.113.7"},
		{"10.0.0.5", []string{"1.2.3.4, 203.0.113.7"}, "203.0.113.7"},
		// Behind a CDN the edge appends the CDN's address.
		{"10.0.0.5", []string{"1.2.3.4, 203.0.113.7, 198.51.100.20"}, "203.0.113.7"},
		{"10.0.0.5", []string{"1.2.3.4", "203.0.113.7"}, "203.0.113.7"},
		// Only trusted hops: the left-most.
		{"127.0.0.1", []string{"10.9.9.9"}, "10.9.9.9"},
		// Garbage stops at what was vouched for.
		{"10.0.0.5", []string{"bogus, 203.0.113.7"}, "203.0.113.7"},
		{"10.0.0.5", []string{"203.0.113.7, bogus"}, "10.0.0.5"},
		{"::1", []string{"2001:db8::1"}, "2001:db8::1"},
		{"10.0.0.5", []string{"::ffff:203.0.113.7"}, "203.0.113.7"},
	}
	for _, c := range cases {
		got := resolveClient(netip.MustParseAddr(c.peer), c.xff, trusted)
		if got.String() != c.want {
			t.Errorf("peer %s xff %q: got %s, want %s", c.peer, c.xff, got, c.want)
		}
	}
}

func TestNormalizeAllowIPs(t *testing.T) {
	got, err := normalizeAllowIPs([]string{"203.0.113.7", "10.0.0.1/8, 2001:db8::/32", "203.0.113.7/32"})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"10.0.0.0/8", "2001:db8::/32", "203.0.113.7/32"}
	if len(got) != len(want) {
		t.Fatalf("got %v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got %v, want %v", got, want)
		}
	}
	for _, bad := range []string{"example.com", "10.0.0.0/33", "fe80::1%eth0"} {
		if _, err := normalizeAllowIPs([]string{bad}); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	var many []string
	for i := range 21 {
		many = append(many, netip.AddrFrom4([4]byte{10, 0, 0, byte(i)}).String())
	}
	if _, err := normalizeAllowIPs(many); err == nil {
		t.Error("21 ranges accepted")
	}
	if got, err := normalizeAllowIPs(nil); err != nil || len(got) != 0 {
		t.Errorf("empty: %v %v", got, err)
	}
}

func TestAllowedFrom(t *testing.T) {
	allow := []string{"10.0.0.0/8", "2001:db8::/32"}
	for ip, want := range map[string]bool{"10.2.3.4": true, "11.0.0.1": false, "2001:db8::5": true, "2001:db9::5": false, "::ffff:10.1.1.1": true} {
		if got := allowedFrom(allow, netip.MustParseAddr(ip)); got != want {
			t.Errorf("%s: got %v", ip, got)
		}
	}
	if !allowedFrom(nil, netip.Addr{}) {
		t.Error("an empty list allows all")
	}
	if allowedFrom(allow, netip.Addr{}) {
		t.Error("an unknown address passed a list")
	}
}

func TestAllowWithin(t *testing.T) {
	parent := []string{"10.0.0.0/8", "2001:db8::/32"}
	if !allowWithin([]string{"10.1.0.0/16", "10.2.3.4/32", "2001:db8:1::/48"}, parent) {
		t.Error("narrower ranges refused")
	}
	if allowWithin([]string{"0.0.0.0/0"}, parent) || allowWithin([]string{"11.0.0.0/16"}, parent) || allowWithin([]string{"2001:db8::/16"}, parent) {
		t.Error("a wider range accepted")
	}
}
