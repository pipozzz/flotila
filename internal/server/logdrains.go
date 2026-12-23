package server

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/render"
	"github.com/pipozzz/flotila/internal/store"
)

// Log drains (app.LogDrain): a project's app logs shipped to an outside
// service by the log collector (deploy/jobs/log-collector.nomad.hcl). The
// control plane renders every project's drains into one Vector config
// (render.LogDrains) and keeps it in the collector's own variable, which
// only the collector's tasks read; a change restarts Vector on each node.
// A drain's status comes from the store: the collectors send each drain's
// counters and errors there (stream drain-metrics / drain-errors).

const logCollectorVar = "nomad/jobs/" + render.LogCollectorJob

// logDrainView is a drain as the API shows it: which credentials are set,
// never their values, and its status.
type logDrainView struct {
	*app.LogDrain
	HasToken    bool         `json:"has_token"`
	HasPassword bool         `json:"has_password"`
	Status      *drainStatus `json:"status,omitempty"`
}

// drainStatus is what the collectors reported in the last 15 minutes.
type drainStatus struct {
	Sent      int64     `json:"sent"`    // events delivered
	Errors    int64     `json:"errors"`  // failed requests
	Dropped   int64     `json:"dropped"` // events given up on (buffer full, retries exhausted)
	Nodes     int       `json:"nodes"`   // collectors reporting it
	LastSeen  time.Time `json:"last_seen,omitzero"`
	LastError string    `json:"last_error,omitempty"`
	ErrorAt   time.Time `json:"last_error_at,omitzero"`
}

func logDrainOut(d *app.LogDrain) logDrainView {
	return logDrainView{LogDrain: d, HasToken: d.Token != "", HasPassword: d.Password != ""}
}

// collectorState says whether the collector runs a version that reads
// drains: "missing" (not installed), "outdated" (installed from an older
// job file: reinstall it on the Components page) or "ok".
func (s *Server) collectorState() string {
	state, _, _ := s.collectorInfo()
	return state
}

// collectorInfo is collectorState plus whether the collector's job file
// reads render.LogKept (log exclusions; a collector not installed yet
// will, from this release's file). err: the job could not be read.
func (s *Server) collectorInfo() (state string, kept bool, err error) {
	job, _, err := s.nomad.Jobs().Info(render.LogCollectorJob, &api.QueryOptions{Namespace: render.SystemNamespace, AllowStale: true})
	if err != nil && !isNotFound(err) {
		return "missing", false, err
	}
	if err != nil || job == nil || job.Stop != nil && *job.Stop {
		return "missing", true, nil
	}
	state = "outdated"
	for _, g := range job.TaskGroups {
		for _, t := range g.Tasks {
			for _, tp := range t.Templates {
				if tp.DestPath != nil && *tp.DestPath == "local/drains.json" {
					state = "ok"
				}
				if tp.EmbeddedTmpl != nil && strings.Contains(*tp.EmbeddedTmpl, render.LogKept) {
					kept = true
				}
			}
		}
	}
	return state, kept, nil
}

// listLogDrains: GET /api/projects/{project}/log-drains.
func (s *Server) listLogDrains(w http.ResponseWriter, r *http.Request) {
	project, _, ok := s.envGroupTarget(w, r)
	if !ok {
		return
	}
	drains, err := s.store.ListLogDrains(project)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	out := map[string]any{"collector": s.collectorState()}
	views := []logDrainView{}
	if len(drains) > 0 {
		st, err := s.drainStatuses(r.Context(), drains)
		if err != nil {
			out["status_error"] = err.Error()
		}
		for _, d := range drains {
			v := logDrainOut(d)
			v.Status = st[d.ID()]
			views = append(views, v)
		}
	}
	out["drains"] = views
	writeJSON(w, out)
}

func (s *Server) logDrainFor(w http.ResponseWriter, r *http.Request) (*app.LogDrain, bool) {
	project, _, ok := s.envGroupTarget(w, r)
	if !ok {
		return nil, false
	}
	d, err := s.store.GetLogDrain(project, r.PathValue("drain"))
	if errors.Is(err, store.ErrNotFound) {
		httpErr(w, 404, fmt.Errorf("log drain %q not found", r.PathValue("drain")))
		return nil, false
	} else if err != nil {
		httpErr(w, 500, err)
		return nil, false
	}
	return d, true
}

// getLogDrain: GET /api/projects/{project}/log-drains/{drain}.
func (s *Server) getLogDrain(w http.ResponseWriter, r *http.Request) {
	d, ok := s.logDrainFor(w, r)
	if !ok {
		return
	}
	v := logDrainOut(d)
	st, err := s.drainStatuses(r.Context(), []*app.LogDrain{d})
	v.Status = st[d.ID()]
	out := map[string]any{"drain": v}
	if err != nil {
		out["status_error"] = err.Error()
	}
	writeJSON(w, out)
}

// logDrainBody is a PUT: the drain plus its write-only credentials.
type logDrainBody struct {
	app.LogDrain
	Token    *string `json:"token"`
	Password *string `json:"password"`
}

// putLogDrain: PUT /api/projects/{project}/log-drains/{drain}. Omitted
// credentials keep the stored ones ("" removes one).
func (s *Server) putLogDrain(w http.ResponseWriter, r *http.Request) {
	project, _, ok := s.envGroupTarget(w, r)
	if !ok {
		return
	}
	var in logDrainBody
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&in); err != nil {
		httpErr(w, 400, err)
		return
	}
	d := in.LogDrain
	d.Project, d.Name = project, r.PathValue("drain")
	d.URL = strings.TrimSpace(d.URL)
	old, err := s.store.GetLogDrain(project, d.Name)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		httpErr(w, 500, err)
		return
	}
	if old != nil && old.Kind == d.Kind {
		d.Token, d.Password = old.Token, old.Password
	}
	if in.Token != nil {
		d.Token = strings.TrimSpace(*in.Token)
	}
	if in.Password != nil {
		d.Password = *in.Password
	}
	if err := d.Validate(); err != nil {
		httpErr(w, 422, err)
		return
	}
	if err := checkDrainTarget(&d); err != nil {
		httpErr(w, 422, err)
		return
	}
	if err := s.store.PutLogDrain(&d); err != nil {
		httpErr(w, 500, err)
		return
	}
	if err := s.syncLogDrains(); err != nil {
		httpErr(w, 500, fmt.Errorf("saved, but the collector's config: %w", err))
		return
	}
	writeJSON(w, map[string]any{"drain": logDrainOut(&d), "collector": s.collectorState()})
}

// deleteLogDrain: DELETE /api/projects/{project}/log-drains/{drain}.
func (s *Server) deleteLogDrain(w http.ResponseWriter, r *http.Request) {
	d, ok := s.logDrainFor(w, r)
	if !ok {
		return
	}
	if err := s.store.DeleteLogDrain(d.Project, d.Name); err != nil {
		httpErr(w, 500, err)
		return
	}
	if err := s.syncLogDrains(); err != nil {
		httpErr(w, 500, err)
		return
	}
	w.WriteHeader(204)
}

// deleteProjectDrains removes a deleted project's drains.
func (s *Server) deleteProjectDrains(project string) error {
	drains, err := s.store.ListLogDrains(project)
	if err != nil || len(drains) == 0 {
		return err
	}
	for _, d := range drains {
		if err := s.store.DeleteLogDrain(d.Project, d.Name); err != nil {
			return err
		}
	}
	return s.syncLogDrains()
}

var drainSyncMu sync.Mutex

// syncLogDrains writes every project's drains and log exclusions
// (logexclusions.go) into the collector's variable (only when changed, as a change restarts the collectors).
// LogDrainSync repeats it, so two replicas saving at once settle.
func (s *Server) syncLogDrains() error {
	drainSyncMu.Lock()
	defer drainSyncMu.Unlock()
	drains, err := s.store.ListLogDrains("")
	if err != nil {
		return err
	}
	_, kept, err := s.collectorInfo()
	if err != nil {
		return err
	}
	want := render.LogDrains(drains)
	if kept {
		projects, err := s.store.ListProjects()
		if err != nil {
			return err
		}
		want = render.LogCollector(drains, projects)
	}
	items, err := s.store.GetVar(render.SystemNamespace, logCollectorVar)
	if err != nil {
		return err
	}
	if items[render.LogDrainsItem] == want {
		return nil
	}
	if items == nil {
		items = map[string]string{}
	}
	items[render.LogDrainsItem] = want
	return s.store.PutVar(render.SystemNamespace, logCollectorVar, items)
}

// LogDrainSync keeps the collector's config in step with the drains.
func (s *Server) LogDrainSync(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.loopRun("log-drains", func() {
				if s.writable() != nil {
					return
				}
				if err := s.syncLogDrains(); err != nil {
					slog.Warn("log drains: sync", "err", err)
				}
			})
		}
	}
}

// logsQuery runs a LogsQL query against the store, one JSON object a line.
func (s *Server) logsQuery(ctx context.Context, q string) ([]map[string]string, error) {
	addr, err := s.logStore()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "POST", "http://"+addr+"/select/logsql/query", strings.NewReader(url.Values{"query": {q}}.Encode()))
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

// drainStatuses reads the drains' counters and last errors of the last
// 15 minutes from the store. Counters are per collector process, so a
// drain's numbers are the growth of each node's counter in the window.
func (s *Server) drainStatuses(ctx context.Context, drains []*app.LogDrain) (map[string]*drainStatus, error) {
	out := map[string]*drainStatus{}
	ids := make([]string, len(drains))
	for i, d := range drains {
		ids[i] = logQuote(d.ID())
	}
	base := `namespace:="flotila-system" job:="` + render.LogCollectorJob + `" drain:in(` + strings.Join(ids, ",") + `) _time:15m `
	rows, err := s.logsQuery(ctx, base+`stream:="drain-metrics" | stats by (drain, node, metric) max(value) as hi, min(value) as lo, max(_time) as at`)
	if err != nil {
		return out, err
	}
	nodes := map[string]map[string]bool{}
	for _, m := range rows {
		st := out[m["drain"]]
		if st == nil {
			st = &drainStatus{}
			out[m["drain"]] = st
			nodes[m["drain"]] = map[string]bool{}
		}
		nodes[m["drain"]][m["node"]] = true
		st.Nodes = len(nodes[m["drain"]])
		hi, _ := strconv.ParseFloat(m["hi"], 64)
		lo, _ := strconv.ParseFloat(m["lo"], 64)
		n := int64(hi - lo)
		if n == 0 && hi > 0 && hi == lo {
			// One report in the window: the counter since the collector started.
			n = int64(hi)
		}
		switch m["metric"] {
		case "component_sent_events_total":
			st.Sent += n
		case "component_errors_total":
			st.Errors += n
		case "component_discarded_events_total":
			st.Dropped += n
		}
		if t, err := time.Parse(time.RFC3339Nano, m["at"]); err == nil && t.After(st.LastSeen) {
			st.LastSeen = t
		}
	}
	errs, err := s.logsQuery(ctx, base+`stream:="drain-errors" | sort by (_time desc) | limit 200 | fields _time, _msg, drain`)
	if err != nil {
		return out, err
	}
	for _, m := range errs {
		st := out[m["drain"]]
		if st == nil {
			st = &drainStatus{}
			out[m["drain"]] = st
		}
		if st.LastError == "" {
			st.LastError = m["_msg"]
			st.ErrorAt, _ = time.Parse(time.RFC3339Nano, m["_time"])
		}
	}
	return out, nil
}

// testLogDrain: POST /api/projects/{project}/log-drains/{drain}/test
// sends one test line from the control plane the way the collector would
// (same endpoint, credentials and format). It checks the address and
// credentials, not the path from the nodes.
func (s *Server) testLogDrain(w http.ResponseWriter, r *http.Request) {
	d, ok := s.logDrainFor(w, r)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	now := time.Now().UTC()
	line := map[string]any{
		"timestamp": now.Format(time.RFC3339Nano), "message": "flotila log drain test (" + d.Name + ")",
		"namespace": "default", "project": d.Project, "environment": "test", "app": "flotila-test", "level": "info",
		"job": d.Project + "--test--flotila-test", "node": "control-plane",
	}
	if err := sendDrainTest(ctx, d, line, now); err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, map[string]any{"ok": true})
}

// drainHTTP is the client of test sends (tests swap it).
// Private networks only when an admin allows "log_drains" (outbound.go).
var drainHTTP = optIn(outLogDrains).Client(20 * time.Second)

func sendDrainTest(ctx context.Context, d *app.LogDrain, line map[string]any, now time.Time) error {
	post := func(u string, body []byte, ctype string, hdr map[string]string) error {
		req, err := http.NewRequestWithContext(ctx, "POST", u, bytes.NewReader(body))
		if err != nil {
			return err
		}
		req.Header.Set("Content-Type", ctype)
		switch {
		case d.User != "":
			req.SetBasicAuth(d.User, d.Password)
		case d.Token != "" && d.Kind != app.DrainDatadog:
			req.Header.Set("Authorization", "Bearer "+d.Token)
		}
		for k, v := range hdr {
			req.Header.Set(k, v)
		}
		resp, err := drainHTTP.Do(req)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		if resp.StatusCode/100 != 2 {
			return fmt.Errorf("%s answered %s", req.URL.Host, strings.TrimSpace(resp.Status+" "+readSome(resp)))
		}
		return nil
	}
	switch d.Kind {
	case app.DrainHTTP:
		b, _ := json.Marshal(line)
		return post(d.URL, append(b, '\n'), "application/x-ndjson", nil)
	case app.DrainLoki:
		msg, _ := json.Marshal(line)
		body, _ := json.Marshal(map[string]any{"streams": []any{map[string]any{
			"stream": map[string]string{"project": d.Project, "environment": "test", "app": "flotila-test", "source": "flotila", "level": "info"},
			"values": [][]string{{strconv.FormatInt(now.UnixNano(), 10), string(msg)}},
		}}})
		hdr := map[string]string{}
		if d.Tenant != "" {
			hdr["X-Scope-OrgID"] = d.Tenant
		}
		return post(strings.TrimRight(d.URL, "/")+"/loki/api/v1/push", body, "application/json", hdr)
	case app.DrainDatadog:
		u := d.URL
		if u == "" {
			u = "https://http-intake.logs." + cmpOr(d.Site, "datadoghq.com") + "/api/v2/logs"
		}
		body, _ := json.Marshal([]any{map[string]any{"message": line["message"], "ddsource": "flotila", "service": "flotila-test",
			"hostname": "control-plane", "status": "info", "ddtags": "project:" + d.Project + ",env:test"}})
		return post(u, body, "application/json", map[string]string{"DD-API-KEY": d.Token})
	case app.DrainBetterStack:
		line["dt"] = line["timestamp"]
		b, _ := json.Marshal(line)
		return post(cmpOr(d.URL, app.BetterStackURL), b, "application/json", nil)
	case app.DrainSyslog:
		mode, addr, err := d.SyslogAddr()
		if err != nil {
			return err
		}
		msg := fmt.Sprintf("<134>1 %s control-plane %s--test--flotila-test - - - %s\n", now.Format("2006-01-02T15:04:05.000000Z"), d.Project, line["message"])
		dial := optIn(outLogDrains).Dialer(10 * time.Second)
		var c net.Conn
		switch mode {
		case "tls":
			host, _, _ := net.SplitHostPort(addr)
			if c, err = dial(ctx, "tcp", addr); err == nil {
				tc := tls.Client(c, &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12})
				if err = tc.HandshakeContext(ctx); err != nil {
					c.Close()
				}
				c = tc
			}
		default:
			c, err = dial(ctx, mode, addr)
		}
		if err != nil {
			return err
		}
		defer c.Close()
		c.SetDeadline(time.Now().Add(10 * time.Second))
		if mode == "udp" {
			msg = strings.TrimSuffix(msg, "\n")
		}
		_, err = c.Write([]byte(msg))
		return err
	}
	return fmt.Errorf("kind %q", d.Kind)
}

// checkDrainTarget refuses a drain's URL or syslog address that names an
// address the log drains' outbound policy refuses (loopback, link-local,
// metadata, the cluster's ports; private networks unless an admin allows
// "log_drains"). The collector on the nodes sends the logs: this check at
// save time is the only one for names (test sends are checked again).
func checkDrainTarget(d *app.LogDrain) error {
	p := optIn(outLogDrains)
	if d.Kind == app.DrainSyslog {
		if _, addr, err := d.SyslogAddr(); err == nil {
			if err := checkHostPort(p, addr); err != nil {
				return fmt.Errorf("url: %w", err)
			}
		}
		return nil
	}
	if d.URL != "" {
		if err := p.CheckURL(d.URL); err != nil {
			return fmt.Errorf("url: %w", err)
		}
	}
	return nil
}
