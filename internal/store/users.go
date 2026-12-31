package store

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/auth"
)

const (
	userPrefix  = "flotila/users/"
	tokenPrefix = "flotila/tokens/"
	systemPath  = "flotila/system"
)

// GetUser returns the user record (ErrNotFound if none).
func (s *Store) GetUser(name string) (*auth.User, error) {
	v, err := s.peekFresh(userPrefix + name)
	if err != nil {
		return nil, err
	}
	if v == nil {
		return nil, ErrNotFound
	}
	var u auth.User
	if err := json.Unmarshal([]byte(v.Items["user"]), &u); err != nil {
		return nil, fmt.Errorf("decode user %s: %w", name, err)
	}
	return &u, nil
}

func (s *Store) PutUser(u *auth.User) error {
	b, err := json.Marshal(u)
	if err != nil {
		return err
	}
	_, _, err = s.c.Variables().Create(&api.Variable{Path: userPrefix + u.Name, Items: api.VariableItems{"user": string(b)}}, nil)
	return err
}

// UpdateUser changes a user record check-and-set: fn gets the record as
// the leader has it and may refuse (its error is returned as is); a write
// that raced another is retried with the newer record. For changes that
// must not be lost or applied twice (a TOTP step or recovery code used, a
// passkey challenge spent): two replicas checking the same code at once
// both pass a plain read, but only one passes here.
func (s *Store) UpdateUser(name string, fn func(*auth.User) error) (*auth.User, error) {
	for range 5 {
		v, _, err := s.c.Variables().Peek(userPrefix+name, nil)
		if err != nil {
			return nil, err
		}
		if v == nil {
			return nil, ErrNotFound
		}
		var u auth.User
		if err := json.Unmarshal([]byte(v.Items["user"]), &u); err != nil {
			return nil, fmt.Errorf("decode user %s: %w", name, err)
		}
		if err := fn(&u); err != nil {
			return nil, err
		}
		b, err := json.Marshal(&u)
		if err != nil {
			return nil, err
		}
		err = s.checkedPut(&api.Variable{Path: userPrefix + name, ModifyIndex: v.ModifyIndex, Items: api.VariableItems{"user": string(b)}})
		if err == nil {
			return &u, nil
		}
		if !errors.As(err, new(api.ErrCASConflict)) {
			return nil, err
		}
	}
	return nil, errors.New("user: too many concurrent writes")
}

// DeleteUser removes the user and all of their API tokens.
func (s *Store) DeleteUser(name string) error {
	toks, err := s.ListTokens(name)
	if err != nil {
		return err
	}
	for _, t := range toks {
		if err := s.DeleteToken(name, t.ID); err != nil {
			return err
		}
	}
	if err := s.DeleteSessions(name); err != nil {
		return err
	}
	if err := s.DeleteSignIns(name); err != nil {
		return err
	}
	_, err = s.c.Variables().Delete(userPrefix+name, nil)
	return err
}

func (s *Store) ListUsers() ([]*auth.User, error) {
	metas, _, err := s.c.Variables().PrefixList(userPrefix, &api.QueryOptions{AllowStale: true})
	if err != nil {
		return nil, err
	}
	out := []*auth.User{}
	for _, m := range metas {
		if u, err := s.GetUser(strings.TrimPrefix(m.Path, userPrefix)); err == nil {
			out = append(out, u)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// HasUsers reports whether any user exists (auth is then mandatory). One
// entry is enough: the sign-in page's hint asks this without a sign-in.
func (s *Store) HasUsers() (bool, error) {
	metas, _, err := s.c.Variables().PrefixList(userPrefix, &api.QueryOptions{AllowStale: true, PerPage: 1})
	return len(metas) > 0, err
}

func tokenPath(user, id string) string { return tokenPrefix + user + "/" + id }

func (s *Store) PutToken(user string, t auth.Token) error {
	b, err := json.Marshal(t)
	if err != nil {
		return err
	}
	_, _, err = s.c.Variables().Create(&api.Variable{Path: tokenPath(user, t.ID), Items: api.VariableItems{"token": string(b)}}, nil)
	return err
}

func (s *Store) GetToken(user, id string) (*auth.Token, error) {
	v, err := s.peekFresh(tokenPath(user, id))
	if err != nil {
		return nil, err
	}
	if v == nil {
		return nil, ErrNotFound
	}
	var t auth.Token
	if err := json.Unmarshal([]byte(v.Items["token"]), &t); err != nil {
		return nil, err
	}
	return &t, nil
}

func (s *Store) DeleteToken(user, id string) error {
	if _, err := s.c.Variables().Delete(tokenPath(user, id), nil); err != nil {
		return err
	}
	// The usage record is best effort: the token is revoked already.
	if err := s.DeleteTokenUsage(TokenUsageKey(user, id)); err != nil {
		slog.Warn("token usage: not removed", "user", user, "token", id, "err", err)
	}
	return nil
}

func (s *Store) ListTokens(user string) ([]auth.Token, error) {
	metas, _, err := s.c.Variables().PrefixList(tokenPrefix+user+"/", &api.QueryOptions{AllowStale: true})
	if err != nil {
		return nil, err
	}
	out := []auth.Token{}
	for _, m := range metas {
		if t, err := s.GetToken(user, strings.TrimPrefix(m.Path, tokenPrefix+user+"/")); err == nil {
			out = append(out, *t)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Created.After(out[j].Created) })
	return out, nil
}

// TouchToken records the token's last use. Check-and-set on the record
// read, so a token revoked meanwhile is not written back.
func (s *Store) TouchToken(user, id string, at time.Time) error {
	v, _, err := s.c.Variables().Peek(tokenPath(user, id), nil)
	if err != nil || v == nil {
		return err
	}
	var t auth.Token
	if err := json.Unmarshal([]byte(v.Items["token"]), &t); err != nil {
		return err
	}
	if !at.After(t.LastUsed) {
		return nil
	}
	t.LastUsed = at
	b, err := json.Marshal(t)
	if err != nil {
		return err
	}
	v.Items = api.VariableItems{"token": string(b)}
	return s.checkedPut(v)
}

// UpdateToken changes a token's record check-and-set (ErrNotFound when
// it is gone: a revoked token is never written back).
func (s *Store) UpdateToken(user, id string, fn func(*auth.Token)) (*auth.Token, error) {
	v, _, err := s.c.Variables().Peek(tokenPath(user, id), nil)
	if err != nil {
		return nil, err
	}
	if v == nil {
		return nil, ErrNotFound
	}
	var t auth.Token
	if err := json.Unmarshal([]byte(v.Items["token"]), &t); err != nil {
		return nil, err
	}
	fn(&t)
	b, err := json.Marshal(t)
	if err != nil {
		return nil, err
	}
	v.Items = api.VariableItems{"token": string(b)}
	return &t, s.checkedPut(v)
}

// UserToken is a token with its owner (AllTokens).
type UserToken struct {
	User string `json:"user"`
	auth.Token
}

// AllTokens lists every user's tokens (stale reads: reports and events).
func (s *Store) AllTokens() ([]UserToken, error) {
	metas, _, err := s.c.Variables().PrefixList(tokenPrefix, &api.QueryOptions{AllowStale: true})
	if err != nil {
		return nil, err
	}
	out := []UserToken{}
	for _, m := range metas {
		user, id, ok := strings.Cut(strings.TrimPrefix(m.Path, tokenPrefix), "/")
		if !ok {
			continue
		}
		v, _, err := s.c.Variables().Peek(m.Path, Stale)
		if err != nil || v == nil {
			continue
		}
		var t auth.Token
		if json.Unmarshal([]byte(v.Items["token"]), &t) != nil || t.ID != id {
			continue
		}
		t.Hash = ""
		out = append(out, UserToken{User: user, Token: t})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].User != out[j].User {
			return out[i].User < out[j].User
		}
		return out[i].Created.Before(out[j].Created)
	})
	return out, nil
}

// SessionKey returns the cluster-wide cookie signing key, creating it on
// first use. Check-and-set, so two replicas starting together agree on one.
func (s *Store) SessionKey() ([]byte, error) {
	for range 3 {
		v, _, err := s.c.Variables().Peek(systemPath, nil)
		if err != nil {
			return nil, err
		}
		if v != nil && v.Items["session_key"] != "" {
			return hex.DecodeString(v.Items["session_key"])
		}
		nv := &api.Variable{Path: systemPath, Items: api.VariableItems{"session_key": auth.NewKey()}}
		if v != nil {
			nv.ModifyIndex = v.ModifyIndex
			for k, val := range v.Items {
				nv.Items[k] = val
			}
			nv.Items["session_key"] = auth.NewKey()
		}
		if err := s.checkedPut(nv); err == nil {
			return hex.DecodeString(nv.Items["session_key"])
		}
		// lost the race (or transient error): read again
	}
	return nil, fmt.Errorf("could not create session key")
}

// ---------- notifications ----------

const (
	notifyPrefix    = "flotila/notify/"
	notifyStatePath = "flotila/notify-state"
)

// Channel is where notifications go. URL (slack, discord, teams,
// mattermost, googlechat, webhook), Token (telegram, ntfy, pagerduty's
// routing key, gotify's and pushover's app token, matrix's access token,
// opsgenie's API key) and Password (email) are secrets; ntfy's, gotify's
// and matrix's URL is the server, not a secret.
type Channel struct {
	Name  string `json:"name"`
	Kind  string `json:"kind"` // slack | discord | telegram | webhook | email | ntfy | teams | pagerduty | mattermost | googlechat | gotify | pushover | matrix | opsgenie
	URL   string `json:"url,omitempty"`
	Token string `json:"token,omitempty"`
	Chat  string `json:"chat,omitempty"`  // telegram's chat, matrix's room ID
	Topic string `json:"topic,omitempty"` // ntfy
	// email: SMTP server, TLS "starttls" (default), "tls" or "none".
	Host     string   `json:"host,omitempty"`
	Port     int      `json:"port,omitempty"`
	TLS      string   `json:"tls,omitempty"`
	User     string   `json:"user,omitempty"`
	Password string   `json:"password,omitempty"`
	From     string   `json:"from,omitempty"`
	To       []string `json:"to,omitempty"`
	// pushover: User is the user or group key; emergency messages (firing
	// critical alerts) repeat every Retry seconds until acknowledged or
	// Expire seconds pass (defaults 60 and 3600).
	Retry  int `json:"retry,omitempty"`
	Expire int `json:"expire,omitempty"`
	// opsgenie: the account's region, "us" (default) or "eu".
	Region   string   `json:"region,omitempty"`
	Events   []string `json:"events"`
	Projects []string `json:"projects,omitempty"` // empty = all
	// Known: the events there were when Events was chosen. A channel with all
	// alerts of then gets later versions' new ones too (server/notify.go).
	Known []string `json:"known,omitempty"`
	// Templates: message templates (text/template) by event kind or
	// "default" (server/notifytemplates.go).
	Templates map[string]string `json:"templates,omitempty"`
	// slack: interactivity (server/slack.go). SigningSecret, the Slack
	// app's, verifies its requests to /hooks/slack/<channel>; messages of
	// approvals and on-call pages then carry buttons. With EmailMatch and
	// BotToken (scope users:read.email), a Slack user not linked yet whose
	// confirmed email is one flotila user's SSO email acts as that user.
	// Both secrets are write-only.
	SigningSecret string `json:"signing_secret,omitempty"`
	BotToken      string `json:"bot_token,omitempty"`
	EmailMatch    bool   `json:"email_match,omitempty"`
	// Contact: a user's own contact method made into a channel (never
	// stored): sent under the "contacts" outbound policy.
	Contact bool `json:"-"`
}

func (s *Store) GetChannel(name string) (*Channel, error) {
	v, _, err := s.c.Variables().Peek(notifyPrefix+name, Stale)
	if err != nil {
		return nil, err
	}
	if v == nil {
		return nil, ErrNotFound
	}
	var c Channel
	return &c, json.Unmarshal([]byte(v.Items["channel"]), &c)
}

func (s *Store) PutChannel(c *Channel) error {
	b, _ := json.Marshal(c)
	_, _, err := s.c.Variables().Create(&api.Variable{Path: notifyPrefix + c.Name, Items: api.VariableItems{"channel": string(b)}}, nil)
	return err
}

func (s *Store) DeleteChannel(name string) error {
	_, err := s.c.Variables().Delete(notifyPrefix+name, nil)
	return err
}

func (s *Store) ListChannels() ([]*Channel, error) {
	metas, _, err := s.c.Variables().PrefixList(notifyPrefix, &api.QueryOptions{AllowStale: true})
	if err != nil {
		return nil, err
	}
	out := []*Channel{}
	for _, m := range metas {
		if c, err := s.GetChannel(strings.TrimPrefix(m.Path, notifyPrefix)); err == nil {
			out = append(out, c)
		}
	}
	return out, nil
}

// NotifyState is what has been notified already (shared by all replicas).
type NotifyState struct {
	Since time.Time            `json:"since"`
	Seen  map[string]time.Time `json:"seen"`
	// Alerts: conditions by key with the time they were first seen, and
	// those that lasted long enough to be sent (until they clear).
	Pending map[string]time.Time `json:"pending,omitempty"`
	Firing  map[string]Alert     `json:"firing,omitempty"`
}

// Alert is a condition that was sent, kept to send its resolution.
type Alert struct {
	Event   string    `json:"event"`
	Name    string    `json:"name"`
	Project string    `json:"project,omitempty"`
	Detail  string    `json:"detail"`
	Since   time.Time `json:"since"`
	// The rule that fired it and where it went (the resolution follows).
	Rule     string   `json:"rule,omitempty"`
	Channels []string `json:"channels,omitempty"`
	Silenced bool     `json:"silenced,omitempty"`
	// Runbook: the rule's runbook link as it fired (a URL, or a #/ page
	// of the UI without a public URL).
	Runbook string `json:"runbook,omitempty"`
}

// NotifyState returns the state and its modify index (0 = not created yet).
func (s *Store) NotifyState() (*NotifyState, uint64, error) {
	v, _, err := s.c.Variables().Peek(notifyStatePath, nil)
	if err != nil {
		return nil, 0, err
	}
	st := &NotifyState{}
	if v == nil {
		return st, 0, nil
	}
	return st, v.ModifyIndex, json.Unmarshal([]byte(v.Items["state"]), st)
}

// ClaimNotifyState writes the state only if nobody wrote since idx.
func (s *Store) ClaimNotifyState(st *NotifyState, idx uint64) error {
	b, _ := json.Marshal(st)
	v := &api.Variable{Path: notifyStatePath, ModifyIndex: idx, Items: api.VariableItems{"state": string(b)}}
	return s.checkedPut(v)
}

// checkedPut writes only if the variable is unchanged since ModifyIndex
// (0 = must not exist yet).
func (s *Store) checkedPut(v *api.Variable) error {
	var err error
	if v.ModifyIndex == 0 {
		_, _, err = s.c.Variables().CheckedCreate(v, nil)
	} else {
		_, _, err = s.c.Variables().CheckedUpdate(v, nil)
	}
	return err
}

// peekFresh reads a variable from any server and, if it is not there, once
// more from the leader: a user or token created a moment ago through
// another replica may not have reached the follower serving stale reads.
func (s *Store) peekFresh(path string) (*api.Variable, error) {
	v, _, err := s.c.Variables().Peek(path, Stale)
	if err == nil && v == nil {
		v, _, err = s.c.Variables().Peek(path, nil)
	}
	return v, err
}
