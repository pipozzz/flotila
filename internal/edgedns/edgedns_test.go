package edgedns

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/pipozzz/flotila/internal/edgedns/cftest"
	"github.com/pipozzz/flotila/internal/edgedns/dnstest"
)

func TestWant(t *testing.T) {
	nodes := func() []Node {
		return []Node{
			{ID: "a", PublicIP: "203.0.113.1", Healthy: true},
			{ID: "b", PublicIP: "203.0.113.2", Healthy: false, Reason: "edge not running"},
			{ID: "c", Healthy: true}, // no public address
		}
	}
	// b in DNS, first failure: stays.
	ns := nodes()
	want, kept := Want(ns, map[string]int{}, []string{"203.0.113.1", "203.0.113.2"})
	if kept || !reflect.DeepEqual(want, []string{"203.0.113.1", "203.0.113.2"}) || ns[1].Failures != 1 || !ns[1].InDNS {
		t.Fatalf("first failure: %v %v %+v", want, kept, ns[1])
	}
	// second failure in a row: out.
	ns = nodes()
	want, _ = Want(ns, map[string]int{"b": 1}, []string{"203.0.113.1", "203.0.113.2"})
	if !reflect.DeepEqual(want, []string{"203.0.113.1"}) || ns[1].InDNS || ns[2].InDNS {
		t.Fatalf("second failure: %v %+v", want, ns)
	}
	// unhealthy and not in DNS: never added.
	ns = nodes()
	want, _ = Want(ns, nil, nil)
	if !reflect.DeepEqual(want, []string{"203.0.113.1"}) {
		t.Fatalf("new: %v", want)
	}
	// none healthy: keep what is there.
	ns = []Node{{ID: "a", PublicIP: "203.0.113.1"}, {ID: "b", PublicIP: "203.0.113.2"}}
	want, kept = Want(ns, map[string]int{"a": 5, "b": 5}, []string{"203.0.113.2"})
	if !kept || !reflect.DeepEqual(want, []string{"203.0.113.2"}) || !ns[1].InDNS {
		t.Fatalf("none healthy: %v %v %+v", want, kept, ns)
	}
	// recovered: failures reset.
	ns = []Node{{ID: "b", PublicIP: "203.0.113.2", Healthy: true}}
	Want(ns, map[string]int{"b": 3}, nil)
	if ns[0].Failures != 0 || !ns[0].InDNS {
		t.Fatalf("recovered: %+v", ns[0])
	}
}

func TestDiff(t *testing.T) {
	recs := []Record{{ID: "1", Content: "203.0.113.1"}, {ID: "2", Content: "203.0.113.9"}, {ID: "3", Content: "203.0.113.1"}}
	add, rm := Diff(recs, []string{"203.0.113.1", "203.0.113.2"})
	if !reflect.DeepEqual(add, []string{"203.0.113.2"}) || len(rm) != 2 || rm[0].ID != "2" || rm[1].ID != "3" {
		t.Fatalf("diff: %v %v", add, rm)
	}
}

// fakeDNS is a provider's fake: its handler, how to look at a name's
// addresses and add one by hand, and how to point the client at it.
type fakeDNS struct {
	handler http.Handler
	a       func(name string) []string
	add     func(name, ip string)
	point   func(url string) func()
	good    Credentials
}

func fakes() map[string]fakeDNS {
	cf := cftest.New("tok", "example.com", "sub.example.com")
	hz := dnstest.NewHetzner("tok", "example.com", "sub.example.com")
	do := dnstest.NewDigitalOcean("tok", "example.com", "sub.example.com")
	r53 := dnstest.NewRoute53("AKIDEXAMPLE", "secret", "example.com", "sub.example.com")
	set := func(v *string, suffix string) func(string) func() {
		return func(u string) func() {
			old := *v
			*v = u + suffix
			return func() { *v = old }
		}
	}
	return map[string]fakeDNS{
		"cloudflare":   {cf, cf.A, cf.Add, set(&CloudflareEndpoint, "/client/v4"), Credentials{Token: "tok"}},
		"hetzner":      {hz, hz.A, hz.Add, set(&HetznerEndpoint, "/v1"), Credentials{Token: "tok"}},
		"digitalocean": {do, do.A, do.Add, set(&DigitalOceanEndpoint, "/v2"), Credentials{Token: "tok"}},
		"route53":      {r53, r53.A, r53.Add, set(&Route53Endpoint, ""), Credentials{KeyID: "AKIDEXAMPLE", Token: "secret"}},
	}
}

// Records made by hand get the TTL once and lose the proxy.
func TestAdopt(t *testing.T) {
	cf := cftest.New("tok", "example.com")
	srv := httptest.NewServer(cf)
	defer srv.Close()
	old := CloudflareEndpoint
	CloudflareEndpoint = srv.URL + "/client/v4"
	defer func() { CloudflareEndpoint = old }()
	cf.Add("*.example.com", "203.0.113.1") // TTL 1 (automatic)
	c, z := &Cloudflare{Token: "tok"}, Zone{ID: "zone1", Name: "example.com"}
	for i, want := range []bool{true, false} {
		recs, err := c.Records(t.Context(), z, "*.example.com")
		if err != nil || len(recs) != 1 {
			t.Fatalf("%v %v", recs, err)
		}
		if got, err := Adopt(t.Context(), c, z, "*.example.com", recs, 60); got != want || err != nil {
			t.Errorf("run %d: %v %v", i, got, err)
		}
	}
	if recs, _ := c.Records(t.Context(), z, "*.example.com"); recs[0].TTL != 60 || recs[0].Content != "203.0.113.1" {
		t.Errorf("%+v", recs)
	}
	if got, err := Adopt(t.Context(), &Hetzner{}, z, "x", []Record{{Content: "203.0.113.1"}}, 60); got || err != nil {
		t.Errorf("a provider without it: %v %v", got, err)
	}
}

func TestProviders(t *testing.T) {
	for key, f := range fakes() {
		t.Run(key, func(t *testing.T) {
			ts := httptest.NewServer(f.handler)
			defer ts.Close()
			defer f.point(ts.URL)()
			ctx := context.Background()

			bad := f.good
			bad.Token = "bad"
			pb, _ := New(key, bad)
			if _, err := pb.Zone(ctx, "edge.example.com"); !Unauthorized(err) {
				t.Fatalf("bad credentials: %v", err)
			}
			p, err := New(key, f.good)
			if err != nil {
				t.Fatal(err)
			}
			var nz *NoZoneError
			if _, err := p.Zone(ctx, "edge.other.org"); !errors.As(err, &nz) {
				t.Fatalf("zone for other.org: %v", err)
			}
			if z, err := p.Zone(ctx, "edge.sub.example.com"); err != nil || z.Name != "sub.example.com" {
				t.Fatalf("zone: %+v %v", z, err)
			}
			for _, name := range []string{"example.com", "edge.example.com"} { // apex and a sub name
				z, err := p.Zone(ctx, name)
				if err != nil || z.Name != "example.com" {
					t.Fatalf("%s zone: %+v %v", name, z, err)
				}
				if rs, err := p.Records(ctx, z, name); err != nil || len(rs) != 0 {
					t.Fatalf("%s empty: %v %v", name, rs, err)
				}
				if err := p.Create(ctx, z, name, "203.0.113.1", 60); err != nil {
					t.Fatal(err)
				}
				f.add(name, "203.0.113.9")
				rs, err := p.Records(ctx, z, name)
				if err != nil || !reflect.DeepEqual(Addresses(rs), []string{"203.0.113.1", "203.0.113.9"}) {
					t.Fatalf("%s records: %v %v", name, rs, err)
				}
				_, rm := Diff(rs, []string{"203.0.113.1"})
				if err := p.Delete(ctx, z, name, rm[0]); err != nil {
					t.Fatal(err)
				}
				if got := f.a(name); !reflect.DeepEqual(got, []string{"203.0.113.1"}) {
					t.Fatalf("%s after delete: %v", name, got)
				}
				rs, _ = p.Records(ctx, z, name)
				if err := p.Delete(ctx, z, name, rs[0]); err != nil { // the last one
					t.Fatal(err)
				}
				if got := f.a(name); len(got) != 0 {
					t.Fatalf("%s after the last delete: %v", name, got)
				}
				if err := p.Delete(ctx, z, name, Record{ID: "999", Content: "203.0.113.7"}); err == nil {
					t.Fatalf("%s: delete of a missing record", name)
				}
			}
		})
	}
}
