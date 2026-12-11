package edgedns

import (
	"context"
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/pipozzz/flotila/internal/edgedns/cftest"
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

func TestCloudflare(t *testing.T) {
	cf := cftest.New("tok", "example.com", "sub.example.com")
	ts := httptest.NewServer(cf)
	defer ts.Close()
	CloudflareEndpoint = ts.URL + "/client/v4"
	ctx := context.Background()

	if _, _, err := (&Cloudflare{Token: "bad"}).Zone(ctx, "edge.example.com"); !Unauthorized(err) {
		t.Fatalf("bad token: %v", err)
	}
	c := &Cloudflare{Token: "tok"}
	if _, _, err := c.Zone(ctx, "edge.other.org"); err == nil {
		t.Fatal("zone for other.org")
	}
	zid, zone, err := c.Zone(ctx, "edge.sub.example.com")
	if err != nil || zone != "sub.example.com" {
		t.Fatalf("zone: %s %s %v", zid, zone, err)
	}
	zid, zone, err = c.Zone(ctx, "example.com") // apex
	if err != nil || zone != "example.com" {
		t.Fatalf("apex zone: %s %v", zone, err)
	}
	if err := c.Create(ctx, zid, "example.com", "203.0.113.1", 60); err != nil {
		t.Fatal(err)
	}
	cf.Add("example.com", "203.0.113.9")
	rs, err := c.Records(ctx, zid, "example.com")
	if err != nil || !reflect.DeepEqual(Addresses(rs), []string{"203.0.113.1", "203.0.113.9"}) {
		t.Fatalf("records: %v %v", rs, err)
	}
	_, rm := Diff(rs, []string{"203.0.113.1"})
	if err := c.Delete(ctx, zid, rm[0].ID); err != nil {
		t.Fatal(err)
	}
	if got := cf.A("example.com"); !reflect.DeepEqual(got, []string{"203.0.113.1"}) {
		t.Fatalf("after delete: %v", got)
	}
	if err := c.Delete(ctx, zid, "nope"); err == nil {
		t.Fatal("delete of a missing record")
	}
}
