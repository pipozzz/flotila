package server

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/store"
)

func TestAppsDomainName(t *testing.T) {
	ad := "apps.example.com"
	s := &Server{}
	a := &app.App{ID: "shop--production--web", Project: "shop", Environment: "production", Name: "web"}
	if got := s.appsDomainName(a, nil, "web", ad, nil); got != "web-production-shop.apps.example.com" {
		t.Fatalf("got %s", got)
	}
	// Taken by another app (typed by hand): the label with a hash of the app.
	other := &app.App{ID: "blog--production--x", Project: "blog", Services: []app.Service{{Name: "web", Domains: []string{"web-production-shop.apps.example.com"}}}}
	got := s.appsDomainName(a, nil, "web", ad, []*app.App{other})
	if got == "web-production-shop.apps.example.com" || !strings.HasPrefix(got, "web-production-shop-") || !strings.HasSuffix(got, "."+ad) {
		t.Fatalf("taken: got %s", got)
	}
	// A name the service had is kept.
	old := &app.App{Services: []app.Service{{Name: "web", Domains: []string{"own.example.com", got}}}}
	if again := s.appsDomainName(a, old, "web", ad, []*app.App{other}); again != got {
		t.Fatalf("kept: %s", again)
	}
}

func TestCheckAppsDomainNames(t *testing.T) {
	ad := "apps.example.com"
	rest, err := checkAppsDomainNames(ad, []string{"a.apps.example.com", "shop.example.com"}, nil)
	if err != nil || len(rest) != 1 || rest[0] != "shop.example.com" {
		t.Fatalf("%v %v", rest, err)
	}
	if _, err := checkAppsDomainNames(ad, []string{"a.b.apps.example.com"}, nil); err == nil {
		t.Fatal("two labels accepted")
	}
	if _, err := checkAppsDomainNames(ad, []string{"*.apps.example.com"}, nil); err == nil {
		t.Fatal("wildcard accepted (a project's previews domain)")
	}
	if _, err := checkAppsDomainNames(ad, []string{"a.b.apps.example.com"}, []string{"a.b.apps.example.com"}); err != nil {
		t.Fatal("a name kept from before refused")
	}
	if rest, _ := checkAppsDomainNames("", []string{"a.b.apps.example.com"}, nil); len(rest) != 1 {
		t.Fatal("off: every name needs what it needed")
	}
}

func TestAppsDNSVerdict(t *testing.T) {
	ad := "apps.example.com"
	nf := &net.DNSError{Err: "no such host", Name: "x", IsNotFound: true}
	for _, c := range []struct {
		addrs []string
		err   error
		edge  []string
		want  string
	}{
		{nil, nf, []string{"203.0.113.1"}, "missing"},
		{nil, errors.New("timeout"), nil, "missing"},
		{[]string{"203.0.113.1"}, nil, nil, "unknown"},
		{[]string{"203.0.113.1"}, nil, []string{"203.0.113.1", "203.0.113.2"}, "ok"},
		{[]string{"198.51.100.7"}, nil, []string{"203.0.113.1"}, "elsewhere"},
	} {
		st, msg := appsDNSVerdict(ad, c.addrs, c.err, c.edge)
		if st != c.want || msg == "" {
			t.Errorf("%+v: %s %s", c, st, msg)
		}
	}
	if _, msg := appsDNSVerdict(ad, nil, errors.New("timeout"), nil); !strings.Contains(msg, "timeout") || !strings.Contains(msg, "*."+ad) {
		t.Errorf("missing: %s", msg)
	}
}

func TestAppsDomainRoutes(t *testing.T) {
	s, _ := setupNomad(t)
	withPath := func(h http.HandlerFunc, method, target, body string, kv ...string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, target, strings.NewReader(body))
		r = r.WithContext(context.WithValue(r.Context(), idKey{}, rootID))
		for i := 0; i+1 < len(kv); i += 2 {
			r.SetPathValue(kv[i], kv[i+1])
		}
		w := httptest.NewRecorder()
		h(w, r)
		return w
	}
	if w := callAs(s.putAppsDomain, rootID, "PUT", "/api/cluster/apps-domain", `{"domain":"localhost"}`); w.Code != 422 {
		t.Fatalf("invalid: %d %s", w.Code, w.Body)
	}
	if w := callAs(s.putAppsDomain, rootID, "PUT", "/api/cluster/apps-domain", `{"domain":"*.Apps.Example.com","edge_dns":true}`); w.Code != 422 {
		t.Fatalf("edge_dns without edge DNS: %d %s", w.Code, w.Body)
	}
	if w := callAs(s.putAppsDomain, rootID, "PUT", "/api/cluster/apps-domain", `{"domain":"*.Apps.Example.com"}`); w.Code != 200 || !strings.Contains(w.Body.String(), `"wildcard":"*.apps.example.com"`) {
		t.Fatalf("put: %d %s", w.Code, w.Body)
	}
	if w := callAs(s.getAppsDomain, rootID, "GET", "/api/cluster/apps-domain?check=false", ""); !strings.Contains(w.Body.String(), `"domain":"apps.example.com"`) || !strings.Contains(w.Body.String(), `"by":"root"`) {
		t.Fatalf("get: %s", w.Body)
	}
	w := withPath(s.suggestAppsDomain, "GET", "/api/projects/shop/apps-domain?environment=production&name=web", "", "project", "shop")
	if !strings.Contains(w.Body.String(), `"domain":"web-production-shop.apps.example.com"`) {
		t.Fatalf("suggest: %d %s", w.Code, w.Body)
	}
	if w := withPath(s.suggestAppsDomain, "GET", "/api/projects/shop/apps-domain?environment=Prod&name=web", "", "project", "shop"); w.Code != 422 {
		t.Fatalf("bad env: %d", w.Code)
	}
	// Claims under the apps domain are refused.
	if err := s.store.PutProject(&app.Project{Name: "shop", Environments: []string{"production"}}); err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{"x.apps.example.com", "*.apps.example.com", "apps.example.com"} {
		if w := withPath(s.addDomainClaim, "POST", "/api/projects/shop/domains", `{"domain":"`+d+`"}`, "project", "shop"); w.Code != 409 {
			t.Errorf("claim %s: %d %s", d, w.Code, w.Body)
		}
	}
	// "auto" resolves to the name; without an apps domain it is refused.
	a := &app.App{ID: "shop--production--web", Project: "shop", Environment: "production", Name: "web", Services: []app.Service{{Name: "web", Port: 80, Domains: []string{"auto", "shop.example.com"}}}}
	if err := s.resolveAutoDomains(a, nil); err != nil || a.Services[0].Domains[0] != "web-production-shop.apps.example.com" || len(a.Services[0].Domains) != 2 {
		t.Fatalf("auto: %v %v", a.Services[0].Domains, err)
	}
	// Previews without a domain need the apps domain, when turned on.
	pv := `{"environments":["production"],"previews":{"from":"production"}}`
	if w := withPath(s.putProject, "PUT", "/api/projects/shop", pv, "project", "shop"); w.Code != 200 {
		t.Fatalf("previews under the apps domain: %d %s", w.Code, w.Body)
	}
	if w := callAs(s.putAppsDomain, rootID, "PUT", "/api/cluster/apps-domain", `{"domain":""}`); w.Code != 200 {
		t.Fatalf("off: %d %s", w.Code, w.Body)
	}
	if w := withPath(s.putProject, "PUT", "/api/projects/shop", pv, "project", "shop"); w.Code != 200 {
		t.Fatalf("previews kept: %d %s", w.Code, w.Body)
	}
	if w := withPath(s.putProject, "PUT", "/api/projects/other", pv, "project", "other"); w.Code != 422 || !strings.Contains(w.Body.String(), "previews.domain") {
		t.Fatalf("previews without any domain: %d %s", w.Code, w.Body)
	}
	a.Services[0].Domains = []string{"auto"}
	if err := s.resolveAutoDomains(a, nil); !errors.Is(err, app.ErrNoAppsDomain) {
		t.Fatalf("auto without: %v", err)
	}
	// A status page's domain under it would be up for grabs: refused.
	if err := s.store.PutStatusPage(&store.StatusPage{Name: "public", Domain: "status.taken.example.com"}); err != nil {
		t.Fatal(err)
	}
	if w := callAs(s.putAppsDomain, rootID, "PUT", "/api/cluster/apps-domain", `{"domain":"taken.example.com"}`); w.Code != 409 || !strings.Contains(w.Body.String(), "status page public") {
		t.Fatalf("status page under it: %d %s", w.Code, w.Body)
	}
	// The domain that is set may be saved again whatever is under it.
	if err := s.store.PutAppsDomain(&app.AppsDomain{Domain: "taken.example.com"}); err != nil {
		t.Fatal(err)
	}
	if w := callAs(s.putAppsDomain, rootID, "PUT", "/api/cluster/apps-domain", `{"domain":"taken.example.com"}`); w.Code != 200 {
		t.Fatalf("the same domain again: %d %s", w.Code, w.Body)
	}
}
