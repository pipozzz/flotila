package server

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/store"
)

func tmplEvent() event {
	return event{Event: "deploy_failed", Name: "shop" + app.Sep + "prod" + app.Sep + "web", Project: "shop",
		Detail: "health check failing", Time: time.Date(2026, 12, 22, 10, 30, 0, 0, time.UTC), link: "https://f.example/#/events?project=shop"}
}

func TestNotifyTemplateRender(t *testing.T) {
	e := tmplEvent()
	out, err := renderNotifyTemplate(`{{.Icon}} {{upper .Kind}} in {{.Environment}}: {{.Name}} ({{.Severity}})
{{.Message}} {{date "15:04" .Time}} {{.Link}}{{if .Resolved}} resolved{{end}} {{trunc 3 .Project}}`, "webhook", e)
	if err != nil {
		t.Fatal(err)
	}
	want := "❌ DEPLOY_FAILED in prod: web (error)\nhealth check failing 10:30 https://f.example/#/events?project=shop sh…"
	if out != want {
		t.Fatalf("got %q\nwant %q", out, want)
	}
	// Through deliver: the webhook's text is the template's, the event fields stay.
	var got map[string]any
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewDecoder(r.Body).Decode(&got)
	}))
	defer ts.Close()
	c := &store.Channel{Name: "x", Kind: "webhook", URL: ts.URL, Templates: map[string]string{"default": "{{.App}} broke", "build_failed": "build {{.Name}}"}}
	if err := deliver(c, e); err != nil {
		t.Fatal(err)
	}
	if got["text"] != "shop/prod/web broke" || got["event"] != "deploy_failed" || got["detail"] != "health check failing" {
		t.Fatalf("webhook: %v", got)
	}
	e.Event = "build_failed"
	deliver(c, e)
	if got["text"] != "build web" {
		t.Fatalf("per event: %v", got)
	}
	// Digests keep their own text.
	if templateFor(c, "digest") != "" {
		t.Fatal("digest templated")
	}
}

func TestNotifyTemplateEscaping(t *testing.T) {
	e := tmplEvent()
	e.Detail = "<!channel> & <https://evil.example|click> @everyone *x*"
	// Slack: values escaped, the template's own markup kept.
	out, _ := renderNotifyTemplate("*{{.Kind}}* <https://ok.example|open> {{.Message}}", "slack", e)
	if out != "*deploy_failed* <https://ok.example|open> &lt;!channel&gt; &amp; &lt;https://evil.example|click&gt; @everyone *x*" {
		t.Fatalf("slack: %q", out)
	}
	// Discord/Mattermost: Markdown escaped, mentions broken.
	out, _ = renderNotifyTemplate("**{{.Message}}**", "discord", e)
	if strings.Contains(out, "@everyone") || !strings.Contains(out, `\*x\*`) || !strings.HasPrefix(out, "**") {
		t.Fatalf("discord: %q", out)
	}
	out, _ = renderNotifyTemplate("{{print \"@HERE\" .Kind}}", "mattermost", e)
	if strings.Contains(strings.ToLower(out), "@here") {
		t.Fatalf("mention: %q", out)
	}
	// Matrix: the whole output is text, escaped in formatted_body.
	e.custom, _ = renderNotifyTemplate("<b>{{.Kind}}</b><script>x</script>", "matrix", e)
	m := matrixMessage(e)
	if fb := m["formatted_body"].(string); strings.Contains(fb, "<script>") || strings.Contains(fb, "<b>deploy") {
		t.Fatalf("matrix: %q", fb)
	}
	// Email: no control characters, so no header injection through the subject.
	e.Detail = "x"
	out, _ = renderNotifyTemplate("subject\r{{.Kind}}\x00\nBcc: a@b.c\nbody", "email", e)
	e.custom = out
	msg := string(mailMessage(&store.Channel{From: "f@x.y", To: []string{"t@x.y"}}, e))
	hdrs, _, _ := strings.Cut(msg, "\r\n\r\n")
	if strings.Contains(hdrs, "Bcc") || strings.Contains(out, "\r") || strings.Contains(out, "\x00") {
		t.Fatalf("email headers: %q", hdrs)
	}
	// A template cannot change the destination: the URL is the channel's.
	var hits atomic.Int32
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits.Add(1) }))
	defer ts.Close()
	c := &store.Channel{Name: "x", Kind: "slack", URL: ts.URL, Templates: map[string]string{"default": "https://attacker.example {{.Kind}}"}}
	if err := deliver(c, e); err != nil || hits.Load() != 1 {
		t.Fatalf("destination: %v %d", err, hits.Load())
	}
}

func TestNotifyTemplateRefusals(t *testing.T) {
	e := tmplEvent()
	for src, want := range map[string]string{
		`{{call .Kind}}`:                    `"call" is not allowed`,
		`{{printf "%0999999999d" 1}}`:       `"printf" is not allowed`,
		`{{html .Kind}}`:                    `"html" is not allowed`,
		`{{slice .Kind 1}}`:                 `"slice" is not allowed`,
		`{{range 1000000000}}x{{end}}`:      "range is not allowed",
		`{{define "a"}}x{{end}}{{.Kind}}`:   "define and block",
		`{{block "a" .}}x{{end}}`:           "define and block",
		`{{template "t"}}`:                  "template is not allowed",
		`{{.Nope}}`:                         `no entry for key "Nope"`,
		`{{.Kind.Method}}`:                  "",
		`{{if .Kind}}{{_esc .Kind}}{{end}}`: `"_esc" is not allowed`,
		"   ":                               "empty",
		`{{replace "" "x" .Kind}}`:          "empty old string",
		`{{$a := print .Text .Text .Text .Text}}{{$b := print $a $a $a $a}}{{$c := print $b $b $b $b}}{{$d := print $c $c $c $c}}{{print $d $d $d $d}}`: "longer than",
		strings.Repeat("x", tmplMaxBytes+1):        "longer than",
		`{{date "2006" .Time "../../etc/passwd"}}`: "unknown time zone",
	} {
		if _, err := renderNotifyTemplate(src, "slack", e); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%.60q: %v, want %q", src, err, want)
		}
	}
	// Output cap: the text is cut by the writer, not after the fact.
	if _, err := renderNotifyTemplate(strings.Repeat("{{.Text}}", 400), "webhook", e); err == nil || !strings.Contains(err.Error(), "longer than") {
		t.Errorf("output cap: %v", err)
	}
	// Falls back to the built-in text on a render error.
	c := &store.Channel{Name: "x", Kind: "webhook", Templates: map[string]string{"default": "{{index .Kind 99}}"}}
	if got := applyTemplate(c, e); got.custom != "" || got.text() != e.builtinText() {
		t.Fatalf("fallback: %q", got.text())
	}
	// Saving: keys, count, sample checks.
	for _, tc := range []struct {
		tmpl map[string]string
		want string
	}{
		{map[string]string{"nope": "x"}, `"nope" is not an event`},
		{map[string]string{"default": "{{.Projekt}}"}, "templates.default: "},
		{map[string]string{"deploy_failed": "{{call .Kind}}"}, "templates.deploy_failed"},
	} {
		c := &store.Channel{Kind: "slack", Templates: tc.tmpl}
		if err := checkTemplates(c); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%v: %v", tc.tmpl, err)
		}
	}
	many := map[string]string{}
	for _, k := range tmplKeys()[:tmplMaxCount+1] {
		many[k] = "x"
	}
	if err := checkTemplates(&store.Channel{Kind: "slack", Templates: many}); err == nil {
		t.Error("too many templates accepted")
	}
	ok := &store.Channel{Kind: "slack", Templates: map[string]string{"default": "{{.Title}}", "build_failed": " "}}
	if err := checkTemplates(ok); err != nil || len(ok.Templates) != 1 {
		t.Fatalf("valid: %v %v", err, ok.Templates)
	}
}

// fakeVars is a Nomad Variables API in memory (Peek, Create, Delete).
func fakeVars(t *testing.T) (*api.Client, func()) {
	var mu sync.Mutex
	vars := map[string]*api.Variable{}
	var idx uint64
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.URL.Path == "/v1/vars" { // PrefixList
			out := []api.VariableMetadata{}
			for p, v := range vars {
				if strings.HasPrefix(p, r.URL.Query().Get("prefix")) {
					out = append(out, api.VariableMetadata{Path: p, ModifyIndex: v.ModifyIndex})
				}
			}
			json.NewEncoder(w).Encode(out)
			return
		}
		path := strings.TrimPrefix(r.URL.Path, "/v1/var/")
		switch r.Method {
		case "GET":
			v, ok := vars[path]
			if !ok {
				http.NotFound(w, r)
				return
			}
			json.NewEncoder(w).Encode(v)
		case "PUT":
			var v api.Variable
			json.NewDecoder(r.Body).Decode(&v)
			if cas := r.URL.Query().Get("cas"); cas != "" { // check-and-set
				cur := vars[path]
				if (cas == "0" && cur != nil) || (cas != "0" && (cur == nil || fmt.Sprint(cur.ModifyIndex) != cas)) {
					w.WriteHeader(http.StatusConflict)
					if cur == nil {
						cur = &api.Variable{}
					}
					json.NewEncoder(w).Encode(cur)
					return
				}
			}
			idx++
			v.Path, v.ModifyIndex = path, idx
			vars[path] = &v
			json.NewEncoder(w).Encode(v)
		case "DELETE":
			delete(vars, path)
		}
	}))
	c, err := api.NewClient(&api.Config{Address: ts.URL})
	if err != nil {
		t.Fatal(err)
	}
	return c, ts.Close
}

func TestNotifyTemplateAPI(t *testing.T) {
	nc, done := fakeVars(t)
	defer done()
	s := &Server{nomad: nc, store: store.New(nc)}
	var hits atomic.Int32
	var lastText atomic.Value
	hook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var m map[string]any
		json.NewDecoder(r.Body).Decode(&m)
		lastText.Store(m["text"])
		hits.Add(1)
	}))
	defer hook.Close()
	call := func(h http.HandlerFunc, method, name, body string) (int, map[string]any) {
		r := httptest.NewRequest(method, "/x", strings.NewReader(body))
		r.SetPathValue("name", name)
		w := httptest.NewRecorder()
		h(w, r)
		var m map[string]any
		b, _ := io.ReadAll(w.Body)
		json.Unmarshal(b, &m)
		return w.Code, m
	}
	// Invalid templates are refused at save, with the reason.
	code, m := call(s.putChannel, "PUT", "ops", `{"kind":"webhook","url":"`+hook.URL+`","templates":{"default":"{{range .}}{{end}}"}}`)
	if code != 422 || !strings.Contains(m["error"].(string), "range") {
		t.Fatalf("invalid: %d %v", code, m)
	}
	code, _ = call(s.putChannel, "PUT", "ops", `{"kind":"webhook","url":"`+hook.URL+`","templates":{"default":"[{{.Severity}}] {{.App}}: {{.Message}}"}}`)
	if code != 200 {
		t.Fatalf("save: %d", code)
	}
	// Omitted templates are kept; {} removes them.
	call(s.putChannel, "PUT", "ops", `{"kind":"webhook","events":["deploy_failed"]}`)
	if c, _ := s.store.GetChannel("ops"); c.Templates["default"] == "" {
		t.Fatal("templates dropped by a PUT without them")
	}
	// ... also when the kind changes (they are text, checked again).
	for _, k := range []string{"slack", "webhook"} {
		if code, _ = call(s.putChannel, "PUT", "ops", `{"kind":"`+k+`","url":"`+hook.URL+`","events":["deploy_failed"]}`); code != 200 {
			t.Fatalf("kind %s: %d", k, code)
		}
		if c, _ := s.store.GetChannel("ops"); c.Templates["default"] == "" {
			t.Fatalf("templates dropped by a kind change to %s", k)
		}
	}
	// Preview: sample data, nothing sent.
	code, m = call(s.previewTemplate, "POST", "ops", `{"event":"deploy_failed"}`)
	if code != 200 || m["text"] != "[error] shop/production/web: web: health check failing for 2 minutes (exit code 1)" || m["templated"] != true || hits.Load() != 0 {
		t.Fatalf("preview: %d %v hits %d", code, m, hits.Load())
	}
	// An unsaved template with an error: the error and the built-in text.
	code, m = call(s.previewTemplate, "POST", "ops", `{"event":"service_down","template":"{{.Nope}}"}`)
	if code != 200 || m["error"] == nil || m["templated"] != false || !strings.Contains(m["text"].(string), "service down") {
		t.Fatalf("preview error: %d %v", code, m)
	}
	if code, _ = call(s.previewTemplate, "POST", "ops", `{"event":"nope"}`); code != 422 {
		t.Fatalf("unknown event: %d", code)
	}
	// A channel not saved yet: preview with its kind, no send.
	if code, m = call(s.previewTemplate, "POST", "new", `{"kind":"slack","template":"{{.Kind}} <x>"}`); code != 200 || m["text"] != "deploy_failed <x>" {
		t.Fatalf("unsaved: %d %v", code, m)
	}
	if code, _ = call(s.previewTemplate, "POST", "new", `{"kind":"slack","send":true}`); code != 404 {
		t.Fatalf("send unsaved: %d", code)
	}
	// Send: to the channel's own URL, then rate limited.
	code, m = call(s.previewTemplate, "POST", "ops", `{"event":"deploy_failed","send":true}`)
	if code != 200 || m["sent"] != true || hits.Load() != 1 || !strings.HasPrefix(lastText.Load().(string), "[error] shop/production/web") {
		t.Fatalf("send: %d %v hits %d", code, m, hits.Load())
	}
	if code, _ = call(s.previewTemplate, "POST", "ops", `{"send":true}`); code != 429 || hits.Load() != 1 {
		t.Fatalf("rate limit: %d", code)
	}
	code, _ = call(s.putChannel, "PUT", "ops", `{"kind":"webhook","templates":{}}`)
	if c, _ := s.store.GetChannel("ops"); code != 200 || c.Templates != nil {
		t.Fatalf("remove: %d %v", code, c.Templates)
	}
	// Admin only.
	src, _ := os.ReadFile("server.go")
	if !strings.Contains(string(src), `"POST /api/notifications/{name}/preview", s.need(A, s.previewTemplate)`) {
		t.Fatal("preview route not admin")
	}
}

// The channel is one Nomad variable: templates that fit 20 × 4 KiB but
// grow past 64 KiB once JSON-encoded (<, >, & as <) are refused at
// save instead of failing in the store.
func TestNotifyTemplateTotalSize(t *testing.T) {
	src := strings.Repeat("<", 4000) + "{{.Kind}}"
	tm := map[string]string{"default": src}
	for _, ev := range notifyEvents[:12] {
		tm[ev] = src
	}
	c := &store.Channel{Kind: "webhook", Templates: tm}
	if err := checkTemplates(c); err == nil || !strings.Contains(err.Error(), "together") {
		t.Fatalf("total: %v", err)
	}
	c = &store.Channel{Kind: "webhook", Templates: map[string]string{"default": src}}
	if err := checkTemplates(c); err != nil {
		t.Fatal(err)
	}
}

// A template's long first line never makes an email header line over
// 998 bytes, and a newline in a value cannot add a header.
func TestNotifyTemplateMailSubject(t *testing.T) {
	for _, title := range []string{strings.Repeat("a", 5000), strings.Repeat("ž", 3000)} {
		e := event{Event: "deploy_failed", Time: time.Now(), custom: title + "\nBcc: x@evil"}
		m := string(mailMessage(&store.Channel{From: "f@x", To: []string{"t@x"}}, e))
		head, _, _ := strings.Cut(m, "\r\n\r\n")
		for _, l := range strings.Split(head, "\r\n") {
			if len(l) > 998 {
				t.Fatalf("header line of %d bytes", len(l))
			}
			if strings.HasPrefix(l, "Bcc") {
				t.Fatal("header injected")
			}
		}
	}
}

// A link printed into a Markdown channel stays a working URL; anything
// that could mask a link or mention someone is still escaped.
func TestNotifyTemplateMarkdownLinks(t *testing.T) {
	for in, want := range map[string]string{
		"https://f.example/#/events?project=shop": "https://f.example/#/events?project=shop",
		"https://f.example/ack/0123abcd":          "https://f.example/ack/0123abcd",
		"https://f.example/x)[a](https://evil)":   `https://f.example/x\)\[a\]\(https://evil\)`,
		"https://f.example/ @everyone":            "https://f.example/ @\u200beveryone",
		"https://f.example/*bold*":                `https://f.example/\*bold\*`,
		"see https://f.example/#x":                `see https://f.example/\#x`,
		"javascript:alert(1)":                     `javascript:alert\(1\)`,
	} {
		if got := escapeMarkdown(in); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}

// Chat APIs with a length limit get the text cut to fit.
func TestNotifyTemplateChatLimits(t *testing.T) {
	var got atomic.Value
	hook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var m map[string]string
		json.NewDecoder(r.Body).Decode(&m)
		got.Store(m["content"])
	}))
	defer hook.Close()
	e := tmplEvent()
	e.custom = strings.Repeat("x", 8000)
	if err := deliver(&store.Channel{Kind: "discord", URL: hook.URL}, e); err != nil {
		t.Fatal(err)
	}
	if n := len([]rune(got.Load().(string))); n > 2000 {
		t.Fatalf("discord content of %d characters", n)
	}
}
