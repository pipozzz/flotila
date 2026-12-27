// Package auth holds flotila's users, roles, password hashing, stateless
// session cookies and API tokens. Nothing here talks to Nomad.
package auth

import (
	"crypto/hmac"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Role is a fixed permission level; each includes the ones before it.
type Role string

const (
	Viewer   Role = "viewer"   // read apps, databases, builds, logs; no secrets
	Deployer Role = "deployer" // + deploy/delete apps, builds, create databases, credentials
	Admin    Role = "admin"    // + users, delete databases, restore
)

var rank = map[Role]int{Viewer: 1, Deployer: 2, Admin: 3}

// Valid reports whether r is a known role.
func (r Role) Valid() bool { return rank[r] > 0 }

// Allows reports whether a user with role r may do what needs `need`.
func (r Role) Allows(need Role) bool { return rank[r] >= rank[need] && rank[need] > 0 }

// Max is the higher of two roles ("" is below viewer).
func Max(a, b Role) Role {
	if rank[b] > rank[a] {
		return b
	}
	return a
}

// Min is the lower of two roles ("" is below viewer).
func Min(a, b Role) Role {
	if rank[b] < rank[a] {
		return b
	}
	return a
}

// Binding gives a role in one project (to a user, or to a team's members).
type Binding struct {
	Project string `json:"project"`
	Role    Role   `json:"role"`
}

// Team is a group of users with role bindings (all teams are kept in one
// variable, flotila/teams).
type Team struct {
	Name        string    `json:"name"`
	Description string    `json:"description,omitempty"`
	Members     []string  `json:"members"`
	Bindings    []Binding `json:"bindings"`
	// SCIM: the SSO provider whose SCIM client manages the team (a group
	// at the identity provider): it sets the members; admins the bindings.
	SCIM         string `json:"scim,omitempty"`
	SCIMExternal string `json:"scim_external,omitempty"`
}

// SSOGroupSync is what one SSO provider's group mappings gave a user at
// the last sign-in: Bindings are project roles that count on top of the
// user's own (kept apart, so a sync never touches what an admin set),
// Teams the memberships the provider added (and alone may remove).
type SSOGroupSync struct {
	Groups   []string  `json:"groups"`
	Teams    []string  `json:"teams,omitempty"`
	Bindings []Binding `json:"bindings,omitempty"`
	At       time.Time `json:"at"`
}

// Passkey is a registered WebAuthn credential (base64url fields).
type Passkey struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	PublicKey string    `json:"public_key"` // SPKI DER
	Alg       int       `json:"alg"`
	SignCount uint32    `json:"sign_count"`
	Synced    bool      `json:"synced,omitempty"` // backup eligible
	Created   time.Time `json:"created"`
	LastUsed  time.Time `json:"last_used,omitzero"`
}

// ValidTeamName: like user names.
func ValidTeamName(n string) error {
	if !userRe.MatchString(n) {
		return fmt.Errorf("team %q: 2-31 lowercase letters, digits, dashes", n)
	}
	return nil
}

var userRe = regexp.MustCompile(`^[a-z][a-z0-9-]{1,30}$`)

// User is stored (without tokens) in flotila/users/<name>.
type User struct {
	Name string `json:"name"`
	Role Role   `json:"role"`
	// Hash is "pbkdf2-sha256$<iter>$<salt>$<key>"; empty = no password login
	// (token-only account, e.g. for CI).
	Hash string `json:"hash,omitempty"`
	// Gen invalidates sessions: bumped on password or role change.
	Gen     int       `json:"gen"`
	Created time.Time `json:"created"`
	// Projects limits a viewer or deployer to apps and databases of these
	// projects. Empty = everything. Admins are always global.
	Projects []string `json:"projects,omitempty"`

	// TOTP is the confirmed two-factor secret (empty = 2FA off); TOTPPending
	// one being set up, until the user enters a code from it. TOTPLast is the
	// last accepted time step, so a code cannot be replayed.
	TOTP        string   `json:"totp,omitempty"`
	TOTPPending string   `json:"totp_pending,omitempty"`
	TOTPLast    int64    `json:"totp_last,omitempty"`
	Recovery    []string `json:"recovery,omitempty"` // hashes of unused recovery codes

	// SSO links the user to single sign-on identities: provider name → the
	// email (OIDC) or login (GitHub) an admin entered. SSOSubject pins the
	// provider's stable subject id at the first sign-in, so a later account
	// with the same email or a renamed GitHub login cannot take it over.
	SSO        map[string]string `json:"sso,omitempty"`
	SSOSubject map[string]string `json:"sso_subject,omitempty"`
	// SSOGroups: per provider, the groups of the last sign-in and what the
	// provider's group mappings gave the user (see SSOGroupSync).
	SSOGroups map[string]*SSOGroupSync `json:"sso_groups,omitempty"`

	// Bindings raise the user's role in single projects (above Role, and
	// beyond Projects).
	Bindings []Binding `json:"bindings,omitempty"`

	// Disabled accounts cannot sign in or use their tokens (SCIM
	// active=false, or an admin).
	Disabled bool `json:"disabled,omitempty"`
	// SCIM is the SSO provider whose SCIM client manages the account;
	// SCIMExternal the client's externalId.
	SCIM         string `json:"scim,omitempty"`
	SCIMExternal string `json:"scim_external,omitempty"`

	// Passkeys are WebAuthn credentials: passwordless sign-in, and a second
	// factor next to TOTP. PasskeyHandle is the random WebAuthn user handle
	// (the browser returns it on a passwordless sign-in); PasskeyUsed the
	// recently accepted sign-in challenges ("<sha256 hex>|<unix expiry>"),
	// so a captured response cannot be replayed through another replica.
	Passkeys      []Passkey `json:"passkeys,omitempty"`
	PasskeyHandle string    `json:"passkey_handle,omitempty"`
	PasskeyUsed   []string  `json:"passkey_used,omitempty"`

	// WeakPassword: the password the user last signed in with fails the
	// password rules (worked out at sign-in, the password never kept);
	// cleared when the password changes.
	WeakPassword bool `json:"weak_password,omitempty"`
}

// Token is an API token's record (flotila/tokens/<user>/<id>); the secret
// itself is shown once and only its hash is kept.
type Token struct {
	ID      string    `json:"id"`
	Name    string    `json:"name"`
	Hash    string    `json:"hash,omitempty"`
	Created time.Time `json:"created"`
	// Projects limits the token to these projects (empty: all the user
	// has); Role caps what it may do (empty: the user's roles).
	Projects []string `json:"projects,omitempty"`
	Role     Role     `json:"role,omitempty"`
	// ExpiresAt: after it the token is refused (zero: never; tokens made
	// before expiry existed have none). LastUsed is recorded at most once
	// an hour per token (zero: not used since it was recorded).
	ExpiresAt time.Time `json:"expires_at,omitzero"`
	LastUsed  time.Time `json:"last_used,omitzero"`
	// AllowIPs: CIDRs the token may be used from (empty: anywhere); a
	// request from elsewhere is refused with 403.
	AllowIPs []string `json:"allow_ips,omitempty"`
	// Scopes: the kinds of work the token is for (read, deploy, env,
	// logs, exec, addons, admin; empty: all its role allows).
	Scopes []string `json:"scopes,omitempty"`
	// CreatedIP: the address the token was made from (a CLI login's: the
	// CLI's that collected it); Networks: other networks (/24, /48) it was
	// used from in its first days (suspicious activity, anomalies.go).
	CreatedIP string   `json:"created_ip,omitempty"`
	Networks  []string `json:"networks,omitempty"`
}

// Expired: the token has an expiry and it has passed.
func (t Token) Expired(now time.Time) bool {
	return !t.ExpiresAt.IsZero() && !now.Before(t.ExpiresAt)
}

// IdleSince is when the token was last used, or created if never.
func (t Token) IdleSince() time.Time {
	if t.LastUsed.After(t.Created) {
		return t.LastUsed
	}
	return t.Created
}

// ParseLifetime reads a token lifetime: "90d", "12h", "2w" or a Go
// duration ("36h30m").
func ParseLifetime(s string) (time.Duration, error) {
	s = strings.TrimSpace(s)
	if n, ok := strings.CutSuffix(s, "d"); ok {
		d, err := strconv.Atoi(n)
		if err != nil || d < 0 {
			return 0, fmt.Errorf("%q: a number of days like 90d, or a duration like 12h", s)
		}
		return time.Duration(d) * 24 * time.Hour, nil
	}
	if n, ok := strings.CutSuffix(s, "w"); ok {
		w, err := strconv.Atoi(n)
		if err != nil || w < 0 {
			return 0, fmt.Errorf("%q: a number of weeks like 2w", s)
		}
		return time.Duration(w) * 7 * 24 * time.Hour, nil
	}
	d, err := time.ParseDuration(s)
	if err != nil {
		return 0, fmt.Errorf("%q: a number of days like 90d, or a duration like 12h", s)
	}
	return d, nil
}

func ValidUsername(n string) error {
	if !userRe.MatchString(n) {
		return fmt.Errorf("username %q: 2-31 lowercase letters, digits, dashes", n)
	}
	return nil
}

const pbkdfIter = 600_000 // OWASP guidance for PBKDF2-HMAC-SHA256

// HashPassword derives a salted hash.
func HashPassword(pw string) string {
	salt := make([]byte, 16)
	rand.Read(salt)
	key, _ := pbkdf2.Key(sha256.New, pw, salt, pbkdfIter, 32)
	return fmt.Sprintf("pbkdf2-sha256$%d$%s$%s", pbkdfIter, b64(salt), b64(key))
}

// dummyHash makes a login for an unknown user cost the same as a real one.
var dummyHash = HashPassword("flotila-dummy-password")

// CheckPassword verifies pw in constant time. An empty hash never matches.
func CheckPassword(hash, pw string) bool {
	ok := true
	if hash == "" {
		hash, ok = dummyHash, false
	}
	p := strings.Split(hash, "$")
	if len(p) != 4 || p[0] != "pbkdf2-sha256" {
		return false
	}
	iter, err := strconv.Atoi(p[1])
	salt, err2 := unb64(p[2])
	want, err3 := unb64(p[3])
	if err != nil || err2 != nil || err3 != nil || iter < 1 || iter > 10_000_000 {
		return false
	}
	got, err := pbkdf2.Key(sha256.New, pw, salt, iter, len(want))
	return err == nil && subtle.ConstantTimeCompare(got, want) == 1 && ok
}

// ---- sessions: signed, stateless cookies ----

// Session is what a cookie asserts; the server still loads the user on every
// request, so a role change, password change or deletion applies at once.
type Session struct {
	User    string
	Gen     int
	Expires time.Time
	// ID names the session's record in flotila/sessions/<user> (listed,
	// revocable). Empty: a session issued while that record could not be
	// written, or by an older flotila; it ends at its expiry or when the
	// user's Gen moves.
	ID string
}

const SessionTTL = 12 * time.Hour

// SignSession encodes "user|gen|exp[|id]" with an HMAC-SHA256 tag.
func SignSession(key []byte, s Session) string {
	payload := fmt.Sprintf("%s|%d|%d", s.User, s.Gen, s.Expires.Unix())
	if s.ID != "" {
		payload += "|" + s.ID
	}
	return b64([]byte(payload)) + "." + b64(mac(key, payload))
}

// VerifySession checks the tag and expiry.
func VerifySession(key []byte, cookie string, now time.Time) (Session, error) {
	bad := errors.New("invalid session")
	a, b, ok := strings.Cut(cookie, ".")
	if !ok || len(key) == 0 {
		return Session{}, bad
	}
	payload, err := unb64(a)
	tag, err2 := unb64(b)
	if err != nil || err2 != nil || !hmac.Equal(tag, mac(key, string(payload))) {
		return Session{}, bad
	}
	p := strings.Split(string(payload), "|")
	if len(p) != 3 && len(p) != 4 {
		return Session{}, bad
	}
	gen, err := strconv.Atoi(p[1])
	exp, err2 := strconv.ParseInt(p[2], 10, 64)
	if err != nil || err2 != nil {
		return Session{}, bad
	}
	s := Session{User: p[0], Gen: gen, Expires: time.Unix(exp, 0)}
	if len(p) == 4 {
		if p[3] == "" {
			return Session{}, bad
		}
		s.ID = p[3]
	}
	if !now.Before(s.Expires) {
		return Session{}, errors.New("session expired")
	}
	return s, nil
}

func mac(key []byte, payload string) []byte {
	h := hmac.New(sha256.New, key)
	h.Write([]byte("flotila-session-v1\n" + payload))
	return h.Sum(nil)
}

// ---- API tokens: flt_<user>.<id>.<secret> ----

const tokenPrefix = "flt_"

// NewToken returns the token string (shown once) and its record.
func NewToken(user, name string) (string, Token) {
	id, secret := make([]byte, 5), make([]byte, 24)
	rand.Read(id)
	rand.Read(secret)
	t := Token{ID: hex.EncodeToString(id), Name: name, Created: time.Now().UTC()}
	sec := b64(secret)
	t.Hash = hashSecret(sec)
	return tokenPrefix + user + "." + t.ID + "." + sec, t
}

// ParseToken splits a presented token; ok is false if it is not ours.
func ParseToken(s string) (user, id, secret string, ok bool) {
	if !strings.HasPrefix(s, tokenPrefix) {
		return
	}
	p := strings.Split(strings.TrimPrefix(s, tokenPrefix), ".")
	if len(p) != 3 || !userRe.MatchString(p[0]) || !ValidTokenID(p[1]) || p[2] == "" {
		return
	}
	return p[0], p[1], p[2], true
}

var tokenIDRe = regexp.MustCompile(`^[0-9a-f]{10}$`)

// ValidTokenID guards the id before it is used in a storage path.
func ValidTokenID(id string) bool { return tokenIDRe.MatchString(id) }

// Check compares a presented secret with the stored hash. Secrets are
// 192 random bits, so a plain SHA-256 is enough (no stretching needed).
func (t Token) Check(secret string) bool {
	return subtle.ConstantTimeCompare([]byte(hashSecret(secret)), []byte(t.Hash)) == 1
}

func hashSecret(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

// NewKey returns a random 32-byte key, hex encoded.
func NewKey() string {
	b := make([]byte, 32)
	rand.Read(b)
	return hex.EncodeToString(b)
}

func b64(b []byte) string            { return base64.RawURLEncoding.EncodeToString(b) }
func unb64(s string) ([]byte, error) { return base64.RawURLEncoding.DecodeString(s) }

// UpgradeScopes reads stored token scopes: "db" was renamed to "addons"
// with the add-ons (#902).
func UpgradeScopes(in []string) []string {
	for i, s := range in {
		if s == "db" {
			in[i] = "addons"
		}
	}
	return in
}

// UnmarshalJSON reads a token record (old scope names, UpgradeScopes).
func (t *Token) UnmarshalJSON(b []byte) error {
	type plain Token
	if err := json.Unmarshal(b, (*plain)(t)); err != nil {
		return err
	}
	t.Scopes = UpgradeScopes(t.Scopes)
	return nil
}
