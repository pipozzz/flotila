package render

import (
	"encoding/base64"
	"fmt"
	"maps"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"text/template"
	"time"

	"github.com/pipozzz/flotila/internal/app"
	"golang.org/x/crypto/bcrypt"
)

func edgeApp(sv app.Service) *app.App {
	sv.Name, sv.Port, sv.Count, sv.CPU, sv.MemoryMB, sv.Health = "web", 8080, 1, 100, 64, "/"
	a := &app.App{ID: app.MakeID("shop", "prod", "web"), Name: "web", Project: "shop", Environment: "prod", Image: "acme/web:1",
		Services: []app.Service{sv}}
	a.Defaults()
	return a
}

func TestEdgeRules(t *testing.T) {
	a := edgeApp(app.Service{Domains: []string{"shop.example.com"},
		BasicAuth:    []app.BasicAuth{{User: "ops", Password: "correct horse"}},
		AllowIPs:     []string{"10.1.2.3", " 192.168.7.9/16", "2001:db8::/32"},
		RedirectFrom: []string{"WWW.shop.example.com"}})
	sv := &a.Services[0]
	if err := sv.HashPasswords(nil); err != nil {
		t.Fatal(err)
	}
	if err := a.Validate(); err != nil {
		t.Fatal(err)
	}
	h := sv.BasicAuth[0].PasswordHash
	if sv.BasicAuth[0].Password != "" || bcrypt.CompareHashAndPassword([]byte(h), []byte("correct horse")) != nil {
		t.Fatalf("hash %+v", sv.BasicAuth[0])
	}
	if got := strings.Join(sv.AllowIPs, " "); got != "10.1.2.3/32 192.168.0.0/16 2001:db8::/32" {
		t.Fatalf("allow_ips %q", got)
	}

	s := AppJob(a).TaskGroups[0].Services[0]
	if !slices.Contains(s.Tags, "flotila.redirect=www.shop.example.com shop.example.com") {
		t.Errorf("tags %v", s.Tags)
	}
	if s.Meta["flotila_allow"] != "10.1.2.3/32 192.168.0.0/16 2001:db8::/32" ||
		s.Meta["flotila_auth_0"] != "ops "+base64.StdEncoding.EncodeToString([]byte(h)) {
		t.Errorf("meta %v", s.Meta)
	}
	if m := AppJob(edgeApp(app.Service{Domains: []string{"a.example.com"}})).TaskGroups[0].Services[0].Meta; m != nil {
		t.Errorf("meta without rules %v", m)
	}

	// The same password again keeps the hash (no job change); a new one, or
	// a user without a password and no old hash, does not.
	next := edgeApp(app.Service{Domains: []string{"shop.example.com"}, BasicAuth: []app.BasicAuth{{User: "ops", Password: "correct horse"}, {User: "dev"}}})
	if err := next.Services[0].HashPasswords(sv); err == nil || !strings.Contains(err.Error(), "dev: a password is required") {
		t.Fatalf("missing password: %v", err)
	}
	next.Services[0].BasicAuth = []app.BasicAuth{{User: "ops", Password: "correct horse"}, {User: "dev", Password: "battery staple"}}
	if err := next.Services[0].HashPasswords(sv); err != nil || next.Services[0].BasicAuth[0].PasswordHash != h {
		t.Fatalf("same password: %v", err)
	}
	keep := edgeApp(app.Service{Domains: []string{"shop.example.com"}, BasicAuth: []app.BasicAuth{{User: "ops"}}})
	if err := keep.Services[0].HashPasswords(sv); err != nil || keep.Services[0].BasicAuth[0].PasswordHash != h {
		t.Fatalf("omitted password: %v", err)
	}
}

func TestEdgeValidate(t *testing.T) {
	hash, _ := bcrypt.GenerateFromPassword([]byte("password1"), bcrypt.MinCost)
	for _, c := range []struct {
		sv   app.Service
		want string
	}{
		{app.Service{AllowIPs: []string{"10.0.0.0/8"}}, "need a domain"},
		{app.Service{Domains: []string{"a.example.com"}, AllowIPs: []string{"10.0.0.300"}}, "not an IP address"},
		{app.Service{Domains: []string{"a.example.com"}, RedirectFrom: []string{"a.example.com"}}, "one of the service's domains"},
		{app.Service{Domains: []string{"a.example.com"}, RedirectFrom: []string{"*.example.com"}}, "invalid domain"},
		{app.Service{Domains: []string{"a.example.com"}, BasicAuth: []app.BasicAuth{{User: "a b", PasswordHash: string(hash)}}}, "invalid user"},
		{app.Service{Domains: []string{"a.example.com"}, BasicAuth: []app.BasicAuth{{User: "ops", PasswordHash: "plain"}}}, "bcrypt"},
		{app.Service{Domains: []string{"a.example.com"}, BasicAuth: []app.BasicAuth{{User: "ops", PasswordHash: string(hash)}, {User: "ops", PasswordHash: string(hash)}}}, "twice"},
	} {
		err := edgeApp(c.sv).Validate()
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%+v: got %v, want %q", c.sv, err, c.want)
		}
	}
	short := edgeApp(app.Service{Domains: []string{"a.example.com"}, BasicAuth: []app.BasicAuth{{User: "ops", Password: "short"}}})
	if err := short.Services[0].HashPasswords(nil); err == nil || !strings.Contains(err.Error(), "8 to 72") {
		t.Errorf("short password: %v", err)
	}
}

func TestMaintenanceAndPages(t *testing.T) {
	a := edgeApp(app.Service{Domains: []string{"shop.example.com"},
		Maintenance: &app.Maintenance{Enabled: true, Message: " Back at 5 {env.HOME} <b>\"soon\"</b>\r\nthanks\\ ", AllowIPs: []string{"10.1.2.3"}},
		ErrorPages:  map[string]string{"502": "Bad gateway", "503": " ", "504": "Slow"}})
	if err := a.Validate(); err != nil {
		t.Fatal(err)
	}
	sv := a.Services[0]
	if sv.Maintenance.AllowIPs[0] != "10.1.2.3/32" || len(sv.ErrorPages) != 2 {
		t.Fatalf("normalized %+v %v", sv.Maintenance, sv.ErrorPages)
	}
	m := AppJob(a).TaskGroups[0].Services[0].Meta
	want := map[string]string{
		"flotila_maint":       "Back at 5 &#123;env.HOME&#125; &lt;b&gt;&#34;soon&#34;&lt;/b&gt;<br>thanks&#92;",
		"flotila_maint_allow": "10.1.2.3/32",
		"flotila_page_502":    "Bad gateway",
		"flotila_page_504":    "Slow",
	}
	if len(m) != len(want) {
		t.Errorf("meta %v", m)
	}
	for k, v := range want {
		if m[k] != v {
			t.Errorf("%s = %q, want %q", k, m[k], v)
		}
	}

	// Off: no meta, the message kept; without anything left, nothing kept.
	a.Services[0].Maintenance.Enabled = false
	a.Services[0].ErrorPages = nil
	if m := AppJob(a).TaskGroups[0].Services[0].Meta; m != nil {
		t.Errorf("meta while off %v", m)
	}
	b := edgeApp(app.Service{Domains: []string{"a.example.com"}, Maintenance: &app.Maintenance{}})
	if err := b.Validate(); err != nil || b.Services[0].Maintenance != nil {
		t.Errorf("empty maintenance: %v %+v", err, b.Services[0].Maintenance)
	}
	c := edgeApp(app.Service{Domains: []string{"a.example.com"}, Maintenance: &app.Maintenance{Enabled: true}})
	if m := AppJob(c).TaskGroups[0].Services[0].Meta; m["flotila_maint"] != app.DefaultMaintenanceMessage {
		t.Errorf("default message %v", m)
	}

	for _, tc := range []struct {
		sv   app.Service
		want string
	}{
		{app.Service{Maintenance: &app.Maintenance{Enabled: true}}, "need a domain"},
		{app.Service{Domains: []string{"a.example.com"}, ErrorPages: map[string]string{"404": "x"}}, "not one of 502, 503, 504"},
		{app.Service{Domains: []string{"a.example.com"}, ErrorPages: map[string]string{"502": strings.Repeat("x", 301)}}, "at most 300"},
		{app.Service{Domains: []string{"a.example.com"}, ErrorPages: map[string]string{"502": strings.Repeat("<", 200)}}, "once HTML escaped"},
		{app.Service{Domains: []string{"a.example.com"}, Maintenance: &app.Maintenance{Enabled: true, AllowIPs: []string{"nope"}}}, "maintenance: allow_ips"},
	} {
		err := edgeApp(tc.sv).Validate()
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%+v: got %v, want %q", tc.sv, err, tc.want)
		}
	}
}

func TestSleepingService(t *testing.T) {
	a := edgeApp(app.Service{Domains: []string{"shop.example.com"}, SleepAfter: "30m",
		Autoscale: &app.Autoscale{Min: 2, Max: 4, CPU: 70}})
	tg := AppJob(a).TaskGroups[0]
	if tg.Services[0].Meta["flotila_sleep"] != "30m" || *tg.Count == 0 || !*tg.Scaling.Enabled {
		t.Fatalf("awake: meta %v count %d", tg.Services[0].Meta, *tg.Count)
	}
	a.Sleeping = map[string]time.Time{"web": time.Now()}
	tg = AppJob(a).TaskGroups[0]
	if *tg.Count != 0 || *tg.Scaling.Min != 0 || *tg.Scaling.Enabled || *tg.Update.Canary != 0 {
		t.Fatalf("asleep: count %d scaling %+v canary %d", *tg.Count, tg.Scaling, *tg.Update.Canary)
	}
}

func TestRateLimitMeta(t *testing.T) {
	sv := app.Service{Name: "web", Port: 80, Domains: []string{"a.example.com"},
		RateLimit: &app.RateLimit{Requests: 100, Per: "1m", Paths: []string{"/api/*", "/login"}}}
	m := edgeMeta(&sv)
	if m["flotila_rate"] != "100 1m" || m["flotila_rate_paths"] != "/api/* /login" {
		t.Fatalf("meta %v", m)
	}
	sv.RateLimit.Paths = nil
	if m := edgeMeta(&sv); m["flotila_rate"] != "100 1m" || m["flotila_rate_paths"] != "" {
		t.Fatalf("no paths: %v", m)
	}
}

func TestWAFMeta(t *testing.T) {
	sv := app.Service{Name: "web", Port: 80, Domains: []string{"a.example.com"},
		WAF: &app.WAF{Mode: "block", Exclude: []int{920350, 942100}}}
	if m := edgeMeta(&sv); m["flotila_waf"] != "block 1" || m["flotila_waf_exclude"] != "920350 942100" {
		t.Fatalf("meta %v", m)
	}
	sv.WAF = &app.WAF{Mode: "detect", Paranoia: 3}
	if m := edgeMeta(&sv); m["flotila_waf"] != "detect 3" || m["flotila_waf_exclude"] != "" {
		t.Fatalf("detect: %v", m)
	}
}

func TestSignInMeta(t *testing.T) {
	sv := app.Service{Name: "web", Port: 80, Domains: []string{"a.example.com"}, SignIn: &app.SignIn{}}
	if m := edgeMeta(&sv); m["flotila_sso"] != "on" || len(m) != 1 {
		t.Fatalf("meta %v", m)
	}
}

func TestHeadersMeta(t *testing.T) {
	sv := app.Service{Name: "web", Port: 80, Domains: []string{"a.example.com"}, Headers: &app.Headers{
		Set:      map[string]string{"Cache-Control": "public, max-age=60", "X-Frame-Options": "DENY"},
		Remove:   []string{"Server", "X-Powered-By"},
		Security: &app.SecurityHeaders{IncludeSubdomains: true}}}
	m := edgeMeta(&sv)
	want := map[string]string{
		"flotila_hdr_0":      "Cache-Control public, max-age=60",
		"flotila_hdr_1":      "X-Frame-Options DENY",
		"flotila_hdr_2":      "?Referrer-Policy strict-origin-when-cross-origin",
		"flotila_hdr_3":      "?Strict-Transport-Security max-age=31536000; includeSubDomains",
		"flotila_hdr_4":      "?X-Content-Type-Options nosniff",
		"flotila_hdr_remove": "Server X-Powered-By",
	}
	if !maps.Equal(m, want) {
		t.Fatalf("meta %v", m)
	}
	// The preset drops what remove names.
	sv.Headers = &app.Headers{Remove: []string{"Strict-Transport-Security"}, Security: &app.SecurityHeaders{}}
	if m := edgeMeta(&sv); len(m) != 4 || m["flotila_hdr_remove"] != "Strict-Transport-Security" || strings.Contains(fmt.Sprint(m), "max-age") {
		t.Fatalf("meta %v", m)
	}
}

// TestHeadersTemplate renders the edge template's header block with Go's
// text/template and consul-template's functions over the meta.
func TestHeadersTemplate(t *testing.T) {
	src, err := os.ReadFile("../../deploy/jobs/edge.nomad.hcl")
	if err != nil {
		t.Fatal(err)
	}
	_, part, ok := strings.Cut(string(src), "        {{- if or $m.flotila_hdr_0 $m.flotila_hdr_remove }}")
	if !ok {
		t.Fatal("no header block in the edge template")
	}
	part, _, _ = strings.Cut(part, "            }\n        {{- end }}\n")
	tmpl := "{{ $m := . }}{{- if or $m.flotila_hdr_0 $m.flotila_hdr_remove }}" + part + "            }\n        {{- end }}\n"
	fns := template.FuncMap{
		"regexMatch":      func(re, s string) bool { return regexp.MustCompile(re).MatchString(s) },
		"regexReplaceAll": func(re, repl, s string) string { return regexp.MustCompile(re).ReplaceAllString(s, repl) },
		"split":           func(sep, s string) []string { return strings.Split(s, sep) },
	}
	tp, err := template.New("edge").Funcs(fns).Parse(tmpl)
	if err != nil {
		t.Fatal(err)
	}
	render := func(m map[string]string) string {
		var b strings.Builder
		if err := tp.Execute(&b, m); err != nil {
			t.Fatal(err)
		}
		return b.String()
	}
	sv := app.Service{Name: "web", Port: 80, Domains: []string{"a.example.com"}, Headers: &app.Headers{
		Set:      map[string]string{"Content-Security-Policy": "default-src 'self'; img-src * data:"},
		Remove:   []string{"Server", "X-Powered-By"},
		Security: &app.SecurityHeaders{FrameOptions: "DENY"}}}
	got := render(edgeMeta(&sv))
	want := `
            # Response headers (app.Headers; names and values validated by
            # the control plane: no quotes, backslashes or braces). Applied
            # as the response is written, so they replace the app's own.
            header {
              defer
              Content-Security-Policy "default-src 'self'; img-src * data:"
              ?Referrer-Policy "strict-origin-when-cross-origin"
              ?Strict-Transport-Security "max-age=31536000"
              ?X-Content-Type-Options "nosniff"
              ?X-Frame-Options "DENY"
              -Server
              -X-Powered-By
            }
`
	if got != want {
		t.Fatalf("rendered:\n%s\nwant:\n%s", got, want)
	}
	sv.Headers = &app.Headers{Remove: []string{"Server"}}
	if got := render(edgeMeta(&sv)); !strings.Contains(got, "header {\n              defer\n              -Server\n            }") {
		t.Fatalf("remove only:\n%s", got)
	}
	sv.Headers = nil
	if got := render(map[string]string{"flotila_sso": "on"}); strings.TrimSpace(got) != "" {
		t.Fatalf("without headers:\n%q", got)
	}
}
