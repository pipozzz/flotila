package server

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pipozzz/flotila/internal/auth"
	"github.com/pipozzz/flotila/internal/store"
)

const testSlackSecret = "0123456789abcdef0123456789abcdef" // a fake signing secret

func slackSign(secret, ts string, body []byte) string {
	m := hmac.New(sha256.New, []byte(secret))
	m.Write([]byte("v0:" + ts + ":"))
	m.Write(body)
	return "v0=" + hex.EncodeToString(m.Sum(nil))
}

func TestVerifySlack(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	body := []byte("payload=%7B%7D")
	ts := strconv.FormatInt(now.Unix(), 10)
	h := http.Header{}
	h.Set("X-Slack-Request-Timestamp", ts)
	h.Set("X-Slack-Signature", slackSign(testSlackSecret, ts, body))
	if err := verifySlack(testSlackSecret, h, body, now); err != nil {
		t.Fatal(err)
	}
	if verifySlack("another-secret-0000000", h, body, now) == nil {
		t.Error("another secret accepted")
	}
	if verifySlack(testSlackSecret, h, append(body, 'x'), now) == nil {
		t.Error("another body accepted")
	}
	if verifySlack(testSlackSecret, h, body, now.Add(6*time.Minute)) == nil || verifySlack(testSlackSecret, h, body, now.Add(-6*time.Minute)) == nil {
		t.Error("a timestamp outside 5 minutes accepted")
	}
	h.Del("X-Slack-Request-Timestamp")
	if verifySlack(testSlackSecret, h, body, now) == nil {
		t.Error("no timestamp accepted")
	}
}

func TestSlackMessage(t *testing.T) {
	c := &store.Channel{Kind: "slack", URL: "https://hooks.slack.com/services/x"}
	e := event{Event: "approval_requested", Name: "a<b>", Detail: "x & y", approval: "abc123"}
	if _, ok := slackMessage(c, e)["blocks"]; ok {
		t.Fatal("buttons without a signing secret")
	}
	c.SigningSecret = testSlackSecret
	m := slackMessage(c, e)
	b, _ := json.Marshal(m)
	sec := m["blocks"].([]any)[0].(map[string]any)["text"].(map[string]any)["text"].(string)
	if !strings.Contains(sec, "a&lt;b&gt;") || !strings.Contains(sec, "x &amp; y") {
		t.Errorf("not escaped: %q", sec)
	}
	for _, want := range []string{`"flotila_approve"`, `"flotila_reject"`, `"abc123"`} {
		if !strings.Contains(string(b), want) {
			t.Errorf("message lacks %s: %s", want, b)
		}
	}
	if _, ok := slackMessage(c, event{Event: "deploy_failed"})["blocks"]; ok {
		t.Error("buttons on an event with nothing to do")
	}
	b, _ = json.Marshal(slackMessage(c, event{Event: "service_down", Incident: "p--x1", ackable: true}))
	if !strings.Contains(string(b), `"flotila_ack"`) {
		t.Errorf("no acknowledge button: %s", b)
	}
}

func TestSlackResponseOK(t *testing.T) {
	for raw, ok := range map[string]bool{
		"https://hooks.slack.com/actions/T1/1/x": true,
		"http://hooks.slack.com/actions/T1/1/x":  false,
		"https://hooks.slack.com:8443/x":         false,
		"https://evil.example/x":                 false,
		"https://hooks.slack.com.evil.example/x": false,
		"https://u:p@hooks.slack.com/x":          false,
	} {
		if slackResponseOK(raw) != ok {
			t.Errorf("%s: want %v", raw, ok)
		}
	}
}

func TestSlackFlow(t *testing.T) {
	s, _ := setupNomad(t)
	s.Handler()
	if err := s.store.PutSchema(&store.Schema{Version: SchemaVersion}); err != nil {
		t.Fatal(err)
	}
	for _, u := range []*auth.User{{Name: "ada", Role: auth.Deployer}, {Name: "bob", Role: auth.Admin}, {Name: "eve", Role: auth.Viewer}} {
		if err := s.store.PutUser(u); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.store.PutChannel(&store.Channel{Name: "ops", Kind: "slack", URL: "https://hooks.slack.com/services/x", SigningSecret: testSlackSecret, Events: []string{"approval_requested"}}); err != nil {
		t.Fatal(err)
	}
	if err := s.store.PutApproval(&store.Approval{ID: "ap1", Project: "p", Environment: "prod", Kind: "app", Target: "p--prod--web", Action: "update",
		Method: "PATCH", Path: "/api/apps/p--prod--web", RequestedBy: "ada", Requested: time.Now().UTC(), Status: store.ApprovalPending}); err != nil {
		t.Fatal(err)
	}

	// Slack's response_url: a fake on loopback over TLS.
	var mu sync.Mutex
	var got []map[string]any
	rs := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var m map[string]any
		json.NewDecoder(r.Body).Decode(&m)
		mu.Lock()
		got = append(got, m)
		mu.Unlock()
	}))
	defer rs.Close()
	prevHosts, prevHTTP, prevRun := slackResponseHosts, slackHTTP, slackRun
	slackResponseHosts, slackHTTP, slackRun = []string{strings.TrimPrefix(rs.URL, "https://")}, rs.Client(), func(f func()) { f() }
	defer func() { slackResponseHosts, slackHTTP, slackRun = prevHosts, prevHTTP, prevRun }()
	last := func() map[string]any {
		mu.Lock()
		defer mu.Unlock()
		if len(got) == 0 {
			return nil
		}
		m := got[len(got)-1]
		got = nil
		return m
	}

	n := 0
	send := func(secret string, form url.Values, at time.Time) *httptest.ResponseRecorder {
		n++
		form.Set("n", strconv.Itoa(n)) // every request its own signature
		body := []byte(form.Encode())
		ts := strconv.FormatInt(at.Unix(), 10)
		r := httptest.NewRequest("POST", "/hooks/slack/ops", strings.NewReader(string(body)))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.Header.Set("X-Slack-Request-Timestamp", ts)
		r.Header.Set("X-Slack-Signature", slackSign(secret, ts, body))
		w := httptest.NewRecorder()
		s.mux.ServeHTTP(w, r)
		return w
	}
	click := func(user, action, value string) *httptest.ResponseRecorder {
		p, _ := json.Marshal(map[string]any{"type": "block_actions", "team": map[string]string{"id": "T1"},
			"user": map[string]string{"id": user, "username": strings.ToLower(user), "team_id": "T1"}, "response_url": rs.URL + "/actions/T1/1/x",
			"actions": []map[string]string{{"action_id": action, "value": value}},
			"message": map[string]any{"blocks": []map[string]any{{"type": "section", "block_id": "s"}, {"type": "actions", "block_id": "flotila_actions"}}}})
		return send(testSlackSecret, url.Values{"payload": {string(p)}}, time.Now())
	}
	command := func(user, text string) string {
		w := send(testSlackSecret, url.Values{"command": {"/flotila"}, "team_id": {"T1"}, "user_id": {user}, "user_name": {"x"}, "text": {text}}, time.Now())
		if w.Code != 200 {
			t.Fatalf("command: %d %s", w.Code, w.Body)
		}
		var v map[string]string
		json.Unmarshal(w.Body.Bytes(), &v)
		return v["text"]
	}

	// Signatures and timestamps.
	if w := send("ffffffffffffffffffffffffffffffff", url.Values{"command": {"/flotila"}}, time.Now()); w.Code != 401 {
		t.Fatalf("wrong secret: %d", w.Code)
	}
	if w := send(testSlackSecret, url.Values{"command": {"/flotila"}}, time.Now().Add(-10*time.Minute)); w.Code != 401 {
		t.Fatalf("old timestamp: %d", w.Code)
	}
	r := httptest.NewRequest("POST", "/hooks/slack/nope", strings.NewReader("x"))
	w := httptest.NewRecorder()
	s.mux.ServeHTTP(w, r)
	if w.Code != 401 {
		t.Fatalf("unknown channel: %d", w.Code)
	}

	// Not linked: told how, nothing happens.
	if w := click("UBOB", "flotila_reject", "ap1"); w.Code != 200 {
		t.Fatalf("click: %d %s", w.Code, w.Body)
	}
	if m := last(); m == nil || m["response_type"] != "ephemeral" || !strings.Contains(m["text"].(string), "/flotila link") {
		t.Fatalf("unlinked: %v", m)
	}

	// Link codes: made on the Account page, single use.
	code := func(user string) string {
		w := callAs(s.createSlackCode, identity{Name: user, Via: "session"}, "POST", "/api/me/slack/code", "")
		if w.Code != 201 {
			t.Fatalf("code: %d %s", w.Code, w.Body)
		}
		var v struct{ Code string }
		json.Unmarshal(w.Body.Bytes(), &v)
		return v.Code
	}
	for _, via := range []string{"token", "session+mcp"} {
		if w := callAs(s.createSlackCode, identity{Name: "bob", Via: via}, "POST", "/api/me/slack/code", ""); w.Code != 403 {
			t.Fatalf("code through %s: %d", via, w.Code)
		}
	}
	bc := code("bob")
	if txt := command("UBOB", "link "+strings.ToLower(bc)); !strings.Contains(txt, "Linked") {
		t.Fatalf("link: %s", txt)
	}
	if txt := command("UMAL", "link "+bc); !strings.Contains(txt, "unknown, used or expired") {
		t.Fatalf("code used twice: %s", txt)
	}
	if txt := command("UBOB", "whoami"); !strings.Contains(txt, "bob") {
		t.Fatalf("whoami: %s", txt)
	}
	if txt := command("UADA", "link "+code("ada")); !strings.Contains(txt, "Linked") {
		t.Fatalf("link ada: %s", txt)
	}
	for range 5 {
		command("UMAL", "link BCDF-GHJK")
	}
	if txt := command("UMAL", "link "+code("eve")); !strings.Contains(txt, "Too many") {
		t.Fatalf("guessing not limited: %s", txt)
	}

	// The requester cannot approve her own change.
	click("UADA", "flotila_approve", "ap1")
	if m := last(); m == nil || m["response_type"] != "ephemeral" || !strings.Contains(m["text"].(string), "someone else approves") {
		t.Fatalf("own approval: %v", m)
	}
	// An admin rejects it: the message loses its buttons.
	click("UBOB", "flotila_reject", "ap1")
	m := last()
	if m == nil || m["replace_original"] != true || !strings.Contains(m["text"].(string), "Rejected by bob") {
		t.Fatalf("reject: %v", m)
	}
	if b, _ := json.Marshal(m["blocks"]); strings.Contains(string(b), "flotila_actions") {
		t.Errorf("buttons kept: %s", b)
	}
	if a, _, _ := s.store.GetApproval("ap1"); a.Status != store.ApprovalRejected || a.DecidedBy != "bob" {
		t.Fatalf("approval: %+v", a)
	}
	click("UBOB", "flotila_approve", "ap1")
	if m := last(); m == nil || m["response_type"] != "ephemeral" || !strings.Contains(m["text"].(string), "rejected") {
		t.Fatalf("decided already: %v", m)
	}

	// A replayed request is answered but not run again, on this replica or
	// another.
	p, _ := json.Marshal(map[string]any{"type": "block_actions", "user": map[string]string{"id": "UBOB", "team_id": "T1"},
		"response_url": rs.URL + "/x", "actions": []map[string]string{{"action_id": "flotila_ack", "value": "p--i1"}}})
	body := []byte(url.Values{"payload": {string(p)}}.Encode())
	ts := strconv.FormatInt(time.Now().Unix(), 10)
	for i := range 3 {
		if i == 2 { // another replica: nothing remembered in memory
			slackSeen.Lock()
			clear(slackSeen.at)
			slackSeen.Unlock()
		}
		r := httptest.NewRequest("POST", "/hooks/slack/ops", strings.NewReader(string(body)))
		r.Header.Set("X-Slack-Request-Timestamp", ts)
		r.Header.Set("X-Slack-Signature", slackSign(testSlackSecret, ts, body))
		w := httptest.NewRecorder()
		s.mux.ServeHTTP(w, r)
		if m := last(); (i == 0) != (m != nil) {
			t.Fatalf("request %d: %v", i, m)
		}
	}

	// Acknowledge an incident.
	if err := s.store.PutOncallIncident(&store.OncallIncident{ID: "p--i2", Project: "p", Event: "service_down", Detail: "down", Started: time.Now().UTC(),
		NextAt: time.Now().Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	click("UBOB", "flotila_ack", "p--i2")
	if m := last(); m == nil || !strings.Contains(m["text"].(string), "Acknowledged by bob") {
		t.Fatalf("ack: %v", m)
	}
	if in, _ := s.store.GetOncallIncident("p--i2"); in.AckedBy != "bob" {
		t.Fatalf("incident: %+v", in)
	}

	// A reset of the account's sign-ins ends its links.
	if err := s.store.PutSlackLink(&store.SlackLink{Team: "T1", SlackUser: "UADA", User: "ada", Via: "code", Gen: 0}); err != nil {
		t.Fatal(err)
	}
	ada, _ := s.store.GetUser("ada")
	ada.Gen++
	s.store.PutUser(ada)
	click("UADA", "flotila_reject", "ap1")
	if m := last(); m == nil || !strings.Contains(m["text"].(string), "link again") {
		t.Fatalf("reset account: %v", m)
	}
	if l, _ := s.store.SlackLinkOf("T1", "UADA"); l != nil {
		t.Fatal("ended link kept")
	}

	// The Account page lists and removes the links.
	w = callAs(s.getMySlack, identity{Name: "bob"}, "GET", "/api/me/slack", "")
	var v struct {
		Links    []slackLinkView
		Channels []string
	}
	json.Unmarshal(w.Body.Bytes(), &v)
	if len(v.Links) != 1 || v.Links[0].ID != "T1-UBOB" || len(v.Channels) != 1 {
		t.Fatalf("links: %s", w.Body)
	}
	unlink := func(user string) *httptest.ResponseRecorder {
		dr := httptest.NewRequest("DELETE", "/api/me/slack/links/T1-UBOB", nil)
		dr.SetPathValue("id", "T1-UBOB")
		dr = dr.WithContext(context.WithValue(dr.Context(), idKey{}, identity{Name: user}))
		w := httptest.NewRecorder()
		s.deleteMySlackLink(w, dr)
		return w
	}
	if w := unlink("ada"); w.Code != 404 {
		t.Fatalf("another user's link removed: %d", w.Code)
	}
	if w := unlink("bob"); w.Code != 204 {
		t.Fatalf("unlink: %d %s", w.Code, w.Body)
	}
	if l, _ := s.store.SlackLinkOf("T1", "UBOB"); l != nil {
		t.Fatal("link kept")
	}
}

func TestSlackEmailMatch(t *testing.T) {
	s, _ := setupNomad(t)
	for _, u := range []*auth.User{
		{Name: "ada", Role: auth.Deployer, SSO: map[string]string{"okta": "Ada@Example.com"}},
		{Name: "gh", Role: auth.Deployer, SSO: map[string]string{"github": "ada"}},
	} {
		if err := s.store.PutUser(u); err != nil {
			t.Fatal(err)
		}
	}
	confirmed := true
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer xoxb-test-token-1" {
			w.Write([]byte(`{"ok":false,"error":"invalid_auth"}`))
			return
		}
		if r.URL.Path == "/auth.test" {
			w.Write([]byte(`{"ok":true,"team_id":"T1"}`))
			return
		}
		team := "T1"
		if r.URL.Query().Get("user") == "UEXT" {
			team = "T9" // a Slack Connect user of another organisation
		} else if r.URL.Query().Get("user") != "UADA" {
			w.Write([]byte(`{"ok":false,"error":"user_not_found"}`))
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"ok": true, "user": map[string]any{"team_id": team, "is_email_confirmed": confirmed, "profile": map[string]string{"email": "ada@example.com"}}})
	}))
	defer api.Close()
	prev := slackAPI
	slackAPI = api.URL
	defer func() { slackAPI = prev }()
	c := &store.Channel{Name: "ops", Kind: "slack", SigningSecret: testSlackSecret, BotToken: "xoxb-test-token-1"}
	if u, _ := s.slackUser(c, "T1", "UADA", "ada"); u != nil {
		t.Fatal("matched without email_match")
	}
	c.EmailMatch = true
	confirmed = false
	if u, _ := s.slackUser(c, "T1", "UADA", "ada"); u != nil {
		t.Fatal("matched an unconfirmed email")
	}
	confirmed = true
	if u, _ := s.slackUser(c, "T1", "UADA", "ada"); u == nil || u.Name != "ada" {
		t.Fatalf("not matched: %v", u)
	}
	if l, _ := s.store.SlackLinkOf("T1", "UADA"); l == nil || l.Via != "sso_email" {
		t.Fatalf("link: %+v", l)
	}
	if u, _ := s.slackUser(c, "T1", "UOTHER", "x"); u != nil {
		t.Fatal("another Slack user matched")
	}
	if u, _ := s.slackUser(c, "T1", "UEXT", "x"); u != nil {
		t.Fatal("a user of another workspace matched")
	}
	if u, _ := s.slackUser(c, "T9", "UEXT", "x"); u != nil {
		t.Fatal("a click from another workspace matched")
	}
}

func TestSlackChannelSettings(t *testing.T) {
	ok := []store.Channel{{SigningSecret: testSlackSecret}, {SigningSecret: testSlackSecret, BotToken: "xoxb-1234567890-abc", EmailMatch: true}, {}}
	for _, c := range ok {
		if err := checkSlackInteractivity(&c); err != nil {
			t.Errorf("%+v: %v", c, err)
		}
	}
	bad := []store.Channel{{SigningSecret: "short"}, {SigningSecret: testSlackSecret, BotToken: "xoxp-1234567890"}, {SigningSecret: testSlackSecret, EmailMatch: true}}
	for _, c := range bad {
		if checkSlackInteractivity(&c) == nil {
			t.Errorf("%+v accepted", c)
		}
	}
}
