package store

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
)

const (
	alertRulePrefix   = "flotila/alerts/rules/"
	alertSilencesPath = "flotila/alerts/silences"
	alertHistoryPath  = "flotila/alerts/history"
	// AlertHistoryMax is how many fired/resolved records are kept.
	AlertHistoryMax = 100 // a variable holds at most 64 KiB
)

// AlertRule is a condition the notification loop checks (server/alerts.go).
// The built-in rules exist without a variable; storing one with the same
// name overrides it.
type AlertRule struct {
	Name      string  `json:"name"`
	Kind      string  `json:"kind"`                // node_down, service_down, crash_loop, memory_high, disk_high, error_rate, latency_high
	Threshold float64 `json:"threshold,omitempty"` // in the kind's unit (see server.alertKinds)
	For       int     `json:"for_seconds"`         // how long the condition lasts before it is sent
	Disabled  bool    `json:"disabled,omitempty"`
	// Scope (apps and databases; node alerts have none): empty = all.
	Project     string `json:"project,omitempty"`
	Environment string `json:"environment,omitempty"`
	App         string `json:"app,omitempty"` // app or database name
	// Channels to send to; empty = the channels subscribed to the kind.
	Channels []string `json:"channels,omitempty"`
	// Escalation: an escalation policy (<project>--<name>) that pages
	// on-call people until one acknowledges.
	Escalation string `json:"escalation,omitempty"`
	// Log (kind log_match): which log lines count; the threshold is their
	// number within the window.
	Log *LogMatch `json:"log,omitempty"`
	// Growth (kind volume_high): the threshold is growth in GB a day,
	// not size.
	Growth bool `json:"growth,omitempty"`
	// Metric (kind metric): a query over the rule's app's own metrics;
	// the threshold is in the metric's unit.
	Metric *MetricMatch `json:"metric,omitempty"`
	// Runbook: what to do when it fires, an http(s) URL or "notes" /
	// "notes#<heading>" (the firing app's or database's notes in the UI);
	// empty = the kind's page in the docs (server/runbooks.go).
	Runbook string `json:"runbook,omitempty"`
}

// MetricMatch is a metric rule's query (built into PromQL by the control
// plane with the app's label, app.MetricQuery) and its direction.
type MetricMatch struct {
	app.MetricQuery
	// Below: fire when the value is under the threshold (not at or above).
	Below bool `json:"below,omitempty"`
}

// LogMatch selects log lines of apps and databases in central logs with
// the log search's filters (no LogsQL of the caller's own).
type LogMatch struct {
	Text    string `json:"text,omitempty"`    // case-insensitive text in the line
	Level   string `json:"level,omitempty"`   // error | warn | info: that level and worse
	Service string `json:"service,omitempty"` // a service (task group) of the scoped app
	Window  int    `json:"window_seconds"`    // counted over this long, 60 to 86400
}

func (s *Store) GetAlertRule(name string) (*AlertRule, error) { return s.getAlertRule(name, Stale) }

// GetAlertRuleFresh is GetAlertRule from the leader.
func (s *Store) GetAlertRuleFresh(name string) (*AlertRule, error) { return s.getAlertRule(name, nil) }

func (s *Store) getAlertRule(name string, q *api.QueryOptions) (*AlertRule, error) {
	v, _, err := s.c.Variables().Peek(alertRulePrefix+name, q)
	if err != nil {
		return nil, err
	}
	if v == nil {
		return nil, ErrNotFound
	}
	var r AlertRule
	return &r, json.Unmarshal([]byte(v.Items["rule"]), &r)
}

func (s *Store) PutAlertRule(r *AlertRule) error {
	b, _ := json.Marshal(r)
	_, _, err := s.c.Variables().Create(&api.Variable{Path: alertRulePrefix + r.Name, Items: api.VariableItems{"rule": string(b)}}, nil)
	return err
}

func (s *Store) DeleteAlertRule(name string) error {
	_, err := s.c.Variables().Delete(alertRulePrefix+name, nil)
	return err
}

// ListAlertRules returns the stored rules (not the built-in defaults).
func (s *Store) ListAlertRules() ([]*AlertRule, error) {
	metas, _, err := s.c.Variables().PrefixList(alertRulePrefix, &api.QueryOptions{AllowStale: true})
	if err != nil {
		return nil, err
	}
	out := []*AlertRule{}
	for _, m := range metas {
		if r, err := s.GetAlertRule(strings.TrimPrefix(m.Path, alertRulePrefix)); err == nil {
			out = append(out, r)
		}
	}
	return out, nil
}

// Silence keeps alerts from being sent until it ends: those of a rule, or
// one alert (its key). They are still tracked and recorded in the history.
type Silence struct {
	ID      string    `json:"id"`
	Rule    string    `json:"rule,omitempty"`
	Key     string    `json:"key,omitempty"`
	Until   time.Time `json:"until"`
	By      string    `json:"by"`
	Reason  string    `json:"reason,omitempty"`
	Created time.Time `json:"created"`
}

// Silences returns the silences and the variable's modify index.
func (s *Store) Silences() ([]Silence, uint64, error) {
	v, _, err := s.c.Variables().Peek(alertSilencesPath, nil)
	if err != nil || v == nil {
		return []Silence{}, 0, err
	}
	out := []Silence{}
	return out, v.ModifyIndex, json.Unmarshal([]byte(v.Items["silences"]), &out)
}

// PutSilences writes the silences if nobody wrote since idx.
func (s *Store) PutSilences(ss []Silence, idx uint64) error {
	b, _ := json.Marshal(ss)
	return s.checkedPut(&api.Variable{Path: alertSilencesPath, ModifyIndex: idx, Items: api.VariableItems{"silences": string(b)}})
}

// AlertRecord is an alert that fired or resolved.
type AlertRecord struct {
	Time     time.Time `json:"time"`
	Key      string    `json:"key"`
	Rule     string    `json:"rule,omitempty"`
	Kind     string    `json:"kind"`
	Name     string    `json:"name"`
	Project  string    `json:"project,omitempty"`
	Detail   string    `json:"detail"`
	Resolved bool      `json:"resolved,omitempty"`
	Silenced bool      `json:"silenced,omitempty"`
}

// AlertHistory returns the records, newest first, and the modify index.
func (s *Store) AlertHistory() ([]AlertRecord, uint64, error) {
	v, _, err := s.c.Variables().Peek(alertHistoryPath, nil)
	if err != nil || v == nil {
		return []AlertRecord{}, 0, err
	}
	out := []AlertRecord{}
	return out, v.ModifyIndex, json.Unmarshal([]byte(v.Items["history"]), &out)
}

// AddAlertHistory puts records in front, keeping AlertHistoryMax, with a
// check-and-set retry (replicas take turns sending).
func (s *Store) AddAlertHistory(recs []AlertRecord) error {
	var err error
	for range 3 {
		var old []AlertRecord
		var idx uint64
		if old, idx, err = s.AlertHistory(); err != nil {
			return err
		}
		all := append(append([]AlertRecord{}, recs...), old...)
		if len(all) > AlertHistoryMax {
			all = all[:AlertHistoryMax]
		}
		b, _ := json.Marshal(all)
		if err = s.checkedPut(&api.Variable{Path: alertHistoryPath, ModifyIndex: idx, Items: api.VariableItems{"history": string(b)}}); err == nil {
			return nil
		}
	}
	return err
}
