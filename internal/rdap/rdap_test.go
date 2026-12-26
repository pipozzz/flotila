package rdap_test

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/pipozzz/flotila/internal/rdap"
	"github.com/pipozzz/flotila/internal/rdap/rdaptest"
)

func TestRegistrable(t *testing.T) {
	for in, want := range map[string]string{
		"www.example.com":      "example.com",
		"example.com.":         "example.com",
		"*.apps.Example.COM":   "example.com",
		"a.b.example.co.uk":    "example.co.uk",
		"example.co.uk":        "example.co.uk",
		"co.uk":                "",
		"com":                  "",
		"localhost":            "",
		"app.internal":         "",
		"foo.local":            "",
		"10.0.0.1":             "",
		"bad_name.example.com": "",
		"x.y.example.com.au":   "example.com.au",
	} {
		if got := rdap.Registrable(in); got != want {
			t.Errorf("Registrable(%q) = %q, want %q", in, got, want)
		}
	}
	if got := rdap.Longer("a.b.example.xy", "example.xy"); got != "b.example.xy" {
		t.Errorf("Longer = %q", got)
	}
	if got := rdap.Longer("example.xy", "example.xy"); got != "" {
		t.Errorf("Longer of itself = %q", got)
	}
}

func TestEPPStatus(t *testing.T) {
	for in, want := range map[string]string{"client hold": "clientHold", "redemption period": "redemptionPeriod",
		"active": "active", "serverHold": "serverHold", "Client Transfer Prohibited": "clientTransferProhibited", " ": ""} {
		if got := rdap.EPPStatus(in); got != want {
			t.Errorf("EPPStatus(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestParseBootstrap(t *testing.T) {
	m, err := rdap.ParseBootstrap([]byte(`{"services":[[["com","NET"],["http://plain/","https://rdap.example/com/v1"]],[["io"],["http://only-http/"]]]}`), false)
	if err != nil {
		t.Fatal(err)
	}
	if m["com"] != "https://rdap.example/com/v1/" || m["net"] != m["com"] {
		t.Fatalf("got %v", m)
	}
	if _, ok := m["io"]; ok {
		t.Fatal("an http-only server must be left out")
	}
	if _, err := rdap.ParseBootstrap([]byte(`{"services":[]}`), false); err == nil {
		t.Fatal("an empty file must fail")
	}
}

func TestLookup(t *testing.T) {
	f := rdaptest.New("com", "uk")
	defer f.Close()
	exp := time.Date(2027, 3, 4, 5, 6, 7, 0, time.UTC)
	f.Set("example.com", rdaptest.Domain{Registrar: "Example Registrar, Inc.", Expires: exp,
		Status: []string{"client transfer prohibited", "client hold"}, Nameservers: []string{"ns2.dns.example", "ns1.dns.example"}})
	c := &rdap.Client{HTTP: f.Client(), Bootstrap: f.BootstrapURL(), AllowHTTP: true}
	d, err := c.Lookup(context.Background(), "Example.com")
	if err != nil {
		t.Fatal(err)
	}
	if d.Name != "example.com" || d.Registrar != "Example Registrar, Inc." || !d.Expires.Equal(exp) ||
		!slices.Equal(d.Status, []string{"clientTransferProhibited", "clientHold"}) ||
		!slices.Equal(d.Nameservers, []string{"ns1.dns.example", "ns2.dns.example"}) || d.Registered.Year() != 2015 {
		t.Fatalf("got %+v", d)
	}
	if _, err := c.Lookup(context.Background(), "missing.com"); !errors.Is(err, rdap.ErrNotFound) {
		t.Fatalf("missing: %v", err)
	}
	if _, err := c.Lookup(context.Background(), "example.xyz"); !errors.Is(err, rdap.ErrNoRDAP) {
		t.Fatalf("no RDAP: %v", err)
	}
	if _, err := c.Lookup(context.Background(), "bad name"); err == nil {
		t.Fatal("a bad name must fail")
	}
	// Without AllowHTTP the fake's http server is not used.
	c2 := &rdap.Client{HTTP: f.Client(), Bootstrap: f.BootstrapURL()}
	if _, err := c2.Lookup(context.Background(), "example.com"); err == nil {
		t.Fatal("an http server must be refused")
	}
}

func TestParse(t *testing.T) {
	if _, err := rdap.Parse([]byte(`{"objectClassName":"entity"}`)); err == nil {
		t.Fatal("an entity is not a domain")
	}
	d, err := rdap.Parse([]byte(`{"objectClassName":"domain","ldhName":"X.ORG","events":[{"eventAction":"expiration","eventDate":"bad"}]}`))
	if err != nil || d.Name != "x.org" || !d.Expires.IsZero() {
		t.Fatalf("got %+v %v", d, err)
	}
}
