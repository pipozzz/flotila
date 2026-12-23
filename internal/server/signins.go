package server

import (
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/pipozzz/flotila/internal/store"
)

// Sign-in history: every sign-in of a user account (password, passkey,
// SSO) and every failed or refused attempt on it is recorded in
// flotila/signins/<user> (store.SignInHistory, bounded). A successful
// sign-in from a device (user agent summary + /24 or /48 network) not seen
// in 90 days is an auth_new_device event, mailed to the user too; a run
// of failed attempts is one auth_failures event.
//
// Not recorded: attempts on unknown usernames (an attacker could create a
// record per name it guesses; they are logged and throttled only), SSO
// refusals (they rarely name an account), and CI token exchanges (no user
// account; they are LOGIN audit events of ci:<project>/<rule>).

const (
	authFailWindow    = 15 * time.Minute
	authFailThreshold = 5
)

// agentSummary is "Firefox on Linux" from a user agent, roughly (the same
// rules as the UI's sessions list).
func agentSummary(ua string) string {
	has := func(s string) bool { return strings.Contains(ua, s) }
	b := "Browser"
	switch {
	case ua == "":
		return ""
	case has("Edg/"):
		b = "Edge"
	case has("OPR/"):
		b = "Opera"
	case has("Firefox/"):
		b = "Firefox"
	case has("Chrome/"):
		b = "Chrome"
	case has("Safari/"):
		b = "Safari"
	case strings.HasPrefix(ua, "flotila/") || strings.HasPrefix(ua, "flotila-cli"):
		b = "flotila CLI"
	case strings.Contains(strings.ToLower(ua), "curl") || has("Go-http") || strings.Contains(strings.ToLower(ua), "python"):
		b = "Script"
	}
	o := ""
	switch {
	case has("iPhone") || has("iPad"):
		o = "iOS"
	case has("Android"):
		o = "Android"
	case has("Mac OS X"):
		o = "macOS"
	case has("Windows"):
		o = "Windows"
	case has("Linux"):
		o = "Linux"
	}
	if o == "" {
		return b
	}
	return b + " on " + o
}

// networkOf is the /24 (IPv4) or /48 (IPv6) network of an address, or the
// text itself when it is not one.
func networkOf(ip string) string {
	a := net.ParseIP(ip)
	if a == nil {
		return ip
	}
	if v4 := a.To4(); v4 != nil {
		return (&net.IPNet{IP: v4.Mask(net.CIDRMask(24, 32)), Mask: net.CIDRMask(24, 32)}).String()
	}
	return (&net.IPNet{IP: a.Mask(net.CIDRMask(48, 128)), Mask: net.CIDRMask(48, 128)}).String()
}

// deviceKey: the agent summary and the network.
func deviceKey(agent, ip string) string { return agent + "|" + networkOf(ip) }

// recordSignIn notes an attempt on user's account (result ok, failed or
// refused) and sends what it calls for. Best effort: without a writable
// cluster nothing is recorded, and a failed write only logs.
func (s *Server) recordSignIn(r *http.Request, user, method, result, reason string) {
	s.recordSignInEntry(r, user, store.SignIn{Method: method, Result: result, Reason: reason})
}

// recordSignInEntry: recordSignIn with the entry's other fields (SSO
// groups) set by the caller.
func (s *Server) recordSignInEntry(r *http.Request, user string, e store.SignIn) {
	if user == "" || s.writable() != nil {
		return
	}
	method, result, reason := e.Method, e.Result, e.Reason
	ip := s.clientIP(r)
	agent := agentSummary(r.UserAgent())
	e.IP, e.Agent = ip, agent
	now := time.Now().UTC().Truncate(time.Second)
	var isNew bool
	var fails int
	_, err := s.store.UpdateSignIns(user, func(h *store.SignInHistory) {
		isNew = h.Add(e, deviceKey(agent, ip), now)
		fails = h.FailuresSince(now.Add(-authFailWindow))
	})
	if err != nil {
		slog.Warn("sign-in history", "user", user, "err", err)
		return
	}
	switch {
	case isNew:
		s.authEvent(event{Key: "auth/new/" + user + "/" + now.Format(time.RFC3339), Event: "auth_new_device", Name: user, Time: now,
			Detail: fmt.Sprintf("%s signed in from a new device: %s from %s (%s). If this was not you, sign out its session and change your password.",
				user, orUnknown(agent), orUnknown(ip), methodText(method))}, true)
	case result != "ok" && fails == authFailThreshold:
		// Once per run: the attempt that reaches the threshold (the
		// check-and-set write makes it one replica's).
		s.authEvent(event{Key: "auth/fail/" + user + "/" + now.Format(time.RFC3339), Event: "auth_failures", Name: user, Time: now,
			Detail: fmt.Sprintf("%d failed sign-ins to %s within %s, the last from %s (%s): %s.",
				fails, user, authFailWindow, orUnknown(ip), orUnknown(agent), reason)}, false)
	}
}

func orUnknown(s string) string {
	if s == "" {
		return "unknown"
	}
	return s
}

func methodText(m string) string {
	switch {
	case m == "password+totp":
		return "password and code"
	case m == "password+passkey":
		return "password and passkey"
	case m == "invite":
		return "an accepted invite"
	case strings.HasPrefix(m, "sso:"):
		return "single sign-on with " + strings.TrimPrefix(m, "sso:")
	}
	return m
}

// authEvent puts e in the event log and sends it to the channels that
// subscribe to it and, mail set, to the user's own email.
func (s *Server) authEvent(e event, mail bool) {
	s.emit(store.Event{Time: e.Time, Type: e.Event, Name: e.Name, User: e.Name, Detail: e.Detail})
	go func() {
		chans, err := s.store.ListChannels()
		if err != nil {
			slog.Warn("auth event: channels", "err", err)
		}
		s.dispatch(chans, e)
		if !mail {
			return
		}
		for _, c := range s.userMail(e.Name, chans) {
			if err := sendMail(c, e); err != nil {
				slog.Warn("auth event: mail to the user", "user", e.Name, "err", err)
			}
		}
	}()
}

// userMail are the ways to email a user: their email contact methods
// (each through its email channel), or else the email an SSO link names,
// through the first email channel. No email channel: none.
func (s *Server) userMail(user string, chans []*store.Channel) []*store.Channel {
	var out []*store.Channel
	cs, _ := s.store.Contacts(user)
	for i, c := range cs {
		if c.Kind != "email" {
			continue
		}
		if ch, err := s.contactChannel(user, i, c); err == nil {
			out = append(out, ch)
		}
	}
	if len(out) > 0 {
		return out
	}
	u, err := s.store.GetUser(user)
	if err != nil {
		return nil
	}
	var to []string
	for _, v := range u.SSO {
		if strings.Contains(v, "@") && !slices.Contains(to, v) {
			to = append(to, v)
		}
	}
	slices.Sort(to)
	if len(to) == 0 {
		return nil
	}
	for _, c := range chans {
		if c.Kind == "email" {
			ch := *c
			ch.Name, ch.To = user+"-sso-email", to
			return []*store.Channel{&ch}
		}
	}
	return nil
}

// listSignIns: GET /api/me/signins (own) and /api/users/{name}/signins
// (admins), newest first.
func (s *Server) listSignIns(w http.ResponseWriter, r *http.Request) {
	user, ok := s.sessionOwner(w, r)
	if !ok {
		return
	}
	h, err := s.store.SignIns(user)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	cut := time.Now().Add(-store.SignInKeep)
	out := slices.DeleteFunc(h.Entries, func(x store.SignIn) bool { return x.Time.Before(cut) })
	if out == nil {
		out = []store.SignIn{}
	}
	writeJSON(w, out)
}
