package server

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/pipozzz/flotila/internal/auth"
	"github.com/pipozzz/flotila/internal/store"
)

// Dormant accounts and unused tokens: a cluster policy (admin, in
// flotila/dormancy-policy) that disables accounts without activity for
// users_days and revokes API tokens unused for tokens_days. A loop under a
// lease warns the owner warn_days before (account_dormant/token_dormant
// events: the user's inbox, their email and the channels that subscribe),
// then acts. An account's activity is its last successful sign-in (the
// sign-in history's last_ok), the last use of any of its tokens, its
// creation, and the loop seeing it enabled again after it disabled it.
// A warning always comes first, so a new policy acts no sooner than
// warn_days after it is saved.
//
// Never acted on: the last enabled admin (the most recently active admin
// stays), the root token (it is no account), CI tokens (stateless),
// accounts and tokens on the exempt lists, disabled accounts and their
// tokens, expired tokens (refused anyway), and accounts an SSO provider
// manages (SCIM, or SSO without a password) unless include_managed.

const (
	dormancyDay       = 24 * time.Hour
	dormancyEvery     = time.Hour
	dormancyMinDays   = 7
	dormancyMaxDays   = 3650
	dormancyMaxWarn   = 90
	dormancyMaxExempt = 200
	// dormancyStale: the health check warns when the loop has not run
	// for this long while the policy is on.
	dormancyStale = 3 * time.Hour
	// dormancyHealthDays: with the policy off, the health check counts
	// accounts and tokens idle this long.
	dormancyHealthDays = 90
)

type dormancyPolicy struct {
	UsersDays      int      `json:"users_days"`
	TokensDays     int      `json:"tokens_days"`
	WarnDays       int      `json:"warn_days"`
	IncludeManaged bool     `json:"include_managed"`
	ExemptUsers    []string `json:"exempt_users"`
	ExemptTokens   []string `json:"exempt_tokens"`
}

const dormancyLastAdmin = "the last enabled admin"

func (p dormancyPolicy) on() bool { return p.UsersDays > 0 || p.TokensDays > 0 }

func defaultDormancyPolicy() dormancyPolicy {
	return dormancyPolicy{WarnDays: 7, ExemptUsers: []string{}, ExemptTokens: []string{}}
}

// normalize sorts and dedupes the lists and checks the values.
func (p *dormancyPolicy) normalize() error {
	var errs []error
	for _, d := range []struct {
		name string
		v    int
	}{{"users_days", p.UsersDays}, {"tokens_days", p.TokensDays}} {
		if d.v != 0 && (d.v < dormancyMinDays || d.v > dormancyMaxDays) {
			errs = append(errs, fmt.Errorf("%s: 0 (off) or %d-%d", d.name, dormancyMinDays, dormancyMaxDays))
		} else if d.v != 0 && p.WarnDays >= d.v {
			errs = append(errs, fmt.Errorf("warn_days must be less than %s", d.name))
		}
	}
	if p.WarnDays < 1 || p.WarnDays > dormancyMaxWarn {
		errs = append(errs, fmt.Errorf("warn_days: 1-%d", dormancyMaxWarn))
	}
	clean := func(name string, in []string, ok func(string) bool) []string {
		out := []string{}
		for _, x := range in {
			x = strings.TrimSpace(x)
			if x == "" {
				continue
			}
			if !ok(x) {
				errs = append(errs, fmt.Errorf("%s: invalid entry %q", name, trunc(x, 40)))
				continue
			}
			out = append(out, x)
		}
		slices.Sort(out)
		out = slices.Compact(out)
		if len(out) > dormancyMaxExempt {
			errs = append(errs, fmt.Errorf("%s: at most %d", name, dormancyMaxExempt))
		}
		return out
	}
	p.ExemptUsers = clean("exempt_users", p.ExemptUsers, func(n string) bool { return auth.ValidUsername(n) == nil })
	p.ExemptTokens = clean("exempt_tokens", p.ExemptTokens, auth.ValidTokenID)
	return errors.Join(errs...)
}

// dormancyPolicy reads the policy (none or unreadable: off).
func (s *Server) dormancyPolicy() (dormancyPolicy, error) {
	p := defaultDormancyPolicy()
	raw, err := s.store.DormancyPolicy()
	if err != nil || raw == "" {
		return p, err
	}
	if err := json.Unmarshal([]byte(raw), &p); err != nil {
		return defaultDormancyPolicy(), err
	}
	if p.normalize() != nil {
		return defaultDormancyPolicy(), errors.New("the stored dormancy policy is invalid")
	}
	return p, nil
}

// managedAccount: an SSO provider manages the account (SCIM, or SSO
// without a password).
func managedAccount(u *auth.User) bool {
	return u.SCIM != "" || (u.Hash == "" && len(u.SSO) > 0)
}

// dormantItem is an account or token the policy acts on, or soon will.
type dormantItem struct {
	Kind       string    `json:"kind"` // user | token
	User       string    `json:"user"`
	Role       auth.Role `json:"role,omitempty"`
	Token      string    `json:"token,omitempty"`
	TokenName  string    `json:"token_name,omitempty"`
	LastActive time.Time `json:"last_active"`
	IdleDays   int       `json:"idle_days"`
	// Status: warn (the owner is warned now), warned (waiting until Due),
	// act (disabled or revoked now), kept (never: Reason says why).
	Status string    `json:"status"`
	Warned time.Time `json:"warned,omitzero"`
	Due    time.Time `json:"due,omitzero"`
	Reason string    `json:"reason,omitempty"`
}

func (it dormantItem) key() string {
	if it.Kind == "token" {
		return "token/" + it.User + "/" + it.Token
	}
	return "user/" + it.User
}

// dormancyInput is what the plan is worked out from.
type dormancyInput struct {
	users   []*auth.User
	tokens  []store.UserToken
	signIns map[string]time.Time // last successful sign-in per user
}

func idleDays(d time.Duration) int { return int(d / dormancyDay) }

// dormancyPlan: the accounts and tokens idle at least days - warn_days,
// with what the policy does to each now. Pure: the loop and the preview
// share it.
func dormancyPlan(p dormancyPolicy, st *store.DormancyState, in dormancyInput, now time.Time) []dormantItem {
	out := []dormantItem{}
	if st == nil {
		st = &store.DormancyState{}
	}
	warn := time.Duration(p.WarnDays) * dormancyDay
	// status decides warn / warned / act for an item idle since last.
	status := func(it *dormantItem, days int) {
		mark := st.Marks[it.key()]
		if mark != nil && !mark.Last.Before(it.LastActive) {
			it.Warned, it.Due = mark.Warned, mark.Due
			// The period may have been shortened or lengthened since.
			if due := it.LastActive.Add(time.Duration(days) * dormancyDay); due.After(it.Due) {
				it.Due = due
			}
			if min := it.Warned.Add(warn); min.After(it.Due) {
				it.Due = min
			}
			it.Status = "warned"
			if !now.Before(it.Due) {
				it.Status = "act"
			}
			return
		}
		it.Status = "warn"
		it.Due = it.LastActive.Add(time.Duration(days) * dormancyDay)
		if min := now.Add(warn); min.After(it.Due) {
			it.Due = min
		}
	}
	lastUse := map[string]time.Time{}
	for _, t := range in.tokens {
		if t.LastUsed.After(lastUse[t.User]) {
			lastUse[t.User] = t.LastUsed
		}
	}
	disabled := map[string]bool{}
	for _, u := range in.users {
		disabled[u.Name] = u.Disabled
	}

	if p.UsersDays > 0 {
		var admins []dormantItem
		enabledAdmins := 0
		for _, u := range in.users {
			if u.Disabled {
				continue
			}
			if u.Role == auth.Admin {
				enabledAdmins++
			}
			last := u.Created
			for _, t := range []time.Time{in.signIns[u.Name], lastUse[u.Name], st.Restored[u.Name]} {
				if t.After(last) {
					last = t
				}
			}
			idle := now.Sub(last)
			if idle < time.Duration(p.UsersDays)*dormancyDay-warn {
				continue
			}
			it := dormantItem{Kind: "user", User: u.Name, Role: u.Role, LastActive: last, IdleDays: idleDays(idle)}
			switch {
			case slices.Contains(p.ExemptUsers, u.Name):
				it.Status, it.Reason = "kept", "exempt"
			case managedAccount(u) && !p.IncludeManaged:
				it.Status, it.Reason = "kept", "managed by single sign-on"
			default:
				status(&it, p.UsersDays)
			}
			if u.Role == auth.Admin && it.Status == "act" {
				admins = append(admins, it)
				continue
			}
			out = append(out, it)
		}
		// Never the last enabled admin: the most recently active ones
		// stay when every admin would go.
		slices.SortFunc(admins, func(a, b dormantItem) int { return a.LastActive.Compare(b.LastActive) })
		for _, it := range admins {
			if enabledAdmins <= 1 {
				it.Status, it.Reason = "kept", dormancyLastAdmin
			} else {
				enabledAdmins--
			}
			out = append(out, it)
		}
	}

	if p.TokensDays > 0 {
		for _, t := range in.tokens {
			if disabled[t.User] || t.Expired(now) {
				continue
			}
			last := t.IdleSince()
			idle := now.Sub(last)
			if idle < time.Duration(p.TokensDays)*dormancyDay-warn {
				continue
			}
			it := dormantItem{Kind: "token", User: t.User, Token: t.ID, TokenName: t.Name, LastActive: last, IdleDays: idleDays(idle)}
			if slices.Contains(p.ExemptTokens, t.ID) {
				it.Status, it.Reason = "kept", "exempt"
			} else {
				status(&it, p.TokensDays)
			}
			out = append(out, it)
		}
	}
	slices.SortStableFunc(out, func(a, b dormantItem) int {
		return cmp.Or(cmp.Compare(a.Kind, b.Kind), a.LastActive.Compare(b.LastActive), cmp.Compare(a.User, b.User))
	})
	return out
}

func (s *Server) dormancyInput() (dormancyInput, error) {
	users, err := s.store.ListUsers()
	if err != nil {
		return dormancyInput{}, err
	}
	tokens, err := s.store.AllTokens()
	if err != nil {
		return dormancyInput{}, err
	}
	names := make([]string, 0, len(users))
	for _, u := range users {
		if !u.Disabled {
			names = append(names, u.Name)
		}
	}
	return dormancyInput{users: users, tokens: tokens, signIns: s.store.LastSignIns(names)}, nil
}

// Dormancy runs the policy every dormancyEvery under a lease.
func (s *Server) Dormancy(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.loopRun("dormancy", func() {
				if err := s.dormancyOnce(time.Now().UTC(), false); err != nil {
					slog.Warn("dormancy", "err", err)
				}
			})
		}
	}
}

// dormancyOnce applies the policy (force: even when it ran within
// dormancyEvery).
func (s *Server) dormancyOnce(now time.Time, force bool) error {
	if s.writable() != nil {
		return nil
	}
	if ok, err := s.store.TakeDormancyLease(replicaID, now, now.Add(20*time.Minute)); err != nil || !ok {
		return err
	}
	st, err := s.store.GetDormancyState()
	if err != nil {
		return err
	}
	if !force && now.Sub(st.Checked) < dormancyEvery-time.Minute {
		return nil
	}
	p, err := s.dormancyPolicy()
	if err != nil {
		return err
	}
	in, err := s.dormancyInput()
	if err != nil {
		return err
	}
	s.dormancyApply(p, st, in, now)
	return s.store.PutDormancyState(st)
}

// dormancyApply warns, disables and revokes as the plan says, and keeps
// the state.
func (s *Server) dormancyApply(p dormancyPolicy, st *store.DormancyState, in dormancyInput, now time.Time) {
	// Accounts the loop disabled that are enabled again restart their
	// period from now.
	for _, u := range in.users {
		if _, ok := st.Disabled[u.Name]; ok && !u.Disabled {
			delete(st.Disabled, u.Name)
			if st.Restored == nil {
				st.Restored = map[string]time.Time{}
			}
			st.Restored[u.Name] = now
		}
	}
	known := map[string]bool{}
	for _, u := range in.users {
		known[u.Name] = true
	}
	for name := range st.Disabled {
		if !known[name] {
			delete(st.Disabled, name)
		}
	}
	for name, t := range st.Restored {
		if !known[name] || now.Sub(t) > time.Duration(dormancyMaxDays)*dormancyDay {
			delete(st.Restored, name)
		}
	}

	plan := dormancyPlan(p, st, in, now)
	marks := map[string]*store.DormancyMark{}
	for _, it := range plan {
		switch it.Status {
		case "warn":
			marks[it.key()] = &store.DormancyMark{Kind: it.Kind, User: it.User, Token: it.Token, TokenName: it.TokenName,
				Last: it.LastActive, Warned: now, Due: it.Due}
		case "warned":
			m := *st.Marks[it.key()]
			m.Due = it.Due
			marks[it.key()] = &m
		case "kept":
			// The last admin keeps its warning (no new one each hour).
			if m := st.Marks[it.key()]; m != nil && it.Reason == dormancyLastAdmin {
				marks[it.key()] = m
			}
		case "act":
			if err := s.dormancyAct(it); err != nil {
				slog.Warn("dormancy: not acted on", "kind", it.Kind, "user", it.User, "token", it.Token, "err", err)
				marks[it.key()] = st.Marks[it.key()] // tried again next time
				continue
			}
			if it.Kind == "user" {
				if st.Disabled == nil {
					st.Disabled = map[string]time.Time{}
				}
				st.Disabled[it.User] = now
			}
			st.AddAction(store.DormancyAction{Time: now, Kind: it.Kind, User: it.User, Token: it.Token, TokenName: it.TokenName, IdleDays: it.IdleDays}, now)
		}
	}
	st.Marks, st.Checked = marks, now
}

// dormancyAct disables an account (its sessions end) or revokes a token.
func (s *Server) dormancyAct(it dormantItem) error {
	if it.Kind == "token" {
		return s.store.DeleteToken(it.User, it.Token)
	}
	_, err := s.store.UpdateUser(it.User, func(u *auth.User) error {
		if u.Disabled {
			return nil
		}
		if u.Role == auth.Admin {
			// Checked again against the store: never the last one.
			if n, err := s.enabledAdmins(); err != nil || n <= 1 {
				return cmp.Or(err, errors.New(dormancyLastAdmin))
			}
		}
		u.Disabled = true
		u.Gen++
		return nil
	})
	return err
}

// dormancyEvents: warnings and actions the loop recorded since from.
func (s *Server) dormancyEvents(from time.Time) []event {
	st, err := s.store.GetDormancyState()
	if err != nil {
		return nil
	}
	return dormancyEventsOf(st, from)
}

func dormancyEventsOf(st *store.DormancyState, from time.Time) []event {
	var out []event
	what := func(kind, user, name string) string {
		if kind == "token" {
			return fmt.Sprintf("API token %q of %s", name, user)
		}
		return "the account " + user
	}
	for k, m := range st.Marks {
		if m.Warned.Before(from) {
			continue
		}
		ev, act := "account_dormant", "disabled"
		if m.Kind == "token" {
			ev, act = "token_dormant", "revoked"
		}
		idle := idleDays(m.Warned.Sub(m.Last))
		out = append(out, event{Key: fmt.Sprintf("dormancy/%s/warn/%d", k, m.Warned.Unix()), Event: ev, Name: m.User, Time: m.Warned, owner: m.User,
			Detail: fmt.Sprintf("%s has not been used for %d days and will be %s on %s under the cluster's dormancy policy; sign in or use it to keep it.",
				upperFirst(what(m.Kind, m.User, m.TokenName)), idle, act, m.Due.UTC().Format("2006-01-02"))})
	}
	for _, a := range st.Actions {
		if a.Time.Before(from) {
			continue
		}
		ev, act, key := "account_dormant", "disabled", "user/"+a.User
		if a.Kind == "token" {
			ev, act, key = "token_dormant", "revoked", "token/"+a.User+"/"+a.Token
		}
		out = append(out, event{Key: fmt.Sprintf("dormancy/%s/done/%d", key, a.Time.Unix()), Event: ev, Name: a.User, Time: a.Time, owner: a.User,
			Detail: fmt.Sprintf("%s was %s after %d days without use (dormancy policy).", upperFirst(what(a.Kind, a.User, a.TokenName)), act, a.IdleDays)})
	}
	slices.SortFunc(out, func(a, b event) int { return a.Time.Compare(b.Time) })
	return out
}

// ---------- API (admin) ----------

type dormancyView struct {
	dormancyPolicy
	Checked time.Time              `json:"checked,omitzero"`
	Actions []store.DormancyAction `json:"actions"`
}

// GET /api/dormancy/policy: the policy, when the loop last ran and what
// it did (admin).
func (s *Server) getDormancyPolicy(w http.ResponseWriter, r *http.Request) {
	p, err := s.dormancyPolicy()
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	v := dormancyView{dormancyPolicy: p, Actions: []store.DormancyAction{}}
	if st, err := s.store.GetDormancyState(); err == nil {
		v.Checked = st.Checked
		if st.Actions != nil {
			v.Actions = st.Actions
		}
	}
	writeJSON(w, v)
}

// PUT /api/dormancy/policy {"users_days","tokens_days","warn_days",
// "include_managed","exempt_users","exempt_tokens"} (admin)
func (s *Server) putDormancyPolicy(w http.ResponseWriter, r *http.Request) {
	p := defaultDormancyPolicy()
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<10)).Decode(&p); err != nil {
		httpErr(w, 400, err)
		return
	}
	if err := p.normalize(); err != nil {
		httpErr(w, 422, err)
		return
	}
	b, _ := json.Marshal(p)
	if err := s.store.PutDormancyPolicy(b); err != nil {
		httpErr(w, 500, err)
		return
	}
	addAuditNote(r, fmt.Sprintf("accounts %d days, tokens %d days, warn %d days, managed %v, %d exempt accounts, %d exempt tokens",
		p.UsersDays, p.TokensDays, p.WarnDays, p.IncludeManaged, len(p.ExemptUsers), len(p.ExemptTokens)))
	s.getDormancyPolicy(w, r)
}

// GET /api/dormancy/preview[?users_days=&tokens_days=&warn_days=&include_managed=]:
// what the policy (or the stored one with these values changed) does
// now: accounts and tokens idle at least days - warn_days (admin).
func (s *Server) dormancyPreview(w http.ResponseWriter, r *http.Request) {
	p, err := s.dormancyPolicy()
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	q := r.URL.Query()
	for _, f := range []struct {
		name string
		v    *int
	}{{"users_days", &p.UsersDays}, {"tokens_days", &p.TokensDays}, {"warn_days", &p.WarnDays}} {
		if x := q.Get(f.name); x != "" {
			n, err := strconv.Atoi(x)
			if err != nil {
				httpErr(w, 422, fmt.Errorf("%s: a number", f.name))
				return
			}
			*f.v = n
		}
	}
	if x := q.Get("include_managed"); x != "" {
		p.IncludeManaged = x == "true"
	}
	if err := p.normalize(); err != nil {
		httpErr(w, 422, err)
		return
	}
	in, err := s.dormancyInput()
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	st, err := s.store.GetDormancyState()
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	writeJSON(w, map[string]any{"policy": p, "items": dormancyPlan(p, st, in, time.Now().UTC())})
}

// ---------- health ----------

func (s *Server) checkDormancy() healthCheck {
	const id, cat, title = "dormancy", "security", "Dormant accounts and unused tokens"
	c := healthCheck{ID: id, Category: cat, Title: title, Status: "ok", Docs: "/guide/sign-in#dormant-accounts-and-unused-tokens"}
	p, err := s.dormancyPolicy()
	if err != nil {
		return unknownCheck(id, cat, title, err)
	}
	in, err := s.dormancyInput()
	if err != nil {
		return unknownCheck(id, cat, title, err)
	}
	st, err := s.store.GetDormancyState()
	if err != nil {
		return unknownCheck(id, cat, title, err)
	}
	now := time.Now().UTC()
	if !p.on() {
		probe := dormancyPolicy{UsersDays: dormancyHealthDays, TokensDays: dormancyHealthDays, WarnDays: 1, IncludeManaged: true}
		users, tokens := 0, 0
		var items []string
		for _, it := range dormancyPlan(probe, nil, in, now) {
			if it.IdleDays < dormancyHealthDays {
				continue
			}
			if it.Kind == "user" {
				users++
				items = append(items, it.User)
			} else {
				tokens++
				items = append(items, it.User+"/"+it.TokenName)
			}
		}
		if users+tokens == 0 {
			c.Finding = fmt.Sprintf("no dormancy policy; no account or API token unused for %d days", dormancyHealthDays)
			return c
		}
		c.Status, c.Items = "warn", items
		c.Finding = fmt.Sprintf("no dormancy policy; %d account(s) and %d API token(s) unused for %d days or more", users, tokens, dormancyHealthDays)
		c.Hint = "disable or revoke them on the Users page, or set a dormancy policy there to do it automatically"
		return c
	}
	if now.Sub(st.Checked) > dormancyStale {
		c.Status = "warn"
		c.Finding = "the dormancy policy is on but has not been applied for " + cmpOr(ago(st.Checked, now), "ever")
		c.Hint = "the control plane's loop runs hourly; check that a replica is running and the cluster is writable"
		return c
	}
	warned, kept := 0, []string{}
	for _, it := range dormancyPlan(p, st, in, now) {
		switch {
		case it.Status == "warned":
			warned++
		case it.Reason == dormancyLastAdmin:
			kept = append(kept, it.User)
		}
	}
	var parts []string
	if p.UsersDays > 0 {
		parts = append(parts, fmt.Sprintf("accounts after %d days", p.UsersDays))
	}
	if p.TokensDays > 0 {
		parts = append(parts, fmt.Sprintf("tokens after %d days", p.TokensDays))
	}
	c.Finding = fmt.Sprintf("dormancy policy on (%s); %d warned, %d acted on in 90 days", strings.Join(parts, ", "), warned, len(st.Actions))
	if len(kept) > 0 {
		c.Status, c.Items = "warn", kept
		c.Finding += "; the only enabled admin is dormant: " + strings.Join(kept, ", ")
		c.Hint = "add a second admin, or have this one sign in"
	}
	return c
}

// ago: "3h" / "2d" since t ("" when t is zero).
func ago(t, now time.Time) string {
	if t.IsZero() {
		return ""
	}
	d := now.Sub(t)
	if d < 2*dormancyDay {
		return fmt.Sprintf("%dh", int(d.Hours()))
	}
	return fmt.Sprintf("%dd", idleDays(d))
}
