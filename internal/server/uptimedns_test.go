package server

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/pipozzz/flotila/internal/store"
)

func TestValidDNSCheck(t *testing.T) {
	c := &store.Check{Type: "dns", Target: " example.com "}
	if err := validCheck(c); err != nil {
		t.Fatal(err)
	}
	if c.Target != "example.com" || c.DNS == nil || c.DNS.Record != "A" || c.DNS.Match != "any" || c.Interval != 60 || c.Timeout != 10 || c.Expect != "" {
		t.Fatalf("defaults: %+v %+v", c, c.DNS)
	}
	c = &store.Check{Type: "dns", Target: "_dmarc.example.com.", DNS: &store.DNSCheck{Record: "txt", Resolver: "1.1.1.1", Values: []string{" v=DMARC1; p=none ", ""}, Match: "all"}}
	if err := validCheck(c); err != nil {
		t.Fatal(err)
	}
	if c.DNS.Record != "TXT" || c.DNS.Resolver != "1.1.1.1:53" || len(c.DNS.Values) != 1 || c.DNS.Values[0] != "v=DMARC1; p=none" {
		t.Fatalf("normalised: %+v", c.DNS)
	}
	for in, want := range map[string]string{"2606:4700::1111": "[2606:4700::1111]:53", "[::1]:5353": "[::1]:5353", "ns.example.com:53": "ns.example.com:53", "127.0.0.1:18600": "127.0.0.1:18600"} {
		if got, err := normResolver(in); err != nil || got != want {
			t.Errorf("normResolver(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, bad := range []store.Check{
		{Type: "dns", Target: "https://example.com"},
		{Type: "dns", Target: "exa mple.com"},
		{Type: "dns", Target: "example.com", DNS: &store.DNSCheck{Record: "SRV"}},
		{Type: "dns", Target: "example.com", DNS: &store.DNSCheck{Resolver: "1.1.1.1:0"}},
		{Type: "dns", Target: "example.com", DNS: &store.DNSCheck{Resolver: "a b:53"}},
		{Type: "dns", Target: "example.com", DNS: &store.DNSCheck{Match: "some"}},
		{Type: "dns", Target: "example.com", DNS: &store.DNSCheck{Values: []string{"::1"}}},
		{Type: "dns", Target: "example.com", DNS: &store.DNSCheck{Record: "AAAA", Values: []string{"1.2.3.4"}}},
		{Type: "dns", Target: "example.com", DNS: &store.DNSCheck{Record: "MX", Values: []string{"not a name"}}},
		{Type: "dns", Target: "example.com", Keyword: "x"},
		{Type: "dns", Target: "example.com", Locations: []string{"edge"}},
		{Type: "dns", Target: "example.com", Locations: []string{"control-plane", "edge:n1"}},
		{Type: "tcp", Target: "db:5432", DNS: &store.DNSCheck{}},
		{Type: "heartbeat", DNS: &store.DNSCheck{}},
	} {
		if err := validCheck(&bad); err == nil {
			t.Errorf("%+v %+v: accepted", bad, bad.DNS)
		}
	}
}

func TestJudgeDNS(t *testing.T) {
	for _, tc := range []struct {
		d      store.DNSCheck
		answer []string
		ok     bool
		why    string
	}{
		{store.DNSCheck{Record: "A"}, []string{"1.2.3.4"}, true, ""},
		{store.DNSCheck{Record: "A"}, nil, false, "no A records"},
		{store.DNSCheck{Record: "A", Values: []string{"9.9.9.9", "1.2.3.4"}}, []string{"1.2.3.4"}, true, ""},
		{store.DNSCheck{Record: "A", Values: []string{"9.9.9.9", "1.2.3.4"}, Match: "all"}, []string{"1.2.3.4"}, false, "answer 1.2.3.4; missing 9.9.9.9"},
		{store.DNSCheck{Record: "A", Values: []string{"9.9.9.9"}}, []string{"1.2.3.4", "5.6.7.8"}, false, "answer 1.2.3.4, 5.6.7.8; expected any of 9.9.9.9"},
		{store.DNSCheck{Record: "AAAA", Values: []string{"2001:DB8:0::1"}}, []string{"2001:db8::1"}, true, ""},
		{store.DNSCheck{Record: "CNAME", Values: []string{"Edge.Example.net"}}, []string{"edge.example.net."}, true, ""},
		{store.DNSCheck{Record: "MX", Values: []string{"mx1.example.com.", "mx2.example.com"}, Match: "all"}, []string{"mx2.example.com.", "mx1.example.com."}, true, ""},
		{store.DNSCheck{Record: "TXT", Values: []string{"v=spf1 -all"}}, []string{"V=SPF1 -all"}, false, "answer V=SPF1 -all; expected any of v=spf1 -all"},
	} {
		ok, why := judgeDNS(&tc.d, tc.answer)
		if ok != tc.ok || why != tc.why {
			t.Errorf("%+v %v: %v %q, want %v %q", tc.d, tc.answer, ok, why, tc.ok, tc.why)
		}
	}
}

func TestRunDNS(t *testing.T) {
	old := dnsLookup
	defer func() { dnsLookup = old }()
	var asked []string
	dnsLookup = func(ctx context.Context, resolver, record, name string) ([]string, error) {
		if _, ok := ctx.Deadline(); !ok {
			t.Error("no deadline")
		}
		asked = append(asked, resolver+" "+record+" "+name)
		if name == "gone.example.com" {
			return nil, errors.New("lookup gone.example.com: no such host")
		}
		return []string{"10.0.0.1"}, nil
	}
	c := &store.Check{Type: "dns", Target: "app.example.com", DNS: &store.DNSCheck{Resolver: "192.0.2.53", Values: []string{"10.0.0.1"}}}
	if err := validCheck(c); err != nil {
		t.Fatal(err)
	}
	if res := probe(context.Background(), c); !res.OK || res.Error != "" || res.Code != 0 {
		t.Fatalf("up: %+v", res)
	}
	c.DNS.Values = []string{"10.0.0.2"}
	if res := probe(context.Background(), c); res.OK || res.Error != "answer 10.0.0.1; expected any of 10.0.0.2" {
		t.Fatalf("mismatch: %+v", res)
	}
	c.Target = "gone.example.com"
	if res := probe(context.Background(), c); res.OK || !strings.Contains(res.Error, "no such host") {
		t.Fatalf("lookup error: %+v", res)
	}
	if asked[0] != "192.0.2.53:53 A app.example.com" {
		t.Fatalf("asked %v", asked)
	}
	// The edge never gets it.
	c.Locations = []string{"edge"}
	if checkOnEdge(c, "n1") || strings.Contains(probeList([]*store.Check{c}, "n1", nil), c.ID+" ") {
		t.Fatal("dns check on the edge")
	}
}

func TestJSONPath(t *testing.T) {
	doc := map[string]any{"data": map[string]any{"status": "ok", "n": 3.0}, "items": []any{map[string]any{"ok": true}, nil}, "a.b": 1.0}
	for path, want := range map[string]any{"data.status": "ok", "data.n": 3.0, "items.0.ok": true, "items.1": nil} {
		if got, ok := jsonPath(doc, path); !ok || got != want {
			t.Errorf("%s: %v %v", path, got, ok)
		}
	}
	for _, path := range []string{"data.missing", "items.2", "items.-1", "items.01", "items.x", "data.status.x", "a.b"} {
		if got, ok := jsonPath(doc, path); ok {
			t.Errorf("%s: found %v", path, got)
		}
	}
}

func TestValidJSONAssertions(t *testing.T) {
	as := []store.JSONAssertion{{Path: " data.status ", Value: "ok"}, {Path: "items.0", Op: "exists"}}
	if err := validJSONAssertions(as); err != nil || as[0].Op != "equals" || as[0].Path != "data.status" {
		t.Fatalf("%+v %v", as, err)
	}
	for _, bad := range [][]store.JSONAssertion{
		{{Path: "", Value: "x"}},
		{{Path: "a..b", Value: "x"}},
		{{Path: "a b", Value: "x"}},
		{{Path: "a", Op: "equals"}},
		{{Path: "a", Op: "exists", Value: true}},
		{{Path: "a", Op: "matches", Value: "x"}},
		{{Path: "a", Value: strings.Repeat("x", 600)}},
		make([]store.JSONAssertion, 6),
	} {
		if err := validJSONAssertions(bad); err == nil {
			t.Errorf("%+v: accepted", bad)
		}
	}
	if err := validCheck(&store.Check{Type: "tcp", Target: "db:5432", JSON: []store.JSONAssertion{{Path: "a", Op: "exists"}}}); err == nil {
		t.Error("json on a tcp check accepted")
	}
	if err := validCheck(&store.Check{Target: "https://x.example", Locations: []string{"edge"}, JSON: []store.JSONAssertion{{Path: "a", Op: "exists"}}}); err == nil {
		t.Error("json on the edge accepted")
	}
}

func TestJudgeJSON(t *testing.T) {
	body := []byte(`{"data":{"status":"ok","code":200,"error":null},"items":[{"ok":true}]}`)
	for _, tc := range []struct {
		a   store.JSONAssertion
		why string
	}{
		{store.JSONAssertion{Path: "data.status", Op: "equals", Value: "ok"}, ""},
		{store.JSONAssertion{Path: "data.code", Op: "equals", Value: 200.0}, ""},
		{store.JSONAssertion{Path: "data.code", Op: "equals", Value: "200"}, ""},
		{store.JSONAssertion{Path: "items.0.ok", Op: "equals", Value: "true"}, ""},
		{store.JSONAssertion{Path: "items.0.ok", Op: "equals", Value: true}, ""},
		{store.JSONAssertion{Path: "data.error", Op: "exists"}, ""},
		{store.JSONAssertion{Path: "data.missing", Op: "not_equals", Value: "x"}, ""},
		{store.JSONAssertion{Path: "data.status", Op: "not_equals", Value: "down"}, ""},
		{store.JSONAssertion{Path: "data.status", Op: "equals", Value: "down"}, `json data.status: "ok", expected "down"`},
		{store.JSONAssertion{Path: "data.status", Op: "not_equals", Value: "ok"}, `json data.status: "ok", expected not "ok"`},
		{store.JSONAssertion{Path: "items.1", Op: "exists"}, "json items.1: missing"},
		{store.JSONAssertion{Path: "data.x", Op: "equals", Value: 1.0}, "json data.x: missing, expected 1"},
	} {
		if why := judgeJSON([]store.JSONAssertion{tc.a}, body); why != tc.why {
			t.Errorf("%+v: %q, want %q", tc.a, why, tc.why)
		}
	}
	if why := judgeJSON([]store.JSONAssertion{{Path: "a", Op: "exists"}}, []byte("<html>")); why != "response is not JSON" {
		t.Errorf("html: %q", why)
	}
	if why := judgeJSON(nil, []byte("<html>")); why != "" {
		t.Errorf("no assertions: %q", why)
	}
}

func TestProbeJSON(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"status":"degraded","checks":[{"db":"ok"}]}`))
	}))
	defer srv.Close()
	c := &store.Check{Target: srv.URL, JSON: []store.JSONAssertion{{Path: "checks.0.db", Value: "ok"}}}
	if err := validCheck(c); err != nil {
		t.Fatal(err)
	}
	if res := probe(context.Background(), c); !res.OK || res.Code != 200 {
		t.Fatalf("up: %+v", res)
	}
	c.JSON = append(c.JSON, store.JSONAssertion{Path: "status", Op: "equals", Value: "ok"})
	if res := probe(context.Background(), c); res.OK || res.Code != 200 || res.Error != `json status: "degraded", expected "ok"` {
		t.Fatalf("down: %+v", res)
	}
}

// lookupDNS through the system's resolver: localhost comes from the hosts
// file, no network needed.
func TestLookupDNSLocalhost(t *testing.T) {
	got, err := lookupDNS(context.Background(), "", "A", "localhost")
	if err != nil || !slices.Contains(got, "127.0.0.1") {
		t.Fatalf("%v %v", got, err)
	}
}
