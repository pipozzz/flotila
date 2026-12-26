package server

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/pipozzz/flotila/internal/store"
)

// Alert rules, silences and history (admin): GET /api/alerts and below.

var ruleNameRe = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,39}$`)

type ruleView struct {
	*store.AlertRule
	Builtin  bool `json:"builtin"`            // one of the built-in rules (named after its kind)
	Modified bool `json:"modified,omitempty"` // a built-in rule with stored changes
	// RunbookDefault: the kind's page in the docs, used without a runbook.
	RunbookDefault string `json:"runbook_default,omitempty"`
}

type alertView struct {
	Key      string    `json:"key"`
	Rule     string    `json:"rule,omitempty"`
	Kind     string    `json:"kind"`
	Name     string    `json:"name,omitempty"`
	Project  string    `json:"project,omitempty"`
	Detail   string    `json:"detail,omitempty"`
	Since    time.Time `json:"since"`
	Silenced bool      `json:"silenced,omitempty"`
	Runbook  string    `json:"runbook,omitempty"` // firing: the rule's runbook link
}

// listAlerts: GET /api/alerts, the kinds, rules in force, firing and
// pending alerts and the active silences.
func (s *Server) listAlerts(w http.ResponseWriter, _ *http.Request) {
	rules, err := s.alertRules()
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	views := make([]ruleView, len(rules))
	for i, r := range rules {
		_, builtin := kindOf(r.Name)
		builtin = builtin && r.Kind == r.Name
		views[i] = ruleView{AlertRule: r, Builtin: builtin, RunbookDefault: defaultRunbook(r.Kind)}
		if builtin {
			// By name: builtinRules leaves out the custom kinds, so its
			// positions are not alertKinds' positions.
			defs := builtinRules()
			if j := slices.IndexFunc(defs, func(d *store.AlertRule) bool { return d.Name == r.Name }); j >= 0 {
				views[i].Modified = !rulesEqual(r, defs[j])
			}
		}
	}
	st, _, err := s.store.NotifyState()
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	silences, _, err := s.store.Silences()
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	now := time.Now()
	active := []store.Silence{}
	for _, m := range silences {
		if now.Before(m.Until) {
			active = append(active, m)
		}
	}
	muted := func(rule, key string) bool {
		return slices.ContainsFunc(active, func(m store.Silence) bool { return (m.Rule != "" && m.Rule == rule) || (m.Key != "" && m.Key == key) })
	}
	firing, pending := []alertView{}, []alertView{}
	for k, a := range st.Firing {
		firing = append(firing, alertView{Key: k, Rule: a.Rule, Kind: a.Event, Name: a.Name, Project: a.Project, Detail: a.Detail,
			Since: a.Since, Silenced: muted(a.Rule, k), Runbook: a.Runbook})
	}
	for k, t := range st.Pending {
		if _, f := st.Firing[k]; f {
			continue
		}
		kind, _, _ := strings.Cut(k, "/")
		rule := kind
		if _, r, ok := strings.Cut(k, "#"); ok {
			rule = r
		}
		pending = append(pending, alertView{Key: k, Rule: rule, Kind: kind, Since: t, Silenced: muted(rule, k)})
	}
	byTime := func(v []alertView) {
		slices.SortFunc(v, func(a, b alertView) int { return b.Since.Compare(a.Since) })
	}
	byTime(firing)
	byTime(pending)
	writeJSON(w, map[string]any{"kinds": alertKinds, "rules": views, "firing": firing, "pending": pending, "silences": active})
}

func rulesEqual(a, b *store.AlertRule) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return string(x) == string(y)
}

// putAlertRule: PUT /api/alerts/rules/{name}. A built-in rule's name keeps
// its kind; storing it overrides the defaults.
func (s *Server) putAlertRule(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	var rule store.AlertRule
	if err := json.NewDecoder(io.LimitReader(r.Body, 8192)).Decode(&rule); err != nil {
		httpErr(w, 400, err)
		return
	}
	rule.Name = name
	if err := s.validRule(&rule); err != nil {
		httpErr(w, 422, err)
		return
	}
	if err := s.store.PutAlertRule(&rule); err != nil {
		httpErr(w, 500, err)
		return
	}
	writeJSON(w, rule)
}

func (s *Server) validRule(r *store.AlertRule) error {
	if !ruleNameRe.MatchString(r.Name) {
		return errors.New("name: lowercase letters, digits, dashes and underscores, starting with a letter")
	}
	if r.Kind == "" {
		r.Kind = r.Name
	}
	k, ok := kindOf(r.Kind)
	if !ok {
		return fmt.Errorf("kind %q: one of %s", r.Kind, strings.Join(alertEvents, ", "))
	}
	if _, builtin := kindOf(r.Name); builtin && r.Kind != r.Name {
		return fmt.Errorf("rule %s is built in: its kind is %s", r.Name, r.Name)
	}
	if r.Kind == "metric" {
		// any number: the metric's own unit, either direction
	} else if k.Unit == "" {
		r.Threshold = 0
	} else if r.Threshold <= 0 {
		return fmt.Errorf("threshold (%s) must be above 0", k.Unit)
	} else if k.Unit == "percent" && r.Threshold > 100 {
		return errors.New("threshold is a percentage: at most 100")
	}
	if r.Kind == "log_match" {
		if r.Name == r.Kind {
			return errors.New("a log_match rule needs a name of its own")
		}
		if err := validLogMatch(r); err != nil {
			return err
		}
	} else if r.Log != nil {
		return errors.New("log is for log_match rules")
	}
	if r.Kind == "metric" {
		if r.Name == r.Kind {
			return errors.New("a metric rule needs a name of its own")
		}
		if err := s.validMetricRule(r); err != nil {
			return err
		}
	} else if r.Metric != nil {
		return errors.New("metric is for metric rules")
	}
	if r.Growth && r.Kind != "volume_high" {
		return errors.New("growth is for volume_high rules")
	}
	r.Runbook = strings.TrimSpace(r.Runbook)
	if err := validRunbook(r.Runbook, k.Scoped); err != nil {
		return err
	}
	if r.For < 0 || r.For > 86400 {
		return errors.New("for_seconds: 0 to 86400")
	}
	if !k.Scoped && (r.Project != "" || r.Environment != "" || r.App != "") {
		return fmt.Errorf("%s alerts are about nodes: no project, environment or app", r.Kind)
	}
	if (r.Environment != "" || r.App != "") && r.Project == "" {
		return errors.New("an environment or app needs its project")
	}
	if r.Project != "" {
		if _, err := s.store.GetProject(r.Project); err != nil {
			return fmt.Errorf("project %q: %w", r.Project, err)
		}
	}
	for _, c := range r.Channels {
		if _, err := s.store.GetChannel(c); err != nil {
			return fmt.Errorf("channel %q: %w", c, err)
		}
	}
	if r.Escalation != "" {
		p, err := s.store.GetPolicy(r.Escalation)
		if err != nil {
			return fmt.Errorf("escalation %q: %w", r.Escalation, err)
		}
		if r.Project != "" && p.Project != r.Project {
			return fmt.Errorf("escalation %q is in project %s, the rule in %s", r.Escalation, p.Project, r.Project)
		}
	}
	return nil
}

// deleteAlertRule: DELETE /api/alerts/rules/{name}. A built-in rule goes
// back to its defaults.
func (s *Server) deleteAlertRule(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if _, err := s.store.GetAlertRule(name); errors.Is(err, store.ErrNotFound) {
		if _, builtin := kindOf(name); builtin {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		httpErr(w, 404, err)
		return
	} else if err != nil {
		httpErr(w, 500, err)
		return
	}
	if err := s.store.DeleteAlertRule(name); err != nil {
		httpErr(w, 500, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// addSilence: POST /api/alerts/silences {"rule"|"key", "minutes", "reason"}.
func (s *Server) addSilence(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Rule    string `json:"rule"`
		Key     string `json:"key"`
		Minutes int    `json:"minutes"`
		Reason  string `json:"reason"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&body); err != nil {
		httpErr(w, 400, err)
		return
	}
	if (body.Rule == "") == (body.Key == "") {
		httpErr(w, 422, errors.New("silence either a rule or one alert (key)"))
		return
	}
	if body.Minutes < 1 || body.Minutes > 30*24*60 {
		httpErr(w, 422, errors.New("minutes: 1 to 43200 (30 days)"))
		return
	}
	if len(body.Key) > 300 || len(body.Reason) > 300 {
		httpErr(w, 422, errors.New("key and reason: at most 300 characters"))
		return
	}
	if body.Rule != "" {
		rules, err := s.alertRules()
		if err != nil {
			httpErr(w, 500, err)
			return
		}
		if !slices.ContainsFunc(rules, func(x *store.AlertRule) bool { return x.Name == body.Rule }) {
			httpErr(w, 422, fmt.Errorf("no rule %q", body.Rule))
			return
		}
	}
	id := make([]byte, 4)
	rand.Read(id)
	now := time.Now().UTC()
	m := store.Silence{ID: hex.EncodeToString(id), Rule: body.Rule, Key: body.Key, Until: now.Add(time.Duration(body.Minutes) * time.Minute),
		By: who(r).Name, Reason: body.Reason, Created: now}
	if err := s.editSilences(func(ss []store.Silence) []store.Silence { return append(ss, m) }); err != nil {
		httpErr(w, 500, err)
		return
	}
	writeJSON(w, m)
}

// deleteSilence: DELETE /api/alerts/silences/{id}, ends it now.
func (s *Server) deleteSilence(w http.ResponseWriter, r *http.Request) {
	id, found := r.PathValue("id"), false
	if err := s.editSilences(func(ss []store.Silence) []store.Silence {
		return slices.DeleteFunc(ss, func(m store.Silence) bool {
			found = found || m.ID == id
			return m.ID == id
		})
	}); err != nil {
		httpErr(w, 500, err)
		return
	}
	if !found {
		httpErr(w, 404, errors.New("no such silence"))
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// editSilences changes the list with a check-and-set retry, dropping the
// silences that ended.
func (s *Server) editSilences(f func([]store.Silence) []store.Silence) error {
	var err error
	for range 3 {
		ss, idx, e := s.store.Silences()
		if e != nil {
			return e
		}
		now := time.Now()
		ss = slices.DeleteFunc(ss, func(m store.Silence) bool { return !now.Before(m.Until) })
		if err = s.store.PutSilences(f(ss), idx); err == nil {
			return nil
		}
	}
	return err
}

// alertHistory: GET /api/alerts/history, newest first.
func (s *Server) alertHistory(w http.ResponseWriter, _ *http.Request) {
	h, _, err := s.store.AlertHistory()
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	writeJSON(w, h)
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n] + "…"
}
