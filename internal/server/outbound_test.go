package server

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/gitforge"
	"github.com/pipozzz/flotila/internal/netguard"
	"github.com/pipozzz/flotila/internal/secretstore"
	"github.com/pipozzz/flotila/internal/store"
)

// withOutbound sets the classes an admin allowed on private networks for
// one test.
func withOutbound(t *testing.T, classes ...string) {
	outbound.mu.Lock()
	old := outbound.read
	outbound.read, outbound.known = func() ([]string, error) { return classes, nil }, false
	outbound.mu.Unlock()
	t.Cleanup(func() {
		outbound.mu.Lock()
		outbound.read, outbound.known = old, false
		outbound.mu.Unlock()
	})
}

// fakeDNS resolves names the way an attacker's DNS would at connect time.
func fakeDNS(t *testing.T) {
	t.Cleanup(netguard.SetLookupForTests(func(ctx context.Context, host string) ([]netip.Addr, error) {
		switch host {
		case "meta.example":
			return []netip.Addr{netip.MustParseAddr("169.254.169.254")}, nil
		case "private.example":
			return []netip.Addr{netip.MustParseAddr("10.0.0.9")}, nil
		case "local.example":
			return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
		case "nomad.example":
			return []netip.Addr{netip.MustParseAddr("10.0.0.2")}, nil
		}
		return nil, errors.New("no such host")
	}))
}

// redirector answers every request with a redirect to the target.
func redirector(t *testing.T, target string) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target, http.StatusFound)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func refusedErr(err error) bool {
	return err != nil && strings.Contains(err.Error(), "refused address")
}

func TestOutboundWebhooks(t *testing.T) {
	fakeDNS(t)
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits.Add(1) }))
	defer srv.Close()
	ev := store.Event{Seq: 1, Type: "audit"}
	send := func(u string) store.WebhookDelivery {
		return sendWebhook(context.Background(), &store.Webhook{ID: "p--h", URL: u, Secret: "s"}, ev)
	}
	// Saving: metadata, loopback names and private literals refused.
	strictNet(t)
	for _, u := range []string{"http://169.254.169.254/latest/meta-data/", "http://[fd00:ec2::254]/", "http://localhost/x",
		"http://10.0.0.5/hook", "http://192.168.1.1:8080/", "http://10.0.0.5:4646/v1/jobs"} {
		if err := validWebhookURL(u); err == nil {
			t.Errorf("%s accepted", u)
		}
	}
	if err := validWebhookURL("https://hooks.example.com/in"); err != nil {
		t.Fatal(err)
	}
	// Sending: the address dialled is checked (DNS rebinding).
	for _, u := range []string{"http://meta.example/", "http://private.example/", "http://local.example/"} {
		if d := send(u); !refusedErr(errors.New(d.Error)) {
			t.Errorf("%s: %+v", u, d)
		}
	}
	if d := send(srv.URL); !refusedErr(errors.New(d.Error)) || hits.Load() != 0 {
		t.Fatalf("loopback: %+v", d)
	}
	// The admin's opt-in lets private networks through, never metadata.
	withOutbound(t, outWebhooks)
	if err := validWebhookURL("http://10.0.0.5/hook"); err != nil {
		t.Fatal(err)
	}
	if err := validWebhookURL("http://169.254.169.254/"); err == nil {
		t.Fatal("metadata with the opt-in")
	}
	if d := send("http://meta.example/"); !refusedErr(errors.New(d.Error)) {
		t.Fatalf("metadata with the opt-in: %+v", d)
	}
}

func TestOutboundWebhookRedirectNotFollowed(t *testing.T) {
	r := redirector(t, "http://169.254.169.254/latest/meta-data/")
	d := sendWebhook(context.Background(), &store.Webhook{ID: "p--h", URL: r.URL, Secret: "s"}, store.Event{Seq: 1})
	if d.Status != http.StatusFound {
		t.Fatalf("redirect followed: %+v", d)
	}
}

func TestOutboundNotify(t *testing.T) {
	fakeDNS(t)
	ev := event{Event: "test", Detail: "x", Time: time.Now()}
	// Channels (an admin's): metadata and loopback refused at once (no
	// retries), also through DNS and redirects.
	start := time.Now()
	urls := []string{redirector(t, "http://169.254.169.254/").URL, "http://meta.example/hook", "http://local.example/hook"}
	for i, u := range urls {
		if i == 1 {
			strictNet(t) // the redirector above is on 127.0.0.1
		}
		if err := deliver(&store.Channel{Name: "c", Kind: "webhook", URL: u}, ev); !refusedErr(err) {
			t.Errorf("%s: %v", u, err)
		}
	}
	if time.Since(start) > 2*time.Second {
		t.Errorf("refusals retried: %s", time.Since(start))
	}
	// A user's contact: private networks refused too (no opt-in).
	if err := deliver(&store.Channel{Name: "u-contact-1", Kind: "webhook", URL: "http://private.example/x", Contact: true}, ev); !refusedErr(err) {
		t.Fatalf("contact to a private network: %v", err)
	}
	if err := optIn(outContacts).CheckAddr(netip.MustParseAddrPort("10.0.0.9:80")); err == nil {
		t.Fatal("contacts reach private networks without the opt-in")
	}
	if err := netguard.Private.CheckAddr(netip.MustParseAddrPort("10.0.0.9:80")); err != nil {
		t.Fatalf("channels reach private networks: %v", err)
	}
	// Saving a channel names its target.
	for _, c := range []store.Channel{{Kind: "webhook", URL: "http://169.254.169.254/"}, {Kind: "gotify", URL: "http://localhost:80"},
		{Kind: "email", Host: "127.0.0.1", Port: 25}, {Kind: "email", Host: "10.0.0.2", Port: 8500}} {
		strictNet(t)
		if err := checkChannelTarget(&c); err == nil {
			t.Errorf("%+v accepted", c)
		}
	}
	// SMTP: the dial is guarded; a refusal is not retried.
	temp, err := sendMailOnce(&store.Channel{Host: "meta.example", Port: 25}, []byte("x"))
	if !refusedErr(err) || temp {
		t.Fatalf("smtp: %v temp=%v", err, temp)
	}
}

func TestOutboundContactsSave(t *testing.T) {
	withOutbound(t)
	if err := optIn(outContacts).CheckURL("http://10.0.0.1/x"); err == nil {
		t.Fatal("private contact URL accepted")
	}
	withOutbound(t, outContacts)
	if err := optIn(outContacts).CheckURL("http://10.0.0.1/x"); err != nil {
		t.Fatal(err)
	}
}

func TestOutboundChecks(t *testing.T) {
	fakeDNS(t)
	withOutbound(t)
	for _, c := range []store.Check{
		{Type: "http", Target: "http://169.254.169.254/latest/meta-data/"},
		{Type: "http", Target: "http://10.0.0.5/health"},
		{Type: "http", Target: "http://[::ffff:169.254.169.254]/"},
		{Type: "tcp", Target: "10.0.0.5:5432"},
		{Type: "tcp", Target: "169.254.169.254:80"},
		{Type: "tcp", Target: "localhost:22"},
		{Type: "http-steps", Steps: []store.CheckStep{{URL: "https://ok.example/"}, {URL: "http://169.254.169.254/{{x}}"}}},
		{Type: "dns", Target: "example.com", DNS: &store.DNSCheck{Resolver: "169.254.169.254:53"}},
	} {
		strictNet(t)
		if err := checkTargetAllowed(&c); err == nil {
			t.Errorf("%s %s accepted", c.Type, c.Target)
		}
	}
	// Run time: DNS rebinding, loopback, a redirect to metadata.
	run := func(target string) store.CheckResult {
		res, _ := runCheck(context.Background(), &store.Check{Type: "http", Target: target, Timeout: 5, Expect: "2xx"}, nil)
		return res
	}
	if res := run("http://meta.example/"); res.OK || !strings.Contains(res.Error, "refused address") {
		t.Errorf("rebinding: %+v", res)
	}
	if res := run(redirector(t, "http://169.254.169.254/").URL); res.OK || !strings.Contains(res.Error, "refused address") {
		t.Errorf("redirect: %+v", res)
	}
	tcp, _ := runCheck(context.Background(), &store.Check{Type: "tcp", Target: "private.example:5432", Timeout: 2}, nil)
	if tcp.OK || !strings.Contains(tcp.Error, "refused address") {
		t.Errorf("tcp to a private network: %+v", tcp)
	}
	ok := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer ok.Close()
	strictNet(t)
	if res := run(ok.URL); res.OK || !strings.Contains(res.Error, "refused address") {
		t.Errorf("loopback: %+v", res)
	}
	// With the opt-in: private targets save, metadata still refused.
	withOutbound(t, outChecks)
	if err := checkTargetAllowed(&store.Check{Type: "tcp", Target: "10.0.0.5:5432"}); err != nil {
		t.Fatal(err)
	}
	if err := checkTargetAllowed(&store.Check{Type: "tcp", Target: "10.0.0.5:4646"}); err == nil {
		t.Fatal("a Nomad port with the opt-in")
	}
	if res := run("http://meta.example/"); res.OK || !strings.Contains(res.Error, "refused address") {
		t.Errorf("metadata with the opt-in: %+v", res)
	}
}

func TestOutboundLogDrainsAndGitOps(t *testing.T) {
	fakeDNS(t)
	withOutbound(t)
	for _, d := range []app.LogDrain{{Kind: app.DrainHTTP, URL: "http://10.0.0.5/in"}, {Kind: app.DrainLoki, URL: "http://169.254.169.254"},
		{Kind: app.DrainSyslog, URL: "tcp://10.0.0.5:514"}} {
		if err := checkDrainTarget(&d); err == nil {
			t.Errorf("%+v accepted", d)
		}
	}
	for _, c := range []*http.Client{drainHTTP, gitopsHTTP} {
		if _, err := c.Get("http://private.example/x"); !refusedErr(err) {
			t.Errorf("rebinding: %v", err)
		}
	}
	withOutbound(t, outLogDrains)
	if err := checkDrainTarget(&app.LogDrain{Kind: app.DrainHTTP, URL: "http://10.0.0.5/in"}); err != nil {
		t.Fatal(err)
	}
}

// The admins' integrations reach private networks, never metadata,
// loopback or the cluster's ports, also after a redirect.
func TestOutboundPrivateCallers(t *testing.T) {
	fakeDNS(t)
	meta := redirector(t, "http://169.254.169.254/latest/meta-data/")
	clients := map[string]*http.Client{"sso": ssoHTTP, "templates": templateHTTP, "notify": notifyHTTP,
		"secret stores": secretstore.Client, "git forges": gitforge.Client, "audit sinks": auditHTTPClient()}
	for name, c := range clients {
		if name == "audit sinks" {
			continue // never follows redirects
		}
		if _, err := c.Get(meta.URL); !refusedErr(err) {
			t.Errorf("%s redirect: %v", name, err)
		}
	}
	strictNet(t)
	for name, c := range clients {
		for _, u := range []string{"http://meta.example/", "http://local.example/", "http://nomad.example:4646/v1/jobs"} {
			if _, err := c.Get(u); !refusedErr(err) {
				t.Errorf("%s %s: %v", name, u, err)
			}
		}
	}
}

func TestOutboundHardening(t *testing.T) {
	var down atomic.Bool
	nc, _, done := fakeFeatureNomad(t, nil, &down)
	defer done()
	s := &Server{nomad: nc, store: store.New(nc)}
	withOutbound(t)
	outbound.mu.Lock()
	outbound.read = s.readOutbound
	outbound.mu.Unlock()
	if code, m := hardeningCall(t, s, "PUT", "10.0.0.5", `{"outbound_private":["checks","nope"]}`); code != 422 {
		t.Fatalf("unknown kind: %d %v", code, m)
	}
	code, m := hardeningCall(t, s, "PUT", "10.0.0.5", `{"outbound_private":["webhooks","checks","checks"]}`)
	if code != 200 || len(m["outbound_private"].([]any)) != 2 || len(m["outbound_classes"].([]any)) != len(outboundClasses) {
		t.Fatalf("put: %d %v", code, m)
	}
	if !outbound.allows(outChecks) || outbound.allows(outContacts) {
		t.Fatal("the cache did not see the change")
	}
	if code, m = hardeningCall(t, s, "PUT", "10.0.0.5", `{"outbound_private":[]}`); code != 200 || len(m["outbound_private"].([]any)) != 0 {
		t.Fatalf("off: %d %v", code, m)
	}
	if outbound.allows(outChecks) {
		t.Fatal("still allowed")
	}
}

func TestCheckHostPort(t *testing.T) {
	strictNet(t)
	for _, hp := range []string{"127.0.0.1:53", "[::1]:53", "localhost:53", "169.254.169.254:80", "10.0.0.1:8500"} {
		if err := checkHostPort(netguard.Private, hp); err == nil {
			t.Errorf("%s accepted", hp)
		}
	}
	if err := checkHostPort(netguard.Private, "dns.example:53"); err != nil {
		t.Fatal(err)
	}
}

func TestMigrateOutbound(t *testing.T) {
	fakeDNS(t)
	var down atomic.Bool
	nc, _, done := fakeFeatureNomad(t, nil, &down)
	defer done()
	s := &Server{nomad: nc, store: store.New(nc)}

	// A fresh cluster: the record is written with no kinds.
	if err := s.migrateOutbound(); err != nil {
		t.Fatal(err)
	}
	if v, _ := s.store.GetVar("default", outboundPath); v == nil || v["private"] != "" {
		t.Fatalf("fresh: %v", v)
	}
	s.store.PutVar("default", outboundPath, nil)

	// An upgrade: a private webhook, a public check, a contact on a name
	// that resolves to metadata (refused always: allows nothing), a GitOps
	// URL that does not resolve.
	if err := s.store.PutWebhook(&store.Webhook{ID: "shop--ci", Project: "shop", Name: "ci", URL: "http://10.0.0.5/hook"}); err != nil {
		t.Fatal(err)
	}
	if err := s.store.PutCheck(&store.Check{ID: "shop--web", Project: "shop", Name: "web", Type: "http", Target: "https://192.0.2.10/"}); err != nil {
		t.Fatal(err)
	}
	if err := s.store.PutContacts("ana", []store.Contact{{Kind: "webhook", URL: "http://meta.example/x"}}); err != nil {
		t.Fatal(err)
	}
	if err := s.migrateOutbound(); err != nil {
		t.Fatal(err)
	}
	got, err := s.readOutbound()
	if err != nil || len(got) != 1 || got[0] != outWebhooks {
		t.Fatalf("after the upgrade: %v %v", got, err)
	}
	// A rerun changes nothing, also with a private check added since.
	if err := s.store.PutCheck(&store.Check{ID: "shop--db", Project: "shop", Name: "db", Type: "tcp", Target: "private.example:5432"}); err != nil {
		t.Fatal(err)
	}
	if err := s.migrateOutbound(); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.readOutbound(); len(got) != 1 || got[0] != outWebhooks {
		t.Fatalf("rerun: %v", got)
	}
	if migrations[2].to != 3 || migrations[2].name != "allow private networks for outbound kinds that already had private targets" {
		t.Fatalf("migration not appended: %d", SchemaVersion)
	}
}

func TestTargetNeedsPrivate(t *testing.T) {
	fakeDNS(t)
	for target, want := range map[string]bool{"http://10.0.0.5/": true, "tcp://private.example:5432": true, "dns://192.168.1.1:53": true,
		"http://meta.example/": false, "http://169.254.169.254/": false, "https://192.0.2.10/": false, "http://nope.example/": false,
		"tcp://127.0.0.1:22": false, "": false} {
		if got := targetNeedsPrivate(target); got != want {
			t.Errorf("%q: %v, want %v", target, got, want)
		}
	}
}
