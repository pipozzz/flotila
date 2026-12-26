package server

// Approve, reject and acknowledge from Slack (#837).
//
// A slack channel with its Slack app's signing secret sends Block Kit
// messages: approval_requested/approval_partial with Approve and Reject,
// on-call pages with Acknowledge. Slack posts a click to the app's
// Interactivity Request URL, POST /hooks/slack/<channel>, signed with the
// signing secret (v0 HMAC-SHA256 over "v0:<timestamp>:<body>", the
// timestamp within 5 minutes, each signature taken once per replica).
//
// The Slack user (workspace + user ID, as Slack signs them) maps to a
// flotila user by a verified link: a one-time code from the Account page
// typed as "/flotila link CODE" (a slash command of the same app pointing
// at the same URL), or, when the channel turns it on, the Slack user's
// confirmed email equal to exactly one user's SSO email (users.info with
// the channel's bot token). The action then runs through the API's own
// routes as that user, via "slack": need() checks the role, lockdowns,
// archives and audits; approve() adds the approval rules (never the
// requester, required approvals, freezes). The result replaces the
// message's buttons through the interaction's response_url, which must be
// on hooks.slack.com; errors go to the clicking user only.

import (
	"bytes"
	"cmp"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/pipozzz/flotila/internal/auth"
	"github.com/pipozzz/flotila/internal/netguard"
	"github.com/pipozzz/flotila/internal/store"
)

const (
	slackMaxSkew  = 5 * time.Minute
	slackCodeTTL  = 10 * time.Minute
	slackCodesMax = 500
	slackBodyMax  = 64 << 10
)

var (
	// slackResponseHosts: where response_url may point (the only place
	// the interaction handler sends to).
	slackResponseHosts = []string{"hooks.slack.com"}
	// slackAPI: Slack's Web API (users.info for SSO email matching).
	slackAPI  = "https://slack.com/api"
	slackHTTP = netguard.Public.Client(10 * time.Second)
	// slackRun runs an action after the request was answered (Slack
	// wants an answer within 3 seconds); tests run it inline.
	slackRun = func(f func()) {
		go func() {
			defer func() {
				if r := recover(); r != nil {
					slog.Error("slack: action panicked", "panic", r)
				}
			}()
			f()
		}()
	}

	slackSecretRe   = regexp.MustCompile(`^[A-Za-z0-9]{16,128}$`)
	slackBotTokenRe = regexp.MustCompile(`^xoxb-[A-Za-z0-9-]{10,250}$`)
	slackValueRe    = regexp.MustCompile(`^[A-Za-z0-9_.~-]{1,100}$`)
)

// checkSlackInteractivity checks a slack channel's interactivity settings.
func checkSlackInteractivity(c *store.Channel) error {
	if c.SigningSecret != "" && !slackSecretRe.MatchString(c.SigningSecret) {
		return errors.New("signing_secret: the Slack app's signing secret (Basic Information → App Credentials)")
	}
	if c.BotToken != "" && !slackBotTokenRe.MatchString(c.BotToken) {
		return errors.New("bot_token: a bot token (xoxb-…) with the scope users:read.email")
	}
	if c.EmailMatch && (c.BotToken == "" || c.SigningSecret == "") {
		return errors.New("email_match: needs signing_secret and bot_token")
	}
	return nil
}

// ---------- messages ----------

// slackMessage: the text, plus Block Kit buttons when the channel takes
// interactions and the event can be acted on.
func slackMessage(c *store.Channel, e event) map[string]any {
	text := e.text()
	m := map[string]any{"text": text}
	acts := slackActions(e)
	if c.SigningSecret == "" || len(acts) == 0 {
		return m
	}
	m["blocks"] = []any{
		map[string]any{"type": "section", "text": map[string]any{"type": "mrkdwn", "text": truncRunes(slackEsc(text), 2900)}},
		map[string]any{"type": "actions", "block_id": "flotila_actions", "elements": acts},
	}
	return m
}

func slackEsc(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(s)
}

func slackButton(text, action, value, style string, confirm string) map[string]any {
	b := map[string]any{"type": "button", "text": map[string]any{"type": "plain_text", "text": text}, "action_id": action, "value": value}
	if style != "" {
		b["style"] = style
	}
	if confirm != "" {
		b["confirm"] = map[string]any{
			"title":   map[string]any{"type": "plain_text", "text": text + "?"},
			"text":    map[string]any{"type": "plain_text", "text": confirm},
			"confirm": map[string]any{"type": "plain_text", "text": text},
			"deny":    map[string]any{"type": "plain_text", "text": "Cancel"},
		}
	}
	return b
}

func slackActions(e event) []any {
	var out []any
	if e.approval != "" && slackValueRe.MatchString(e.approval) {
		out = append(out,
			slackButton("Approve", "flotila_approve", e.approval, "primary", "The change is applied as you once enough approvals are in."),
			slackButton("Reject", "flotila_reject", e.approval, "danger", "The change is dropped."))
	}
	if e.ackable && e.Incident != "" && slackValueRe.MatchString(e.Incident) {
		out = append(out, slackButton("Acknowledge", "flotila_ack", e.Incident, "primary", ""))
	}
	return out
}

// ---------- the endpoint ----------

// verifySlack checks Slack's request signature and its timestamp.
func verifySlack(secret string, h http.Header, body []byte, now time.Time) error {
	ts := h.Get("X-Slack-Request-Timestamp")
	sec, err := strconv.ParseInt(ts, 10, 64)
	if err != nil {
		return errors.New("no timestamp")
	}
	if d := now.Sub(time.Unix(sec, 0)); d > slackMaxSkew || d < -slackMaxSkew {
		return errors.New("timestamp outside 5 minutes")
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte("v0:" + ts + ":"))
	mac.Write(body)
	want := "v0=" + hex.EncodeToString(mac.Sum(nil))
	if !hmac.Equal([]byte(h.Get("X-Slack-Signature")), []byte(want)) {
		return errors.New("signature does not match")
	}
	return nil
}

// slackSeen remembers the signatures taken in the last 5 minutes (a
// request replayed within its timestamp's window is answered, not run).
var slackSeen = struct {
	sync.Mutex
	at map[string]time.Time
}{at: map[string]time.Time{}}

func slackFirst(key string, now time.Time) bool {
	slackSeen.Lock()
	defer slackSeen.Unlock()
	for k, t := range slackSeen.at {
		if now.Sub(t) > 2*slackMaxSkew {
			delete(slackSeen.at, k)
		}
	}
	if _, ok := slackSeen.at[key]; ok {
		return false
	}
	slackSeen.at[key] = now
	return true
}

// slackTries limits wrong link codes per Slack user (per replica).
var slackTries = struct {
	sync.Mutex
	at map[string][]time.Time
}{at: map[string][]time.Time{}}

func slackTryAllowed(key string, now time.Time) bool {
	slackTries.Lock()
	defer slackTries.Unlock()
	ts := slices.DeleteFunc(slackTries.at[key], func(t time.Time) bool { return now.Sub(t) > 15*time.Minute })
	slackTries.at[key] = ts
	if len(ts) == 0 {
		delete(slackTries.at, key)
	}
	return len(ts) < 5
}

func slackTryFailed(key string, now time.Time) {
	slackTries.Lock()
	defer slackTries.Unlock()
	slackTries.at[key] = append(slackTries.at[key], now)
}

// slackHook: POST /hooks/slack/{channel}, Slack's interactions and slash
// commands for one channel's Slack app.
func (s *Server) slackHook(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(io.LimitReader(r.Body, slackBodyMax+1))
	if err != nil || len(body) > slackBodyMax {
		httpErr(w, http.StatusRequestEntityTooLarge, errors.New("request too large"))
		return
	}
	c, err := s.store.GetChannel(r.PathValue("channel"))
	now := time.Now()
	// The same answer for a channel without buttons as for a bad
	// signature: the endpoint does not tell which channels take them.
	if err != nil || c.Kind != "slack" || c.SigningSecret == "" || verifySlack(c.SigningSecret, r.Header, body, now) != nil {
		httpErr(w, 401, errors.New("the request's signature or timestamp is not valid"))
		return
	}
	seenKey := c.Name + "\x00" + r.Header.Get("X-Slack-Signature")
	if !slackFirst(seenKey, now) {
		w.WriteHeader(http.StatusOK) // a retry or a replay: taken already
		return
	}
	// Across replicas too; a store error lets it through (the actions
	// themselves refuse a second approve, reject or acknowledge).
	if first, err := s.store.MarkSlackSeen(seenKey, now, 2*slackMaxSkew); !first {
		w.WriteHeader(http.StatusOK)
		return
	} else if err != nil {
		slog.Warn("slack: replay record not written", "err", err)
	}
	form, err := url.ParseQuery(string(body))
	if err != nil {
		httpErr(w, 400, errors.New("not a form"))
		return
	}
	switch {
	case form.Get("payload") != "":
		s.slackInteraction(w, c, form.Get("payload"))
	case form.Get("command") != "":
		s.slackCommand(w, c, form, now)
	default:
		httpErr(w, 400, errors.New("neither an interaction nor a command"))
	}
}

type slackInteractionPayload struct {
	Type string `json:"type"`
	Team struct {
		ID string `json:"id"`
	} `json:"team"`
	User struct {
		ID       string `json:"id"`
		Username string `json:"username"`
		TeamID   string `json:"team_id"`
	} `json:"user"`
	ResponseURL string `json:"response_url"`
	Actions     []struct {
		ActionID string `json:"action_id"`
		Value    string `json:"value"`
	} `json:"actions"`
	Message struct {
		Blocks []json.RawMessage `json:"blocks"`
	} `json:"message"`
}

// slackResponseOK: response_url is an https URL on Slack's hooks host.
func slackResponseOK(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && u.Scheme == "https" && u.User == nil && slices.Contains(slackResponseHosts, u.Host)
}

func (s *Server) slackInteraction(w http.ResponseWriter, c *store.Channel, raw string) {
	var p slackInteractionPayload
	if err := json.Unmarshal([]byte(raw), &p); err != nil {
		httpErr(w, 400, errors.New("payload: not JSON"))
		return
	}
	if p.Type != "block_actions" || len(p.Actions) == 0 {
		w.WriteHeader(http.StatusOK) // nothing flotila asked for
		return
	}
	if !slackResponseOK(p.ResponseURL) {
		httpErr(w, 400, errors.New("response_url: not Slack's"))
		return
	}
	w.WriteHeader(http.StatusOK)
	slackRun(func() { s.slackAct(c, &p) })
}

// slackAct runs the clicked action as the linked user and tells Slack.
func (s *Server) slackAct(c *store.Channel, p *slackInteractionPayload) {
	act := p.Actions[0]
	if !slackValueRe.MatchString(act.Value) {
		return
	}
	var path, body, verb string
	switch act.ActionID {
	case "flotila_approve":
		path, body, verb = "/api/approvals/"+act.Value+"/approve", `{"comment":"from Slack"}`, "approve"
	case "flotila_reject":
		path, body, verb = "/api/approvals/"+act.Value+"/reject", `{"comment":"rejected from Slack"}`, "reject"
	case "flotila_ack":
		path, verb = "/api/oncall/incidents/"+act.Value+"/ack", "acknowledge"
	default:
		return
	}
	// The workspace the click came from, as /flotila link records it
	// (the command's team_id).
	team := cmp.Or(p.Team.ID, p.User.TeamID)
	u, why := s.slackUser(c, team, p.User.ID, p.User.Username)
	if u == nil {
		slackRespond(p.ResponseURL, map[string]any{"response_type": "ephemeral", "replace_original": false, "text": why})
		return
	}
	id := s.identityFor(u, "slack", nil)
	code, out := s.asSlack(id, path, body)
	final, text := slackResult(verb, u.Name, code, out)
	if !final {
		slackRespond(p.ResponseURL, map[string]any{"response_type": "ephemeral", "replace_original": false, "text": slackEsc(text)})
		return
	}
	// The message without its buttons (or with them, while more approvals
	// are needed), and who did what.
	var blocks []any
	keep := strings.Contains(text, "more approval")
	for _, b := range p.Message.Blocks {
		var head struct {
			Type    string `json:"type"`
			BlockID string `json:"block_id"`
		}
		if json.Unmarshal(b, &head) != nil || (head.Type == "actions" && head.BlockID == "flotila_actions" && !keep) {
			continue
		}
		blocks = append(blocks, b)
		if len(blocks) >= 45 {
			break
		}
	}
	blocks = append(blocks, map[string]any{"type": "context", "elements": []any{map[string]any{"type": "mrkdwn", "text": slackEsc(text)}}})
	slackRespond(p.ResponseURL, map[string]any{"replace_original": true, "text": slackEsc(text), "blocks": blocks})
}

// asSlack sends a request through the API's routes as id (need() checks
// the role, scopes, lockdowns and archives and audits it).
func (s *Server) asSlack(id identity, path, body string) (int, []byte) {
	ctx := context.WithValue(context.Background(), hookIDKey{}, id)
	req := httptest.NewRequestWithContext(ctx, http.MethodPost, path, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	if s.mux == nil {
		return 500, []byte(`{"error":"no routes"}`)
	}
	s.mux.ServeHTTP(rec, req)
	return rec.Code, rec.Body.Bytes()
}

// slackResult: whether the action happened (the message is updated for
// everyone) and the line saying so; otherwise why not (to the clicker).
func slackResult(verb, user string, code int, out []byte) (bool, string) {
	var v struct {
		Error    string `json:"error"`
		Status   string `json:"status"`
		Message  string `json:"message"`
		Approval *struct {
			Status string `json:"status"`
			Error  string `json:"error"`
		} `json:"approval"`
		AckedBy string `json:"acked_by"`
	}
	json.Unmarshal(out, &v)
	if code >= 300 && (v.Approval == nil || v.Approval.Status != store.ApprovalFailed) {
		msg := cmp.Or(v.Error, http.StatusText(code))
		if code == 409 && strings.Contains(string(out), `"stale"`) {
			msg = "the target changed since the request: review it again in flotila"
		}
		return false, fmt.Sprintf("Could not %s: %s", verb, msg)
	}
	switch {
	case verb == "acknowledge":
		return true, fmt.Sprintf("✅ Acknowledged by %s (from Slack). Escalation stopped.", user)
	case verb == "reject":
		return true, fmt.Sprintf("❌ Rejected by %s (from Slack).", user)
	case v.Status == "partially approved":
		return true, fmt.Sprintf("👍 %s (from Slack): %s.", user, v.Message)
	case v.Approval != nil && v.Approval.Status == store.ApprovalFailed:
		return true, fmt.Sprintf("⚠️ Approved by %s (from Slack), but applying it failed: %s", user, v.Approval.Error)
	}
	return true, fmt.Sprintf("✅ Approved by %s (from Slack) and applied.", user)
}

// slackUser maps a Slack user to an enabled flotila user, or says why not.
func (s *Server) slackUser(c *store.Channel, team, slackUser, slackName string) (*auth.User, string) {
	howto := "Your Slack account is not linked to flotila yet: on flotila's Account page, under Slack, make a link code and type `/flotila link CODE` here."
	if !store.SlackIDRe.MatchString(team) || !store.SlackIDRe.MatchString(slackUser) {
		return nil, howto
	}
	l, err := s.store.SlackLinkOf(team, slackUser)
	if err != nil {
		return nil, "flotila could not read the link right now: try again"
	}
	if l == nil && c.EmailMatch && c.BotToken != "" {
		if u := s.slackEmailUser(c, team, slackUser); u != nil {
			l = &store.SlackLink{Team: team, SlackUser: slackUser, SlackName: trunc(slackName, 80), User: u.Name, Via: "sso_email", Linked: time.Now().UTC(), Gen: u.Gen}
			if err := s.store.PutSlackLink(l); err != nil {
				return nil, "flotila could not store the link right now: try again"
			}
			s.emit(store.Event{Time: l.Linked, Type: "slack_linked", Name: u.Name, User: u.Name,
				Detail: fmt.Sprintf("Slack user %s (%s/%s) linked by SSO email through channel %s", l.SlackName, team, slackUser, c.Name)})
		}
	}
	if l == nil {
		return nil, howto
	}
	u, err := s.store.GetUser(l.User)
	if err != nil || u.Disabled {
		return nil, "The flotila account this Slack user is linked to is disabled or gone."
	}
	if u.Gen != l.Gen {
		// The user changed the password, signed out everywhere or had
		// sessions revoked since: the link ended with them.
		s.store.DeleteSlackLink(l.ID())
		return nil, "This Slack link ended when the flotila account's sign-ins were reset: link again with a new code from the Account page."
	}
	id := s.identityFor(u, "slack", nil)
	if st := s.twoFactorPolicy().state(u, id.identityTop(), time.Now()); st.Status == "blocked" {
		return nil, "Your flotila account needs a second factor first: set one up on the Account page."
	}
	return u, ""
}

// slackGet calls a Slack Web API method with the channel's bot token.
func slackGet(c *store.Channel, method string, v any) error {
	req, err := http.NewRequest(http.MethodGet, slackAPI+"/"+method, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.BotToken)
	resp, err := slackHTTP.Do(req)
	if err != nil {
		return netguardSafe(err)
	}
	defer resp.Body.Close()
	return json.NewDecoder(io.LimitReader(resp.Body, 256<<10)).Decode(v)
}

// slackEmailUser: the one enabled user whose SSO email is the Slack user's
// confirmed email (nil: none, several, or Slack did not say). Only for a
// member of the bot's own workspace, clicking in it: another
// organisation's admins (Slack Connect) set their users' emails.
func (s *Server) slackEmailUser(c *store.Channel, team, slackUser string) *auth.User {
	var self struct {
		OK     bool   `json:"ok"`
		Error  string `json:"error"`
		TeamID string `json:"team_id"`
	}
	if err := slackGet(c, "auth.test", &self); err != nil || !self.OK || self.TeamID == "" || self.TeamID != team {
		slog.Warn("slack: email match refused", "channel", c.Name, "err", cmp.Or(self.Error, "another workspace"))
		return nil
	}
	var v struct {
		OK    bool   `json:"ok"`
		Error string `json:"error"`
		User  struct {
			TeamID           string `json:"team_id"`
			Deleted          bool   `json:"deleted"`
			IsBot            bool   `json:"is_bot"`
			IsEmailConfirmed bool   `json:"is_email_confirmed"`
			Profile          struct {
				Email string `json:"email"`
			} `json:"profile"`
		} `json:"user"`
	}
	if err := slackGet(c, "users.info?user="+url.QueryEscape(slackUser), &v); err != nil || !v.OK {
		slog.Warn("slack: users.info refused", "channel", c.Name, "err", v.Error)
		return nil
	}
	email := strings.TrimSpace(v.User.Profile.Email)
	if v.User.TeamID != self.TeamID || v.User.Deleted || v.User.IsBot || !v.User.IsEmailConfirmed || !strings.Contains(email, "@") {
		return nil
	}
	users, err := s.store.ListUsers()
	if err != nil {
		return nil
	}
	var found *auth.User
	for _, u := range users {
		if u.Disabled {
			continue
		}
		for _, e := range u.SSO {
			if strings.Contains(e, "@") && strings.EqualFold(strings.TrimSpace(e), email) {
				if found != nil && found.Name != u.Name {
					return nil // ambiguous: link by code instead
				}
				found = u
			}
		}
	}
	return found
}

// netguardSafe drops a URL (it may carry a token) from a client error.
func netguardSafe(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		return ue.Err
	}
	return err
}

// slackRespond posts to an interaction's response_url (Slack's host only).
func slackRespond(target string, msg map[string]any) {
	if !slackResponseOK(target) {
		return
	}
	b, _ := json.Marshal(msg)
	req, err := http.NewRequest(http.MethodPost, target, bytes.NewReader(b))
	if err != nil {
		return
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := slackHTTP.Do(req)
	if err != nil {
		slog.Warn("slack: response not sent", "err", netguardSafe(err))
		return
	}
	resp.Body.Close()
	if resp.StatusCode >= 300 {
		slog.Warn("slack: response refused", "status", resp.StatusCode)
	}
}

// ---------- the slash command ----------

func slackCodeHash(code string) string {
	h := sha256.Sum256([]byte("slack-link:" + code))
	return hex.EncodeToString(h[:])
}

// slackCommand answers "/flotila link CODE", "/flotila unlink" and
// "/flotila whoami" (only to the user who typed it).
func (s *Server) slackCommand(w http.ResponseWriter, c *store.Channel, f url.Values, now time.Time) {
	reply := func(text string) {
		writeJSON(w, map[string]string{"response_type": "ephemeral", "text": text})
	}
	team, su := f.Get("team_id"), f.Get("user_id")
	if !store.SlackIDRe.MatchString(team) || !store.SlackIDRe.MatchString(su) {
		reply("Slack did not say who you are.")
		return
	}
	cmdName := f.Get("command")
	verb, arg, _ := strings.Cut(strings.TrimSpace(f.Get("text")), " ")
	switch strings.ToLower(verb) {
	case "link":
		key := team + "-" + su
		if !slackTryAllowed(key, now) {
			reply("Too many wrong codes: wait 15 minutes.")
			return
		}
		code := normCLICode(arg)
		var sc *store.SlackCode
		var err error
		if code != "" {
			sc, err = s.store.TakeSlackCode(slackCodeHash(code))
		}
		if err != nil {
			reply("flotila could not check the code right now: try again.")
			return
		}
		if sc == nil || !now.Before(sc.Expires) {
			slackTryFailed(key, now)
			reply("That code is unknown, used or expired: make a new one on flotila's Account page.")
			return
		}
		u, err := s.store.GetUser(sc.User)
		if err == nil && u.Gen != sc.Gen {
			reply("That code ended when the account's sign-ins were reset: make a new one.")
			return
		}
		if err != nil || u.Disabled {
			reply("The flotila account of that code is disabled or gone.")
			return
		}
		l := &store.SlackLink{Team: team, SlackUser: su, SlackName: trunc(f.Get("user_name"), 80), User: u.Name, Via: "code", Linked: now.UTC(), Gen: u.Gen}
		if err := s.store.PutSlackLink(l); err != nil {
			reply("flotila could not store the link right now: try again.")
			return
		}
		s.emit(store.Event{Time: l.Linked, Type: "slack_linked", Name: u.Name, User: u.Name,
			Detail: fmt.Sprintf("Slack user %s (%s/%s) linked by code through channel %s", l.SlackName, team, su, c.Name)})
		reply(fmt.Sprintf("Linked: buttons you click in flotila's messages now act as the flotila user *%s*.", slackEsc(u.Name)))
	case "unlink":
		l, err := s.store.SlackLinkOf(team, su)
		if err != nil {
			reply("flotila could not read the link right now: try again.")
			return
		}
		if l == nil {
			reply("Your Slack account is not linked.")
			return
		}
		if err := s.store.DeleteSlackLink(l.ID()); err != nil {
			reply("flotila could not remove the link right now: try again.")
			return
		}
		s.emit(store.Event{Time: now.UTC(), Type: "slack_unlinked", Name: l.User, User: l.User,
			Detail: fmt.Sprintf("Slack user %s (%s/%s) unlinked from Slack", l.SlackName, team, su)})
		reply("Unlinked.")
	case "whoami":
		l, _ := s.store.SlackLinkOf(team, su)
		if l == nil {
			reply("Your Slack account is not linked to flotila.")
			return
		}
		reply(fmt.Sprintf("You act as the flotila user *%s* (linked %s by %s).", slackEsc(l.User), l.Linked.Format("2006-01-02"), map[string]string{"code": "code", "sso_email": "SSO email"}[l.Via]))
	default:
		reply(fmt.Sprintf("`%[1]s link CODE` links your Slack account (the code is on flotila's Account page), `%[1]s unlink` removes the link, `%[1]s whoami` shows it.", slackEsc(cmp.Or(cmdName, "/flotila"))))
	}
}

// ---------- API: the caller's links ----------

type slackLinkView struct {
	ID        string    `json:"id"`
	Team      string    `json:"team"`
	SlackUser string    `json:"slack_user"`
	SlackName string    `json:"slack_name,omitempty"`
	Via       string    `json:"via"`
	Linked    time.Time `json:"linked"`
}

// GET /api/me/slack: the caller's Slack links and the channels with
// buttons (names only).
func (s *Server) getMySlack(w http.ResponseWriter, r *http.Request) {
	ls, err := s.store.SlackLinks(who(r).Name)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	out := []slackLinkView{}
	for _, l := range ls {
		out = append(out, slackLinkView{ID: l.ID(), Team: l.Team, SlackUser: l.SlackUser, SlackName: l.SlackName, Via: l.Via, Linked: l.Linked})
	}
	chans := []string{}
	if cs, err := s.store.ListChannels(); err == nil {
		for _, c := range cs {
			if c.Kind == "slack" && c.SigningSecret != "" {
				chans = append(chans, c.Name)
			}
		}
	}
	writeJSON(w, map[string]any{"links": out, "channels": chans})
}

// POST /api/me/slack/code: a one-time code (10 minutes) the caller types
// into Slack as "/flotila link CODE".
func (s *Server) createSlackCode(w http.ResponseWriter, r *http.Request) {
	id := who(r)
	// Only a browser session (with a recent sign-in confirmation): a
	// link acts with the user's full roles, which an API token limited
	// to projects, a role or scopes must not hand out.
	if id.Via != "session" {
		httpErr(w, 403, errors.New("link Slack from the Account page in the browser: API tokens cannot"))
		return
	}
	u, err := s.store.GetUser(id.Name)
	if err != nil {
		httpErr(w, 422, errors.New("only user accounts link Slack"))
		return
	}
	now := time.Now().UTC()
	n, err := s.store.PruneSlackCodes(slackCodeTTL, now)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	if n >= slackCodesMax {
		httpErr(w, 429, errors.New("too many link codes waiting: try again in a few minutes"))
		return
	}
	for range 5 {
		code := newCLICode()
		c := &store.SlackCode{Hash: slackCodeHash(code), User: u.Name, Gen: u.Gen, Created: now, Expires: now.Add(slackCodeTTL)}
		if err := s.store.CreateSlackCode(c); err != nil {
			continue // taken (or a write error): another code
		}
		w.WriteHeader(http.StatusCreated)
		writeJSON(w, map[string]any{"code": code, "expires": c.Expires, "command": "/flotila link " + code})
		return
	}
	httpErr(w, 500, errors.New("no code could be stored"))
}

// DELETE /api/me/slack/links/{id}: remove one of the caller's links.
func (s *Server) deleteMySlackLink(w http.ResponseWriter, r *http.Request) {
	team, su, ok := strings.Cut(r.PathValue("id"), "-")
	if !ok {
		httpErr(w, 404, errors.New("no such link"))
		return
	}
	l, err := s.store.SlackLinkOf(team, su)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	if l == nil || l.User != who(r).Name {
		httpErr(w, 404, errors.New("no such link"))
		return
	}
	if err := s.store.DeleteSlackLink(l.ID()); err != nil {
		httpErr(w, 500, err)
		return
	}
	s.emit(store.Event{Time: time.Now().UTC(), Type: "slack_unlinked", Name: l.User, User: l.User,
		Detail: fmt.Sprintf("Slack user %s (%s/%s) unlinked on the Account page", l.SlackName, l.Team, l.SlackUser)})
	w.WriteHeader(http.StatusNoContent)
}
