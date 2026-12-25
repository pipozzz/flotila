package server

import (
	"cmp"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/auth"
	"github.com/pipozzz/flotila/internal/store"
)

// Responses to suspicious activity findings (anomalies.go): end the
// user's sessions, disable the user, revoke the API token, block an
// address (addressblocks.go). An admin takes one from the finding (POST
// .../respond, step-up re-authentication, audited); a detector's policy
// may take some at once on each new finding (respond, off by default),
// as "anomalies". Each is recorded on the finding with who and when;
// disabling a user and blocking an address can be undone.
//
// Never: an automatic response disabling the last enabled admin, or any
// response against the root token (findings about it name no user).
// Manual responses that would hit the caller (their own sessions, the
// token they call with, their own address) need confirm (409
// "affects_you" otherwise); disabling oneself is refused, as on the
// Users page.

const (
	anomalyBy         = "anomalies" // who automatic responses are by
	codeAffectsYou    = "affects_you"
	autoBlocksMax     = 5 // addresses an automatic response blocks per finding
	respondReasonMax  = 200
	respondBodyMax    = 4096
	respondTargetsMax = 10
)

// respondErr carries an HTTP status (and code) to the handler.
type respondErr struct {
	status int
	code   string
	err    error
}

func (e respondErr) Error() string { return e.err.Error() }

func unprocessable(err error) error { return respondErr{http.StatusUnprocessableEntity, "", err} }
func affectsYou(msg string) error {
	return respondErr{http.StatusConflict, codeAffectsYou, errors.New(msg)}
}

func writeRespondErr(w http.ResponseWriter, err error) {
	var re respondErr
	if errors.As(err, &re) {
		if re.code != "" {
			writeJSONCode(w, re.status, map[string]string{"error": re.Error(), "code": re.code})
			return
		}
		httpErr(w, re.status, re.err)
		return
	}
	if errors.Is(err, store.ErrNotFound) {
		httpErr(w, 404, err)
		return
	}
	httpErr(w, 500, err)
}

// rootBearer: the request carries the root token (never blocked).
func (s *Server) rootBearer(r *http.Request) bool {
	h := r.Header.Get("Authorization")
	if h == "" && isWebsocket(r) {
		if t := bearerSubprotocol(r); t != "" {
			h = "Bearer " + t
		}
	}
	tok, ok := strings.CutPrefix(h, "Bearer ")
	return ok && s.token != "" && subtle.ConstantTimeCompare([]byte(tok), []byte(s.token)) == 1
}

// ---------- what a finding names ----------

// anomalyUser: a name that can be a user's (not root, a CI rule, a
// deploy hook or GitOps).
func anomalyUser(n string) string {
	if n == "" || n == "root" || n == "open" || strings.Contains(n, ":") || auth.ValidUsername(n) != nil {
		return ""
	}
	return n
}

// anomalyTargets: the user, token and addresses a finding names, from its
// detector, subject, the event that raised it (nil: unknown) and the
// values its window counted.
func anomalyTargets(det, subject string, e *store.Event, values []string) (user, token string, addrs []string) {
	switch det {
	case "token_new_address":
		u, id, _ := strings.Cut(subject, "/")
		if user = anomalyUser(u); user != "" && auth.ValidTokenID(id) {
			token = id
		}
		if e != nil {
			if _, rest, ok := strings.Cut(e.Detail, " was used from "); ok {
				a, _, _ := strings.Cut(rest, " ")
				addrs = append(addrs, a)
			}
		}
	case "rate_limit_storm":
		switch {
		case strings.HasPrefix(subject, "token:"):
			u, id, _ := strings.Cut(strings.TrimPrefix(subject, "token:"), "/")
			if user = anomalyUser(u); user != "" && auth.ValidTokenID(id) {
				token = id
			}
		case strings.HasPrefix(subject, "session:"):
			if e != nil {
				user = anomalyUser(e.User)
			}
		case strings.HasPrefix(subject, "ip:"):
			if a := strings.TrimPrefix(subject, "ip:"); a != "unknown" {
				addrs = append(addrs, a)
			}
		}
	case "root_token":
	default:
		n, _, _ := strings.Cut(subject, " (")
		user = anomalyUser(n)
		if det == "signin_addresses" {
			addrs = append(addrs, values...)
		}
	}
	if len(addrs) > respondTargetsMax {
		addrs = addrs[:respondTargetsMax]
	}
	return user, token, addrs
}

// targetsOf fills what an older finding (recorded before responses)
// names from its subject.
func targetsOf(f *store.AnomalyFinding) {
	if f.User == "" && f.Token == "" && len(f.Addresses) == 0 {
		f.User, f.Token, f.Addresses = anomalyTargets(f.Detector, f.Subject, nil, nil)
	}
}

// availableActions: the responses that apply to a finding (blocking an
// address always: the admin may name one).
func availableActions(f store.AnomalyFinding) []string {
	out := []string{}
	if f.User != "" {
		out = append(out, app.AnomalyEndSessions, app.AnomalyDisableUser)
	}
	if f.Token != "" {
		out = append(out, app.AnomalyRevokeToken)
	}
	return append(out, app.AnomalyBlockAddress)
}

// ---------- the actions ----------

// endSessionsOf ends every session of user: a new generation ends those
// without a record, and the records go.
func (s *Server) endSessionsOf(user string) error {
	u, err := s.store.GetUser(user)
	if err != nil {
		return err
	}
	u.Gen++
	if err := s.store.PutUser(u); err != nil {
		return err
	}
	return s.revokeSessions(user, func(store.SessionRec) bool { return true })
}

// lastEnabledAdmin: user is an enabled admin and no other enabled admin
// exists.
func (s *Server) lastEnabledAdmin(u *auth.User) (bool, error) {
	if u.Role != auth.Admin || u.Disabled {
		return false, nil
	}
	users, err := s.store.ListUsers()
	if err != nil {
		return false, err
	}
	for _, o := range users {
		if o.Name != u.Name && o.Role == auth.Admin && !o.Disabled {
			return false, nil
		}
	}
	return true, nil
}

// setUserDisabled disables (and signs out) or enables a user; never the
// last enabled admin. changed: it was not so already.
func (s *Server) setUserDisabled(user string, disabled bool) (changed bool, err error) {
	u, err := s.store.GetUser(user)
	if err != nil {
		return false, err
	}
	if u.Disabled == disabled {
		return false, nil
	}
	if disabled {
		last, err := s.lastEnabledAdmin(u)
		if err != nil {
			return false, err
		}
		if last {
			return false, unprocessable(fmt.Errorf("%s is the last enabled admin and stays enabled", user))
		}
		u.Gen++
	}
	u.Disabled = disabled
	if err := s.store.PutUser(u); err != nil {
		return false, err
	}
	if disabled {
		if err := s.revokeSessions(user, func(store.SessionRec) bool { return true }); err != nil {
			slog.Warn("anomalies: sessions of a disabled user not removed", "user", user, "err", err)
		}
	}
	return true, nil
}

// revokeTokenOf deletes an API token.
func (s *Server) revokeTokenOf(user, id string) error {
	if _, err := s.store.GetToken(user, id); err != nil {
		return fmt.Errorf("token %s of %s: %w", id, user, store.ErrNotFound)
	}
	return s.store.DeleteToken(user, id)
}

// recordActions appends responses to a finding.
func (s *Server) recordActions(id string, acts []store.AnomalyAction) (*store.AnomalyFinding, error) {
	var got *store.AnomalyFinding
	err := s.store.UpdateAnomalyFindings(func(cur []store.AnomalyFinding) ([]store.AnomalyFinding, bool) {
		i := slices.IndexFunc(cur, func(f store.AnomalyFinding) bool { return f.ID == id })
		if i < 0 {
			got = nil
			return nil, false
		}
		n := 0
		for _, a := range cur[i].Actions {
			n = max(n, a.N)
		}
		for _, a := range acts {
			n++
			a.N = n
			cur[i].Actions = append(cur[i].Actions, a)
		}
		if len(cur[i].Actions) > store.AnomalyActionsMax {
			cur[i].Actions = cur[i].Actions[len(cur[i].Actions)-store.AnomalyActionsMax:]
		}
		f := cur[i]
		got = &f
		return cur, true
	})
	if err == nil && got == nil {
		err = fmt.Errorf("finding %q: %w", id, store.ErrNotFound)
	}
	return got, err
}

func (s *Server) findingByID(id string) (*store.AnomalyFinding, error) {
	fs, _, err := s.store.AnomalyFindings()
	if err != nil {
		return nil, err
	}
	i := slices.IndexFunc(fs, func(f store.AnomalyFinding) bool { return f.ID == id })
	if i < 0 {
		return nil, fmt.Errorf("finding %q: %w", id, store.ErrNotFound)
	}
	f := fs[i]
	targetsOf(&f)
	return &f, nil
}

// ---------- API (admin) ----------

type respondBody struct {
	Action string `json:"action"`
	// Target: the address or network to block (default: the first the
	// finding names); for the other actions, if given, the finding's user
	// or token.
	Target  string `json:"target"`
	Minutes int    `json:"minutes"`
	Reason  string `json:"reason"`
	Confirm bool   `json:"confirm"`
}

// respondAnomaly: POST /api/security/anomalies/{id}/respond.
func (s *Server) respondAnomaly(w http.ResponseWriter, r *http.Request) {
	var body respondBody
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, respondBodyMax))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&body); err != nil {
		httpErr(w, 400, err)
		return
	}
	f, err := s.findingByID(r.PathValue("id"))
	if err != nil {
		writeRespondErr(w, err)
		return
	}
	act, err := s.respond(r, f, body)
	if err != nil {
		writeRespondErr(w, err)
		return
	}
	addAuditNote(r, fmt.Sprintf("%s %s (finding %s)", act.Action, act.Target, f.ID))
	got, err := s.recordActions(f.ID, []store.AnomalyAction{act})
	if err != nil {
		httpErr(w, 500, fmt.Errorf("done, but not recorded on the finding: %w", err))
		return
	}
	targetsOf(got)
	writeJSON(w, got)
}

// respond takes one manual response.
func (s *Server) respond(r *http.Request, f *store.AnomalyFinding, b respondBody) (store.AnomalyAction, error) {
	me := who(r)
	act := store.AnomalyAction{Action: b.Action, By: me.Name, At: time.Now().UTC()}
	needUser := func() (string, error) {
		if f.User == "" {
			return "", unprocessable(errors.New("this finding names no user (the root token, a CI rule or a deploy hook)"))
		}
		if b.Target != "" && b.Target != f.User {
			return "", unprocessable(fmt.Errorf("target: this finding is about %s", f.User))
		}
		return f.User, nil
	}
	switch b.Action {
	case app.AnomalyEndSessions:
		user, err := needUser()
		if err != nil {
			return act, err
		}
		if user == me.Name && me.Via == "session" && !b.Confirm {
			return act, affectsYou("this ends your own session too; send confirm to go on")
		}
		act.Target = user
		return act, s.endSessionsOf(user)
	case app.AnomalyDisableUser:
		user, err := needUser()
		if err != nil {
			return act, err
		}
		if user == me.Name && me.Via != "root" {
			return act, unprocessable(errors.New("you cannot disable yourself"))
		}
		act.Target = user
		if changed, err := s.setUserDisabled(user, true); err != nil {
			return act, err
		} else if !changed {
			return act, unprocessable(fmt.Errorf("%s is disabled already", user))
		}
		return act, nil
	case app.AnomalyRevokeToken:
		if f.Token == "" {
			return act, unprocessable(errors.New("this finding names no API token"))
		}
		if b.Target != "" && b.Target != f.Token {
			return act, unprocessable(fmt.Errorf("target: this finding is about token %s", f.Token))
		}
		if me.cred == "token:"+f.User+"/"+f.Token && !b.Confirm {
			return act, affectsYou("this is the token you are calling with; send confirm to revoke it anyway")
		}
		act.Target = f.User + "/" + f.Token
		return act, s.revokeTokenOf(f.User, f.Token)
	case app.AnomalyBlockAddress:
		target := b.Target
		if target == "" {
			if len(f.Addresses) == 0 {
				return act, unprocessable(errors.New("target: this finding names no address; give one"))
			}
			target = f.Addresses[0]
		}
		reason := cmp.Or(clipStr(b.Reason, respondReasonMax), "suspicious activity: "+f.Detector)
		blk, err := s.blockFor(r, target, b.Minutes, reason, f.ID, b.Confirm)
		if err != nil {
			return act, err
		}
		act.Target, act.Until, act.Block = blk.Prefix, blk.Until, blk.ID
		return act, nil
	}
	return act, unprocessable(fmt.Errorf("action: one of %s", strings.Join(app.AnomalyActions, ", ")))
}

// undoAnomalyAction: POST /api/security/anomalies/{id}/actions/{n}/undo:
// enable a disabled user again, lift an address block.
func (s *Server) undoAnomalyAction(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	n, err := strconv.Atoi(r.PathValue("n"))
	if err != nil {
		httpErr(w, 404, errors.New("no such action"))
		return
	}
	f, err := s.findingByID(id)
	if err != nil {
		writeRespondErr(w, err)
		return
	}
	i := slices.IndexFunc(f.Actions, func(a store.AnomalyAction) bool { return a.N == n })
	if i < 0 {
		httpErr(w, 404, errors.New("no such action"))
		return
	}
	a := f.Actions[i]
	if !a.Undone.IsZero() {
		httpErr(w, 409, fmt.Errorf("undone already by %s", a.UndoneBy))
		return
	}
	if a.Skipped != "" {
		httpErr(w, 422, errors.New("this response was not taken"))
		return
	}
	switch a.Action {
	case app.AnomalyDisableUser:
		if _, err := s.setUserDisabled(a.Target, false); err != nil && !errors.Is(err, store.ErrNotFound) {
			writeRespondErr(w, err)
			return
		}
	case app.AnomalyBlockAddress:
		if _, err := s.removeBlock(a.Block); err != nil { // gone already: expired or lifted
			httpErr(w, 500, err)
			return
		}
	default:
		httpErr(w, 422, fmt.Errorf("%s cannot be undone", a.Action))
		return
	}
	now, by := time.Now().UTC(), who(r).Name
	var got *store.AnomalyFinding
	err = s.store.UpdateAnomalyFindings(func(cur []store.AnomalyFinding) ([]store.AnomalyFinding, bool) {
		k := slices.IndexFunc(cur, func(f store.AnomalyFinding) bool { return f.ID == id })
		if k < 0 {
			return nil, false
		}
		for j := range cur[k].Actions {
			if cur[k].Actions[j].N == n {
				cur[k].Actions[j].Undone, cur[k].Actions[j].UndoneBy = now, by
			}
		}
		f := cur[k]
		got = &f
		return cur, true
	})
	if err != nil || got == nil {
		httpErr(w, 500, fmt.Errorf("undone, but not recorded on the finding: %v", err))
		return
	}
	addAuditNote(r, fmt.Sprintf("undo %s %s (finding %s)", a.Action, a.Target, id))
	targetsOf(got)
	writeJSON(w, got)
}

// ---------- automatic responses ----------

// autoRespond takes the detector's automatic responses to a new finding
// and records them (skipped ones with the reason).
func (s *Server) autoRespond(f store.AnomalyFinding, set app.AnomalySetting) {
	if len(set.Respond) == 0 {
		return
	}
	now := time.Now().UTC()
	var acts []store.AnomalyAction
	skip := func(a store.AnomalyAction, why string) {
		a.Skipped = why
		acts = append(acts, a)
	}
	for _, action := range set.Respond {
		a := store.AnomalyAction{Action: action, By: anomalyBy, At: now, Auto: true}
		switch action {
		case app.AnomalyEndSessions, app.AnomalyDisableUser:
			if f.User == "" {
				skip(a, "the finding names no user")
				continue
			}
			a.Target = f.User
			var err error
			if action == app.AnomalyEndSessions {
				err = s.endSessionsOf(f.User)
			} else {
				var changed bool
				if changed, err = s.setUserDisabled(f.User, true); err == nil && !changed {
					skip(a, "disabled already")
					continue
				}
			}
			if err != nil {
				skip(a, err.Error())
				continue
			}
			acts = append(acts, a)
		case app.AnomalyRevokeToken:
			if f.Token == "" {
				skip(a, "the finding names no API token")
				continue
			}
			a.Target = f.User + "/" + f.Token
			if err := s.revokeTokenOf(f.User, f.Token); err != nil {
				skip(a, err.Error())
				continue
			}
			acts = append(acts, a)
		case app.AnomalyBlockAddress:
			if len(f.Addresses) == 0 {
				skip(a, "the finding names no address")
				continue
			}
			mins := cmp.Or(set.BlockMinutes, app.AnomalyBlockDefault)
			for _, addr := range f.Addresses[:min(len(f.Addresses), autoBlocksMax)] {
				b := a
				b.Target = addr
				p, err := s.checkBlockPrefix(addr)
				if err != nil {
					skip(b, err.Error())
					continue
				}
				blk, err := s.addBlock(p, time.Duration(mins)*time.Minute, anomalyBy, "automatic response: "+f.Detector, f.ID)
				if err != nil {
					skip(b, err.Error())
					continue
				}
				b.Target, b.Until, b.Block = blk.Prefix, blk.Until, blk.ID
				acts = append(acts, b)
			}
		}
	}
	for _, a := range acts {
		detail := fmt.Sprintf("automatic response to finding %s: %s %s", f.ID, a.Action, a.Target)
		status := http.StatusOK
		if a.Skipped != "" {
			detail += " skipped: " + a.Skipped
			status = http.StatusUnprocessableEntity
		}
		slog.Warn("audit", "user", anomalyBy, "method", "RESPOND", "finding", f.ID, "action", a.Action, "target", a.Target, "skipped", a.Skipped)
		s.emit(store.Event{Time: now, Type: "audit", User: anomalyBy, Method: "RESPOND", Name: f.ID,
			Path: "/api/security/anomalies/" + f.ID + "/respond", Status: status, Detail: clipStr(detail, 400)})
	}
	if _, err := s.recordActions(f.ID, acts); err != nil {
		slog.Warn("anomalies: automatic responses not recorded", "finding", f.ID, "err", err)
	}
}
