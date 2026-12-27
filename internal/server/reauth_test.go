package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/pipozzz/flotila/internal/auth"
	"github.com/pipozzz/flotila/internal/store"
	"github.com/pipozzz/flotila/internal/webauthn"
	"github.com/pipozzz/flotila/internal/webauthn/softauth"
)

// TestReauthRoutes: every sensitive route is a route behind need().
func TestReauthRoutes(t *testing.T) {
	src, err := os.ReadFile("server.go")
	if err != nil {
		t.Fatal(err)
	}
	re := regexp.MustCompile(`mux\.HandleFunc\("([^"]+)",\s*s\.need(?:Any|Opt)?\(`)
	routes := map[string]bool{}
	for _, m := range re.FindAllStringSubmatch(string(src), -1) {
		routes[m[1]] = true
	}
	for p := range reauthRoutes {
		if !routes[p] {
			t.Errorf("reauthRoutes names %q, which is no route behind need()", p)
		}
	}
	for _, p := range []string{"POST /api/me/tokens", "PUT /api/hardening", "GET /api/addons/{name}/credentials", "DELETE /api/projects/{project}"} {
		if _, ok := reauthRoutes[p]; !ok {
			t.Errorf("%s is not a sensitive route", p)
		}
	}
	for _, c := range []struct {
		pattern, target string
		want            bool
	}{
		{"DELETE /api/apps/{name}", "/api/apps/x", false},
		{"DELETE /api/apps/{name}", "/api/apps/x?purge=true", true},
		{"DELETE /api/addons/{name}", "/api/addons/x?purge_data=true", true},
		{"POST /api/me/tokens", "/api/me/tokens", true},
		{"GET /api/me", "/api/me", false},
	} {
		r := httptest.NewRequest("GET", c.target, nil)
		r.Pattern = c.pattern
		if got := needsReauth(r); got != c.want {
			t.Errorf("%s %s: needsReauth %v", c.pattern, c.target, got)
		}
	}
}

type reauthEnv struct {
	t      *testing.T
	s      *Server
	cookie *http.Cookie
	user   string
}

// session signs u in (a session record and its cookie).
func reauthSession(t *testing.T, s *Server, u *auth.User) *reauthEnv {
	t.Helper()
	w := httptest.NewRecorder()
	if err := s.issueSession(w, httptest.NewRequest("POST", "/api/login", nil), u, "password"); err != nil {
		t.Fatal(err)
	}
	cs := w.Result().Cookies()
	if len(cs) != 1 {
		t.Fatalf("cookies: %v", cs)
	}
	return &reauthEnv{t: t, s: s, cookie: cs[0], user: u.Name}
}

func (e *reauthEnv) call(h http.HandlerFunc, role auth.Role, pattern, method, target string, body any) *httptest.ResponseRecorder {
	var rd *strings.Reader
	if body == nil {
		rd = strings.NewReader("")
	} else {
		b, _ := json.Marshal(body)
		rd = strings.NewReader(string(b))
	}
	r := httptest.NewRequest(method, target, rd)
	r.AddCookie(e.cookie)
	r.Pattern = pattern
	w := httptest.NewRecorder()
	e.s.need(role, h)(w, r)
	return w
}

func (e *reauthEnv) sid() string {
	key, _ := e.s.sessionKey()
	sess, err := auth.VerifySession(key, e.cookie.Value, time.Now())
	if err != nil {
		e.t.Fatal(err)
	}
	return sess.ID
}

// age moves the session's sign-in and confirmation back by d, as another
// replica would see it (this replica's cache forgets it).
func (e *reauthEnv) age(d time.Duration) {
	e.t.Helper()
	id := e.sid()
	err := e.s.store.UpdateSessions(e.user, func(recs []store.SessionRec) []store.SessionRec {
		for i := range recs {
			if recs[i].ID == id {
				recs[i].Created = recs[i].Created.Add(-d)
				recs[i].ReauthAt = recs[i].ReauthAt.Add(-d)
			}
		}
		return recs
	})
	if err != nil {
		e.t.Fatal(err)
	}
	e.s.sessCache.set(e.user+"/"+id, false)
}

func (e *reauthEnv) token(name string) *httptest.ResponseRecorder {
	return e.call(e.s.createToken, auth.Viewer, "POST /api/me/tokens", "POST", "/api/me/tokens", map[string]any{"name": name})
}

func reauthCode(w *httptest.ResponseRecorder) string {
	var out struct {
		Code string `json:"code"`
	}
	json.Unmarshal(w.Body.Bytes(), &out)
	return out.Code
}

func TestReauthWindow(t *testing.T) {
	s := writableNomad(t)
	hash := auth.HashPassword("pw-123456789")
	u := &auth.User{Name: "ann", Role: auth.Admin, Hash: hash, Created: time.Now()}
	if err := s.store.PutUser(u); err != nil {
		t.Fatal(err)
	}
	e := reauthSession(t, s, u)
	// Fresh from the sign-in: allowed.
	if w := e.token("a"); w.Code != 200 {
		t.Fatalf("fresh session: %d %s", w.Code, w.Body)
	}
	// Eleven minutes later: a sensitive route asks for a confirmation,
	// others do not.
	e.age(11 * time.Minute)
	w := e.token("b")
	if w.Code != 403 || reauthCode(w) != codeReauth || !strings.Contains(w.Body.String(), `"error":"reauth_required"`) {
		t.Fatalf("old session: %d %s", w.Code, w.Body)
	}
	if w := e.call(s.listTokens, auth.Viewer, "GET /api/me/tokens", "GET", "/api/me/tokens", nil); w.Code != 200 {
		t.Fatalf("a plain route: %d %s", w.Code, w.Body)
	}
	if w := e.call(s.deleteApp, auth.Deployer, "DELETE /api/apps/{name}", "DELETE", "/api/apps/x", nil); w.Code == 403 && reauthCode(w) == codeReauth {
		t.Fatalf("a delete into the trash asked for a confirmation")
	}
	if w := e.call(s.deleteApp, auth.Deployer, "DELETE /api/apps/{name}", "DELETE", "/api/apps/x?purge=true", nil); reauthCode(w) != codeReauth {
		t.Fatalf("a purge did not ask: %d %s", w.Code, w.Body)
	}
	// The status says what to confirm with.
	w = e.call(s.getReauth, auth.Viewer, "GET /api/me/reauth", "GET", "/api/me/reauth", nil)
	var st reauthStatus
	json.Unmarshal(w.Body.Bytes(), &st)
	if w.Code != 200 || st.Minutes != defaultReauthMinutes || !st.Password || st.TOTP || st.Passkey || time.Until(st.Until) > 0 {
		t.Fatalf("status: %d %s", w.Code, w.Body)
	}
	// A wrong password does not confirm (and is in the history).
	reauth := func(body any) *httptest.ResponseRecorder {
		return e.call(s.postReauth, auth.Viewer, "POST /api/me/reauth", "POST", "/api/me/reauth", body)
	}
	if w := reauth(map[string]any{"password": "nope"}); w.Code != 401 {
		t.Fatalf("wrong password: %d %s", w.Code, w.Body)
	}
	if w := e.token("c"); w.Code != 403 {
		t.Fatalf("after a wrong password: %d", w.Code)
	}
	if w := reauth(map[string]any{"password": "pw-123456789"}); w.Code != 200 {
		t.Fatalf("reauth: %d %s", w.Code, w.Body)
	}
	if w := e.token("d"); w.Code != 200 {
		t.Fatalf("after reauth: %d %s", w.Code, w.Body)
	}
	h, err := s.store.SignIns("ann")
	if err != nil {
		t.Fatal(err)
	}
	var methods []string
	for _, x := range h.Entries {
		methods = append(methods, x.Method+"/"+x.Result)
	}
	if got := strings.Join(methods, ","); !strings.Contains(got, "reauth:password/ok") || !strings.Contains(got, "reauth:password/failed") {
		t.Fatalf("history: %s", got)
	}

	// A confirmation through another replica: this replica's cache still
	// has the old time and reads the leader before it refuses.
	e.age(11 * time.Minute)
	if w := e.token("e"); w.Code != 403 {
		t.Fatalf("aged again: %d", w.Code)
	}
	id := e.sid()
	s.store.UpdateSessions("ann", func(recs []store.SessionRec) []store.SessionRec {
		for i := range recs {
			if recs[i].ID == id {
				recs[i].ReauthAt = time.Now()
			}
		}
		return recs
	})
	if w := e.token("f"); w.Code != 200 {
		t.Fatalf("confirmed elsewhere: %d %s", w.Code, w.Body)
	}

	// Tokens are not affected.
	e.age(30 * time.Minute)
	secret, rec := auth.NewToken("ann", "admin")
	rec.Role = auth.Admin
	s.store.PutToken("ann", rec)
	if w := tokenCall(s, s.createToken, auth.Viewer, "POST /api/me/tokens", "POST", "/api/me/tokens", secret, `{"name":"g"}`); w.Code != 200 {
		t.Fatalf("token: %d %s", w.Code, w.Body)
	}
	if w := tokenCall(s, s.postReauth, auth.Viewer, "POST /api/me/reauth", "POST", "/api/me/reauth", secret, `{"password":"pw-123456789"}`); w.Code != 422 {
		t.Fatalf("token reauth: %d %s", w.Code, w.Body)
	}

	// reauth_minutes 0 turns it off; the PUT without it keeps it.
	put := func(body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("PUT", "/api/sessions/policy", strings.NewReader(body))
		w := httptest.NewRecorder()
		s.putSessionPolicy(w, withAuditNote(r))
		return w
	}
	if w := put(`{"reauth_minutes":0}`); w.Code != 200 {
		t.Fatalf("policy: %d %s", w.Code, w.Body)
	}
	if w := e.token("h"); w.Code != 200 {
		t.Fatalf("off: %d %s", w.Code, w.Body)
	}
	if w := put(`{"idle_minutes":0}`); w.Code != 200 || s.sessionPolicy().ReauthMinutes != 0 {
		t.Fatalf("kept: %d %s", w.Code, w.Body)
	}
	if w := put(`{"reauth_minutes":721}`); w.Code != 422 {
		t.Fatalf("too long: %d", w.Code)
	}
	if w := put(`{"reauth_minutes":60}`); w.Code != 200 {
		t.Fatal(w.Body)
	}
	if w := e.token("i"); w.Code != 200 { // 30 minutes old, window 60
		t.Fatalf("within 60: %d %s", w.Code, w.Body)
	}
	if got := readSessionPolicy(nil).ReauthMinutes; got != defaultReauthMinutes {
		t.Fatalf("default: %d", got)
	}
}

func TestReauthTOTPAndPasskey(t *testing.T) {
	s := writableNomad(t)
	hash := auth.HashPassword("pw-123456789")
	secret := auth.NewTOTPSecret()
	u := &auth.User{Name: "bob", Role: auth.Viewer, Hash: hash, TOTP: secret, Created: time.Now()}
	if err := s.store.PutUser(u); err != nil {
		t.Fatal(err)
	}
	e := reauthSession(t, s, u)
	reauth := func(body any) *httptest.ResponseRecorder {
		return e.call(s.postReauth, auth.Viewer, "POST /api/me/reauth", "POST", "/api/me/reauth", body)
	}
	// The password alone asks for the code.
	if w := reauth(map[string]any{"password": "pw-123456789"}); w.Code != 401 || !strings.Contains(w.Body.String(), "totp_required") {
		t.Fatalf("no code: %d %s", w.Code, w.Body)
	}
	if w := reauth(map[string]any{"password": "pw-123456789", "code": "000000"}); w.Code != 401 {
		t.Fatalf("wrong code: %d %s", w.Code, w.Body)
	}
	code, _ := auth.TOTPCode(secret, auth.TOTPStep(time.Now()))
	if w := reauth(map[string]any{"password": "pw-123456789", "code": code}); w.Code != 200 {
		t.Fatalf("code: %d %s", w.Code, w.Body)
	}

	// Register a passkey (the session is fresh), then confirm with it.
	key := softauth.New("example.com", "http://example.com")
	w := e.call(s.passkeyOptions, auth.Viewer, "POST /api/me/passkeys/options", "POST", "/api/me/passkeys/options", nil)
	if w.Code != 200 {
		t.Fatalf("options: %d %s", w.Code, w.Body)
	}
	var start struct {
		State   string `json:"state"`
		Options struct {
			Challenge string `json:"challenge"`
			User      struct {
				ID string `json:"id"`
			} `json:"user"`
		} `json:"options"`
	}
	json.Unmarshal(w.Body.Bytes(), &start)
	ch, _ := webauthn.UnB64(start.Options.Challenge)
	handle, _ := webauthn.UnB64(start.Options.User.ID)
	reg := key.Create(ch, handle)
	reg["state"], reg["name"] = start.State, "laptop"
	if w := e.call(s.addPasskey, auth.Viewer, "POST /api/me/passkeys", "POST", "/api/me/passkeys", reg); w.Code != 201 {
		t.Fatalf("add passkey: %d %s", w.Code, w.Body)
	}
	e.age(20 * time.Minute)
	if w := e.call(s.passkeyOptions, auth.Viewer, "POST /api/me/passkeys/options", "POST", "/api/me/passkeys/options", nil); reauthCode(w) != codeReauth {
		t.Fatalf("old session added a passkey: %d %s", w.Code, w.Body)
	}
	w = e.call(s.reauthPasskeyOptions, auth.Viewer, "POST /api/me/reauth/passkey/options", "POST", "/api/me/reauth/passkey/options", nil)
	if w.Code != 200 {
		t.Fatalf("reauth options: %d %s", w.Code, w.Body)
	}
	json.Unmarshal(w.Body.Bytes(), &start)
	ch, _ = webauthn.UnB64(start.Options.Challenge)
	as := key.Get(ch)
	as["state"] = start.State
	if w := reauth(map[string]any{"passkey": as}); w.Code != 200 {
		t.Fatalf("passkey reauth: %d %s", w.Code, w.Body)
	}
	if w := reauth(map[string]any{"passkey": as}); w.Code != 401 {
		t.Fatalf("replayed: %d %s", w.Code, w.Body)
	}
	if w := e.call(s.passkeyOptions, auth.Viewer, "POST /api/me/passkeys/options", "POST", "/api/me/passkeys/options", nil); w.Code != 200 {
		t.Fatalf("after passkey reauth: %d %s", w.Code, w.Body)
	}
	// A state for another user does not confirm this one.
	other, ch2 := newState("reauth", "eve")
	tok, _ := s.signState(other)
	as = key.Get(ch2)
	as["state"] = tok
	if w := reauth(map[string]any{"passkey": as}); w.Code != 422 {
		t.Fatalf("another user's state: %d %s", w.Code, w.Body)
	}
}

func TestReauthSSO(t *testing.T) {
	s := writableNomad(t)
	u := &auth.User{Name: "cy", Role: auth.Admin, Created: time.Now(),
		SSO: map[string]string{"corp": "cy@example.com"}, SSOSubject: map[string]string{"corp": "sub-cy"}}
	if err := s.store.PutUser(u); err != nil {
		t.Fatal(err)
	}
	e := reauthSession(t, s, u)
	e.age(15 * time.Minute)
	if w := e.token("a"); w.Code != 403 {
		t.Fatalf("old: %d", w.Code)
	}
	p := &store.SSOProvider{Name: "corp", Kind: "oidc"}
	finish := func(sub string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		s.finishReauthSSO(w, httptest.NewRequest("GET", "/api/sso/corp/callback", nil), p,
			&ssoIdentity{Subject: sub, Key: "cy@example.com"}, ssoState{Provider: "corp", Reauth: "cy", ReauthSession: e.sid(), Return: "#/users"})
		return w
	}
	// Another identity at the provider does not confirm this account.
	if w := finish("sub-mallory"); w.Code != 302 || !strings.HasPrefix(w.Header().Get("Location"), "/?reauth=failed&sso_error=") {
		t.Fatalf("another identity: %d %v", w.Code, w.Header())
	}
	if w := e.token("b"); w.Code != 403 {
		t.Fatalf("after another identity: %d", w.Code)
	}
	if w := finish("sub-cy"); w.Code != 302 || w.Header().Get("Location") != "/?reauth=ok#/users" {
		t.Fatalf("sso reauth: %d %v", w.Code, w.Header())
	}
	if w := e.token("c"); w.Code != 200 {
		t.Fatalf("after sso: %d %s", w.Code, w.Body)
	}
	// The status lists the linked provider.
	s.store.PutSSO(&store.SSOProvider{Name: "corp", Kind: "oidc", Title: "Corp"})
	w := e.call(s.getReauth, auth.Viewer, "GET /api/me/reauth", "GET", "/api/me/reauth", nil)
	if !strings.Contains(w.Body.String(), `"sso":[{"name":"corp","title":"Corp"}]`) || !strings.Contains(w.Body.String(), `"password":false`) {
		t.Fatalf("status: %s", w.Body)
	}
}
