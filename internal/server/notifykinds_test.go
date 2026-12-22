package server

import (
	"bufio"
	"encoding/base64"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/pipozzz/flotila/internal/store"
)

// fakeSMTP is a plain-text SMTP server that keeps what it receives.
type fakeSMTP struct {
	ln   net.Listener
	mu   sync.Mutex
	msgs []smtpMsg
	// Fail answers RCPT with this reply when set (e.g. "550 no such user").
	Fail string
}

type smtpMsg struct {
	From, Auth string
	To         []string
	Data       string
}

func newFakeSMTP(t *testing.T, addr string) *fakeSMTP {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeSMTP{ln: ln}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go f.serve(c)
		}
	}()
	return f
}

func (f *fakeSMTP) Port() int { return f.ln.Addr().(*net.TCPAddr).Port }

func (f *fakeSMTP) Messages() []smtpMsg {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]smtpMsg(nil), f.msgs...)
}

func (f *fakeSMTP) serve(c net.Conn) {
	defer c.Close()
	r := bufio.NewReader(c)
	say := func(s string) { _, _ = io.WriteString(c, s+"\r\n") }
	say("220 fake ESMTP")
	var m smtpMsg
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return
		}
		line = strings.TrimRight(line, "\r\n")
		cmd := strings.ToUpper(line)
		switch {
		case strings.HasPrefix(cmd, "EHLO"), strings.HasPrefix(cmd, "HELO"):
			say("250-fake")
			say("250 AUTH PLAIN")
		case strings.HasPrefix(cmd, "AUTH PLAIN"):
			b, _ := base64.StdEncoding.DecodeString(strings.TrimSpace(line[len("AUTH PLAIN"):]))
			m.Auth = strings.ReplaceAll(string(b), "\x00", "|")
			say("235 ok")
		case strings.HasPrefix(cmd, "MAIL FROM:"):
			m.From = strings.Trim(line[len("MAIL FROM:"):], "<> ")
			say("250 ok")
		case strings.HasPrefix(cmd, "RCPT TO:"):
			f.mu.Lock()
			fail := f.Fail
			f.mu.Unlock()
			if fail != "" {
				say(fail)
				continue
			}
			m.To = append(m.To, strings.Trim(line[len("RCPT TO:"):], "<> "))
			say("250 ok")
		case cmd == "DATA":
			say("354 go on")
			var b strings.Builder
			for {
				l, err := r.ReadString('\n')
				if err != nil {
					return
				}
				if l == ".\r\n" {
					break
				}
				b.WriteString(l)
			}
			m.Data = b.String()
			f.mu.Lock()
			f.msgs = append(f.msgs, m)
			f.mu.Unlock()
			m = smtpMsg{}
			say("250 queued")
		case cmd == "QUIT":
			say("221 bye")
			return
		default:
			say("250 ok")
		}
	}
}

func TestEmailChannel(t *testing.T) {
	f := newFakeSMTP(t, "127.0.0.1:0")
	c := &store.Channel{Name: "mail", Kind: "email", Host: "127.0.0.1", Port: f.Port(), TLS: "none",
		User: "bot", Password: "s3cret", From: "flotila@example.com", To: []string{"ops@example.com", "dev@example.com"}}
	if err := checkChannel(c); err != nil {
		t.Fatal(err)
	}
	e := event{Event: "deploy_failed", Name: "shop--production--web", Project: "shop", Detail: "health checks failed", Time: time.Now()}
	if err := deliver(c, e); err != nil {
		t.Fatal(err)
	}
	ms := f.Messages()
	if len(ms) != 1 {
		t.Fatalf("messages: %v", ms)
	}
	m := ms[0]
	if m.From != "flotila@example.com" || strings.Join(m.To, ",") != "ops@example.com,dev@example.com" || m.Auth != "|bot|s3cret" {
		t.Fatalf("envelope: %+v", m)
	}
	for _, want := range []string{"Subject: =?utf-8?q?", "deploy_failed", "health checks failed", "Project: shop", "To: ops@example.com, dev@example.com"} {
		if !strings.Contains(m.Data, want) {
			t.Errorf("no %q in\n%s", want, m.Data)
		}
	}
	// A permanent failure is not retried.
	f.mu.Lock()
	f.Fail = "550 no such user"
	f.mu.Unlock()
	start := time.Now()
	if err := deliver(c, e); err == nil || !strings.Contains(err.Error(), "550") || time.Since(start) > time.Second {
		t.Fatalf("550: %v after %s", err, time.Since(start))
	}
	// STARTTLS is the default and refused when the server lacks it.
	c.TLS = "starttls"
	if err := deliver(c, e); err == nil || !strings.Contains(err.Error(), "STARTTLS") {
		t.Fatalf("starttls: %v", err)
	}
}

func TestCheckChannel(t *testing.T) {
	ok := &store.Channel{Kind: "email", Host: "smtp.example.com", User: "u", Password: "p", From: "a@example.com", To: []string{"b@example.com"}, URL: "x"}
	if err := checkChannel(ok); err != nil || ok.Port != 587 || ok.TLS != "starttls" || ok.URL != "" {
		t.Fatalf("defaults: %v %+v", err, ok)
	}
	for _, c := range []store.Channel{
		{Kind: "email", Host: "smtp.example.com", From: "a@example.com"},
		{Kind: "email", Host: "smtp.example.com", From: "Ops <a@example.com>", To: []string{"b@example.com"}},
		{Kind: "email", Host: "smtp.example.com", From: "a@example.com", To: []string{"b@example.com"}, User: "u"},
		{Kind: "email", Host: "bad host", From: "a@example.com", To: []string{"b@example.com"}},
		{Kind: "email", Host: "smtp.example.com", TLS: "ssl", From: "a@example.com", To: []string{"b@example.com"}},
		{Kind: "ntfy", Topic: "a b"},
		{Kind: "ntfy", URL: "ftp://x", Topic: "alerts"},
		{Kind: "teams", URL: "http://example.com/hook"},
		{Kind: "pagerduty", Token: "short"},
		{Kind: "mattermost", URL: "http://chat.example.com/hooks/x"},
		{Kind: "googlechat", URL: "https://user:pw@chat.googleapis.com/v1/spaces/x/messages"},
		{Kind: "gotify", URL: "http://gotify.example.com", Token: "Abc.def123456"},
		{Kind: "gotify", URL: "http://8.8.8.8", Token: "Abc.def123456"},
		{Kind: "gotify", URL: "https://gotify.example.com?x=1", Token: "Abc.def123456"},
		{Kind: "gotify", URL: "https://gotify.example.com", Token: "x y"},
		{Kind: "pushover", Token: strings.Repeat("a", 30), User: "short"},
		{Kind: "pushover", Token: "short", User: strings.Repeat("u", 30)},
		{Kind: "pushover", Token: strings.Repeat("a", 30), User: strings.Repeat("u", 30), Retry: 10},
		{Kind: "pushover", Token: strings.Repeat("a", 30), User: strings.Repeat("u", 30), Retry: 600, Expire: 300},
	} {
		if err := checkChannel(&c); err == nil {
			t.Errorf("accepted %+v", c)
		}
	}
	for _, u := range []string{"http://10.0.0.5:8080/", "http://192.168.1.2", "http://127.0.0.1:9", "http://[fd00::1]", "http://100.101.102.103",
		"http://gotify", "http://gotify.lan", "http://gotify.service.consul", "https://gotify.example.com/sub/"} {
		g := &store.Channel{Kind: "gotify", URL: u, Token: "AbC.dEf-12_345", Chat: "x"}
		if err := checkChannel(g); err != nil || strings.HasSuffix(g.URL, "/") || g.Chat != "" {
			t.Errorf("gotify %s: %v %+v", u, err, g)
		}
	}
	po := &store.Channel{Kind: "pushover", Token: strings.Repeat("a", 30), User: strings.Repeat("u", 30), Host: "x", URL: "y"}
	if err := checkChannel(po); err != nil || po.Retry != 60 || po.Expire != 3600 || po.User == "" || po.Host != "" || po.URL != "" {
		t.Fatalf("pushover: %v %+v", err, po)
	}
	n := &store.Channel{Kind: "ntfy", Topic: "flotila-ops", Host: "x", To: []string{"y"}, Retry: 60}
	if err := checkChannel(n); err != nil || n.URL != "https://ntfy.sh" || n.Host != "" || n.To != nil || n.Retry != 0 {
		t.Fatalf("ntfy: %v %+v", err, n)
	}
}

func TestHTTPChannels(t *testing.T) {
	type req struct {
		Path, Auth string
		Body       map[string]any
	}
	var got []req
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var b map[string]any
		_ = json.NewDecoder(r.Body).Decode(&b)
		got = append(got, req{r.URL.Path, r.Header.Get("Authorization"), b})
		w.WriteHeader(202)
	}))
	defer srv.Close()
	old := pagerDutyURL
	pagerDutyURL = srv.URL
	defer func() { pagerDutyURL = old }()
	now := time.Now()

	ntfy := &store.Channel{Kind: "ntfy", URL: srv.URL + "/", Topic: "ops", Token: "tk_1"}
	if err := checkChannel(ntfy); err != nil {
		t.Fatal(err)
	}
	if err := deliver(ntfy, event{Event: "node_down", Name: "n1", Detail: "no heartbeat", Time: now}); err != nil {
		t.Fatal(err)
	}
	g := got[0]
	if g.Path != "" && g.Path != "/" || g.Auth != "Bearer tk_1" || g.Body["topic"] != "ops" || g.Body["priority"] != 5.0 || g.Body["message"] != "no heartbeat" {
		t.Fatalf("ntfy: %+v", g)
	}

	teams := &store.Channel{Kind: "teams", URL: srv.URL + "/workflows/1"}
	if err := deliver(teams, event{Event: "build_failed", Name: "shop--production--web", Project: "shop", Time: now}); err != nil {
		t.Fatal(err)
	}
	if b, _ := json.Marshal(got[1].Body); got[1].Path != "/workflows/1" || !strings.Contains(string(b), `"AdaptiveCard"`) || !strings.Contains(string(b), "build failed") {
		t.Fatalf("teams: %s", b)
	}

	pd := &store.Channel{Kind: "pagerduty", Token: strings.Repeat("a", 32)}
	if err := checkChannel(pd); err != nil {
		t.Fatal(err)
	}
	fire := event{Event: "service_down", Name: "shop--production--web", Project: "shop", alertKey: "service_down/shop--production--web/web", Time: now}
	clear := fire
	clear.Resolved = true
	for _, e := range []event{fire, clear, {Event: "deploy_succeeded", Name: "x", Time: now}, {Event: "test", Time: now}} {
		if err := deliver(pd, e); err != nil {
			t.Fatal(err)
		}
	}
	pds := got[2:]
	if len(pds) != 5 {
		t.Fatalf("pagerduty requests: %+v", pds)
	}
	key := "flotila/service_down/shop--production--web/web"
	if pds[0].Path != "/v2/enqueue" || pds[0].Body["event_action"] != "trigger" || pds[0].Body["dedup_key"] != key ||
		pds[0].Body["payload"].(map[string]any)["severity"] != "critical" || pds[0].Body["routing_key"] != pd.Token {
		t.Fatalf("trigger: %+v", pds[0])
	}
	if pds[1].Body["event_action"] != "resolve" || pds[1].Body["dedup_key"] != key || pds[1].Body["payload"] != nil {
		t.Fatalf("resolve: %+v", pds[1])
	}
	if pds[2].Path != "/v2/change/enqueue" {
		t.Fatalf("change: %+v", pds[2])
	}
	if pds[3].Body["event_action"] != "trigger" || pds[4].Body["event_action"] != "resolve" || pds[3].Body["dedup_key"] != pds[4].Body["dedup_key"] {
		t.Fatalf("test: %+v %+v", pds[3], pds[4])
	}
}

func TestMoreChannels(t *testing.T) {
	type req struct {
		Path string
		Hdr  http.Header
		Body map[string]any
	}
	var mu sync.Mutex
	var got []req
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var b map[string]any
		_ = json.NewDecoder(r.Body).Decode(&b)
		mu.Lock()
		got = append(got, req{r.URL.Path, r.Header, b})
		mu.Unlock()
		w.WriteHeader(200)
	}))
	defer srv.Close()
	old := pushoverURL
	pushoverURL = srv.URL
	defer func() { pushoverURL = old }()
	now := time.Now()
	last := func() req { mu.Lock(); defer mu.Unlock(); return got[len(got)-1] }
	fail := event{Event: "deploy_failed", Name: "shop--production--web", Project: "shop", Detail: "health check failed", Time: now}

	mm := &store.Channel{Kind: "mattermost", URL: srv.URL + "/hooks/abc"}
	if err := deliver(mm, fail); err != nil {
		t.Fatal(err)
	}
	if g := last(); g.Path != "/hooks/abc" || g.Body["username"] != "flotila" ||
		!strings.HasPrefix(g.Body["text"].(string), "**❌ flotila: deploy failed: shop/production/web**\nhealth check failed\n_deploy_failed · shop · ") {
		t.Fatalf("mattermost: %+v", g)
	}

	gc := &store.Channel{Kind: "googlechat", URL: srv.URL + "/v1/spaces/AAA/messages"}
	if err := deliver(gc, fail); err != nil {
		t.Fatal(err)
	}
	if g := last(); g.Path != "/v1/spaces/AAA/messages" || g.Body["text"] != "*❌ flotila: deploy failed: shop/production/web*\nhealth check failed\nProject: shop" {
		t.Fatalf("googlechat: %+v", g)
	}

	gf := &store.Channel{Kind: "gotify", URL: srv.URL + "/", Token: "AbcDef.12345"}
	if err := checkChannel(gf); err != nil {
		t.Fatal(err)
	}
	if err := deliver(gf, event{Event: "node_down", Name: "n1", Detail: "no heartbeat", Time: now}); err != nil {
		t.Fatal(err)
	}
	if g := last(); g.Path != "/message" || g.Hdr.Get("X-Gotify-Key") != "AbcDef.12345" || g.Body["priority"] != 9.0 || g.Body["message"] != "no heartbeat" {
		t.Fatalf("gotify: %+v", g)
	}
	if err := deliver(gf, event{Event: "test", Detail: "works", Time: now}); err != nil {
		t.Fatal(err)
	}
	if g := last(); g.Body["priority"] != 5.0 {
		t.Fatalf("gotify test: %+v", g)
	}

	po := &store.Channel{Kind: "pushover", Token: strings.Repeat("a", 30), User: strings.Repeat("u", 30)}
	if err := checkChannel(po); err != nil {
		t.Fatal(err)
	}
	fire := event{Event: "service_down", Name: "shop--production--web", Project: "shop", alertKey: "service_down/shop--production--web/web",
		AckURL: "https://flotila.example.com/ack/x", Time: now}
	if err := deliver(po, fire); err != nil {
		t.Fatal(err)
	}
	g := last()
	tag := pushoverTag(fire)
	if g.Path != "/1/messages.json" || g.Body["priority"] != 2.0 || g.Body["retry"] != 60.0 || g.Body["expire"] != 3600.0 ||
		g.Body["tags"] != tag || g.Body["user"] != po.User || g.Body["token"] != po.Token || g.Body["url"] != fire.AckURL {
		t.Fatalf("pushover emergency: %+v", g)
	}
	n := len(got)
	clear := fire
	clear.Resolved, clear.AckURL = true, ""
	if err := deliver(po, clear); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	cancel, resolved := got[n], got[n+1]
	mu.Unlock()
	if cancel.Path != "/1/receipts/cancel_by_tag/"+tag+".json" || cancel.Body["token"] != po.Token {
		t.Fatalf("pushover cancel: %+v", cancel)
	}
	if resolved.Body["priority"] != -1.0 || resolved.Body["tags"] != nil || resolved.Body["retry"] != nil {
		t.Fatalf("pushover resolved: %+v", resolved)
	}
	for _, c := range []struct {
		e    event
		prio float64
	}{{fail, 1}, {event{Event: "db_failover", Name: "x", Time: now}, 1}, {event{Event: "memory_high", Name: "x", Time: now}, 0},
		{event{Event: "deploy_succeeded", Name: "x", Time: now}, -1}, {event{Event: "test", Time: now}, 0}} {
		if err := deliver(po, c.e); err != nil {
			t.Fatal(err)
		}
		if g := last(); g.Body["priority"] != c.prio || g.Body["tags"] != nil {
			t.Errorf("pushover %s: %+v", c.e.Event, g.Body)
		}
	}
	long := event{Event: "digest", Name: "weekly", Detail: strings.Repeat("é", 2000), Time: now}
	if err := deliver(po, long); err != nil {
		t.Fatal(err)
	}
	if m := last().Body["message"].(string); utf8.RuneCountInString(m) != 1024 || !strings.HasSuffix(m, "…") {
		t.Fatalf("pushover message length %d", utf8.RuneCountInString(m))
	}
	for _, c := range []*store.Channel{mm, gc, gf, po} {
		b, _ := json.Marshal(viewChannel(c))
		if strings.Contains(string(b), "hooks/abc") || strings.Contains(string(b), "spaces/AAA") || strings.Contains(string(b), "AbcDef") || strings.Contains(string(b), "aaaaaaaaaa") {
			t.Errorf("secret in the view: %s", b)
		}
	}
	if v := viewChannel(gf); v.URL != srv.URL || !v.HasToken {
		t.Errorf("gotify view: %+v", v)
	}
}

func TestMatrixOpsgenieChannels(t *testing.T) {
	type req struct {
		Method, Path, Query string
		Hdr                 http.Header
		Body                map[string]any
	}
	var mu sync.Mutex
	var got []req
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var b map[string]any
		_ = json.NewDecoder(r.Body).Decode(&b)
		mu.Lock()
		got = append(got, req{r.Method, r.URL.EscapedPath(), r.URL.RawQuery, r.Header, b})
		mu.Unlock()
		w.WriteHeader(202)
	}))
	defer srv.Close()
	old := opsgenieURLs
	opsgenieURLs = map[string]string{"us": srv.URL + "/us", "eu": srv.URL + "/eu"}
	defer func() { opsgenieURLs = old }()
	reqs := func() []req { mu.Lock(); defer mu.Unlock(); return append([]req(nil), got...) }
	now := time.Now()

	// Validation.
	for _, c := range []store.Channel{
		{Kind: "matrix", URL: "http://matrix.example.org", Chat: "!abc:example.org", Token: "syt_abcdefgh"},
		{Kind: "matrix", URL: "https://matrix.example.org", Chat: "#ops:example.org", Token: "syt_abcdefgh"},
		{Kind: "matrix", URL: "https://matrix.example.org", Chat: "!abc:example.org", Token: "has space"},
		{Kind: "matrix", URL: "https://matrix.example.org?x=1", Chat: "!abc:example.org", Token: "syt_abcdefgh"},
		{Kind: "opsgenie", Token: "not-a-uuid"},
		{Kind: "opsgenie", Token: "0b2a8c1e-3f4d-4e5a-9b6c-7d8e9f0a1b2c", Region: "asia"},
	} {
		if err := checkChannel(&c); err == nil {
			t.Errorf("accepted %+v", c)
		}
	}
	mx := &store.Channel{Kind: "matrix", URL: srv.URL + "/", Chat: " !AbCd:example.org ", Token: "syt_bot_token.1", Topic: "x", Region: "eu"}
	if err := checkChannel(mx); err != nil || strings.HasSuffix(mx.URL, "/") || mx.Chat != "!AbCd:example.org" || mx.Topic != "" || mx.Region != "" {
		t.Fatalf("matrix: %v %+v", err, mx)
	}
	for _, room := range []string{"!AbCd:example.org:8448", "!31hneApxJ_1o-63DmFrpeqnkFfWppnzWso1JvH3ogLM"} {
		if err := checkChannel(&store.Channel{Kind: "matrix", URL: "http://synapse.lan:8008", Chat: room, Token: "syt_abcdefgh"}); err != nil {
			t.Errorf("matrix room %s: %v", room, err)
		}
	}
	og := &store.Channel{Kind: "opsgenie", Token: "0b2a8c1e-3f4d-4e5a-9b6c-7d8e9f0a1b2c", URL: "x", Chat: "y", User: "z"}
	if err := checkChannel(og); err != nil || og.Region != "us" || og.URL != "" || og.Chat != "" || og.User != "" {
		t.Fatalf("opsgenie: %v %+v", err, og)
	}

	// Matrix: PUT with the token, a stable transaction ID, HTML escaped.
	fail := event{Event: "deploy_failed", Name: "shop--production--web", Project: "shop", Detail: "health <check> failed\nexit 1", Time: now}
	if err := deliver(mx, fail); err != nil {
		t.Fatal(err)
	}
	if err := deliver(mx, fail); err != nil {
		t.Fatal(err)
	}
	g := reqs()
	prefix := "/_matrix/client/v3/rooms/%21AbCd:example.org/send/m.room.message/flotila-"
	if g[0].Method != "PUT" || !strings.HasPrefix(g[0].Path, prefix) || g[0].Hdr.Get("Authorization") != "Bearer syt_bot_token.1" ||
		g[0].Body["msgtype"] != "m.text" || g[0].Body["format"] != "org.matrix.custom.html" ||
		!strings.HasPrefix(g[0].Body["body"].(string), "❌ flotila: deploy failed: shop/production/web\nhealth <check> failed") ||
		!strings.HasPrefix(g[0].Body["formatted_body"].(string), "<strong>❌ flotila: deploy failed: shop/production/web</strong><br>health &lt;check&gt; failed<br>exit 1<br><em>deploy_failed · shop · ") {
		t.Fatalf("matrix: %+v", g[0])
	}
	if g[1].Path != g[0].Path {
		t.Fatalf("matrix txn of the same event differs: %s %s", g[0].Path, g[1].Path)
	}
	if err := deliver(mx, event{Event: "deploy_succeeded", Name: "x", Time: now}); err != nil {
		t.Fatal(err)
	}
	if err := deliver(mx, event{Event: "test", Time: now}); err != nil {
		t.Fatal(err)
	}
	g = reqs()
	if g[2].Body["msgtype"] != "m.notice" || g[3].Body["msgtype"] != "m.text" || g[2].Path == g[0].Path {
		t.Fatalf("matrix msgtypes: %+v %+v", g[2], g[3])
	}

	// Opsgenie: an alert creates and its resolution closes by alias.
	n := len(g)
	fire := event{Event: "service_down", Name: "shop--production--web", Project: "shop", alertKey: "service_down/shop--production--web/web", Rule: "r1", Time: now}
	clear := fire
	clear.Resolved = true
	for _, e := range []event{fire, clear, {Event: "memory_high", Name: "x", Time: now}, fail, {Event: "test", Time: now}} {
		if err := deliver(og, e); err != nil {
			t.Fatal(err)
		}
	}
	g = reqs()[n:]
	if len(g) != 6 {
		t.Fatalf("opsgenie requests: %+v", g)
	}
	alias := "flotila:service_down:shop--production--web:web"
	if g[0].Method != "POST" || g[0].Path != "/us/v2/alerts" || g[0].Hdr.Get("Authorization") != "GenieKey "+og.Token ||
		g[0].Body["alias"] != alias || g[0].Body["priority"] != "P1" || g[0].Body["entity"] != "shop/production/web" ||
		g[0].Body["details"].(map[string]any)["rule"] != "r1" || g[0].Body["source"] != "flotila" {
		t.Fatalf("opsgenie create: %+v", g[0])
	}
	if g[1].Path != "/us/v2/alerts/"+alias+"/close" || g[1].Query != "identifierType=alias" || g[1].Body["source"] != "flotila" {
		t.Fatalf("opsgenie close: %+v", g[1])
	}
	if g[2].Body["priority"] != "P3" || g[3].Body["priority"] != "P2" || g[3].Body["description"] != "health <check> failed\nexit 1" {
		t.Fatalf("opsgenie priorities: %+v %+v", g[2].Body, g[3].Body)
	}
	if g[4].Body["priority"] != "P5" || !strings.HasSuffix(g[5].Path, "/close") || !strings.Contains(g[5].Path, g[4].Body["alias"].(string)) {
		t.Fatalf("opsgenie test: %+v %+v", g[4], g[5])
	}
	og.Region = "eu"
	if err := deliver(og, fail); err != nil {
		t.Fatal(err)
	}
	if g := reqs(); g[len(g)-1].Path != "/eu/v2/alerts" {
		t.Fatalf("opsgenie eu: %+v", g[len(g)-1])
	}

	// Views: no secrets, the settings for the form.
	for _, c := range []*store.Channel{mx, og} {
		b, _ := json.Marshal(viewChannel(c))
		if strings.Contains(string(b), "syt_bot") || strings.Contains(string(b), "0b2a8c1e") {
			t.Errorf("secret in the view: %s", b)
		}
	}
	if v := viewChannel(mx); v.URL != srv.URL || v.Chat != "!AbCd:example.org" || !v.HasToken || !strings.HasPrefix(v.Target, "!AbCd:example.org on ") {
		t.Errorf("matrix view: %+v", v)
	}
	if v := viewChannel(og); v.Region != "eu" || !v.HasToken || v.Target != "Opsgenie Alert API (EU)" {
		t.Errorf("opsgenie view: %+v", v)
	}
}
