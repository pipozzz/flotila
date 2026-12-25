package server

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/auth"
	"github.com/pipozzz/flotila/internal/ciauth"
	"github.com/pipozzz/flotila/internal/store"
)

// Keyless CI deploys: a project trusts an OIDC issuer's ID tokens whose
// claims match (store.CITrust); POST /api/auth/ci-token exchanges such a
// token for a short-lived flotila token limited to the project and a
// role. The flotila token is stateless (HMAC with the session key), so
// any replica accepts it; deleting the rule revokes the tokens it gave.

const ciTokenPrefix = "flci_"

// identifying claims: a rule must pin one of them to something narrower
// than "*", or every repository on GitHub could deploy.
var identifyingClaims = []string{"sub", "repository", "repository_id", "repository_owner", "repository_owner_id",
	"project_path", "project_id", "namespace_path", "namespace_id"}

var claimNameRe = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,64}$`)

type ciTrustBody struct {
	Issuer   string            `json:"issuer"`
	Audience string            `json:"audience"`
	Claims   map[string]string `json:"claims"`
	Role     string            `json:"role"`
	TTL      int               `json:"ttl_minutes"`
	AllowIPs []string          `json:"allow_ips"`
	Scopes   []string          `json:"scopes"`
}

func issuerURL(s string) (string, error) {
	switch s {
	case "github":
		return ciauth.GitHubIssuer, nil
	case "gitlab":
		return ciauth.GitLabIssuer, nil
	}
	u, err := url.Parse(s)
	if err != nil || u.Host == "" || u.RawQuery != "" || u.Fragment != "" {
		return "", fmt.Errorf("issuer: github, gitlab or the issuer's URL (got %q)", s)
	}
	if u.Scheme != "https" && !(u.Scheme == "http" && isLoopback(u.Hostname())) {
		return "", errors.New("issuer: an https URL")
	}
	return strings.TrimRight(s, "/"), nil
}

func (b *ciTrustBody) toTrust(project, name string) (*store.CITrust, error) {
	var errs []error
	if err := app.ValidSegment("rule", name); err != nil {
		errs = append(errs, err)
	}
	iss, err := issuerURL(strings.TrimSpace(b.Issuer))
	if err != nil {
		errs = append(errs, err)
	}
	aud := cmpOr(strings.TrimSpace(b.Audience), "flotila")
	if len(aud) > 200 {
		errs = append(errs, errors.New("audience: at most 200 characters"))
	}
	if len(b.Claims) == 0 || len(b.Claims) > 10 {
		errs = append(errs, errors.New("claims: 1 to 10 claim patterns, e.g. {\"repository\": \"acme/web\"}"))
	}
	pinned := false
	for k, p := range b.Claims {
		if !claimNameRe.MatchString(k) || p == "" || len(p) > 300 {
			errs = append(errs, fmt.Errorf("claims.%s: a claim name and a pattern (* matches anything)", k))
		}
		if slices.Contains(identifyingClaims, k) && !strings.HasPrefix(p, "*") {
			pinned = true
		}
	}
	if len(b.Claims) > 0 && !pinned {
		errs = append(errs, fmt.Errorf("claims: pin one of %s to a value (not starting with *), or any repository could deploy", strings.Join(identifyingClaims, ", ")))
	}
	role := cmpOr(b.Role, string(auth.Deployer))
	if role != string(auth.Deployer) && role != string(auth.Viewer) {
		errs = append(errs, errors.New("role: viewer or deployer"))
	}
	ttl := b.TTL
	if ttl == 0 {
		ttl = 15
	}
	if ttl < 5 || ttl > 60 {
		errs = append(errs, errors.New("ttl_minutes: 5-60"))
	}
	allow, err := normalizeAllowIPs(b.AllowIPs)
	if err != nil {
		errs = append(errs, err)
	}
	scopes, err := normalizeScopes(b.Scopes)
	if err != nil {
		errs = append(errs, err)
	}
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	return &store.CITrust{Name: name, Project: project, Issuer: iss, Audience: aud, Claims: b.Claims, Role: role, TTL: ttl, AllowIPs: allow, Scopes: scopes}, nil
}

// GET /api/projects/{project}/ci-trust
func (s *Server) listCITrust(w http.ResponseWriter, r *http.Request) {
	ts, err := s.store.ListCITrust(r.PathValue("project"))
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	writeJSON(w, s.ciTrustUsage(ts, time.Now().UTC())) // with its tokens' usage (tokenusage.go)
}

// PUT /api/projects/{project}/ci-trust/{name} (admin of the project)
func (s *Server) putCITrust(w http.ResponseWriter, r *http.Request) {
	project := r.PathValue("project")
	if _, err := s.store.GetProject(project); errors.Is(err, store.ErrNotFound) {
		httpErr(w, 404, errors.New("no such project"))
		return
	}
	var b ciTrustBody
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&b); err != nil {
		httpErr(w, 400, err)
		return
	}
	t, err := b.toTrust(project, r.PathValue("name"))
	if err != nil {
		httpErr(w, 422, err)
		return
	}
	t.Created, t.By = time.Now().UTC(), who(r).Name
	if old, err := s.store.GetCITrust(project, t.Name); err == nil {
		t.Created, t.By, t.LastUsed, t.LastSubject = old.Created, old.By, old.LastUsed, old.LastSubject
	}
	if err := s.store.PutCITrust(t); err != nil {
		httpErr(w, 500, err)
		return
	}
	writeJSON(w, t)
}

// DELETE /api/projects/{project}/ci-trust/{name}: also revokes the
// tokens it gave.
func (s *Server) deleteCITrust(w http.ResponseWriter, r *http.Request) {
	if _, err := s.store.GetCITrust(r.PathValue("project"), r.PathValue("name")); errors.Is(err, store.ErrNotFound) {
		httpErr(w, 404, err)
		return
	}
	if err := s.store.DeleteCITrust(r.PathValue("project"), r.PathValue("name")); err != nil {
		httpErr(w, 500, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// ---- the exchange ----

type ciClaims struct {
	Trust   string `json:"t"`
	Project string `json:"p"`
	Role    string `json:"r"`
	Subject string `json:"s"`
	Expires int64  `json:"e"`
}

func (s *Server) ciMAC(payload string) ([]byte, error) {
	key, err := s.sessionKey()
	if err != nil {
		return nil, err
	}
	m := hmac.New(sha256.New, key)
	m.Write([]byte("flotila-ci-token:" + payload))
	return m.Sum(nil), nil
}

func (s *Server) mintCIToken(c ciClaims) (string, error) {
	b, _ := json.Marshal(c)
	p := base64.RawURLEncoding.EncodeToString(b)
	mac, err := s.ciMAC(p)
	if err != nil {
		return "", err
	}
	return ciTokenPrefix + p + "." + base64.RawURLEncoding.EncodeToString(mac), nil
}

// ciIdentity: a token from the exchange, while its rule exists.
func (s *Server) ciIdentity(r *http.Request, tok string) (identity, error) {
	p, sig, ok := strings.Cut(strings.TrimPrefix(tok, ciTokenPrefix), ".")
	if !ok {
		return identity{}, errUnauth
	}
	want, err := s.ciMAC(p)
	if err != nil {
		return identity{}, err
	}
	got, err := base64.RawURLEncoding.DecodeString(sig)
	if err != nil || subtle.ConstantTimeCompare(got, want) != 1 {
		return identity{}, errUnauth
	}
	b, _ := base64.RawURLEncoding.DecodeString(p)
	var c ciClaims
	if json.Unmarshal(b, &c) != nil || time.Now().Unix() > c.Expires {
		return identity{}, errUnauth
	}
	t, err := s.store.GetCITrust(c.Project, c.Trust)
	if err != nil {
		return identity{}, errUnauth // the rule was removed: its tokens with it
	}
	name := "ci:" + c.Project + "/" + c.Trust
	if err := s.checkAllowIPs(r, name, fmt.Sprintf("CI token of rule %q", c.Trust), t.AllowIPs); err != nil {
		return identity{}, err
	}
	role := auth.Min(auth.Role(c.Role), auth.Role(t.Role))
	return identity{Name: name, Role: role, Via: "ci", Projects: []string{c.Project},
		base: role, baseIn: []string{c.Project}, tokenLimited: true, allowIPs: t.AllowIPs, Scopes: t.Scopes}, nil
}

// ciToken: POST /api/auth/ci-token {"token","project"} (no sign-in: the
// CI's ID token is the credential) → {"token","expires","project","role",
// "rule","subject"}.
func (s *Server) ciToken(w http.ResponseWriter, r *http.Request) {
	ip := s.clientIP(r)
	if s.logins.blocked("ip:"+ip, loginMaxIP) {
		httpErr(w, http.StatusTooManyRequests, errors.New("too many failed attempts; try again in a few minutes"))
		return
	}
	fail := func(code int, err error) {
		s.logins.failed("ip:" + ip)
		slog.Warn("ci token refused", "ip", ip, "err", err)
		httpErr(w, code, err)
	}
	var b struct {
		Token   string `json:"token"`
		Project string `json:"project"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&b); err != nil || b.Token == "" {
		fail(400, errors.New(`want {"token": "<the CI job's OIDC ID token>"}`))
		return
	}
	iss, err := ciauth.Unverified(b.Token)
	if err != nil {
		fail(401, err)
		return
	}
	all, err := s.store.ListCITrust(b.Project)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	var rules []*store.CITrust
	for _, t := range all {
		if strings.TrimRight(t.Issuer, "/") == strings.TrimRight(iss, "/") {
			rules = append(rules, t)
		}
	}
	if len(rules) == 0 {
		fail(401, fmt.Errorf("no project trusts tokens from %s", iss))
		return
	}
	// Verify once per audience; then the rules whose claims match.
	verified := map[string]ciauth.Claims{}
	var lastErr error
	var hits []*store.CITrust
	var claims ciauth.Claims
	for _, t := range rules {
		c, ok := verified[t.Audience]
		if !ok {
			if c, err = s.ciVerifier.Verify(r.Context(), b.Token, t.Issuer, t.Audience); err != nil {
				lastErr = err
				verified[t.Audience] = nil
				continue
			}
			verified[t.Audience] = c
		}
		if c == nil {
			continue
		}
		claims = c
		match := true
		for k, p := range t.Claims {
			if !ciauth.Match(p, c.String(k)) {
				match = false
			}
		}
		if match {
			hits = append(hits, t)
		}
	}
	if claims == nil {
		fail(401, fmt.Errorf("token not accepted: %v", lastErr))
		return
	}
	sub := claims.String("sub")
	if len(hits) == 0 {
		fail(403, fmt.Errorf("no trust rule matches this token (sub %q)", sub))
		return
	}
	pick := hits[0]
	for _, t := range hits[1:] {
		if t.Project != pick.Project {
			fail(400, errors.New("rules of several projects match this token: pass \"project\""))
			return
		}
		if auth.Role(t.Role).Allows(auth.Role(pick.Role)) && t.Role != pick.Role {
			pick = t // the higher role
		}
	}
	if err := s.checkAllowIPs(r, "ci:"+pick.Project+"/"+pick.Name, fmt.Sprintf("CI trust rule %q", pick.Name), pick.AllowIPs); err != nil {
		httpErr(w, http.StatusForbidden, err)
		return
	}
	exp := time.Now().Add(time.Duration(pick.TTL) * time.Minute)
	if e, ok := claims["exp"].(float64); ok && time.Unix(int64(e), 0).Add(time.Duration(pick.TTL)*time.Minute).Before(exp) {
		exp = time.Unix(int64(e), 0).Add(time.Duration(pick.TTL) * time.Minute)
	}
	tok, err := s.mintCIToken(ciClaims{Trust: pick.Name, Project: pick.Project, Role: pick.Role, Subject: sub, Expires: exp.Unix()})
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	user := "ci:" + pick.Project + "/" + pick.Name
	slog.Info("audit", "user", user, "via", "ci", "method", "LOGIN", "subject", sub, "ip", ip)
	s.emit(store.Event{Time: time.Now().UTC(), Type: "audit", Project: pick.Project, Name: pick.Name, User: user, Method: "LOGIN",
		Path: r.URL.Path, Status: 200, Detail: fmt.Sprintf("CI token for %s (%s), %s until %s", sub, iss, pick.Role, exp.UTC().Format(time.RFC3339))})
	if time.Since(pick.LastUsed) > time.Minute && s.writable() == nil {
		pick.LastUsed, pick.LastSubject = time.Now().UTC(), sub
		s.store.PutCITrust(pick)
	}
	writeJSON(w, map[string]any{"token": tok, "expires": exp.UTC(), "project": pick.Project, "role": pick.Role, "rule": pick.Name, "subject": sub, "scopes": pick.Scopes})
}
