package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/pipozzz/flotila/internal/store"
)

func TestValidSteps(t *testing.T) {
	c := &store.Check{Type: "http-steps", Steps: []store.CheckStep{
		{Method: "post", URL: " https://example.com/login ", Body: `{"pw":"x"}`, BodySecret: true,
			Headers:  []store.CheckHeader{{Name: "Content-Type", Value: "application/json"}},
			Captures: []store.CheckCapture{{Name: "token", From: "json", Path: "data.token"}}},
		{URL: "https://example.com/account?t={{token}}", Headers: []store.CheckHeader{{Name: "Authorization", Value: "Bearer {{ token }}"}}},
	}}
	if err := validCheck(c); err != nil {
		t.Fatal(err)
	}
	if c.Target != "https://example.com/login" || c.Steps[0].Method != "POST" || c.Steps[1].Method != "GET" ||
		c.Steps[1].Expect != "200-399" || !c.Steps[1].Headers[0].Secret || c.Timeout != 30 || c.CertExpiryDays == nil {
		t.Fatalf("normalised: %+v", c)
	}
	ok := func() store.CheckStep { return store.CheckStep{URL: "https://example.com/"} }
	for name, mod := range map[string]func(*store.Check){
		"no steps":      func(c *store.Check) { c.Steps = nil },
		"too many":      func(c *store.Check) { c.Steps = make([]store.CheckStep, 11) },
		"check keyword": func(c *store.Check) { c.Keyword = "x" },
		"bad url":       func(c *store.Check) { c.Steps[0].URL = "ftp://x" },
		"method":        func(c *store.Check) { c.Steps[0].Method = "TRACE" },
		"unknown var":   func(c *store.Check) { c.Steps[0].URL = "https://x/{{token}}" },
		"later var": func(c *store.Check) {
			c.Steps = append(c.Steps, ok())
			c.Steps[0].Body = "{{t}}"
			c.Steps[1].Captures = []store.CheckCapture{{Name: "t", From: "header", Path: "X-T"}}
		},
		"same step var": func(c *store.Check) {
			c.Steps[0].Body = "{{t}}"
			c.Steps[0].Captures = []store.CheckCapture{{Name: "t", From: "header", Path: "X-T"}}
		},
		"twice": func(c *store.Check) {
			c.Steps[0].Captures = []store.CheckCapture{{Name: "t", From: "header", Path: "X"}, {Name: "t", From: "header", Path: "Y"}}
		},
		"capture from": func(c *store.Check) { c.Steps[0].Captures = []store.CheckCapture{{Name: "t", From: "body", Path: "x"}} },
		"capture path": func(c *store.Check) {
			c.Steps[0].Captures = []store.CheckCapture{{Name: "t", From: "json", Path: "a..b"}}
		},
		"header newline":  func(c *store.Check) { c.Steps[0].Headers = []store.CheckHeader{{Name: "X", Value: "a\nb"}} },
		"header empty":    func(c *store.Check) { c.Steps[0].Headers = []store.CheckHeader{{Name: "Authorization", Secret: true}} },
		"header name":     func(c *store.Check) { c.Steps[0].Headers = []store.CheckHeader{{Name: "X Y", Value: "1"}} },
		"expect":          func(c *store.Check) { c.Steps[0].Expect = "2xx" },
		"edge":            func(c *store.Check) { c.Locations = []string{"edge"} },
		"steps for http":  func(c *store.Check) { c.Type = "http"; c.Target = "https://example.com" },
		"timeout over 60": func(c *store.Check) { c.Timeout = 61 },
		"json assertion":  func(c *store.Check) { c.Steps[0].JSON = []store.JSONAssertion{{Path: "a", Op: "maybe"}} },
		"body too large":  func(c *store.Check) { c.Steps[0].Body = strings.Repeat("x", stepBodyMax+1) },
		"bad capture name": func(c *store.Check) {
			c.Steps[0].Captures = []store.CheckCapture{{Name: "1a", From: "header", Path: "X"}}
		},
	} {
		c := &store.Check{Type: "http-steps", Interval: 120, Steps: []store.CheckStep{ok()}}
		mod(c)
		if err := validCheck(c); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	c = &store.Check{Type: "http-steps", Interval: 120, Timeout: 60, Steps: []store.CheckStep{ok()}}
	if err := validCheck(c); err != nil {
		t.Errorf("timeout 60: %v", err)
	}
}

func TestStepSecrets(t *testing.T) {
	old := &store.Check{Type: "http-steps", Steps: []store.CheckStep{{
		URL: "https://x/login", Body: "pw=hush", BodySecret: true,
		Headers: []store.CheckHeader{{Name: "Authorization", Value: "Basic abc", Secret: true}, {Name: "X-Key", Value: "k1", Secret: true}, {Name: "Accept", Value: "text/html"}},
	}}}
	out := redactSteps(old.Steps)
	b, _ := json.Marshal(out)
	for _, leak := range []string{"hush", "abc", "k1"} {
		if strings.Contains(string(b), leak) {
			t.Fatalf("%s leaks: %s", leak, b)
		}
	}
	if out[0].Headers[2].Value != "text/html" || old.Steps[0].Headers[0].Value != "Basic abc" || old.Steps[0].Body == "" {
		t.Fatalf("redacted the wrong values: %+v / %+v", out, old.Steps)
	}
	// A PUT of what GET returned keeps the values; a new value replaces one.
	c := &store.Check{Type: "http-steps", Steps: redactSteps(old.Steps)}
	c.Steps[0].Headers[1].Value = "k2"
	keepStepSecrets(c, old)
	st := c.Steps[0]
	if st.Body != "pw=hush" || st.Headers[0].Value != "Basic abc" || st.Headers[1].Value != "k2" {
		t.Fatalf("kept: %+v", st)
	}
	// Not into another type, nor a header that was not secret.
	c = &store.Check{Type: "http-steps", Steps: []store.CheckStep{{URL: "https://x/", Headers: []store.CheckHeader{{Name: "Accept", Secret: true}}}}}
	keepStepSecrets(c, old)
	if c.Steps[0].Headers[0].Value != "" {
		t.Fatalf("kept a value that was not secret: %+v", c.Steps[0])
	}
}

func TestRunSteps(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/login":
			var in struct{ Password string }
			json.NewDecoder(r.Body).Decode(&in)
			if r.Method != "POST" || in.Password != "hunter2" {
				w.WriteHeader(401)
				return
			}
			http.SetCookie(w, &http.Cookie{Name: "sid", Value: "s1", Path: "/"})
			w.Header().Set("X-Request-Id", "r-42")
			w.Write([]byte(`{"data":{"token":"tok-1","n":7}}`))
		case "/account":
			if r.Header.Get("Authorization") != "Bearer tok-1" || r.URL.Query().Get("n") != "7" {
				w.WriteHeader(403)
				return
			}
			if c, err := r.Cookie("sid"); err != nil || c.Value != "s1" {
				w.WriteHeader(400)
				return
			}
			w.Write([]byte(`{"user":"ann","req":"` + r.Header.Get("X-Req") + `"}`))
		default:
			w.WriteHeader(500)
		}
	}))
	defer srv.Close()
	steps := func(pw string) []store.CheckStep {
		return []store.CheckStep{
			{Method: "POST", URL: srv.URL + "/login", Body: `{"password":"` + pw + `"}`,
				Headers:  []store.CheckHeader{{Name: "Content-Type", Value: "application/json"}},
				Captures: []store.CheckCapture{{Name: "token", From: "json", Path: "data.token"}, {Name: "n", From: "json", Path: "data.n"}, {Name: "rid", From: "header", Path: "X-Request-Id"}}},
			{URL: srv.URL + "/account?n={{n}}", Keyword: "ann", Headers: []store.CheckHeader{{Name: "Authorization", Value: "Bearer {{token}}"}, {Name: "X-Req", Value: "{{rid}}"}},
				JSON: []store.JSONAssertion{{Path: "req", Op: "equals", Value: "r-42"}}},
		}
	}
	run := func(c *store.Check) store.CheckResult {
		t.Helper()
		if err := validCheck(c); err != nil {
			t.Fatal(err)
		}
		return probe(context.Background(), c)
	}
	if r := run(&store.Check{Type: "http-steps", Steps: steps("hunter2")}); !r.OK || r.Code != 200 {
		t.Fatalf("signed in: %+v", r)
	}
	r := run(&store.Check{Type: "http-steps", Steps: steps("wrong")})
	if r.OK || r.Code != 401 || r.Error != "step 1 (POST /login): status 401, expected 200-399" {
		t.Fatalf("wrong password: %+v", r)
	}
	s := steps("hunter2")
	s[1].Name = "account page"
	s[1].Headers[0].Value = "Bearer nope"
	if r := run(&store.Check{Type: "http-steps", Steps: s}); r.OK || r.Error != "step 2 (account page): status 403, expected 200-399" {
		t.Fatalf("bad token: %+v", r)
	}
	s = steps("hunter2")
	s[0].Captures[0].Path = "data.missing"
	if r := run(&store.Check{Type: "http-steps", Steps: s}); r.OK || r.Error != "step 1 (POST /login): capture token: json data.missing missing" {
		t.Fatalf("capture: %+v", r)
	}
	s = steps("hunter2")
	s = append(s, store.CheckStep{URL: srv.URL + "/boom?secret={{token}}"})
	if r := run(&store.Check{Type: "http-steps", Steps: s}); r.OK || r.Code != 500 || !strings.HasPrefix(r.Error, "step 3 (GET /boom): status 500") {
		t.Fatalf("third: %+v", r)
	}
	// A connection error names the step without the URL (captured values).
	s = steps("hunter2")
	s[1].URL = "http://127.0.0.1:1/x?t={{token}}"
	if r := run(&store.Check{Type: "http-steps", Steps: s}); r.OK || !strings.HasPrefix(r.Error, "step 2 (GET /x): ") || strings.Contains(r.Error, "tok-1") {
		t.Fatalf("refused: %+v", r)
	}
	if got := stepLabel(0, store.CheckStep{Method: "GET", URL: "https://example.com"}); got != "step 1 (GET /)" {
		t.Errorf("label %q", got)
	}
}
