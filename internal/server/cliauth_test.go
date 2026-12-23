package server

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/pipozzz/flotila/internal/auth"
	"github.com/pipozzz/flotila/internal/seal"
	"github.com/pipozzz/flotila/internal/store"
)

func TestCLICode(t *testing.T) {
	for range 50 {
		c := newCLICode()
		if len(c) != 9 || c[4] != '-' || normCLICode(c) != c {
			t.Fatalf("code %q", c)
		}
		if normCLICode(strings.ToLower(strings.ReplaceAll(c, "-", " "))) != c {
			t.Fatalf("lower case %q", c)
		}
	}
	for _, bad := range []string{"", "ABCD", "ABCD-EFGH", "BCDF-GHJK-L", "BCDF/GHJK"} { // vowels are never in a code
		if normCLICode(bad) != "" {
			t.Errorf("%q accepted", bad)
		}
	}
	if h := cliHost(" my laptop.local\n"); h != "my-laptop.local" {
		t.Errorf("host %q", h)
	}
	if h := cliHost(strings.Repeat("a", 80)); len(h) != 50 {
		t.Errorf("long host %d", len(h))
	}
	if h := cliHost("<>"); h != "unknown" {
		t.Errorf("empty host %q", h)
	}
}

func TestCLIApprovalCheck(t *testing.T) {
	now := time.Now()
	exp, _, _, err := cliApproval{}.check(0, now)
	if err != nil || exp.Sub(now) < 89*24*time.Hour || exp.Sub(now) > 91*24*time.Hour {
		t.Fatalf("default: %v %v", exp, err)
	}
	exp, _, _, err = cliApproval{}.check(30, now) // the policy caps the default
	if err != nil || exp.Sub(now) > 31*24*time.Hour {
		t.Fatalf("capped: %v %v", exp, err)
	}
	if _, _, _, err := (cliApproval{ExpiresIn: "60d"}).check(30, now); err == nil {
		t.Fatal("past the maximum accepted")
	}
	if _, _, _, err := (cliApproval{Role: "root"}).check(0, now); err == nil {
		t.Fatal("bad role accepted")
	}
	if _, _, sc, err := (cliApproval{Scopes: []string{"deploy", "logs"}}).check(0, now); err != nil || len(sc) != 2 {
		t.Fatalf("scopes %v %v", sc, err)
	}
}

func TestCLIAuthFlow(t *testing.T) {
	s, vars := setupNomad(t)
	if err := s.store.PutSchema(&store.Schema{Version: SchemaVersion}); err != nil {
		t.Fatal(err)
	}
	if err := s.store.PutUser(&auth.User{Name: "ada", Role: auth.Deployer}); err != nil {
		t.Fatal(err)
	}
	key, err := seal.NewKey()
	if err != nil {
		t.Fatal(err)
	}
	ada := identity{Name: "ada", Role: auth.Deployer, Via: "session", base: auth.Deployer, baseAll: true}
	start := func() (code, secret string) {
		t.Helper()
		w := callAs(s.createCLIAuth, identity{}, "POST", "/api/cli-auth", `{"host":"laptop","public_key":"`+key.Public+`"}`)
		if w.Code != 201 {
			t.Fatalf("create: %d %s", w.Code, w.Body)
		}
		var out struct{ Code, Secret, URL, Name string }
		json.Unmarshal(w.Body.Bytes(), &out)
		if normCLICode(out.Code) == "" || len(out.Secret) < 40 || !strings.HasSuffix(out.URL, "/#/cli-auth?code="+out.Code) || out.Name != "cli@laptop" {
			t.Fatalf("create: %s", w.Body)
		}
		return out.Code, out.Secret
	}
	poll := func(code, secret string) (int, map[string]any) {
		w := callAs(s.pollCLIAuth, identity{}, "POST", "/api/cli-auth/poll", `{"code":"`+code+`","secret":"`+secret+`"}`)
		var m map[string]any
		json.Unmarshal(w.Body.Bytes(), &m)
		return w.Code, m
	}
	withCode := func(h http.HandlerFunc, code string) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) { r.SetPathValue("code", code); h(w, r) }
	}

	if w := callAs(s.createCLIAuth, identity{}, "POST", "/api/cli-auth", `{"host":"x","public_key":"nope"}`); w.Code != 422 {
		t.Fatalf("bad key: %d", w.Code)
	}
	code, secret := start()
	// Nothing secret is stored in the clear.
	for p, v := range vars {
		if strings.HasPrefix(p, "flotila/cli-auth/") && (strings.Contains(v.Items["request"], secret) || strings.Contains(p, code)) {
			t.Fatalf("secret or code in %s", p)
		}
	}
	if c, m := poll(code, secret); c != 202 || m["status"] != "pending" {
		t.Fatalf("pending: %d %v", c, m)
	}
	if c, _ := poll(code, "another-secret"); c != 404 {
		t.Fatalf("wrong secret: %d", c)
	}
	// A token cannot approve, a session sees the request (any spelling of the code).
	tok := ada
	tok.Via = "token"
	if w := callAs(withCode(s.getCLIAuth, code), tok, "GET", "/x", ""); w.Code != 403 {
		t.Fatalf("token view: %d", w.Code)
	}
	w := callAs(withCode(s.getCLIAuth, strings.ToLower(strings.ReplaceAll(code, "-", ""))), ada, "GET", "/x", "")
	var view cliAuthView
	json.Unmarshal(w.Body.Bytes(), &view)
	if w.Code != 200 || view.Host != "laptop" || view.Status != "pending" || view.DefaultDays != 90 || strings.Contains(w.Body.String(), "secret") {
		t.Fatalf("view: %d %s", w.Code, w.Body)
	}
	if w := callAs(withCode(s.approveCLIAuth, code), ada, "POST", "/x", `{"expires_in":"7d","scopes":["deploy"]}`); w.Code != 200 {
		t.Fatalf("approve: %d %s", w.Code, w.Body)
	}
	if w := callAs(withCode(s.approveCLIAuth, code), ada, "POST", "/x", `{}`); w.Code != 409 {
		t.Fatalf("approve twice: %d", w.Code)
	}
	c, m := poll(code, secret)
	if c != 200 || m["status"] != "approved" || m["user"] != "ada" {
		t.Fatalf("approved: %d %v", c, m)
	}
	p, _, err := seal.Open([]seal.Key{key}, m["sealed_token"].(string))
	if err != nil || p.Key != cliAuthSealKey {
		t.Fatalf("open: %v", err)
	}
	user, id, sec, ok := auth.ParseToken(p.Value)
	if !ok || user != "ada" {
		t.Fatalf("token %q", p.Value)
	}
	rec, err := s.store.GetToken("ada", id)
	if err != nil || rec.Name != "cli@laptop" || !rec.Check(sec) || len(rec.Scopes) != 1 ||
		rec.ExpiresAt.Sub(time.Now()) > 8*24*time.Hour {
		t.Fatalf("stored token %+v %v", rec, err)
	}
	// Collected once.
	if c, _ := poll(code, secret); c != 404 {
		t.Fatalf("second collection: %d", c)
	}

	// Denied: the CLI hears it once.
	code, secret = start()
	if w := callAs(withCode(s.denyCLIAuth, code), ada, "POST", "/x", ""); w.Code != 200 {
		t.Fatalf("deny: %d %s", w.Code, w.Body)
	}
	if c, m := poll(code, secret); c != 403 || m["status"] != "denied" {
		t.Fatalf("denied: %d %v", c, m)
	}
	if c, _ := poll(code, secret); c != 404 {
		t.Fatalf("denied twice: %d", c)
	}

	// Expired: neither approved nor collected.
	code, secret = start()
	req, _ := s.store.CLIAuthByHash(cliCodeHash(code))
	req.Expires = time.Now().Add(-time.Second)
	if err := s.store.UpdateCLIAuth(req); err != nil {
		t.Fatal(err)
	}
	if w := callAs(withCode(s.approveCLIAuth, code), ada, "POST", "/x", `{}`); w.Code != 404 {
		t.Fatalf("approve expired: %d", w.Code)
	}
	if c, _ := poll(code, secret); c != 404 {
		t.Fatalf("poll expired: %d", c)
	}

	// Approved just before the expiry: still collected in the grace time;
	// past it, the token nobody holds is revoked.
	expire := func(code string, by time.Duration) {
		t.Helper()
		req, _ := s.store.CLIAuthByHash(cliCodeHash(code))
		req.Expires = time.Now().Add(-by)
		if err := s.store.UpdateCLIAuth(req); err != nil {
			t.Fatal(err)
		}
	}
	code, secret = start()
	callAs(withCode(s.approveCLIAuth, code), ada, "POST", "/x", `{}`)
	expire(code, time.Minute)
	if c, _ := poll(code, secret); c != 200 {
		t.Fatalf("in the grace time: %d", c)
	}
	code, secret = start()
	callAs(withCode(s.approveCLIAuth, code), ada, "POST", "/x", `{}`)
	req, _ = s.store.CLIAuthByHash(cliCodeHash(code))
	expire(code, cliAuthGrace+time.Second)
	if c, _ := poll(code, secret); c != 404 {
		t.Fatalf("past the grace time: %d", c)
	}
	if _, err := s.store.GetToken("ada", req.TokenID); err == nil {
		t.Fatal("the uncollected token was not revoked")
	}
	if k := cliThrottleKey("2001:db8:1:2:3:4:5:6"); k != "2001:db8:1:2::/64" {
		t.Errorf("v6 key %q", k)
	}
	if k := cliThrottleKey("192.0.2.7"); k != "192.0.2.7" {
		t.Errorf("v4 key %q", k)
	}

	// Creating is throttled per address.
	for i := 0; ; i++ {
		w := callAs(s.createCLIAuth, identity{}, "POST", "/api/cli-auth", `{"host":"x","public_key":"`+key.Public+`"}`)
		if w.Code == 429 {
			break
		}
		if i > cliAuthMaxIP {
			t.Fatal("never throttled")
		}
	}
}
