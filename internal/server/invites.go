package server

// User invitations. An admin makes an invite (role, project limit,
// bindings, teams, expiry); its single-use link /invite/<token> goes out
// by email when an email channel exists and is shown once to the admin.
// The invitee opens it and picks a username and password (and sets up
// TOTP when the invite asks for it), or signs in with single sign-on,
// which binds that identity to the new account.
//
// The token is 32 random bytes; only its sha256 is stored
// (store/invites.go). Accepting deletes the invite with a check-and-set,
// so a link makes one account however often it is posted. Lookups of the
// public routes count as failed sign-ins per address when the token is
// unknown or expired, so links cannot be guessed at speed.

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/auth"
	"github.com/pipozzz/flotila/internal/store"
)

const (
	inviteDefaultTTL = 7 * 24 * time.Hour
	inviteMinTTL     = time.Hour
	inviteMaxTTL     = 30 * 24 * time.Hour
	// inviteTOTPTTL: how long a TOTP secret handed out with an invite's
	// details may be confirmed.
	inviteTOTPTTL = 30 * time.Minute
)

var (
	inviteTokenRe = regexp.MustCompile(`^[A-Za-z0-9_-]{43}$`)
	inviteEmailRe = regexp.MustCompile(`^[^@\s<>,;:"()\[\]\\]+@[^@\s<>,;:"()\[\]\\]+\.[^@\s<>,;:"()\[\]\\]+$`)
)

// inviteView is an invite as admins see it (never the token).
type inviteView struct {
	*store.Invite
	Expired bool `json:"expired"`
}

// inviteRequest is the body of POST /api/invites.
type inviteRequest struct {
	Role       auth.Role      `json:"role"`
	Projects   []string       `json:"projects"`
	Bindings   []auth.Binding `json:"bindings"`
	Teams      []string       `json:"teams"`
	Email      string         `json:"email"`
	ExpiresIn  string         `json:"expires_in"` // 7d (default), 1h-30d
	Require2FA bool           `json:"require_2fa"`
	First      bool           `json:"first"` // bootstrap.sh: the first admin account
}

// checkInvite validates and normalizes a request against the inviter's
// identity and the teams there are; the result has no hash, ID or times.
func checkInvite(b inviteRequest, by identity, teams []auth.Team) (*store.Invite, time.Duration, error) {
	if !b.Role.Valid() {
		return nil, 0, fmt.Errorf("role %q: one of admin, deployer, viewer", b.Role)
	}
	// What an invite grants never exceeds what its maker has.
	if !by.global().Allows(b.Role) {
		return nil, 0, fmt.Errorf("role %s: above your own (%s)", b.Role, by.global())
	}
	ps := slices.Compact(slices.Sorted(slices.Values(b.Projects)))
	for _, p := range ps {
		if err := app.ValidProject(p); err != nil || p == "" {
			return nil, 0, fmt.Errorf("projects: invalid name %q", p)
		}
	}
	if b.Role == auth.Admin && len(ps) > 0 {
		return nil, 0, errors.New("admins are global: remove the projects or pick deployer/viewer")
	}
	bs, err := validBindings(b.Bindings)
	if err != nil {
		return nil, 0, err
	}
	for _, x := range bs {
		if !by.roleIn(x.Project).Allows(x.Role) {
			return nil, 0, fmt.Errorf("bindings: %s in %s is above your own role there", x.Role, x.Project)
		}
	}
	ts := slices.Compact(slices.Sorted(slices.Values(b.Teams)))
	for _, n := range ts {
		i := slices.IndexFunc(teams, func(t auth.Team) bool { return t.Name == n })
		if i < 0 {
			return nil, 0, fmt.Errorf("teams: no team %q", n)
		}
		if teams[i].SCIM != "" {
			return nil, 0, fmt.Errorf("teams: %s is managed by SCIM; its identity provider sets the members", n)
		}
		for _, x := range teams[i].Bindings {
			if !by.roleIn(x.Project).Allows(x.Role) {
				return nil, 0, fmt.Errorf("teams: %s gives %s in %s, above your own role there", n, x.Role, x.Project)
			}
		}
	}
	email := strings.TrimSpace(b.Email)
	if email != "" && (len(email) > 200 || !inviteEmailRe.MatchString(email)) {
		return nil, 0, fmt.Errorf("email %q: not an address", email)
	}
	ttl := inviteDefaultTTL
	if b.ExpiresIn != "" {
		if ttl, err = auth.ParseLifetime(b.ExpiresIn); err != nil {
			return nil, 0, fmt.Errorf("expires_in: %w", err)
		}
		if ttl < inviteMinTTL || ttl > inviteMaxTTL {
			return nil, 0, errors.New("expires_in: between 1h and 30d")
		}
	}
	inv := &store.Invite{Role: b.Role, Projects: ps, Bindings: bs, Teams: ts, Email: email, Require2FA: b.Require2FA}
	if len(inv.Bindings) == 0 {
		inv.Bindings = nil
	}
	return inv, ttl, nil
}

// listInvites: GET /api/invites (admin), oldest first.
func (s *Server) listInvites(w http.ResponseWriter, _ *http.Request) {
	invs, err := s.store.Invites()
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	now := time.Now()
	out := []inviteView{}
	for _, inv := range invs {
		out = append(out, inviteView{inv, inv.Expired(now)})
	}
	writeJSON(w, out)
}

// createInvite: POST /api/invites (admin) → the invite, its token and
// link (shown once) and the email channel it went out through, if any.
func (s *Server) createInvite(w http.ResponseWriter, r *http.Request) {
	var b inviteRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<10)).Decode(&b); err != nil {
		httpErr(w, 400, err)
		return
	}
	teams, err := s.store.ListTeams()
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	id := who(r)
	inv, ttl, err := checkInvite(b, id, teams)
	if err != nil {
		httpErr(w, 422, err)
		return
	}
	all, err := s.store.Invites()
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	if b.First {
		if inv.Role != auth.Admin || !id.everywhere() {
			httpErr(w, 422, errors.New("first: only an admin of every project invites the first admin"))
			return
		}
		has, err := s.store.HasUsers()
		if err != nil {
			httpErr(w, 500, err)
			return
		}
		if has {
			httpErr(w, 409, errors.New("first: somebody has an account already"))
			return
		}
		inv.First = true
	}
	now := time.Now().UTC().Truncate(time.Second)
	pending := 0
	for _, x := range all {
		// A new first-admin link replaces the one before.
		if x.Expired(now) || (b.First && x.First) {
			if err := s.store.DeleteInvite(x); err != nil {
				slog.Warn("invites: old one not removed", "id", x.ID, "err", err)
			}
			continue
		}
		pending++
	}
	if pending >= store.InvitesMax {
		httpErr(w, 422, fmt.Errorf("at most %d invites may wait; revoke some", store.InvitesMax))
		return
	}
	token := randToken()
	inv.Hash, inv.ID, inv.By, inv.Created, inv.Expires = store.HookHash(token), randomHex(6), id.Name, now, now.Add(ttl)
	if err := s.store.PutInvite(inv); err != nil {
		httpErr(w, 500, err)
		return
	}
	link := s.inviteURL(r, token)
	via := ""
	if inv.Email != "" {
		if c := s.firstEmailChannel(); c != nil {
			via = c.Name
			go func() {
				if err := sendInviteMail(c, inv, link); err != nil {
					slog.Warn("invites: mail", "id", inv.ID, "channel", c.Name, "err", err)
				}
			}()
		}
	}
	addAuditNote(r, "invite "+inv.ID+" as "+string(inv.Role))
	s.inviteEvent(event{Key: "invite/" + inv.ID, Event: "user_invited", Name: inviteLabel(inv), Time: now,
		Detail: fmt.Sprintf("%s invited %s as %s; the link expires %s.", id.Name, inviteLabel(inv), inviteGrants(inv), inv.Expires.Format(time.RFC3339))}, id.Name)
	writeJSON(w, map[string]any{"invite": inviteView{inv, false}, "token": token, "url": link, "emailed": via})
}

// inviteURL is the link to hand out: flotila's public URL (or the
// address the admin uses) + /invite/<token>.
func (s *Server) inviteURL(r *http.Request, token string) string {
	base := s.ackBase()
	if base == "" {
		base = publicBase(r)
	}
	return base + "/invite/" + token
}

func inviteLabel(inv *store.Invite) string {
	if inv.Email != "" {
		return inv.Email
	}
	return "invite " + inv.ID
}

// inviteGrants describes what an accepted invite gives.
func inviteGrants(inv *store.Invite) string {
	s := string(inv.Role)
	if len(inv.Projects) > 0 {
		s += " in " + strings.Join(inv.Projects, ", ")
	}
	for _, b := range inv.Bindings {
		s += fmt.Sprintf(", %s in %s", b.Role, b.Project)
	}
	if len(inv.Teams) > 0 {
		s += ", teams " + strings.Join(inv.Teams, ", ")
	}
	return s
}

// inviteEvent records e (by: the inviter, whom both events concern) and
// sends it to the channels that subscribe to it.
func (s *Server) inviteEvent(e event, by string) {
	s.emit(store.Event{Time: e.Time, Type: e.Event, Name: e.Name, User: by, Detail: e.Detail})
	go func() {
		chans, err := s.store.ListChannels()
		if err != nil {
			slog.Warn("invite event: channels", "err", err)
			return
		}
		s.dispatch(chans, e)
	}()
}

func (s *Server) firstEmailChannel() *store.Channel {
	chans, err := s.store.ListChannels()
	if err != nil {
		return nil
	}
	slices.SortFunc(chans, func(a, b *store.Channel) int { return strings.Compare(a.Name, b.Name) })
	for _, c := range chans {
		if c.Kind == "email" {
			return c
		}
	}
	return nil
}

// sendInviteMail sends the link to the invite's address only.
func sendInviteMail(c *store.Channel, inv *store.Invite, link string) error {
	ch := *c
	ch.To = []string{inv.Email}
	var b strings.Builder
	hdr := func(k, v string) { b.WriteString(k + ": " + v + "\r\n") }
	hdr("From", c.From)
	hdr("To", inv.Email)
	hdr("Subject", mime.QEncoding.Encode("utf-8", "You are invited to flotila"))
	hdr("Date", time.Now().Format(time.RFC1123Z))
	hdr("Message-ID", fmt.Sprintf("<%d.invite-%s@flotila>", time.Now().UnixNano(), inv.ID))
	hdr("MIME-Version", "1.0")
	hdr("Content-Type", "text/plain; charset=utf-8")
	hdr("Content-Transfer-Encoding", "8bit")
	hdr("Auto-Submitted", "auto-generated")
	body := fmt.Sprintf("%s invited you to flotila as %s.\n\nOpen this link to choose your username and password, or to sign in with single sign-on:\n\n%s\n\nThe link works once and expires %s.\nIf you did not expect it, ignore this message.\n",
		inv.By, inviteGrants(inv), link, inv.Expires.UTC().Format("2006-01-02 15:04 UTC"))
	b.WriteString("\r\n")
	b.WriteString(strings.ReplaceAll(body, "\n", "\r\n"))
	return sendMailBytes(&ch, []byte(b.String()))
}

// revokeInvite: DELETE /api/invites/{id} (admin).
func (s *Server) revokeInvite(w http.ResponseWriter, r *http.Request) {
	invs, err := s.store.Invites()
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	for _, inv := range invs {
		if inv.ID == r.PathValue("id") {
			if err := s.store.DeleteInvite(inv); err != nil {
				httpErr(w, 500, err)
				return
			}
			addAuditNote(r, "invite "+inviteLabel(inv))
			w.WriteHeader(http.StatusNoContent)
			return
		}
	}
	httpErr(w, 404, errors.New("no such invite"))
}

// ---- the invitee (no sign-in: the token is the secret) ----

var errNoInvite = errors.New("this invite does not exist, was used or has expired")

// openInvite finds the pending invite of a token; unknown and expired
// ones count as failed sign-ins of the address. A nil invite with a nil
// error was answered already.
func (s *Server) openInvite(w http.ResponseWriter, r *http.Request, token string) *store.Invite {
	ip := s.clientIP(r)
	if s.logins.blocked("ip:"+ip, loginMaxIP) {
		w.Header().Set("Retry-After", "300")
		httpErr(w, http.StatusTooManyRequests, errors.New("too many failed attempts; try again in a few minutes"))
		return nil
	}
	var inv *store.Invite
	if inviteTokenRe.MatchString(token) {
		var err error
		if inv, err = s.store.InviteByToken(token); err != nil {
			httpErr(w, 503, err)
			return nil
		}
	}
	if s.inviteDead(inv) {
		s.logins.failed("ip:" + ip)
		slog.Warn("invite refused", "ip", ip)
		httpErr(w, 404, errNoInvite)
		return nil
	}
	return inv
}

// inviteDead: unknown, expired, or a first-admin link after somebody made
// an account another way (also when that cannot be read).
func (s *Server) inviteDead(inv *store.Invite) bool {
	if inv == nil || inv.Expired(time.Now()) {
		return true
	}
	if !inv.First {
		return false
	}
	has, err := s.store.HasUsers()
	return err != nil || has
}

// inviteTOTP binds a TOTP secret handed out with an invite's details to
// that invite (signed with the session key): the secret is the server's,
// not one the client picks.
type inviteTOTP struct {
	Secret  string `json:"s"`
	Invite  string `json:"i"` // the invite's hash
	Expires int64  `json:"e"`
}

// getInvite: GET /api/invites/{token} (public) → what accepting gives and
// how to accept (sign-in providers; a TOTP secret when 2FA is required).
func (s *Server) getInvite(w http.ResponseWriter, r *http.Request) {
	inv := s.openInvite(w, r, r.PathValue("token"))
	if inv == nil {
		return
	}
	bs := inv.Bindings
	if bs == nil {
		bs = []auth.Binding{}
	}
	out := map[string]any{"role": inv.Role, "projects": orEmpty(inv.Projects), "bindings": bs, "teams": orEmpty(inv.Teams),
		"email": inv.Email, "by": inv.By, "expires": inv.Expires, "require_2fa": inv.Require2FA, "first": inv.First,
		"password_min_length": s.passwordPolicy().MinLength}
	sso := []map[string]string{}
	if ps, err := s.store.ListSSO(); err == nil {
		for _, p := range ps {
			t := p.Title
			if t == "" {
				t = p.Name
			}
			sso = append(sso, map[string]string{"name": p.Name, "title": t, "kind": p.Kind})
		}
	}
	out["sso"] = sso
	if inv.Require2FA {
		key, err := s.sessionKey()
		if err != nil {
			httpErr(w, 500, err)
			return
		}
		secret := auth.NewTOTPSecret()
		issuer := "flotila"
		if h := strings.Split(r.Host, ":")[0]; h != "" && h != "localhost" {
			issuer = "flotila " + h
		}
		out["totp"] = map[string]string{"secret": secret, "url": auth.TOTPURL(issuer, "new user", secret),
			"setup": signBlob(key, "flotila-invite-totp-v1", inviteTOTP{secret, inv.Hash, time.Now().Add(inviteTOTPTTL).Unix()})}
	}
	writeJSON(w, out)
}

func orEmpty(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

// acceptInvite: POST /api/invites/{token}/accept {username, password,
// totp_setup, totp_code} (public) → the new account signed in; with 2FA,
// its recovery codes (once).
func (s *Server) acceptInvite(w http.ResponseWriter, r *http.Request) {
	var b struct {
		Username  string `json:"username"`
		Password  string `json:"password"`
		TOTPSetup string `json:"totp_setup"`
		TOTPCode  string `json:"totp_code"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 8192)).Decode(&b); err != nil {
		httpErr(w, 400, err)
		return
	}
	if err := s.writable(); err != nil {
		w.Header().Set("Retry-After", "30")
		httpErr(w, http.StatusServiceUnavailable, fmt.Errorf("accepting invites works again after the upgrade (%w)", err))
		return
	}
	inv := s.openInvite(w, r, r.PathValue("token"))
	if inv == nil {
		return
	}
	name := strings.ToLower(strings.TrimSpace(b.Username))
	if err := auth.ValidUsername(name); err != nil {
		httpErr(w, 422, err)
		return
	}
	if name == "root" || name == "dev" {
		httpErr(w, 422, fmt.Errorf("username %q is reserved", name))
		return
	}
	if err := s.checkNewPassword(r.Context(), b.Password, name, inv.Email); err != nil {
		httpErr(w, 422, err)
		return
	}
	if _, err := s.store.GetUser(name); err == nil {
		httpErr(w, 409, fmt.Errorf("the username %s is taken; pick another", name))
		return
	} else if !errors.Is(err, store.ErrNotFound) {
		httpErr(w, 500, err)
		return
	}
	u := &auth.User{Name: name, Role: inv.Role, Hash: auth.HashPassword(b.Password), Created: time.Now().UTC(),
		Projects: inv.Projects, Bindings: inv.Bindings}
	var codes []string
	if inv.Require2FA {
		key, err := s.sessionKey()
		if err != nil {
			httpErr(w, 500, err)
			return
		}
		var st inviteTOTP
		if verifyBlob(key, "flotila-invite-totp-v1", b.TOTPSetup, &st) != nil || st.Invite != inv.Hash || time.Now().Unix() > st.Expires {
			httpErr(w, 422, errors.New("this invite requires two-factor sign-in: set it up with the secret from the invite (reload the page for a new one)"))
			return
		}
		step, ok := auth.CheckTOTP(st.Secret, strings.TrimSpace(b.TOTPCode), time.Now(), 0)
		if !ok {
			s.logins.failed("ip:" + s.clientIP(r))
			httpErr(w, 422, errors.New("that code does not match; check the time on your phone and try the next one"))
			return
		}
		var hashes []string
		codes, hashes = auth.NewRecoveryCodes()
		u.TOTP, u.TOTPLast, u.Recovery = st.Secret, step, hashes
	}
	if !s.useInvite(w, inv) {
		return
	}
	if err := s.store.CreateUser(u); err != nil {
		s.restoreInvite(inv)
		httpErr(w, 409, fmt.Errorf("the username %s is taken; pick another", name))
		return
	}
	s.joinTeams(u.Name, inv.Teams)
	if err := s.issueSession(w, r, u, "password"); err != nil {
		httpErr(w, 500, err)
		return
	}
	s.recordSignIn(r, u.Name, "invite", "ok", "")
	s.invited(r, inv, u, "password")
	out := map[string]any{"me": s.identityFor(u, "session", nil).view()}
	if codes != nil {
		out["recovery_codes"] = codes
	}
	writeJSON(w, out)
}

// useInvite takes the invite out of the store; only one caller wins.
func (s *Server) useInvite(w http.ResponseWriter, inv *store.Invite) bool {
	if err := s.store.UseInvite(inv); err != nil {
		httpErr(w, 404, errNoInvite)
		return false
	}
	return true
}

// restoreInvite puts an invite back when the account could not be made
// after all (a name taken a moment ago). Best effort.
func (s *Server) restoreInvite(inv *store.Invite) {
	if err := s.store.PutInvite(inv); err != nil {
		slog.Warn("invites: not restored", "id", inv.ID, "err", err)
	}
}

// joinTeams adds a new account to the invite's teams (those still there
// and not managed by SCIM). Best effort.
func (s *Server) joinTeams(user string, teams []string) {
	if len(teams) == 0 {
		return
	}
	err := s.store.UpdateTeams(func(m map[string]auth.Team) error {
		for _, n := range teams {
			t, ok := m[n]
			if !ok || t.SCIM != "" || slices.Contains(t.Members, user) {
				continue
			}
			t.Members = slices.Sorted(slices.Values(append(t.Members, user)))
			m[n] = t
		}
		return nil
	})
	if err != nil {
		slog.Warn("invites: teams not joined", "user", user, "teams", teams, "err", err)
	}
}

// invited records an accepted invite.
func (s *Server) invited(r *http.Request, inv *store.Invite, u *auth.User, how string) {
	slog.Info("audit", "user", u.Name, "via", "invite", "method", "CREATE-USER", "role", u.Role, "invite", inv.ID, "by", inv.By, "ip", s.clientIP(r))
	s.audit(u.Name, "CREATE-USER", r, http.StatusOK, "invite "+inv.ID+" from "+inv.By+" accepted with "+how)
	now := time.Now().UTC()
	s.inviteEvent(event{Key: "invite/" + inv.ID + "/accepted", Event: "invite_accepted", Name: u.Name, Time: now,
		Detail: fmt.Sprintf("%s accepted the invite of %s (%s) with %s, as %s.", u.Name, inv.By, inviteLabel(inv), how, inviteGrants(inv))}, inv.By)
}

// acceptInviteSSO makes the account of an invite accepted with single
// sign-on: the identity is linked (pinned to its subject) and must not
// have an account yet. username "" = one from the identity.
func (s *Server) acceptInviteSSO(r *http.Request, p *store.SSOProvider, id *ssoIdentity, token, username string) (*auth.User, error) {
	ssoUserMu.Lock()
	defer ssoUserMu.Unlock()
	if err := s.writable(); err != nil {
		return nil, err
	}
	inv, err := s.store.InviteByToken(token)
	if err != nil {
		return nil, err
	}
	if s.inviteDead(inv) {
		return nil, errNoInvite
	}
	us, err := s.store.ListUsers()
	if err != nil {
		return nil, err
	}
	for _, u := range us {
		if u.SSOSubject[p.Name] == id.Subject || (id.Key != "" && strings.EqualFold(u.SSO[p.Name], id.Key)) {
			return nil, fmt.Errorf("%s already has the account %s; sign in with it instead", id.Key, u.Name)
		}
	}
	name := username
	if name == "" {
		name = freeUsername(us, usernameFrom(id.Name))
	}
	u := &auth.User{Name: name, Role: inv.Role, Created: time.Now().UTC(), Projects: inv.Projects, Bindings: inv.Bindings,
		SSO: map[string]string{p.Name: id.Key}, SSOSubject: map[string]string{p.Name: id.Subject}}
	if err := s.store.UseInvite(inv); err != nil {
		return nil, errNoInvite
	}
	if err := s.store.CreateUser(u); err != nil {
		s.restoreInvite(inv)
		return nil, fmt.Errorf("the username %s is taken; open the invite again and pick another", name)
	}
	s.joinTeams(u.Name, inv.Teams)
	s.invited(r, inv, u, "sign-in with "+p.Name)
	return u, nil
}

// inviteRedirect: GET /invite/{token} → the UI's page for it (the token
// stays in the fragment, which browsers do not send on).
func (s *Server) inviteRedirect(w http.ResponseWriter, r *http.Request) {
	t := r.PathValue("token")
	if !inviteTokenRe.MatchString(t) {
		http.Redirect(w, r, "/", http.StatusFound)
		return
	}
	w.Header().Set("Referrer-Policy", "no-referrer")
	http.Redirect(w, r, "/#/invite/"+t, http.StatusFound)
}
