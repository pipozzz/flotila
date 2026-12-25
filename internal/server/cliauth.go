package server

// Browser login of the CLI (flotila login URL without a token), a device
// flow:
//
//  1. The CLI makes an X25519 key pair and POSTs /api/cli-auth {host,
//     public_key} without signing in. The answer has a short user code, a
//     device secret (kept here only as a hash) and the UI link
//     #/cli-auth?code=<code>; the CLI opens it and prints the code.
//  2. A signed-in user (a browser session: a token cannot approve) sees the
//     code, the CLI's host, address and the token name and approves or
//     denies it. Approval mints an ordinary API token for that user (90
//     days unless they pick less, capped by the cluster's maximum token
//     lifetime, optionally limited to projects, a role or scopes), named
//     cli@<host>, sealed to the CLI's public key: the stored record never
//     holds the token in the clear.
//  3. The CLI polls POST /api/cli-auth/poll {code, secret}; once approved
//     it gets the sealed token, and the record is deleted with a
//     check-and-set, so it is handed out once.
//
// Requests last 10 minutes (an approved token waits 2 more for its poll).
// Creating them and wrong secrets are throttled per address (an IPv6 /64,
// s.logins) on top of the routes' "auth" rate class; at most
// store.CLIAuthMax wait at once. Old requests are removed when the next
// one is made; the token of an approved one nobody collected is revoked.

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/auth"
	"github.com/pipozzz/flotila/internal/seal"
	"github.com/pipozzz/flotila/internal/store"
)

const (
	cliAuthTTL      = 10 * time.Minute
	cliAuthGrace    = 2 * time.Minute // an approved token is collected this long after the expiry
	cliAuthMaxIP    = 10              // requests (and wrong secrets) per address and login window
	cliAuthTokenTTL = 90              // days, the default token lifetime
	cliAuthInterval = 2               // seconds between polls
	// cliAuthSealKey binds the sealed token's payload (seal.Payload.Key).
	cliAuthSealKey = "FLOTILA_TOKEN"
)

// User codes: 8 letters without vowels (no words) and without letters
// that read alike, shown as XXXX-XXXX.
const cliCodeAlphabet = "BCDFGHJKLMNPQRSTVWXZ"

func newCLICode() string {
	b := make([]byte, 8)
	rand.Read(b)
	out := make([]byte, 0, 9)
	for i, c := range b {
		if i == 4 {
			out = append(out, '-')
		}
		out = append(out, cliCodeAlphabet[int(c)%len(cliCodeAlphabet)])
	}
	return string(out)
}

// normCLICode: the code as typed (any case, with or without the dash or
// spaces) in its canonical form, "" when it cannot be one.
func normCLICode(s string) string {
	s = strings.ToUpper(strings.NewReplacer("-", "", " ", "").Replace(s))
	if len(s) != 8 {
		return ""
	}
	for _, c := range s {
		if !strings.ContainsRune(cliCodeAlphabet, c) {
			return ""
		}
	}
	return s[:4] + "-" + s[4:]
}

func cliCodeHash(code string) string {
	h := sha256.Sum256([]byte("cli-auth:" + code))
	return hex.EncodeToString(h[:])
}

var cliHostRe = regexp.MustCompile(`[^A-Za-z0-9._-]+`)

// cliHost: the host name the CLI sent, cut to what a token name can hold.
func cliHost(s string) string {
	s = strings.Trim(cliHostRe.ReplaceAllString(strings.TrimSpace(s), "-"), "-.")
	if len(s) > 50 {
		s = s[:50]
	}
	if s == "" {
		s = "unknown"
	}
	return s
}

// POST /api/cli-auth {host, public_key} (no sign-in): a new request.
func (s *Server) createCLIAuth(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Host      string `json:"host"`
		PublicKey string `json:"public_key"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&body); err != nil {
		httpErr(w, 400, err)
		return
	}
	if _, err := seal.ParsePublic(body.PublicKey); err != nil {
		httpErr(w, 422, err)
		return
	}
	ip := s.clientIP(r)
	if s.logins.blocked("cli:"+cliThrottleKey(ip), cliAuthMaxIP) {
		w.Header().Set("Retry-After", "300")
		httpErr(w, http.StatusTooManyRequests, errors.New("too many CLI login requests from this address; try again in a few minutes"))
		return
	}
	if err := s.writable(); err != nil {
		httpErr(w, 503, err)
		return
	}
	now := time.Now().UTC()
	n, old, err := s.store.CLIAuthList(cliAuthTTL+cliAuthGrace+time.Minute, now)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	for _, h := range old {
		if req, err := s.store.CLIAuthByHash(h); err == nil && req != nil {
			s.dropCLIAuth(req)
		}
	}
	if n >= store.CLIAuthMax {
		w.Header().Set("Retry-After", "60")
		httpErr(w, http.StatusTooManyRequests, errors.New("too many CLI logins are waiting; try again in a few minutes"))
		return
	}
	s.logins.failed("cli:" + cliThrottleKey(ip))
	secret := randToken()
	sh := sha256.Sum256([]byte(secret))
	host := cliHost(body.Host)
	req := &store.CLIAuth{SecretHash: hex.EncodeToString(sh[:]), PublicKey: strings.TrimSpace(body.PublicKey),
		Host: host, Name: "cli@" + host, Addr: ip, Agent: agentSummary(r.UserAgent()),
		Created: now.Truncate(time.Second), Expires: now.Add(cliAuthTTL).Truncate(time.Second), Status: "pending"}
	var code string
	for range 5 { // a code still in use: another one
		code = newCLICode()
		req.Hash = cliCodeHash(code)
		if err = s.store.CreateCLIAuth(req); err == nil {
			break
		}
	}
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	slog.Info("cli login requested", "host", host, "ip", ip)
	base := s.ackBase()
	if base == "" {
		base = publicBase(r)
	}
	cliJSON(w, http.StatusCreated, map[string]any{"code": code, "secret": secret, "expires": req.Expires, "expires_in": int(cliAuthTTL.Seconds()),
		"interval": cliAuthInterval, "url": base + "/#/cli-auth?code=" + url.QueryEscape(code), "name": req.Name})
}

// cliAuthView is what the UI shows of a request (never the secret's hash,
// the key or the sealed token).
type cliAuthView struct {
	Code    string    `json:"code"`
	Host    string    `json:"host"`
	Name    string    `json:"name"`
	Addr    string    `json:"addr"`
	Agent   string    `json:"agent"`
	Created time.Time `json:"created"`
	Expires time.Time `json:"expires"`
	Status  string    `json:"status"`
	User    string    `json:"user,omitempty"`
	// MaxDays: the cluster's maximum token lifetime (0: none); the
	// approval form offers lifetimes up to it.
	MaxDays     int `json:"max_days"`
	DefaultDays int `json:"default_days"`
}

// cliAuthRequest reads the request of the {code} in the path for a
// signed-in browser session (nil after an answer was written).
func (s *Server) cliAuthRequest(w http.ResponseWriter, r *http.Request) (*store.CLIAuth, string) {
	if who(r).Via != "session" {
		httpErr(w, 403, errors.New("approve CLI logins in the browser, signed in as yourself"))
		return nil, ""
	}
	code := normCLICode(r.PathValue("code"))
	if code == "" {
		httpErr(w, 404, errors.New("no such CLI login request: check the code"))
		return nil, ""
	}
	req, err := s.store.CLIAuthByHash(cliCodeHash(code))
	if err != nil {
		httpErr(w, 500, err)
		return nil, ""
	}
	if req == nil || req.Expired(time.Now()) {
		httpErr(w, 404, errors.New("no such CLI login request (it lasts 10 minutes): start flotila login again"))
		return nil, ""
	}
	return req, code
}

func (s *Server) cliAuthView(req *store.CLIAuth, code string) cliAuthView {
	maxDays := s.tokenMaxDays()
	def := cliAuthTokenTTL
	if maxDays > 0 && maxDays < def {
		def = maxDays
	}
	return cliAuthView{Code: code, Host: req.Host, Name: req.Name, Addr: req.Addr, Agent: req.Agent, Created: req.Created,
		Expires: req.Expires, Status: req.Status, User: req.User, MaxDays: maxDays, DefaultDays: def}
}

// GET /api/cli-auth/{code} (signed in): the request, to approve or deny.
func (s *Server) getCLIAuth(w http.ResponseWriter, r *http.Request) {
	req, code := s.cliAuthRequest(w, r)
	if req == nil {
		return
	}
	writeJSON(w, s.cliAuthView(req, code))
}

// cliApproval is what the approver may choose for the token.
type cliApproval struct {
	ExpiresIn string    `json:"expires_in"` // default 90d (or the cluster's maximum)
	Projects  []string  `json:"projects"`
	Role      auth.Role `json:"role"`
	Scopes    []string  `json:"scopes"`
}

// check validates an approval against the cluster's maximum lifetime and
// returns the token's expiry, projects and scopes.
func (a cliApproval) check(maxDays int, now time.Time) (time.Time, []string, []string, error) {
	if a.Role != "" && !a.Role.Valid() {
		return time.Time{}, nil, nil, fmt.Errorf("role %q: one of admin, deployer, viewer (or empty for your own)", a.Role)
	}
	projects := slices.Compact(slices.Sorted(slices.Values(a.Projects)))
	for _, p := range projects {
		if err := app.ValidProject(p); err != nil {
			return time.Time{}, nil, nil, fmt.Errorf("projects: %w", err)
		}
	}
	scopes, err := normalizeScopes(a.Scopes)
	if err != nil {
		return time.Time{}, nil, nil, err
	}
	in := strings.TrimSpace(a.ExpiresIn)
	if in == "" {
		days := cliAuthTokenTTL
		if maxDays > 0 && maxDays < days {
			days = maxDays
		}
		in = fmt.Sprintf("%dd", days)
	}
	exp, err := tokenExpiry(in, time.Time{}, maxDays, now)
	if err != nil {
		return time.Time{}, nil, nil, err
	}
	return exp, projects, scopes, nil
}

// POST /api/cli-auth/{code}/approve {expires_in, projects, role, scopes}
// (signed in): mint the token for the CLI.
func (s *Server) approveCLIAuth(w http.ResponseWriter, r *http.Request) {
	req, code := s.cliAuthRequest(w, r)
	if req == nil {
		return
	}
	var body cliApproval
	if err := json.NewDecoder(io.LimitReader(r.Body, 8192)).Decode(&body); err != nil && !errors.Is(err, io.EOF) {
		httpErr(w, 400, err)
		return
	}
	if req.Status != "pending" {
		httpErr(w, 409, fmt.Errorf("this request was %s already", req.Status))
		return
	}
	id := who(r)
	now := time.Now().UTC()
	exp, projects, scopes, err := body.check(s.tokenMaxDays(), now)
	if err != nil {
		httpErr(w, 422, err)
		return
	}
	toks, _ := s.store.ListTokens(id.Name)
	live := 0
	for _, t := range toks {
		if !t.Expired(now) {
			live++
		}
	}
	if live >= 20 {
		httpErr(w, 422, errors.New("token limit reached (20); revoke one on the Account page first"))
		return
	}
	secret, rec := auth.NewToken(id.Name, req.Name)
	rec.Projects, rec.Role, rec.ExpiresAt, rec.Scopes = projects, body.Role, exp, scopes
	sealed, err := seal.Seal(req.PublicKey, cliAuthSealKey, "", secret)
	if err != nil {
		httpErr(w, 422, fmt.Errorf("the CLI's key: %w", err))
		return
	}
	if err := s.store.PutToken(id.Name, rec); err != nil {
		httpErr(w, 500, err)
		return
	}
	req.Status, req.User, req.Decided = "approved", id.Name, now.Truncate(time.Second)
	req.Sealed, req.TokenID, req.TokenExpires = sealed, rec.ID, rec.ExpiresAt
	if err := s.store.UpdateCLIAuth(req); err != nil {
		// Decided elsewhere meanwhile: the token is not handed out.
		s.store.DeleteToken(id.Name, rec.ID)
		httpErr(w, 409, errors.New("this request changed meanwhile; reload"))
		return
	}
	addAuditNote(r, fmt.Sprintf("CLI login %s approved: token %q (%s) for %s from %s", code, rec.Name, rec.ID, req.Host, req.Addr))
	s.emit(store.Event{Time: now, Type: "cli_login", Name: id.Name, User: id.Name,
		Detail: fmt.Sprintf("%s approved a CLI login from %s (%s): API token %q expires %s.", id.Name, req.Host, req.Addr, rec.Name, exp.Format(time.RFC3339))})
	writeJSON(w, s.cliAuthView(req, code))
}

// POST /api/cli-auth/{code}/deny (signed in): refuse the request; the CLI
// learns it on its next poll.
func (s *Server) denyCLIAuth(w http.ResponseWriter, r *http.Request) {
	req, code := s.cliAuthRequest(w, r)
	if req == nil {
		return
	}
	if req.Status != "pending" {
		httpErr(w, 409, fmt.Errorf("this request was %s already", req.Status))
		return
	}
	req.Status, req.User, req.Decided = "denied", who(r).Name, time.Now().UTC().Truncate(time.Second)
	if err := s.store.UpdateCLIAuth(req); err != nil {
		httpErr(w, 409, errors.New("this request changed meanwhile; reload"))
		return
	}
	addAuditNote(r, fmt.Sprintf("CLI login %s from %s (%s) denied", code, req.Host, req.Addr))
	writeJSON(w, s.cliAuthView(req, code))
}

// POST /api/cli-auth/poll {code, secret} (no sign-in, the CLI): 202 while
// pending; 200 {status: approved, sealed_token, user, token_id,
// expires_at} once (the request is gone after it); 403 denied; 404 unknown,
// collected, expired or a wrong secret.
func (s *Server) pollCLIAuth(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Code   string `json:"code"`
		Secret string `json:"secret"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&body); err != nil {
		httpErr(w, 400, err)
		return
	}
	if err := s.writable(); err != nil { // the CLI retries until its request expires
		w.Header().Set("Retry-After", "30")
		httpErr(w, 503, err)
		return
	}
	ip := s.clientIP(r)
	if s.logins.blocked("clipoll:"+cliThrottleKey(ip), cliAuthMaxIP) {
		w.Header().Set("Retry-After", "300")
		httpErr(w, http.StatusTooManyRequests, errors.New("too many failed CLI login polls from this address; try again in a few minutes"))
		return
	}
	gone := func() {
		s.logins.failed("clipoll:" + cliThrottleKey(ip))
		httpErr(w, 404, errors.New("no such CLI login request (expired, collected, or another secret): start flotila login again"))
	}
	code := normCLICode(body.Code)
	if code == "" || body.Secret == "" {
		gone()
		return
	}
	req, err := s.store.CLIAuthByHash(cliCodeHash(code))
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	sh := sha256.Sum256([]byte(body.Secret))
	if req == nil || subtle.ConstantTimeCompare([]byte(hex.EncodeToString(sh[:])), []byte(req.SecretHash)) != 1 {
		gone()
		return
	}
	now := time.Now()
	if (req.Status == "pending" && req.Expired(now)) || (req.Status == "approved" && req.Expired(now.Add(-cliAuthGrace))) {
		s.dropCLIAuth(req)
		gone()
		return
	}
	switch req.Status {
	case "pending":
		cliJSON(w, http.StatusAccepted, map[string]any{"status": "pending", "expires": req.Expires, "interval": cliAuthInterval})
	case "denied":
		s.store.TakeCLIAuth(req)
		cliJSON(w, http.StatusForbidden, map[string]any{"status": "denied", "error": "the login was denied in the browser"})
	case "approved":
		if err := s.store.TakeCLIAuth(req); err != nil {
			gone() // collected by another poll meanwhile
			return
		}
		// The token's home network is the CLI's, not the browser's that
		// approved it (anomalies.go: token_new_address).
		if _, err := s.store.UpdateToken(req.User, req.TokenID, func(t *auth.Token) { t.CreatedIP = ip }); err != nil {
			slog.Warn("cli login: token address not recorded", "user", req.User, "err", err)
		}
		slog.Info("audit", "user", req.User, "method", "CLI-LOGIN", "token", req.TokenID, "host", req.Host, "ip", ip)
		cliJSON(w, 200, map[string]any{"status": "approved", "sealed_token": req.Sealed, "user": req.User,
			"token_id": req.TokenID, "name": req.Name, "expires_at": nilTime(req.TokenExpires)})
	default:
		gone()
	}
}

func cliJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v)
}

// cliThrottleKey: the address a client is throttled by (IPv6: its /64,
// which one machine usually has whole).
func cliThrottleKey(ip string) string {
	a, err := netip.ParseAddr(ip)
	if err != nil || a.Unmap().Is4() {
		return ip
	}
	p, _ := a.Prefix(64)
	return p.String()
}

// dropCLIAuth removes a request nobody will collect; an approved one's
// token goes with it (nobody holds it).
func (s *Server) dropCLIAuth(req *store.CLIAuth) {
	if err := s.store.TakeCLIAuth(req); err != nil {
		return // changed or collected meanwhile
	}
	if req.Status == "approved" && req.TokenID != "" {
		if err := s.store.DeleteToken(req.User, req.TokenID); err != nil {
			slog.Warn("cli login: uncollected token not revoked", "user", req.User, "token", req.TokenID, "err", err)
		}
	}
}
