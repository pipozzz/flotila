package server

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/pipozzz/flotila/internal/auth"
	"github.com/pipozzz/flotila/internal/store"
)

// Log alerts (kind log_match): a rule counts the log lines of its scope
// that match its text, level and service within its window, in central
// logs; at the threshold it fires with a few of the lines. The filter is
// built like the log search's (logFilter), from fields, never from LogsQL
// a user wrote. Each rule is its own observation (observation.rule).

const (
	logAlertSamples   = 3
	logAlertSampleMax = 300 // characters of a sample line
)

func validLogMatch(r *store.AlertRule) error {
	m := r.Log
	if m == nil {
		return errors.New("log: the lines to count (text, level, service, window_seconds)")
	}
	m.Text = strings.TrimSpace(m.Text)
	if m.Text == "" && m.Level == "" {
		return errors.New("log: a text or a level, or every line would count")
	}
	if m.Window == 0 {
		m.Window = 300
	}
	if m.Window < 60 || m.Window > 86400 {
		return errors.New("log.window_seconds: 60 to 86400")
	}
	if m.Service != "" && r.App == "" {
		return errors.New("log.service needs the rule's app")
	}
	if _, err := logFilter(identity{Role: auth.Admin}, logMatchQuery(r)); err != nil {
		return fmt.Errorf("log: %w", err)
	}
	if r.Threshold < 1 {
		r.Threshold = 1
	}
	return nil
}

// logMatchQuery is the rule as the log search's filters.
func logMatchQuery(r *store.AlertRule) url.Values {
	q := url.Values{}
	set := func(k, v string) {
		if v != "" {
			q.Set(k, v)
		}
	}
	set("project", r.Project)
	set("environment", r.Environment)
	set("app", r.App)
	if m := r.Log; m != nil {
		set("q", m.Text)
		set("level", m.Level)
		set("service", m.Service)
	}
	return q
}

// logObservations counts the lines of each log_match rule. unknown: the
// rules whose count could not be read (central logs down).
func (s *Server) logObservations(rules []*store.AlertRule, now time.Time) (out []observation, unknown []string) {
	var todo []*store.AlertRule
	for _, r := range rules {
		if r.Kind == "log_match" && !r.Disabled && r.Log != nil {
			todo = append(todo, r)
		}
	}
	if len(todo) == 0 {
		return nil, nil
	}
	addr, err := s.logStore()
	if err != nil {
		return nil, []string{"log_match/"}
	}
	for _, r := range todo {
		filter, err := logFilter(identity{Role: auth.Admin}, logMatchQuery(r))
		if err != nil {
			continue // validated on save
		}
		window := fmt.Sprintf("_time:%ds", r.Log.Window)
		rows, err := logQuery(addr, fmt.Sprintf("%s %s | stats count() n", filter, window))
		if err != nil {
			slog.Debug("alerts: log query", "rule", r.Name, "err", err)
			unknown = append(unknown, "log_match/"+r.Name)
			continue
		}
		n := 0
		if len(rows) > 0 {
			n, _ = strconv.Atoi(rows[0]["n"])
		}
		if float64(n) < r.Threshold {
			continue // under the threshold: nothing observed (resolves a firing one)
		}
		var samples []string
		if rows, err := logQuery(addr, fmt.Sprintf("%s %s | sort by (_time desc) | limit %d | fields _time, _msg, app, group", filter, window, logAlertSamples)); err == nil {
			for _, m := range rows {
				line := truncate(strings.TrimSpace(m["_msg"]), logAlertSampleMax)
				if m["app"] != "" {
					line = m["app"] + "/" + m["group"] + ": " + line
				}
				samples = append(samples, line)
			}
		}
		rule, count, win := r, n, time.Duration(r.Log.Window)*time.Second
		out = append(out, observation{kind: "log_match", target: r.Name, rule: r.Name, name: "log rule " + r.Name,
			project: r.Project, env: r.Environment, ws: r.App, value: float64(n),
			detail: func(th float64) string {
				d := fmt.Sprintf("%d log lines %s in the last %s (threshold %d)", count, describeLogMatch(rule), win, int(th))
				if len(samples) > 0 {
					d += "; latest:\n" + strings.Join(samples, "\n")
				}
				return d
			}})
	}
	return out, unknown
}

// describeLogMatch says which lines a rule counts.
func describeLogMatch(r *store.AlertRule) string {
	var parts []string
	if r.Log.Text != "" {
		parts = append(parts, fmt.Sprintf("containing %q", r.Log.Text))
	}
	if r.Log.Level != "" {
		parts = append(parts, "at level "+r.Log.Level+" or worse")
	}
	where := "of all apps"
	switch {
	case r.App != "" && r.Log.Service != "":
		where = "of " + r.Project + "/" + r.App + " service " + r.Log.Service
	case r.App != "":
		where = "of " + r.Project + "/" + r.App
	case r.Environment != "":
		where = "in " + r.Project + "/" + r.Environment
	case r.Project != "":
		where = "in project " + r.Project
	}
	return strings.Join(append(parts, where), " ")
}

// logQuery runs a LogsQL query against the store and returns its rows.
func logQuery(addr, query string) ([]map[string]string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "POST", "http://"+addr+"/select/logsql/query", strings.NewReader(url.Values{"query": {query}}.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("log store: %s", readSome(resp))
	}
	var out []map[string]string
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 64<<10), 4<<20)
	for sc.Scan() {
		var m map[string]string
		if json.Unmarshal(sc.Bytes(), &m) == nil {
			out = append(out, m)
		}
	}
	return out, sc.Err()
}
