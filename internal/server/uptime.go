package server

import (
	"cmp"
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/store"
)

// Uptime checks: an HTTP request (with JSON assertions, uptimejson.go), a
// TCP connection or a DNS lookup (uptimedns.go) the control plane makes
// every interval_seconds. One replica at a time runs them (a lease in
// flotila/uptime/lease); each run is added to the check's state (latest
// results, hourly and daily sums). The check_down alert kind watches the
// consecutive failures; status pages (statuspages.go) show them publicly.

const (
	uptimeLease       = 30 * time.Second
	uptimeParallel    = 16
	defaultExpect     = "200-399"
	checkBodyMax      = 1 << 20 // read for the keyword
	checkErrMax       = 200
	checkIntervalMin  = 30
	checkIntervalMax  = 86400
	checkTimeoutMax   = 30
	checkKeywordMax   = 200
	checkUserAgent    = "flotila-uptime"
	checkDefaultEvery = 60
	checkDefaultLimit = 10
)

// checkView is a check with its state, for the API.
type checkView struct {
	*store.Check
	Status   string             `json:"status"` // up | down | paused | pending
	Last     *store.CheckResult `json:"last,omitempty"`
	Since    time.Time          `json:"since,omitzero"`
	Failures int                `json:"failures"`
	Uptime   map[string]float64 `json:"uptime"`           // "24h", "7d", "30d" → percent; missing: no data
	AvgMS    *float64           `json:"avg_ms,omitempty"` // over 24h
	// Per location (control-plane, edge:<node>), and the failing ones
	// that count.
	Results []locationView `json:"results"`
	Failing []string       `json:"failing,omitempty"`
	// HTTPS: the certificate the control plane's latest run saw.
	Cert *checkCert `json:"cert,omitempty"`
	// Detail only.
	Recent []store.CheckResult `json:"recent,omitempty"`
	Hours  []store.CheckBucket `json:"hours,omitempty"`
	Days   []store.CheckBucket `json:"days,omitempty"`
}

// newCheckView judges the check over its locations' states (locStates).
func newCheckView(c *store.Check, ls map[string]*store.CheckState, now time.Time, detail bool) *checkView {
	vd := judge(c, ls, now)
	v := &checkView{Check: c, Status: vd.status, Last: vd.last, Since: vd.since, Failures: vd.failures, Results: vd.locs, Failing: vd.failing}
	if st := ls[locControlPlane]; st != nil && st.Cert != nil && checkHTTPS(c) {
		v.Cert = newCheckCert(c, st.Cert, now)
	}
	if c.Paused {
		v.Status = "paused"
	}
	if v.Results == nil {
		v.Results = []locationView{}
	}
	var sts []*store.CheckState
	for _, st := range ls {
		sts = append(sts, st)
	}
	v.Uptime, v.AvgMS = uptimeOf(sts, now)
	if detail {
		if st, one := ls[locControlPlane]; one && len(ls) == 1 {
			v.Recent, v.Hours, v.Days = st.Recent, st.Hours, st.Days
		} else {
			v.Recent, v.Hours, v.Days = mergeStates(ls)
		}
	}
	return v
}

func (s *Server) listChecks(w http.ResponseWriter, r *http.Request) {
	cs, err := s.store.ListChecks()
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	id, now := who(r), time.Now().UTC()
	out := []any{}
	for _, c := range cs {
		if !id.sees(c.Project) {
			continue
		}
		out = append(out, checkOut(r, c, s.locStatesOr(c), now, false))
	}
	writeJSON(w, out)
}

func (s *Server) loadCheck(w http.ResponseWriter, r *http.Request) *store.Check {
	c, err := s.store.GetCheck(r.PathValue("id"))
	if errors.Is(err, store.ErrNotFound) || (err == nil && !who(r).sees(c.Project)) {
		httpErr(w, 404, store.ErrNotFound)
		return nil
	} else if err != nil {
		httpErr(w, 500, err)
		return nil
	}
	return c
}

func (s *Server) getCheck(w http.ResponseWriter, r *http.Request) {
	c := s.loadCheck(w, r)
	if c == nil {
		return
	}
	ls, err := s.locStates(c)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	writeJSON(w, checkOut(r, c, ls, time.Now().UTC(), true))
}

// validCheck fills the defaults and checks the fields.
func validCheck(c *store.Check) error {
	if c.Type == "" {
		c.Type = "http"
	}
	if err := validLocations(c); err != nil {
		return err
	}
	if c.Type == "http-steps" {
		if err := validSteps(c); err != nil {
			return err
		}
	} else if len(c.Steps) > 0 {
		return errors.New("steps is for http-steps checks")
	}
	if err := validCertFields(c); err != nil {
		return err
	}
	if checkUsesEdge(c) && (c.Type == "dns" || c.Type == "http-steps" || len(c.JSON) > 0) {
		return errors.New("locations: dns and http-steps checks and json assertions run from the control plane only")
	}
	if c.DNS != nil && c.Type != "dns" {
		return errors.New("dns is for dns checks")
	}
	if c.Type != "http" && len(c.JSON) > 0 {
		return errors.New("json is for http checks")
	}
	if c.Type == "heartbeat" {
		return validHeartbeat(c)
	}
	if c.Interval == 0 {
		c.Interval = checkDefaultEvery
	}
	timeoutMax := checkTimeoutMax
	if c.Type == "http-steps" { // for all the steps
		timeoutMax = stepsTimeoutMax
	}
	if c.Timeout == 0 {
		c.Timeout = min(checkDefaultLimit, c.Interval)
		if c.Type == "http-steps" {
			c.Timeout = min(checkTimeoutMax, c.Interval)
		}
	}
	c.Target = strings.TrimSpace(c.Target)
	switch c.Type {
	case "http":
		u, err := url.Parse(c.Target)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return errors.New("target: an http:// or https:// URL")
		}
		if c.Expect == "" {
			c.Expect = defaultExpect
		}
		if _, err := parseExpect(c.Expect); err != nil {
			return err
		}
		if len(c.Keyword) > checkKeywordMax {
			return fmt.Errorf("keyword: at most %d characters", checkKeywordMax)
		}
		if err := validJSONAssertions(c.JSON); err != nil {
			return err
		}
	case "http-steps": // validSteps
	case "tcp":
		host, port, err := net.SplitHostPort(c.Target)
		if p, perr := strconv.Atoi(port); err != nil || host == "" || perr != nil || p < 1 || p > 65535 {
			return errors.New("target: host:port")
		}
		if c.Expect != "" || c.Keyword != "" {
			return errors.New("expect_status and keyword are for http checks")
		}
	case "dns":
		if err := validDNSCheck(c); err != nil {
			return err
		}
	default:
		return errors.New("type: http, http-steps, tcp, dns or heartbeat")
	}
	if c.Grace != 0 {
		return errors.New("grace_seconds is for heartbeat checks")
	}
	if len(c.Target) > 500 {
		return errors.New("target: at most 500 characters")
	}
	if err := checkTargetAllowed(c); err != nil {
		return err
	}
	if c.Interval < checkIntervalMin || c.Interval > checkIntervalMax {
		return fmt.Errorf("interval_seconds: %d to %d", checkIntervalMin, checkIntervalMax)
	}
	if c.Timeout < 1 || c.Timeout > timeoutMax || c.Timeout > c.Interval {
		return fmt.Errorf("timeout_seconds: 1 to %d, at most the interval", timeoutMax)
	}
	return nil
}

// parseExpect reads "200-399" or "200,204,301-302" into ranges.
func parseExpect(s string) ([][2]int, error) {
	var out [][2]int
	bad := fmt.Errorf("expect_status %q: status codes and ranges, e.g. 200-399 or 200,204", s)
	for part := range strings.SplitSeq(s, ",") {
		lo, hi, isRange := strings.Cut(strings.TrimSpace(part), "-")
		a, err := strconv.Atoi(strings.TrimSpace(lo))
		if err != nil {
			return nil, bad
		}
		b := a
		if isRange {
			if b, err = strconv.Atoi(strings.TrimSpace(hi)); err != nil {
				return nil, bad
			}
		}
		if a < 100 || b > 599 || a > b {
			return nil, bad
		}
		out = append(out, [2]int{a, b})
	}
	return out, nil
}

// putCheck: PUT /api/checks/{id}, id = <project>--<name>. The results of an
// existing check are kept.
func (s *Server) putCheck(w http.ResponseWriter, r *http.Request) {
	var c store.Check
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 128<<10)).Decode(&c); err != nil {
		httpErr(w, 400, err)
		return
	}
	cid := r.PathValue("id")
	project, name, ok := strings.Cut(cid, "--")
	if !ok {
		httpErr(w, 422, errors.New("check ID: <project>--<name>"))
		return
	}
	for _, p := range [][2]string{{"project", project}, {"check", name}} {
		if err := app.ValidSegment(p[0], p[1]); err != nil {
			httpErr(w, 422, err)
			return
		}
	}
	id := who(r)
	if !id.sees(project) {
		httpErr(w, 403, errors.New("not in your projects"))
		return
	}
	if _, err := s.store.GetProject(project); errors.Is(err, store.ErrNotFound) {
		httpErr(w, 422, fmt.Errorf("project %q does not exist", project))
		return
	} else if err != nil {
		httpErr(w, 500, err)
		return
	}
	old, err := s.store.GetCheck(cid)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		httpErr(w, 500, err)
		return
	}
	keepStepSecrets(&c, old) // write-only values a PUT left empty
	if err := validCheck(&c); err != nil {
		httpErr(w, 422, err)
		return
	}
	c.ID, c.Project, c.Name, c.By, c.Created = cid, project, name, id.Name, time.Now().UTC()
	c.Token = ""
	if old != nil {
		c.By, c.Created = old.By, old.Created
		if c.Type == "heartbeat" && r.URL.Query().Get("rotate_token") != "true" {
			c.Token = old.Token
		}
	}
	if c.Type == "heartbeat" && c.Token == "" {
		c.Token = newPingToken()
	}
	if checkUsesEdge(&c) {
		if err := s.ensureProbeToken(); err != nil {
			httpErr(w, 500, err)
			return
		}
	}
	if err := s.store.PutCheck(&c); err != nil {
		httpErr(w, 500, err)
		return
	}
	if !checkUsesEdge(&c) { // results of nodes that no longer run it
		if err := s.store.DeleteEdgeCheckStates(cid); err != nil {
			slog.Warn("uptime: remove edge results", "check", cid, "err", err)
		}
	}
	s.uptimeMu.Lock()
	delete(s.uptimeLast, cid) // a changed check runs on the next tick
	s.uptimeMu.Unlock()
	writeJSON(w, checkOut(r, &c, s.locStatesOr(&c), time.Now().UTC(), false))
}

func (s *Server) deleteCheck(w http.ResponseWriter, r *http.Request) {
	c := s.loadCheck(w, r)
	if c == nil {
		return
	}
	pages, err := s.store.ListStatusPages()
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	for _, p := range pages {
		for _, comp := range p.Components {
			if comp.Check == c.ID {
				httpErr(w, 409, fmt.Errorf("status page %s shows this check; remove it there first", p.Name))
				return
			}
		}
	}
	if err := s.store.DeleteCheck(c.ID); err != nil {
		httpErr(w, 500, err)
		return
	}
	s.deleteBadgesOf(c.Project, store.BadgeCheck, c.ID)
	w.WriteHeader(http.StatusNoContent)
}

// runCheckNow: POST /api/checks/{id}/run runs the check now and records
// the result (also for a paused check).
func (s *Server) runCheckNow(w http.ResponseWriter, r *http.Request) {
	c := s.loadCheck(w, r)
	if c == nil {
		return
	}
	if c.Type == "heartbeat" {
		httpErr(w, 422, errors.New("a heartbeat check runs when it is pinged: "+pingPathPrefix+"<token>"))
		return
	}
	if !checkOnControlPlane(c) {
		httpErr(w, 422, errors.New("this check runs from the edge nodes only; they run it at its interval"))
		return
	}
	res := s.recordCheck(r.Context(), c)
	writeJSON(w, res)
}

// recordCheck runs the check and adds the result to its state.
func (s *Server) recordCheck(ctx context.Context, c *store.Check) store.CheckResult {
	res, cert := runCheck(ctx, c, checkRoots)
	st, err := s.store.CheckState(c.ID)
	if err != nil {
		slog.Warn("uptime: state", "check", c.ID, "err", err)
		return res
	}
	st.Add(res)
	if cert != nil { // a run that got no certificate keeps the last one
		st.Cert = cert
	} else if !checkHTTPS(c) {
		st.Cert = nil
	}
	if err := s.store.PutCheckState(c.ID, st); err != nil {
		slog.Warn("uptime: store result", "check", c.ID, "err", err)
	}
	s.uptimeMu.Lock()
	if s.uptimeLast == nil {
		s.uptimeLast = map[string]time.Time{}
	}
	s.uptimeLast[c.ID] = res.Time
	s.uptimeMu.Unlock()
	return res
}

// probe runs the check once.
func probe(ctx context.Context, c *store.Check) store.CheckResult {
	res, _ := runCheck(ctx, c, nil)
	return res
}

// probeCert runs the check once and returns the certificate of an https
// target's server (nil when there was none: http, tcp, no connection).
// roots: the trusted roots, nil for the system's.
func runCheck(ctx context.Context, c *store.Check, roots *x509.CertPool) (store.CheckResult, *store.CertInfo) {
	start := time.Now().UTC()
	res := store.CheckResult{Time: start}
	ctx, cancel := context.WithTimeout(ctx, time.Duration(c.Timeout)*time.Second)
	defer cancel()
	var cert *store.CertInfo
	fail := func(err error) (store.CheckResult, *store.CertInfo) {
		res.MS = int(time.Since(start).Milliseconds())
		var ce *certError
		if errors.As(err, &ce) {
			res.Error = truncate(ce.Error(), checkErrMax)
		} else {
			res.Error = truncate(err.Error(), checkErrMax)
		}
		return res, cert
	}
	if c.Type == "tcp" {
		conn, err := optIn(outChecks).DialContext(ctx, "tcp", c.Target)
		if err != nil {
			return fail(err)
		}
		conn.Close()
		res.MS, res.OK = int(time.Since(start).Milliseconds()), true
		return res, nil
	}
	if c.Type == "dns" {
		return runDNS(ctx, c, start), nil
	}
	var seen *store.CertInfo
	client := checkClient(c, roots, &seen)
	if c.Type == "http-steps" {
		runSteps(ctx, c, client, &res)
		res.MS = int(time.Since(start).Milliseconds())
		if checkHTTPS(c) {
			cert = seen
		}
		return res, cert
	}
	code, _, _, why, err := doHTTP(ctx, client, httpReq{method: "GET", url: c.Target, expect: c.Expect, keyword: c.Keyword, json: c.JSON})
	if checkHTTPS(c) {
		cert = seen
	}
	if err != nil {
		return fail(err)
	}
	res.Code = code
	res.MS = int(time.Since(start).Milliseconds())
	res.OK, res.Error = why == "", truncate(why, checkErrMax)
	return res, cert
}

// httpReq is one request of an http check or of a step, with what its
// response must be.
type httpReq struct {
	method, url string
	header      [][2]string // the name Host sets the request's host
	body        string
	expect      string
	keyword     string
	json        []store.JSONAssertion
	readBody    bool // also without keyword and json (captures)
}

// doHTTP makes the request and judges the response: its status, headers,
// body (read when needed, at most checkBodyMax) and why it is not what the
// request expects ("" when it is); err: no response.
func doHTTP(ctx context.Context, client *http.Client, q httpReq) (code int, hdr http.Header, body []byte, why string, err error) {
	var rb io.Reader
	if q.body != "" {
		rb = strings.NewReader(q.body)
	}
	req, err := http.NewRequestWithContext(ctx, cmp.Or(q.method, "GET"), q.url, rb)
	if err != nil {
		return 0, nil, nil, "", err
	}
	req.Header.Set("User-Agent", checkUserAgent)
	set := map[string]bool{}
	for _, h := range q.header {
		k := http.CanonicalHeaderKey(h[0])
		switch {
		case k == "Host":
			req.Host = h[1]
		case set[k]:
			req.Header.Add(k, h[1])
		default:
			req.Header.Set(k, h[1])
			set[k] = true
		}
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, nil, nil, "", err
	}
	defer resp.Body.Close()
	if q.keyword != "" || len(q.json) > 0 || q.readBody {
		if body, err = io.ReadAll(io.LimitReader(resp.Body, checkBodyMax)); err != nil {
			return resp.StatusCode, resp.Header, nil, "", err
		}
	}
	ok, why := judgeHTTP(q.expect, q.keyword, resp.StatusCode, q.keyword == "" || strings.Contains(string(body), q.keyword))
	if ok {
		why = judgeJSON(q.json, body)
	}
	return resp.StatusCode, resp.Header, body, why, nil
}

// judgeHTTP: whether the status is one the check expects and the body
// had its keyword, else why not.
func judgeHTTP(expect, keyword string, code int, hasKeyword bool) (bool, string) {
	if expect == "" {
		expect = defaultExpect
	}
	ranges, _ := parseExpect(expect)
	ok := false
	for _, rg := range ranges {
		ok = ok || (code >= rg[0] && code <= rg[1])
	}
	switch {
	case !ok:
		return false, fmt.Sprintf("status %d, expected %s", code, expect)
	case !hasKeyword:
		return false, fmt.Sprintf("response does not contain %q", truncate(keyword, 60))
	}
	return true, ""
}

type uptimeState struct {
	uptimeMu   sync.Mutex
	uptimeLast map[string]time.Time // check ID → last run, on the lease holder
	uptimeHeld bool
	// The edge probes' token (edgechecks.go), cached; probeTokOK: this
	// replica made sure it exists.
	probeTok   string
	probeTokAt time.Time
	probeTokOK bool
}

// Uptime runs on every replica; the one holding the lease runs the checks
// that are due.
func (s *Server) Uptime(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.loopRun("uptime", func() { s.uptimeOnce(ctx) })
		}
	}
}

func (s *Server) uptimeOnce(ctx context.Context) {
	if s.writable() != nil {
		return
	}
	now := time.Now().UTC()
	held, err := s.store.TakeUptimeLease(replicaID, now, now.Add(uptimeLease))
	if err != nil || !held {
		s.uptimeMu.Lock()
		if s.uptimeHeld { // another replica took over: its runs are not ours
			s.uptimeLast, s.uptimeHeld = nil, false
		}
		s.uptimeMu.Unlock()
		return
	}
	s.uptimeMu.Lock()
	s.uptimeHeld = true
	s.uptimeMu.Unlock()
	cs, err := s.store.ListChecks()
	if err != nil {
		slog.Warn("uptime: list checks", "err", err)
		return
	}
	sem := make(chan struct{}, uptimeParallel)
	var wg sync.WaitGroup
	maint := s.maintenanceChecks(now)
	for _, c := range cs {
		if checkUsesEdge(c) {
			s.uptimeMu.Lock()
			ok := s.probeTokOK
			s.uptimeMu.Unlock()
			if !ok {
				if err := s.ensureProbeToken(); err != nil {
					slog.Warn("uptime: probe token", "err", err)
				}
			}
		}
		if c.Paused || maint[c.ID] || s.projectArchived(c.Project) { // in a status page's maintenance window (or archived): no runs
			continue
		}
		if c.Type == "heartbeat" {
			s.heartbeatDue(c, now)
			continue
		}
		if !checkOnControlPlane(c) { // the edge nodes run it
			continue
		}
		s.uptimeMu.Lock()
		last, known := s.uptimeLast[c.ID]
		s.uptimeMu.Unlock()
		if !known { // first time on this replica: from the stored state
			if st, err := s.store.CheckState(c.ID); err == nil && st.Last != nil {
				last = st.Last.Time
			}
		}
		if now.Sub(last) < time.Duration(c.Interval)*time.Second {
			continue
		}
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer func() { <-sem; wg.Done() }()
			s.recordCheck(ctx, c)
		}()
	}
	wg.Wait()
}

// checkObservations feeds the check_down alerts: checks down now (by
// their down_when over the locations), with the number of consecutive
// failures and the failing locations; and cert_expiring (uptimecerts.go).
func (s *Server) checkObservations() ([]observation, error) {
	cs, err := s.store.ListChecks()
	if err != nil {
		return nil, err
	}
	var out []observation
	now := time.Now().UTC()
	maint := s.maintenanceChecks(now)
	for _, c := range cs {
		if c.Paused || maint[c.ID] || s.projectArchived(c.Project) {
			continue
		}
		ls, err := s.locStates(c)
		if err != nil {
			return nil, err
		}
		if o, ok := certObservation(c, ls[locControlPlane], now); ok {
			out = append(out, o)
		}
		vd := judge(c, ls, now)
		if vd.status != "down" || vd.failures == 0 || vd.last == nil {
			continue
		}
		n, since, why := vd.failures, vd.since, vd.last.Error
		what := c.Target
		if c.Type == "heartbeat" {
			what = "heartbeat"
		} else if c.Type == "dns" && c.DNS != nil {
			what = c.DNS.Record + " " + c.Target
		} else if c.Type == "http-steps" {
			what = fmt.Sprintf("%d steps from %s", len(c.Steps), c.Target)
		}
		where := ""
		if len(c.Locations) > 0 {
			where = fmt.Sprintf(" from %s (%d of %d locations, down when %s)", strings.Join(vd.failing, ", "), len(vd.failing), vd.counted, c.DownWhen)
		}
		out = append(out, observation{kind: "check_down", target: c.ID, name: "check " + c.ID, project: c.Project, ws: c.Name,
			value: float64(n), detail: func(float64) string {
				return fmt.Sprintf("check %s (%s) failed %d times in a row since %s%s: %s", c.Name, what, n, since.Format(time.RFC3339), where, why)
			}})
	}
	return out, nil
}

// checkTargetAllowed refuses a target (or a step's URL, a DNS resolver)
// that names an address the checks' outbound policy refuses: loopback,
// link-local, metadata, the cluster's ports, and private networks unless
// an admin allows "checks" (outbound.go). Names are checked again when
// the control plane connects; edge probes (curl on the edge nodes) only
// get this check.
func checkTargetAllowed(c *store.Check) error {
	p := optIn(outChecks)
	switch c.Type {
	case "http":
		if err := p.CheckURL(c.Target); err != nil {
			return fmt.Errorf("target: %w", err)
		}
	case "tcp":
		if err := checkHostPort(p, c.Target); err != nil {
			return fmt.Errorf("target: %w", err)
		}
	case "http-steps":
		for i, st := range c.Steps {
			if err := p.CheckURL(stepVarRe.ReplaceAllString(st.URL, "x")); err != nil {
				return fmt.Errorf("steps[%d].url: %w", i, err)
			}
		}
	}
	if c.DNS != nil && c.DNS.Resolver != "" {
		if err := checkHostPort(p, c.DNS.Resolver); err != nil {
			return fmt.Errorf("dns.resolver: %w", err)
		}
	}
	return nil
}
