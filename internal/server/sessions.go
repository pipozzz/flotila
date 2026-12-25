package server

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/pipozzz/flotila/internal/auth"
	"github.com/pipozzz/flotila/internal/store"
)

// Browser sessions are signed cookies naming a record in
// flotila/sessions/<user>: the record lists the session (created, last
// seen, address, browser, how it signed in) and deleting it revokes the
// session. Each replica remembers a checked session for sessionRecheck, so
// a revocation reaches every replica within that time. Revoking all of a
// user's sessions also moves the user's Gen, which ends sessions without a
// record too (issued while the record could not be written).

const (
	sessionRecheck  = 10 * time.Second
	sessionSeenStep = 5 * time.Minute
)

type sessionCache struct {
	mu   sync.Mutex
	seen map[string]sessionSeen // user/id → when the record was last found
}

type sessionSeen struct {
	at     time.Time // when the record was found
	reauth time.Time // its Reauthed() then
}

func (c *sessionCache) fresh(key string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	t, ok := c.seen[key]
	return ok && time.Since(t.at) < sessionRecheck
}

// reauthed: the record's last confirmation as last read here (zero: not
// known).
func (c *sessionCache) reauthed(key string) time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.seen[key].reauth
}

// set remembers a found record (ok, with its last confirmation) or
// forgets one.
func (c *sessionCache) set(key string, ok bool, reauth ...time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.seen == nil {
		c.seen = map[string]sessionSeen{}
	}
	if !ok {
		delete(c.seen, key)
		return
	}
	if len(c.seen) > 10000 {
		for k, t := range c.seen {
			if time.Since(t.at) >= sessionRecheck {
				delete(c.seen, k)
			}
		}
	}
	e := sessionSeen{at: time.Now(), reauth: c.seen[key].reauth}
	if len(reauth) > 0 {
		e.reauth = reauth[0]
	}
	c.seen[key] = e
}

// issueSession records a new session for u and sets its cookie. method:
// password, passkey or sso:<provider>.
func (s *Server) issueSession(w http.ResponseWriter, r *http.Request, u *auth.User, method string) error {
	key, err := s.sessionKey()
	if err != nil {
		return err
	}
	now := time.Now()
	exp := now.Add(auth.SessionTTL)
	b := make([]byte, 12)
	rand.Read(b)
	id := hex.EncodeToString(b)
	rec := store.SessionRec{ID: id, Gen: u.Gen, Created: now, LastSeen: now, Expires: exp, IP: s.clientIP(r), Agent: trimAgent(r.UserAgent()), Method: method, ReauthAt: now}
	err = s.store.UpdateSessions(u.Name, func(recs []store.SessionRec) []store.SessionRec {
		// Sessions of an older Gen (password or 2FA changed) cannot sign
		// in any more: drop their records.
		out := slices.DeleteFunc(recs, func(x store.SessionRec) bool { return x.Gen != u.Gen })
		return append(out, rec)
	})
	if err != nil {
		// Without quorum (or while read-only) a sign-in still works, as it
		// did before sessions were recorded; it just cannot be listed.
		slog.Warn("session not recorded", "user", u.Name, "err", err)
		id = ""
	} else {
		s.sessCache.set(u.Name+"/"+id, true, now)
	}
	http.SetCookie(w, &http.Cookie{
		Name: sessionCookie, Value: auth.SignSession(key, auth.Session{User: u.Name, Gen: u.Gen, Expires: exp, ID: id}),
		Path: "/", Expires: exp, HttpOnly: true, SameSite: http.SameSiteStrictMode, Secure: isHTTPS(r),
	})
	return nil
}

func trimAgent(ua string) string {
	if len(ua) > 256 {
		return ua[:256]
	}
	return ua
}

// sessionLive: the cookie's session still has its record (or has none to
// check) and the session policy does not end it (sessionpolicy.go). It
// also moves the record's last-seen time now and then.
func (s *Server) sessionLive(r *http.Request, u *auth.User, sess auth.Session) error {
	now := time.Now()
	if sess.ID == "" {
		if why := s.sessionPolicy().refuses(sess.Expires.Add(-auth.SessionTTL), time.Time{}, now); why != "" {
			return sessionEnded{why}
		}
		return nil
	}
	key := u.Name + "/" + sess.ID
	if s.sessCache.fresh(key) {
		return nil
	}
	recs, err := s.store.Sessions(u.Name, sess.ID)
	if err != nil {
		slog.Warn("sessions: read", "user", u.Name, "err", err)
		return errUnauth
	}
	i := slices.IndexFunc(recs, func(x store.SessionRec) bool { return x.ID == sess.ID })
	if i < 0 {
		s.sessCache.set(key, false)
		return errUnauth
	}
	if why := s.sessionPolicy().refuses(recs[i].Created, recs[i].LastSeen, now); why != "" {
		s.sessCache.set(key, false)
		return sessionEnded{why}
	}
	s.sessCache.set(key, true, recs[i].Reauthed())
	if now.Sub(recs[i].LastSeen) > sessionSeenStep && s.writable() == nil {
		ip, ua := s.clientIP(r), trimAgent(r.UserAgent())
		go func() {
			err := s.store.UpdateSessions(u.Name, func(recs []store.SessionRec) []store.SessionRec {
				for j := range recs {
					if recs[j].ID == sess.ID {
						recs[j].LastSeen, recs[j].IP, recs[j].Agent = time.Now(), ip, ua
					}
				}
				return recs
			})
			if err != nil {
				slog.Warn("sessions: last seen", "user", u.Name, "err", err)
			}
		}()
	}
	return nil
}

// endSession removes the record of the request's session cookie (sign out).
func (s *Server) endSession(r *http.Request) {
	c, err := r.Cookie(sessionCookie)
	if err != nil {
		return
	}
	key, err := s.sessionKey()
	if err != nil {
		return
	}
	sess, err := auth.VerifySession(key, c.Value, time.Now())
	if err != nil || sess.ID == "" {
		return
	}
	if err := s.revokeSessions(sess.User, func(x store.SessionRec) bool { return x.ID == sess.ID }); err != nil {
		slog.Warn("sessions: sign out", "user", sess.User, "err", err)
	}
}

// revokeSessions deletes the records drop matches and forgets them here.
func (s *Server) revokeSessions(user string, drop func(store.SessionRec) bool) error {
	var gone []string
	err := s.store.UpdateSessions(user, func(recs []store.SessionRec) []store.SessionRec {
		gone = gone[:0]
		return slices.DeleteFunc(recs, func(x store.SessionRec) bool {
			if drop(x) {
				gone = append(gone, x.ID)
				return true
			}
			return false
		})
	})
	for _, id := range gone {
		s.sessCache.set(user+"/"+id, false)
	}
	return err
}

type sessionView struct {
	store.SessionRec
	Current bool `json:"current"`
	// Ends: when the session ends under the session policy (idle timeout
	// counted from its last-seen time) or its cookie's expiry.
	Ends time.Time `json:"ends"`
}

func (s *Server) sessionViews(user, current string) ([]sessionView, error) {
	u, err := s.store.GetUser(user)
	if err != nil {
		return nil, err
	}
	recs, err := s.store.Sessions(user, "")
	if err != nil {
		return nil, err
	}
	out := []sessionView{}
	now := time.Now()
	pol := s.sessionPolicy()
	for _, x := range recs {
		if x.Gen != u.Gen || !now.Before(x.Expires) || pol.refuses(x.Created, x.LastSeen, now) != "" {
			continue
		}
		out = append(out, sessionView{SessionRec: x, Current: x.ID == current && current != "", Ends: pol.ends(x.Created, x.LastSeen, x.Expires)})
	}
	slices.SortFunc(out, func(a, b sessionView) int { return b.LastSeen.Compare(a.LastSeen) })
	return out, nil
}

// sessionOwner: /api/me/sessions is the caller's own (a user, by any
// sign-in); /api/users/{name}/sessions is for admins (routes enforce it).
func (s *Server) sessionOwner(w http.ResponseWriter, r *http.Request) (string, bool) {
	if n := r.PathValue("name"); n != "" {
		if _, err := s.store.GetUser(n); err != nil {
			if errors.Is(err, store.ErrNotFound) {
				httpErr(w, 404, err)
			} else {
				httpErr(w, 500, err)
			}
			return "", false
		}
		return n, true
	}
	id := who(r)
	if id.Via != "session" && id.Via != "token" {
		httpErr(w, 422, errors.New("this identity has no sessions"))
		return "", false
	}
	return id.Name, true
}

func (s *Server) listSessions(w http.ResponseWriter, r *http.Request) {
	user, ok := s.sessionOwner(w, r)
	if !ok {
		return
	}
	cur := ""
	if r.PathValue("name") == "" || r.PathValue("name") == who(r).Name {
		cur = who(r).session
	}
	out, err := s.sessionViews(user, cur)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	writeJSON(w, out)
}

// deleteSession revokes one session (the current one too: it is a sign
// out).
func (s *Server) deleteSession(w http.ResponseWriter, r *http.Request) {
	user, ok := s.sessionOwner(w, r)
	if !ok {
		return
	}
	id := r.PathValue("id")
	found := false
	err := s.revokeSessions(user, func(x store.SessionRec) bool {
		if x.ID == id {
			found = true
		}
		return x.ID == id
	})
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	if !found {
		httpErr(w, 404, errors.New("no such session"))
		return
	}
	s.audit(who(r).Name, "REVOKE", r, http.StatusNoContent, "session of "+user)
	w.WriteHeader(http.StatusNoContent)
}

// deleteSessions revokes all of a user's sessions; ?others=true keeps the
// caller's own. Revoking all also moves the user's Gen, which ends the
// sessions without a record too.
func (s *Server) deleteSessions(w http.ResponseWriter, r *http.Request) {
	user, ok := s.sessionOwner(w, r)
	if !ok {
		return
	}
	keep := ""
	if r.URL.Query().Get("others") == "true" {
		keep = who(r).session
		if keep == "" || who(r).Name != user {
			httpErr(w, 422, errors.New("others=true needs a recorded browser session of this user"))
			return
		}
	}
	if keep == "" {
		u, err := s.store.GetUser(user)
		if err != nil {
			httpErr(w, 500, err)
			return
		}
		u.Gen++
		if err := s.store.PutUser(u); err != nil {
			httpErr(w, 500, err)
			return
		}
	}
	if err := s.revokeSessions(user, func(x store.SessionRec) bool { return x.ID != keep }); err != nil {
		httpErr(w, 500, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
