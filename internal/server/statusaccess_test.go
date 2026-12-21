package server

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/pipozzz/flotila/internal/store"
)

// gatedServer serves one cached page "acme" with the given gate.
func gatedServer(t *testing.T, g statusGate) (*Server, http.Handler) {
	t.Helper()
	s := &Server{key: []byte("0123456789abcdef0123456789abcdef")}
	now := time.Now().UTC()
	v := &publicStatus{Version: 1, Page: "acme", Title: "Acme", Status: "operational", Components: []publicComponent{},
		Incidents:   []publicIncident{{ID: "i1", Title: "Secret outage", Impact: "minor", Status: "investigating", Created: now}},
		Maintenance: []publicMaintenance{}, Updated: now, gate: g}
	s.statusPages.views = map[string]cachedView{"acme": {v, now}}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /status/{name}", s.publicStatusPage)
	mux.HandleFunc("GET /status/{name}/{rest...}", s.publicStatusPage)
	mux.HandleFunc("POST /status/{name}/{rest...}", s.publicStatusPage)
	return s, mux
}

func do(h http.Handler, method, target string, body url.Values, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	var r *http.Request
	if body != nil {
		r = httptest.NewRequest(method, target, strings.NewReader(body.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	} else {
		r = httptest.NewRequest(method, target, nil)
	}
	r.RemoteAddr = "192.0.2.7:1234"
	for _, c := range cookies {
		r.AddCookie(c)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestStatusPasswordGate(t *testing.T) {
	hash, _ := bcrypt.GenerateFromPassword([]byte("correct horse"), bcrypt.MinCost)
	g := statusGate{access: accessPassword, project: "p", hash: string(hash), gen: 3, feedToken: "tok123"}
	_, h := gatedServer(t, g)

	w := do(h, "GET", "/status/acme", nil)
	if w.Code != 401 || !strings.Contains(w.Body.String(), `name="password"`) || strings.Contains(w.Body.String(), "Secret outage") {
		t.Fatalf("form: %d %s", w.Code, w.Body)
	}
	if w.Header().Get("Cache-Control") != "private, no-store" || w.Header().Get("X-Robots-Tag") != "noindex" {
		t.Fatalf("headers: %v", w.Header())
	}
	for _, target := range []string{"/status/acme/status.json", "/status/acme/feed.atom", "/status/acme/badge.svg", "/status/acme/embed",
		"/status/acme/status.json?token=wrong", "/status/acme?token=tok123"} {
		if w := do(h, "GET", target, nil); w.Code != 401 || strings.Contains(w.Body.String(), "Secret outage") {
			t.Fatalf("%s: %d %s", target, w.Code, w.Body)
		}
	}
	if w := do(h, "GET", "/status/acme/status.json?token=tok123", nil); w.Code != 200 || !strings.Contains(w.Body.String(), "Secret outage") ||
		w.Header().Get("Cache-Control") != "private, no-store" {
		t.Fatalf("token feed: %d %v", w.Code, w.Header())
	}
	if w := do(h, "POST", "/status/acme/_auth/password", url.Values{"password": {"nope"}}); w.Code != 401 || !strings.Contains(w.Body.String(), "Wrong password") {
		t.Fatalf("wrong password: %d", w.Code)
	}
	w = do(h, "POST", "/status/acme/_auth/password", url.Values{"password": {"correct horse"}})
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/status/acme" {
		t.Fatalf("right password: %d %v", w.Code, w.Header())
	}
	c := w.Result().Cookies()[0]
	if c.Name != statusCookie || c.Path != "/status/acme" || !c.HttpOnly {
		t.Fatalf("cookie: %+v", c)
	}
	w = do(h, "GET", "/status/acme", nil, c)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "Secret outage") || !strings.Contains(w.Body.String(), "feed.atom?token=tok123") ||
		!strings.Contains(w.Body.String(), "/status/acme/_auth/logout") || !strings.Contains(w.Body.String(), `name="robots" content="noindex"`) {
		t.Fatalf("let in: %d", w.Code)
	}
	if w.Header().Get("Cache-Control") != "private, no-store" {
		t.Fatalf("let in: cached as %q", w.Header().Get("Cache-Control"))
	}
	if w := do(h, "GET", "/status/acme/status.json", nil, c); w.Code != 200 {
		t.Fatalf("json with cookie: %d", w.Code)
	}

	// A new password (generation) ends the cookie; so does another page.
	_, h2 := gatedServer(t, statusGate{access: accessPassword, hash: string(hash), gen: 4})
	if w := do(h2, "GET", "/status/acme", nil, c); w.Code != 401 {
		t.Fatalf("old generation: %d", w.Code)
	}
	// A sign_in page does not take a password cookie.
	_, h3 := gatedServer(t, statusGate{access: accessSignIn, gen: 3})
	if w := do(h3, "GET", "/status/acme/status.json", nil, c); w.Code != 401 {
		t.Fatalf("password cookie on sign_in: %d", w.Code)
	}
}

func TestStatusPasswordThrottle(t *testing.T) {
	hash, _ := bcrypt.GenerateFromPassword([]byte("correct horse"), bcrypt.MinCost)
	_, h := gatedServer(t, statusGate{access: accessPassword, hash: string(hash), gen: 1})
	for range statusPwMaxIP {
		do(h, "POST", "/status/acme/_auth/password", url.Values{"password": {"nope"}})
	}
	if w := do(h, "POST", "/status/acme/_auth/password", url.Values{"password": {"correct horse"}}); w.Code != http.StatusTooManyRequests {
		t.Fatalf("not throttled: %d", w.Code)
	}
}

func TestStatusSignInRedirects(t *testing.T) {
	t.Setenv("FLOTILA_PUBLIC_URL", "")
	_, h := gatedServer(t, statusGate{access: accessSignIn, project: "p", domain: "status.example.com"})
	w := do(h, "GET", "/status/acme", nil)
	if w.Code != 302 || w.Header().Get("Location") != "/?next="+url.QueryEscape("/status/acme/_auth/start") {
		t.Fatalf("flotila domain: %d %v", w.Code, w.Header())
	}
	s, h := gatedServer(t, statusGate{access: accessSignIn, project: "p", domain: "status.example.com"})
	s.statusPages.domains, s.statusPages.domAt = map[string]string{"status.example.com": "acme"}, time.Now()
	r := httptest.NewRequest("GET", "/status/_domain/", nil)
	r.Host = "status.example.com"
	r.Header.Set("X-Flotila-Admin", "admin.example.com")
	mw := httptest.NewRecorder()
	h.ServeHTTP(mw, r)
	if mw.Code != 302 || mw.Header().Get("Location") != "https://admin.example.com/status/acme/_auth/start?domain=1" {
		t.Fatalf("own domain: %d %v", mw.Code, mw.Header())
	}
	if mw.Header().Get("Cache-Control") != "private, no-store" {
		t.Fatalf("own domain headers: %v", mw.Header())
	}
	// A forged or foreign code is refused at the callback.
	tk, _ := s.signTicket(edgeTicket{Kind: "code", User: "ann", Domain: "status.example.com", Exp: time.Now().Add(time.Minute).Unix()})
	r = httptest.NewRequest("GET", "/status/_domain/_auth/callback?code="+url.QueryEscape(tk), nil)
	r.Host = "status.example.com"
	mw = httptest.NewRecorder()
	h.ServeHTTP(mw, r)
	if mw.Code != 401 || len(mw.Result().Cookies()) != 0 {
		t.Fatalf("edge code accepted: %d", mw.Code)
	}
}

func TestStatusPublicCached(t *testing.T) {
	_, h := gatedServer(t, statusGate{access: accessPublic})
	w := do(h, "GET", "/status/acme", nil)
	if w.Code != 200 || w.Header().Get("Cache-Control") != "public, max-age=15" || strings.Contains(w.Body.String(), "token=") {
		t.Fatalf("public: %d %v", w.Code, w.Header())
	}
	if w := do(h, "POST", "/status/acme/_auth/password", url.Values{"password": {"x"}}); w.Code != 404 {
		t.Fatalf("password on a public page: %d", w.Code)
	}
}

func TestValidStatusAccess(t *testing.T) {
	for _, c := range []struct {
		p  store.StatusPage
		ok bool
	}{
		{store.StatusPage{}, true},
		{store.StatusPage{Access: "secret"}, false},
		{store.StatusPage{Access: "password", Password: "short"}, false},
		{store.StatusPage{Access: "password", Password: strings.Repeat("x", 73)}, false},
		{store.StatusPage{Access: "password", Password: "long enough"}, true},
		{store.StatusPage{Access: "public", Password: "long enough"}, false},
		{store.StatusPage{Access: "sign_in", SignIn: &store.StatusSignIn{Users: []string{" Ann "}}}, true},
		{store.StatusPage{Access: "sign_in", SignIn: &store.StatusSignIn{Teams: []string{"bad team!"}}}, false},
	} {
		p := c.p
		if err := validStatusAccess(&p); (err == nil) != c.ok {
			t.Errorf("%+v: %v", c.p, err)
		}
	}
	p := store.StatusPage{Access: "sign_in", SignIn: &store.StatusSignIn{Users: []string{" Ann ", "ann"}}}
	validStatusAccess(&p)
	if len(p.SignIn.Users) != 1 || p.SignIn.Users[0] != "ann" {
		t.Fatalf("normalized: %v", p.SignIn.Users)
	}
	p = store.StatusPage{Access: "public", SignIn: &store.StatusSignIn{Users: []string{"ann"}}}
	validStatusAccess(&p)
	if p.SignIn != nil {
		t.Fatal("sign_in kept on a public page")
	}
}
