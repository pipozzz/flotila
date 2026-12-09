package server

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/pipozzz/flotila/internal/store"
)

// fakeOIDC serves discovery and a token endpoint that returns claims as an
// (unsigned) ID token; claims may tweak them per test.
func fakeOIDC(t *testing.T, claims func(iss string) map[string]any) *httptest.Server {
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/.well-known/openid-configuration":
			json.NewEncoder(w).Encode(map[string]string{"issuer": srv.URL, "authorization_endpoint": srv.URL + "/auth", "token_endpoint": srv.URL + "/token"})
		case "/token":
			id, secret, _ := r.BasicAuth()
			r.ParseForm()
			if id != "cid" || secret != "s%26cret" || r.Form.Get("code") != "good" || r.Form.Get("code_verifier") != "ver" {
				w.WriteHeader(400)
				json.NewEncoder(w).Encode(map[string]string{"error": "invalid_grant"})
				return
			}
			b, _ := json.Marshal(claims(srv.URL))
			jwt := "eyJhbGciOiJSUzI1NiJ9." + base64.RawURLEncoding.EncodeToString(b) + ".sig"
			json.NewEncoder(w).Encode(map[string]string{"id_token": jwt, "access_token": "x"})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestOIDCExchange(t *testing.T) {
	st := ssoState{Nonce: "n1", Verifier: "ver"}
	base := func(iss string) map[string]any {
		return map[string]any{"iss": iss, "sub": "123", "aud": "cid", "exp": time.Now().Add(time.Hour).Unix(), "nonce": "n1",
			"email": "Jane@Firma.sk", "email_verified": true, "preferred_username": "jane", "groups": []string{"ops"}}
	}
	cases := []struct {
		name    string
		tweak   func(map[string]any)
		code    string
		wantErr string
	}{
		{"ok", func(map[string]any) {}, "good", ""},
		{"aud list needs azp", func(c map[string]any) { c["aud"] = []string{"cid", "other"} }, "good", "azp"},
		{"aud list with azp", func(c map[string]any) { c["aud"] = []string{"cid", "other"}; c["azp"] = "cid" }, "good", ""},
		{"wrong aud", func(c map[string]any) { c["aud"] = "other" }, "good", "not for this client"},
		{"expired", func(c map[string]any) { c["exp"] = time.Now().Add(-time.Hour).Unix() }, "good", "expired"},
		{"nonce", func(c map[string]any) { c["nonce"] = "n2" }, "good", "nonce"},
		{"iss", func(c map[string]any) { c["iss"] = "https://evil.example" }, "good", "iss"},
		{"bad code", func(map[string]any) {}, "bad", "invalid_grant"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			srv := fakeOIDC(t, func(iss string) map[string]any { m := base(iss); c.tweak(m); return m })
			p := &store.SSOProvider{Name: "kc", Kind: "oidc", Issuer: srv.URL, ClientID: "cid", ClientSecret: "s&cret"}
			id, err := oidcExchange(context.Background(), p, c.code, "http://flotila/cb", st)
			if c.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), c.wantErr) {
					t.Fatalf("err %v, want %q", err, c.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if id.Subject != "123" || id.Key != "jane@firma.sk" || id.Name != "jane" || len(id.Emails) != 1 || id.Groups[0] != "ops" {
				t.Fatalf("%+v", id)
			}
		})
	}

	// Unverified email: neither a link key nor a domain pass.
	srv := fakeOIDC(t, func(iss string) map[string]any { m := base(iss); m["email_verified"] = false; return m })
	p := &store.SSOProvider{Name: "kc", Kind: "oidc", Issuer: srv.URL, ClientID: "cid", ClientSecret: "s&cret", Domains: []string{"firma.sk"}}
	id, err := oidcExchange(context.Background(), p, "good", "http://flotila/cb", st)
	if err != nil || id.Key != "123" || len(id.Emails) != 0 || ssoAllowed(p, id) == "" {
		t.Fatalf("unverified email: %+v %v", id, err)
	}
}

func TestGitHubExchange(t *testing.T) {
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth := r.Header.Get("Authorization")
		switch r.URL.Path {
		case "/login/oauth/access_token":
			r.ParseForm()
			if r.Form.Get("client_secret") != "sec" || r.Form.Get("code") != "good" {
				json.NewEncoder(w).Encode(map[string]string{"error": "bad_verification_code"})
				return
			}
			json.NewEncoder(w).Encode(map[string]string{"access_token": "tok"})
		case "/user":
			if auth != "Bearer tok" {
				w.WriteHeader(401)
				return
			}
			json.NewEncoder(w).Encode(map[string]any{"id": 42, "login": "Octo_Cat"})
		case "/user/orgs":
			json.NewEncoder(w).Encode([]map[string]string{{"login": "Acme"}})
		case "/user/emails":
			json.NewEncoder(w).Encode([]map[string]any{{"email": "o@acme.io", "verified": true}, {"email": "x@evil.io", "verified": false}})
		}
	}))
	defer gh.Close()
	githubTokenURL, githubAPI = gh.URL+"/login/oauth/access_token", gh.URL
	defer func() {
		githubTokenURL, githubAPI = "https://github.com/login/oauth/access_token", "https://api.github.com"
	}()

	p := &store.SSOProvider{Name: "gh", Kind: "github", ClientID: "cid", ClientSecret: "sec", Orgs: []string{"acme"}, Domains: []string{"acme.io"}}
	id, err := githubExchange(context.Background(), p, "good", "http://flotila/cb", ssoState{})
	if err != nil || id.Subject != "42" || id.Key != "octo_cat" || len(id.Emails) != 1 {
		t.Fatalf("%+v %v", id, err)
	}
	if msg := ssoAllowed(p, id); msg != "" {
		t.Fatal(msg)
	}
	p.Orgs = []string{"other"}
	if ssoAllowed(p, id) == "" {
		t.Fatal("org limit not applied")
	}
	p.Orgs, p.Domains = nil, []string{"evil.io"}
	if ssoAllowed(p, id) == "" {
		t.Fatal("unverified email passed the domain limit")
	}
	if _, err := githubExchange(context.Background(), p, "bad", "", ssoState{}); err == nil {
		t.Fatal("bad code accepted")
	}
}

func TestValidSSO(t *testing.T) {
	ok := store.SSOProvider{Name: "google", Kind: "oidc", Issuer: "https://accounts.google.com/", ClientID: "x", ClientSecret: "y"}
	if err := validSSO(&ok); err != nil || ok.Issuer != "https://accounts.google.com" {
		t.Fatal(err, ok.Issuer)
	}
	bad := []store.SSOProvider{
		{Name: "providers", Kind: "github", ClientID: "x", ClientSecret: "y"},
		{Name: "a", Kind: "github", ClientID: "x", ClientSecret: "y"},
		{Name: "kc", Kind: "oidc", Issuer: "http://idp.example.com", ClientID: "x", ClientSecret: "y"},
		{Name: "kc", Kind: "saml", ClientID: "x", ClientSecret: "y"},
		{Name: "gh", Kind: "github", ClientID: "x"},
		{Name: "gh", Kind: "github", ClientID: "x", ClientSecret: "y", AutoCreate: "viewer"}, // anyone on GitHub
		{Name: "gh", Kind: "github", ClientID: "x", ClientSecret: "y", AutoCreate: "root", Orgs: []string{"a"}},
		{Name: "gh", Kind: "github", ClientID: "x", ClientSecret: "y", Groups: []string{"a"}},
	}
	for _, p := range bad {
		if validSSO(&p) == nil {
			t.Errorf("accepted %+v", p)
		}
	}
	loop := store.SSOProvider{Name: "dev", Kind: "oidc", Issuer: "http://127.0.0.1:5556", ClientID: "x", ClientSecret: "y"}
	if err := validSSO(&loop); err != nil {
		t.Fatal("loopback http issuer refused:", err)
	}
}

func TestUsernameFrom(t *testing.T) {
	for in, want := range map[string]string{
		"Jane.Doe@firma.sk": "jane-doe", "Octo_Cat": "octo-cat", "1337": "u-1337", "x": "x-user",
		"a-very-long-name-that-goes-on-and-on-forever": "a-very-long-name-that-goes-on-a",
	} {
		if got := usernameFrom(in); got != want {
			t.Errorf("%q → %q, want %q", in, got, want)
		}
	}
}

func TestSignedBlob(t *testing.T) {
	key := []byte("k")
	st := ssoState{Provider: "gh", State: "s"}
	v := signBlob(key, "l", st)
	var got ssoState
	if verifyBlob(key, "l", v, &got) != nil || got != st {
		t.Fatal("roundtrip")
	}
	if verifyBlob(key, "other", v, &got) == nil || verifyBlob([]byte("k2"), "l", v, &got) == nil || verifyBlob(key, "l", v[:len(v)-2]+"AA", &got) == nil {
		t.Fatal("tampered blob accepted")
	}
}
