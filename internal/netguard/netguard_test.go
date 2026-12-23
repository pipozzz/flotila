package netguard

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"
)

func TestCheckAddr(t *testing.T) {
	cases := []struct {
		addr          string
		public, priv  bool // allowed by Public, by Private
		wantSubstring string
	}{
		{"93.184.216.34:443", true, true, ""},
		{"[2606:4700::1111]:443", true, true, ""},
		{"127.0.0.1:80", false, false, "loopback"},
		{"[::1]:80", false, false, "loopback"},
		{"[::ffff:127.0.0.1]:80", false, false, "loopback"},
		{"169.254.169.254:80", false, false, "metadata"},
		{"[fd00:ec2::254]:80", false, false, "metadata"},
		{"100.100.100.200:80", false, false, "metadata"},
		{"168.63.129.16:80", false, false, "metadata"},
		{"[fe80::1]:80", false, false, "link-local"},
		{"0.0.0.0:80", false, false, "unspecified"},
		{"239.1.2.3:80", false, false, "multicast"},
		{"255.255.255.255:80", false, false, "reserved"},
		{"10.0.0.5:80", false, true, "private"},
		{"172.17.0.1:8080", false, true, "private"},
		{"192.168.1.10:443", false, true, "private"},
		{"100.64.1.1:443", false, true, "private"},
		{"[fd12::1]:443", false, true, "private"},
		{"10.0.0.5:4646", false, false, "Nomad or Consul"},
		{"192.168.1.10:8500", false, false, "Nomad or Consul"},
		{"93.184.216.34:8500", true, true, ""}, // a public host's port is its own business
	}
	for _, c := range cases {
		ap := netip.MustParseAddrPort(c.addr)
		for _, pc := range []struct {
			p    Policy
			want bool
		}{{Public, c.public}, {Private, c.priv}} {
			err := pc.p.CheckAddr(ap)
			if (err == nil) != pc.want {
				t.Errorf("%s private=%v: err=%v, want allowed=%v", c.addr, pc.p.Private, err, pc.want)
			}
			if err != nil && !strings.Contains(err.Error(), c.wantSubstring) {
				t.Errorf("%s: %v, want it to say %q", c.addr, err, c.wantSubstring)
			}
			if err != nil && !Refused(err) {
				t.Errorf("%s: not a refusal: %v", c.addr, err)
			}
		}
	}
}

func TestOptIn(t *testing.T) {
	on := false
	p := OptIn(func() bool { return on })
	ap := netip.MustParseAddrPort("10.1.2.3:443")
	if p.CheckAddr(ap) == nil {
		t.Fatal("private allowed without the opt-in")
	}
	on = true
	if err := p.CheckAddr(ap); err != nil {
		t.Fatal(err)
	}
	if p.CheckAddr(netip.MustParseAddrPort("169.254.169.254:80")) == nil {
		t.Fatal("the opt-in let metadata through")
	}
}

func TestCluster(t *testing.T) {
	ClusterFromURLs("http://203.0.113.9:7777", "unix:///secrets/api.sock", "nomad.example:4646", "")
	defer SetCluster()
	if Private.CheckAddr(netip.MustParseAddrPort("203.0.113.9:7777")) == nil {
		t.Fatal("the cluster's own address allowed")
	}
	if err := Private.CheckAddr(netip.MustParseAddrPort("203.0.113.9:443")); err != nil {
		t.Fatal(err)
	}
}

func TestCheckURL(t *testing.T) {
	for _, u := range []string{"http://localhost/x", "http://LOCALHOST./", "http://a.localhost/", "http://127.0.0.1:9/",
		"http://[::1]/", "http://169.254.169.254/latest/meta-data/", "http://[fd00:ec2::254]/", "http://10.0.0.1:4646/v1/jobs"} {
		if err := Private.CheckURL(u); err == nil {
			t.Errorf("%s allowed", u)
		}
	}
	for _, u := range []string{"https://hooks.example.com/x", "http://gotify.internal/", "https://10.0.0.1/"} {
		if err := Private.CheckURL(u); err != nil {
			t.Errorf("%s: %v", u, err)
		}
	}
	if Public.CheckURL("https://10.0.0.1/") == nil {
		t.Error("private literal allowed by Public")
	}
}

func TestDialRefusesLoopback(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("ok")) }))
	defer srv.Close()
	_, err := Private.Client(5 * time.Second).Get(srv.URL)
	if !Refused(err) {
		t.Fatalf("loopback: %v", err)
	}
	// The test hook lets it through.
	prev := AllowLoopbackForTests(true)
	defer AllowLoopbackForTests(prev)
	resp, err := Private.Client(5 * time.Second).Get(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
}

func TestDialRebinding(t *testing.T) {
	// The name resolves to a private address at connect time.
	defer SetLookupForTests(func(ctx context.Context, host string) ([]netip.Addr, error) {
		switch host {
		case "rebind.example":
			return []netip.Addr{netip.MustParseAddr("10.0.0.7")}, nil
		case "meta.example":
			return []netip.Addr{netip.MustParseAddr("169.254.169.254")}, nil
		case "local.example":
			return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
		}
		return nil, errors.New("no such host")
	})()
	if _, err := Public.DialContext(context.Background(), "tcp", "rebind.example:443"); !Refused(err) {
		t.Fatalf("rebinding to a private address: %v", err)
	}
	if _, err := Private.DialContext(context.Background(), "tcp", "meta.example:80"); !Refused(err) {
		t.Fatalf("rebinding to metadata: %v", err)
	}
	if _, err := Private.DialContext(context.Background(), "tcp", "local.example:80"); !Refused(err) {
		t.Fatalf("rebinding to loopback: %v", err)
	}
	if _, err := Private.Client(time.Second).Get("http://meta.example/latest/meta-data/"); !Refused(err) {
		t.Fatalf("HTTP to metadata: %v", err)
	}
}

func TestRedirectToRefused(t *testing.T) {
	prev := AllowLoopbackForTests(true)
	defer AllowLoopbackForTests(prev)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://169.254.169.254/latest/meta-data/", http.StatusFound)
	}))
	defer srv.Close()
	_, err := Private.Client(5 * time.Second).Get(srv.URL)
	if !Refused(err) {
		t.Fatalf("redirect to metadata: %v", err)
	}
	loop := httptest.NewServer(nil)
	loop.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/again", http.StatusFound) })
	defer loop.Close()
	if _, err := Private.Client(5 * time.Second).Get(loop.URL); err == nil || !strings.Contains(err.Error(), "redirects") {
		t.Fatalf("redirect loop: %v", err)
	}
}

func TestNetDialerControl(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	if _, err := Private.NetDialer(time.Second).Dial("tcp", l.Addr().String()); !Refused(err) {
		t.Fatalf("control: %v", err)
	}
}

func TestReadAll(t *testing.T) {
	if b, err := ReadAll(strings.NewReader("abc"), 3); err != nil || string(b) != "abc" {
		t.Fatal(b, err)
	}
	if _, err := ReadAll(strings.NewReader("abcd"), 3); !errors.Is(err, ErrTooLarge) {
		t.Fatal(err)
	}
}
