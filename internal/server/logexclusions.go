package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/render"
)

// Log exclusion filters (app.LogExclusion): a project's rules for lines
// the log collector drops, or samples, before central logs and log
// drains. They live in the project record (logs.exclude) and are rendered
// with the drains into the collector's variable (render.LogCollector,
// syncLogDrains). Each rule is a transform of its own, so the collectors'
// counters of discarded events are each rule's dropped lines; they reach
// the store as stream exclude-metrics like a drain's counters.

// logExclusionView is a rule as the API shows it, with its counters.
type logExclusionView struct {
	app.LogExclusion
	ID     string            `json:"id"`
	Status *exclusionCounter `json:"status,omitempty"`
}

// exclusionCounter is what the collectors reported in the last hour.
type exclusionCounter struct {
	Dropped  int64     `json:"dropped"` // lines dropped (a sample's: the ones not kept)
	Nodes    int       `json:"nodes"`   // collectors reporting it
	LastSeen time.Time `json:"last_seen,omitzero"`
}

// listLogExclusions: GET /api/projects/{project}/log-exclusions.
func (s *Server) listLogExclusions(w http.ResponseWriter, r *http.Request) {
	project, _, ok := s.envGroupTarget(w, r)
	if !ok {
		return
	}
	p, err := s.store.GetProject(project)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	writeJSON(w, s.logExclusionsOut(r.Context(), p, true))
}

func (s *Server) logExclusionsOut(ctx context.Context, p *app.Project, counters bool) map[string]any {
	state, kept, _ := s.collectorInfo()
	if state == "ok" && !kept {
		state = "outdated"
	}
	out := map[string]any{"collector": state, "max": app.MaxLogExclusions}
	views := []logExclusionView{}
	var rules []app.LogExclusion
	if p.Logs != nil {
		rules = p.Logs.Exclude
	}
	out["mask_secrets"] = p.Logs.MasksSecrets()
	var st map[string]*exclusionCounter
	if counters && len(rules) > 0 {
		var err error
		if st, err = s.exclusionCounters(ctx, p.Name, rules); err != nil {
			out["status_error"] = err.Error()
		}
	}
	for _, e := range rules {
		views = append(views, logExclusionView{LogExclusion: e, ID: e.ID(), Status: st[e.ComponentID(p.Name)]})
	}
	out["exclude"] = views
	return out
}

// putLogExclusions: PUT /api/projects/{project}/log-exclusions replaces
// the project's rules ({"exclude": []} removes them all).
func (s *Server) putLogExclusions(w http.ResponseWriter, r *http.Request) {
	project, _, ok := s.envGroupTarget(w, r)
	if !ok {
		return
	}
	var in struct {
		Exclude []app.LogExclusion `json:"exclude"`
		// MaskSecrets: omitted keeps the stored setting.
		MaskSecrets *bool `json:"mask_secrets"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&in); err != nil {
		httpErr(w, 400, err)
		return
	}
	p, err := s.store.GetProject(project)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	logs := &app.ProjectLogs{Exclude: in.Exclude, MaskSecrets: in.MaskSecrets}
	if in.MaskSecrets == nil && p.Logs != nil {
		logs.MaskSecrets = p.Logs.MaskSecrets
	}
	if logs.MaskSecrets != nil && *logs.MaskSecrets {
		logs.MaskSecrets = nil // the default
	}
	if logs.Empty() {
		logs = nil
	}
	if err := logs.Validate(p.Environments); err != nil {
		httpErr(w, 422, err)
		return
	}
	changed := !reflect.DeepEqual(p.Logs, logs)
	p.Logs = logs
	if changed {
		if err := s.store.PutProject(p); err != nil {
			httpErr(w, 500, err)
			return
		}
		if err := s.syncLogDrains(); err != nil {
			httpErr(w, 500, fmt.Errorf("saved, but the collector's config: %w", err))
			return
		}
	}
	writeJSON(w, s.logExclusionsOut(r.Context(), p, false))
}

// keepLogs is a project PUT's log settings: omitted keeps the stored ones
// (without rules of environments the change removes), {} removes them.
func keepLogs(in, old *app.ProjectLogs, envs []string) *app.ProjectLogs {
	if in == nil {
		if old.Empty() {
			return nil
		}
		kept := &app.ProjectLogs{MaskSecrets: old.MaskSecrets}
		for _, e := range old.Exclude {
			if e.Environment == "" || slices.Contains(envs, e.Environment) {
				kept.Exclude = append(kept.Exclude, e)
			}
		}
		in = kept
	} else if in.MaskSecrets == nil && old != nil {
		in.MaskSecrets = old.MaskSecrets // omitted: kept
	}
	if in.MaskSecrets != nil && *in.MaskSecrets {
		in.MaskSecrets = nil // the default
	}
	if in.Empty() {
		return nil
	}
	return in
}

// syncLogExclusionsAfter re-renders the collector's config after a
// project save or delete changed its rules (LogDrainSync retries).
func (s *Server) syncLogExclusionsAfter(before, after *app.ProjectLogs) {
	if reflect.DeepEqual(before, after) {
		return
	}
	if err := s.syncLogDrains(); err != nil {
		slog.Warn("log exclusions: sync", "err", err)
	}
}

// exclusionCounters reads the rules' dropped-line counters of the last
// hour from the store: per collector the growth of its counter in the
// window (a counter restarts with its collector, which each config change
// does: the numbers are approximate).
func (s *Server) exclusionCounters(ctx context.Context, project string, rules []app.LogExclusion) (map[string]*exclusionCounter, error) {
	out := map[string]*exclusionCounter{}
	ids := make([]string, len(rules))
	for i := range rules {
		ids[i] = logQuote(rules[i].ComponentID(project))
	}
	q := `namespace:="flotila-system" job:="` + render.LogCollectorJob + `" stream:="exclude-metrics" rule:in(` + strings.Join(ids, ",") + `) _time:1h ` +
		`| stats by (rule, node) max(value) as hi, min(value) as lo, max(_time) as at`
	rows, err := s.logsQuery(ctx, q)
	if err != nil {
		return out, err
	}
	for _, m := range rows {
		c := out[m["rule"]]
		if c == nil {
			c = &exclusionCounter{}
			out[m["rule"]] = c
		}
		c.Nodes++
		hi, _ := strconv.ParseFloat(m["hi"], 64)
		lo, _ := strconv.ParseFloat(m["lo"], 64)
		n := int64(hi - lo)
		if n == 0 && hi > 0 {
			n = int64(hi) // one report in the window: since the collector started
		}
		c.Dropped += n
		if t, err := time.Parse(time.RFC3339Nano, m["at"]); err == nil && t.After(c.LastSeen) {
			c.LastSeen = t
		}
	}
	return out, nil
}

// previewLogExclusion: POST /api/projects/{project}/log-exclusions/preview
// checks one rule and tries it on the newest lines of its scope in
// central logs (up to 1000 of the last hour): how many it would drop,
// with a few of them.
func (s *Server) previewLogExclusion(w http.ResponseWriter, r *http.Request) {
	project, _, ok := s.envGroupTarget(w, r)
	if !ok {
		return
	}
	var e app.LogExclusion
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&e); err != nil {
		httpErr(w, 400, err)
		return
	}
	p, err := s.store.GetProject(project)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	if err := (&app.ProjectLogs{Exclude: []app.LogExclusion{e}}).Validate(p.Environments); err != nil {
		httpErr(w, 422, errors.New(strings.TrimPrefix(err.Error(), "logs.exclude[0]: ")))
		return
	}
	q := `namespace:="default" project:=` + logQuote(project)
	for _, f := range []struct{ field, v string }{{"environment", e.Environment}, {"app", e.App}, {"group", e.Service}, {"stream", e.Stream}} {
		if f.v != "" {
			q += " " + f.field + ":=" + logQuote(f.v)
		}
	}
	q += ` _time:1h | sort by (_time desc) | limit 1000 | fields _msg, environment, app, group, stream`
	rows, err := s.logsQuery(r.Context(), q)
	if err != nil {
		writeJSON(w, map[string]any{"id": e.ID(), "error": err.Error()})
		return
	}
	match, err := e.Matcher()
	if err != nil {
		httpErr(w, 422, err)
		return
	}
	matched, examples := 0, []string{}
	lm := s.newLogMasker()
	for _, m := range rows {
		// Matched on the masked line: a rule cannot be used to guess a
		// secret by the count (masksecrets.go).
		e := logEntry{Message: m["_msg"], Project: project, Environment: m["environment"], App: m["app"], Namespace: "default"}
		lm.entry(&e, "")
		m["_msg"] = e.Message
		if match(m["environment"], m["app"], m["group"], m["stream"], m["_msg"]) {
			matched++
			if len(examples) < 5 {
				examples = append(examples, truncate(m["_msg"], 300))
			}
		}
	}
	writeJSON(w, map[string]any{"id": e.ID(), "checked": len(rows), "matched": matched, "examples": examples})
}
