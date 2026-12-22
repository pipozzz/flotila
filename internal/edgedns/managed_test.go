package edgedns

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/pipozzz/flotila/internal/edgedns/cftest"
)

func TestReconcileManaged(t *testing.T) {
	for key, f := range fakes() {
		t.Run(key, func(t *testing.T) {
			ts := httptest.NewServer(f.handler)
			defer ts.Close()
			defer f.point(ts.URL)()
			ctx := context.Background()
			c := f.good
			c.Note = AppNote
			p, err := New(key, c)
			if err != nil {
				t.Fatal(err)
			}
			const name = "shop.example.com"
			z, err := p.Zone(ctx, name)
			if err != nil {
				t.Fatal(err)
			}
			// A new name: both addresses created and owned.
			res, err := Reconcile(ctx, p, z, name, nil, []string{"203.0.113.1", "203.0.113.2"}, 60)
			if err != nil || len(res.Owned) != 2 || !reflect.DeepEqual(res.Added, []string{"203.0.113.1", "203.0.113.2"}) {
				t.Fatalf("create: %+v %v", res, err)
			}
			owned := res.Owned
			// Nothing to do: no calls that change anything.
			res, err = Reconcile(ctx, p, z, name, owned, []string{"203.0.113.1", "203.0.113.2"}, 60)
			if err != nil || len(res.Added)+len(res.Removed) != 0 || len(res.Owned) != 2 {
				t.Fatalf("idempotent: %+v %v", res, err)
			}
			// The edge moves: one address replaced.
			res, err = Reconcile(ctx, p, z, name, owned, []string{"203.0.113.2", "203.0.113.3"}, 60)
			if err != nil || !reflect.DeepEqual(res.Added, []string{"203.0.113.3"}) || !reflect.DeepEqual(res.Removed, []string{"203.0.113.1"}) {
				t.Fatalf("move: %+v %v", res, err)
			}
			owned = res.Owned
			if got := f.a(name); !reflect.DeepEqual(got, []string{"203.0.113.2", "203.0.113.3"}) || !reflect.DeepEqual(Addresses(owned), got) {
				t.Fatalf("after move: %v %v", got, owned)
			}
			// No addresses wanted: nothing removed.
			if res, err = Reconcile(ctx, p, z, name, owned, nil, 60); err != nil || len(res.Removed) != 0 || len(f.a(name)) != 2 {
				t.Fatalf("empty want: %+v %v", res, err)
			}

			// A name with a record made by hand: never touched.
			const other = "www.example.com"
			f.add(other, "198.51.100.7")
			res, err = Reconcile(ctx, p, z, other, nil, []string{"203.0.113.2"}, 60)
			var fe *ForeignError
			if !errors.As(err, &fe) || !reflect.DeepEqual(fe.Addresses, []string{"198.51.100.7"}) || len(res.Owned) != 0 {
				t.Fatalf("foreign: %+v %v", res, err)
			}
			if got := f.a(other); !reflect.DeepEqual(got, []string{"198.51.100.7"}) {
				t.Fatalf("foreign touched: %v", got)
			}
			// RemoveOwned on it deletes nothing (none is flotila's).
			if left, err := RemoveOwned(ctx, p, z, other, owned); err != nil || len(left) != 0 || len(f.a(other)) != 1 {
				t.Fatalf("remove foreign: %v %v %v", left, err, f.a(other))
			}
			// A foreign record joins flotila's name: reported, nothing changes,
			// flotila's records are still known as its own.
			f.add(name, "198.51.100.9")
			res, err = Reconcile(ctx, p, z, name, owned, []string{"203.0.113.4"}, 60)
			if !errors.As(err, &fe) || len(res.Owned) != 2 || len(f.a(name)) != 3 {
				t.Fatalf("foreign later: %+v %v %v", res, err, f.a(name))
			}
			// Removing the domain deletes flotila's records only.
			left, err := RemoveOwned(ctx, p, z, name, res.Owned)
			if err != nil || len(left) != 0 {
				t.Fatalf("remove: %v %v", left, err)
			}
			if got := f.a(name); !reflect.DeepEqual(got, []string{"198.51.100.9"}) {
				t.Fatalf("after remove: %v", got)
			}
		})
	}
}

func TestManagedNoteAndRateLimit(t *testing.T) {
	cf := cftest.New("tok", "example.com")
	limited := false
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if limited && r.Method != "GET" {
			w.WriteHeader(429)
			w.Write([]byte("rate limited"))
			return
		}
		cf.ServeHTTP(w, r)
	}))
	defer ts.Close()
	old := CloudflareEndpoint
	CloudflareEndpoint = ts.URL + "/client/v4"
	defer func() { CloudflareEndpoint = old }()
	ctx := context.Background()
	p, _ := New("cloudflare", Credentials{Token: "tok", Note: AppNote})
	z, _ := p.Zone(ctx, "a.example.com")
	if _, err := Reconcile(ctx, p, z, "a.example.com", nil, []string{"203.0.113.1"}, 60); err != nil {
		t.Fatal(err)
	}
	if got := cf.Comments("a.example.com"); !reflect.DeepEqual(got, []string{AppNote}) {
		t.Fatalf("comments: %v", got)
	}
	edge, _ := New("cloudflare", Credentials{Token: "tok"})
	edge.Create(ctx, z, "edge.example.com", "203.0.113.1", 60)
	if got := cf.Comments("edge.example.com"); !reflect.DeepEqual(got, []string{Comment}) {
		t.Fatalf("edge comments: %v", got)
	}
	limited = true
	res, err := Reconcile(ctx, p, z, "b.example.com", nil, []string{"203.0.113.1", "203.0.113.2"}, 60)
	if !RateLimited(err) || len(res.Added) != 0 || cf.Calls != 2 {
		t.Fatalf("rate limited: %+v %v calls %d", res, err, cf.Calls)
	}
}

// A Route 53 alias (or a set with a routing policy) has no values of its
// own: it must not look like an empty name that flotila may write over.
func TestRoute53AliasIsForeign(t *testing.T) {
	writes := 0
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" {
			writes++
			w.WriteHeader(500)
			return
		}
		w.Header().Set("Content-Type", "text/xml")
		w.Write([]byte(`<?xml version="1.0"?><ListResourceRecordSetsResponse xmlns="https://route53.amazonaws.com/doc/2013-04-01/"><ResourceRecordSets>` +
			`<ResourceRecordSet><Name>shop.example.com.</Name><Type>A</Type><AliasTarget><HostedZoneId>Z2FDTNDATAQYW2</HostedZoneId><DNSName>d111.cloudfront.net.</DNSName><EvaluateTargetHealth>false</EvaluateTargetHealth></AliasTarget></ResourceRecordSet>` +
			`</ResourceRecordSets><IsTruncated>false</IsTruncated><MaxItems>1</MaxItems></ListResourceRecordSetsResponse>`))
	}))
	defer ts.Close()
	old := Route53Endpoint
	Route53Endpoint = ts.URL
	defer func() { Route53Endpoint = old }()
	ctx := context.Background()
	p, _ := New("route53", Credentials{KeyID: "AK", Token: "s", Note: AppNote})
	z := Zone{ID: "Z1", Name: "example.com"}
	res, err := Reconcile(ctx, p, z, "shop.example.com", nil, []string{"203.0.113.1"}, 60)
	var fe *ForeignError
	if !errors.As(err, &fe) || len(res.Added) != 0 || writes != 0 {
		t.Fatalf("alias: %+v %v writes %d", res, err, writes)
	}
	if err := p.Create(ctx, z, "shop.example.com", "203.0.113.1", 60); err == nil || writes != 0 {
		t.Fatalf("create over an alias: %v writes %d", err, writes)
	}
	if err := p.Delete(ctx, z, "shop.example.com", Record{ID: "203.0.113.1", Content: "203.0.113.1"}); err == nil || writes != 0 {
		t.Fatalf("delete in an alias: %v writes %d", err, writes)
	}
}

// A failed listing never deletes: RemoveOwned and Reconcile stop before
// any change.
func TestManagedReadErrorChangesNothing(t *testing.T) {
	cf := cftest.New("tok", "example.com")
	failGet := false
	changes := 0
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" {
			changes++
		} else if failGet && strings.Contains(r.URL.Path, "/dns_records") {
			w.WriteHeader(502)
			w.Write([]byte(`{"success":false,"errors":[{"code":1,"message":"bad gateway"}]}`))
			return
		}
		cf.ServeHTTP(w, r)
	}))
	defer ts.Close()
	old := CloudflareEndpoint
	CloudflareEndpoint = ts.URL + "/client/v4"
	defer func() { CloudflareEndpoint = old }()
	ctx := context.Background()
	p, _ := New("cloudflare", Credentials{Token: "tok", Note: AppNote})
	z, _ := p.Zone(ctx, "a.example.com")
	res, err := Reconcile(ctx, p, z, "a.example.com", nil, []string{"203.0.113.1"}, 60)
	if err != nil || len(res.Owned) != 1 {
		t.Fatal(res, err)
	}
	changes, failGet = 0, true
	left, err := RemoveOwned(ctx, p, z, "a.example.com", res.Owned)
	if err == nil || changes != 0 || !reflect.DeepEqual(left, res.Owned) {
		t.Fatalf("remove on a read error: %v %v changes %d", left, err, changes)
	}
	r2, err := Reconcile(ctx, p, z, "a.example.com", res.Owned, []string{"203.0.113.2"}, 60)
	if err == nil || changes != 0 || !reflect.DeepEqual(r2.Owned, res.Owned) {
		t.Fatalf("reconcile on a read error: %+v %v changes %d", r2, err, changes)
	}
	if got := cf.A("a.example.com"); !reflect.DeepEqual(got, []string{"203.0.113.1"}) {
		t.Fatalf("records: %v", got)
	}
}
