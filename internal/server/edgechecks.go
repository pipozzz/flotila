package server

import (
	"bufio"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/pipozzz/flotila/internal/store"
)

// Uptime checks from the edge nodes. A check's locations say where it runs
// from: the control plane (the uptime loop) and/or the edge nodes, where
// the group "probe" of the edge job (deploy/jobs/edge.nomad.hcl, curl in a
// shell loop) asks the control plane which checks apply to its node
// (GET /_flotila/probe/checks), runs the due ones itself and posts the raw
// outcome (POST /_flotila/probe/results); the control plane judges it with
// the check's settings, so the expect and keyword rules live in one place.
// The probe authenticates with a shared token in the probe group's own
// variable (nomad/jobs/flotila-edge/probe), which the control plane writes
// once a check uses the edge. Each location keeps its own state
// (store.EdgeCheckStates); the check is down when down_when of the
// locations reporting fail.

const (
	locControlPlane = "control-plane"
	locEdge         = "edge"
	locEdgePrefix   = "edge:"
	probeTokenHdr   = "X-Flotila-Probe-Token"
	probeNodeHdr    = "X-Flotila-Node"
	probeBodyMax    = 256 << 10
	probeTokenTTL   = 30 * time.Second
	edgeProbeGroup  = "probe" // the edge job's group (not Caddy's)
)

var edgeNodeRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,62}$`)

// checkLocations is the check's locations, the control plane when none.
func checkLocations(c *store.Check) []string {
	if len(c.Locations) == 0 {
		return []string{locControlPlane}
	}
	return c.Locations
}

func checkOnControlPlane(c *store.Check) bool {
	return slices.Contains(checkLocations(c), locControlPlane)
}

func checkUsesEdge(c *store.Check) bool {
	for _, l := range c.Locations {
		if l == locEdge || strings.HasPrefix(l, locEdgePrefix) {
			return true
		}
	}
	return false
}

// checkOnEdge says whether the edge node runs the check.
func checkOnEdge(c *store.Check, node string) bool {
	return c.Type != "heartbeat" && c.Type != "dns" && c.Type != "http-steps" && len(c.JSON) == 0 && (slices.Contains(c.Locations, locEdge) || slices.Contains(c.Locations, locEdgePrefix+node))
}

// validLocations checks and normalises locations and down_when.
func validLocations(c *store.Check) error {
	var out []string
	for _, l := range c.Locations {
		l = strings.TrimSpace(l)
		switch {
		case l == locControlPlane, l == locEdge:
		case strings.HasPrefix(l, locEdgePrefix) && edgeNodeRe.MatchString(strings.TrimPrefix(l, locEdgePrefix)):
		default:
			return fmt.Errorf("locations: %q is not control-plane, edge or edge:<node>", l)
		}
		if !slices.Contains(out, l) {
			out = append(out, l)
		}
	}
	if len(out) > 20 {
		return errors.New("locations: at most 20")
	}
	if slices.Contains(out, locEdge) { // every edge node includes the single ones
		out = slices.DeleteFunc(out, func(l string) bool { return strings.HasPrefix(l, locEdgePrefix) })
	}
	if len(out) == 1 && out[0] == locControlPlane {
		out = nil // the default
	}
	c.Locations = out
	switch c.DownWhen {
	case "", "any", "majority", "all":
	default:
		return errors.New("down_when: any, majority or all")
	}
	if c.DownWhen == "" {
		c.DownWhen = "any"
	}
	if c.Type == "heartbeat" && (len(c.Locations) > 0 || c.DownWhen != "any") {
		return errors.New("a heartbeat check has no locations or down_when: it is pinged")
	}
	return nil
}

// locStates reads the check's state per location: "control-plane" and
// "edge:<node>" for every node that reported and still runs it.
func (s *Server) locStates(c *store.Check) (map[string]*store.CheckState, error) {
	out := map[string]*store.CheckState{}
	if checkOnControlPlane(c) {
		st, err := s.store.CheckState(c.ID)
		if err != nil {
			return nil, err
		}
		out[locControlPlane] = st
	}
	if checkUsesEdge(c) {
		es, err := s.store.EdgeCheckStates(c.ID)
		if err != nil {
			return nil, err
		}
		for n, st := range es {
			if checkOnEdge(c, n) {
				out[locEdgePrefix+n] = st
			}
		}
	}
	return out, nil
}

// locStatesOr is locStates, with an empty control-plane state on errors.
func (s *Server) locStatesOr(c *store.Check) map[string]*store.CheckState {
	ls, err := s.locStates(c)
	if err != nil {
		return map[string]*store.CheckState{locControlPlane: {}}
	}
	return ls
}

// edgeStale: an edge node whose last result is this old is not counted
// (the node left the edge, or its probe stopped).
func edgeStale(c *store.Check, st *store.CheckState, now time.Time) bool {
	if st.Last == nil {
		return true
	}
	return now.Sub(st.Last.Time) > 3*time.Duration(c.Interval)*time.Second+2*time.Minute
}

// locationView is one location's state in a check's view.
type locationView struct {
	Location string             `json:"location"`
	Status   string             `json:"status"` // up | down | stale | pending
	Last     *store.CheckResult `json:"last,omitempty"`
	Since    time.Time          `json:"since,omitzero"`
	Failures int                `json:"failures"`
	Uptime   map[string]float64 `json:"uptime"`
	AvgMS    *float64           `json:"avg_ms,omitempty"`
}

// verdict is the check's state over its locations.
type verdict struct {
	status   string // up | down | pending
	last     *store.CheckResult
	since    time.Time
	failures int
	failing  []string // locations whose last run failed (counted ones)
	counted  int      // locations with a current result
	locs     []locationView
}

// downNeeded is how many of n locations must fail for the check to be down.
func downNeeded(when string, n int) int {
	switch when {
	case "majority":
		return n/2 + 1
	case "all":
		return n
	}
	return 1
}

// judge combines the locations' states by the check's down_when. With
// one location it is that location's state.
func judge(c *store.Check, ls map[string]*store.CheckState, now time.Time) verdict {
	names := make([]string, 0, len(ls))
	for n := range ls {
		names = append(names, n)
	}
	sort.Slice(names, func(i, j int) bool { // control plane first
		if (names[i] == locControlPlane) != (names[j] == locControlPlane) {
			return names[i] == locControlPlane
		}
		return names[i] < names[j]
	})
	var v verdict
	var failing, up []*store.CheckState
	for _, n := range names {
		st := ls[n]
		lv := locationView{Location: n, Status: "pending", Last: st.Last, Since: st.Since, Failures: st.Failures}
		lv.Uptime, lv.AvgMS = uptimeOf([]*store.CheckState{st}, now)
		switch {
		case st.Last == nil:
		case n != locControlPlane && edgeStale(c, st, now):
			lv.Status = "stale"
		case st.Last.OK:
			lv.Status = "up"
			up = append(up, st)
		default:
			lv.Status = "down"
			failing = append(failing, st)
			v.failing = append(v.failing, n)
		}
		v.locs = append(v.locs, lv)
	}
	v.counted = len(failing) + len(up)
	need := downNeeded(c.DownWhen, v.counted)
	switch {
	case v.counted == 0:
		v.status = "pending"
	case len(failing) >= need:
		v.status = "down"
		// Down since the need-th location failed; as many failures in a
		// row as that location has.
		top := slices.Clone(failing)
		sort.SliceStable(top, func(i, j int) bool { return top[i].Failures > top[j].Failures })
		v.failures = top[need-1].Failures
		for _, st := range top[:need] {
			if st.Since.After(v.since) {
				v.since = st.Since
			}
			if v.last == nil || st.Last.Time.After(v.last.Time) {
				v.last = st.Last
			}
		}
	default:
		v.status = "up"
		for _, st := range append(slices.Clone(up), failing...) {
			if v.last == nil || st.Last.Time.After(v.last.Time) {
				v.last = st.Last
			}
		}
		for _, st := range up {
			if v.since.IsZero() || st.Since.Before(v.since) {
				v.since = st.Since
			}
		}
	}
	return v
}

// uptimeOf sums the hourly and daily buckets of the states into uptime
// percentages and the average time over 24h.
func uptimeOf(sts []*store.CheckState, now time.Time) (map[string]float64, *float64) {
	out := map[string]float64{}
	sum := func(from time.Time, days bool) (up, total int, ms int64) {
		for _, st := range sts {
			bs := st.Hours
			if days {
				bs = st.Days
			}
			for _, b := range bs {
				if !b.Start.Before(from) {
					up, total, ms = up+b.Up, total+b.Total, ms+b.MS
				}
			}
		}
		return
	}
	var avg *float64
	if up, total, ms := sum(now.Add(-24*time.Hour).Truncate(time.Hour), false); total > 0 {
		out["24h"] = 100 * float64(up) / float64(total)
		a := float64(ms) / float64(total)
		avg = &a
	}
	day := func(n int) time.Time {
		y, m, d := now.UTC().AddDate(0, 0, -n+1).Date()
		return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
	}
	for k, n := range map[string]int{"7d": 7, "30d": 30, "90d": 90} {
		if up, total, _ := sum(day(n), true); total > 0 {
			out[k] = 100 * float64(up) / float64(total)
		}
	}
	return out, avg
}

// mergeStates merges the locations' recent results (tagged with their
// location) and buckets, for the detail view of a check with several.
func mergeStates(ls map[string]*store.CheckState) (recent []store.CheckResult, hours, days []store.CheckBucket) {
	add := func(into []store.CheckBucket, bs []store.CheckBucket) []store.CheckBucket {
		for _, b := range bs {
			i := slices.IndexFunc(into, func(x store.CheckBucket) bool { return x.Start.Equal(b.Start) })
			if i < 0 {
				into = append(into, b)
				continue
			}
			into[i].Up, into[i].Total, into[i].MS = into[i].Up+b.Up, into[i].Total+b.Total, into[i].MS+b.MS
		}
		return into
	}
	for n, st := range ls {
		for _, r := range st.Recent {
			r.Location = n
			recent = append(recent, r)
		}
		hours, days = add(hours, st.Hours), add(days, st.Days)
	}
	sort.SliceStable(recent, func(i, j int) bool { return recent[i].Time.Before(recent[j].Time) })
	if n := len(recent) - store.CheckRecentMax; n > 0 {
		recent = recent[n:]
	}
	by := func(bs []store.CheckBucket) {
		sort.Slice(bs, func(i, j int) bool { return bs[i].Start.Before(bs[j].Start) })
	}
	by(hours)
	by(days)
	return
}

// probeToken is the token the edge probes send (cached for a moment).
func (s *Server) probeToken(refresh bool) string {
	s.uptimeMu.Lock()
	tok, at := s.probeTok, s.probeTokAt
	s.uptimeMu.Unlock()
	if tok != "" && !refresh && time.Since(at) < probeTokenTTL {
		return tok
	}
	tok, err := s.store.ProbeToken()
	if err != nil {
		slog.Warn("edge checks: probe token", "err", err)
		return ""
	}
	s.uptimeMu.Lock()
	s.probeTok, s.probeTokAt = tok, time.Now()
	s.uptimeMu.Unlock()
	return tok
}

// ensureProbeToken writes the probe's token once a check uses the edge.
func (s *Server) ensureProbeToken() error {
	tok, err := s.store.EnsureProbeToken(newPingToken() + newPingToken())
	if err != nil {
		return err
	}
	s.uptimeMu.Lock()
	s.probeTok, s.probeTokAt, s.probeTokOK = tok, time.Now(), true
	s.uptimeMu.Unlock()
	return nil
}

// probeAuth checks the probe's token and node; it answers the error.
func (s *Server) probeAuth(w http.ResponseWriter, r *http.Request) (node string, ok bool) {
	got := r.Header.Get(probeTokenHdr)
	match := func(tok string) bool {
		return tok != "" && subtle.ConstantTimeCompare([]byte(tok), []byte(got)) == 1
	}
	if got == "" || !match(s.probeToken(false)) && !match(s.probeToken(true)) {
		httpErr(w, 401, errors.New("probe token missing or wrong"))
		return "", false
	}
	node = r.Header.Get(probeNodeHdr)
	if !edgeNodeRe.MatchString(node) {
		httpErr(w, 400, errors.New("node: "+probeNodeHdr+" with the node's name"))
		return "", false
	}
	return node, true
}

// probeChecks: GET /_flotila/probe/checks, the checks this edge node runs,
// one per line: <id> <type> <interval> <timeout> <keyword base64 or -> <target>
// (type http-insecure: an http check with ignore_tls).
func (s *Server) probeChecks(w http.ResponseWriter, r *http.Request) {
	node, ok := s.probeAuth(w, r)
	if !ok {
		return
	}
	cs, err := s.store.ListChecks()
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	maint := s.maintenanceChecks(time.Now().UTC())
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	io.WriteString(w, probeList(cs, node, maint))
}

func probeList(cs []*store.Check, node string, maint map[string]bool) string {
	var b strings.Builder
	for _, c := range cs {
		if c.Paused || maint[c.ID] || !checkOnEdge(c, node) || strings.ContainsAny(c.Target, " \t\r\n") {
			continue
		}
		kw := "-"
		if c.Keyword != "" {
			kw = base64.StdEncoding.EncodeToString([]byte(c.Keyword))
		}
		typ := c.Type
		if c.IgnoreTLS { // curl -k (older probes take it for http)
			typ = "http-insecure"
		}
		fmt.Fprintf(&b, "%s %s %d %d %s %s\n", c.ID, typ, c.Interval, c.Timeout, kw, c.Target)
	}
	return b.String()
}

// probeLine is one run the probe reports: curl's exit code, the HTTP
// status, the connect and total times in seconds, whether the body had
// the keyword (1, 0 or -) and curl's error message.
type probeLine struct {
	id             string
	exit, code     int
	connect, total float64
	keyword        string
	err            string
}

func parseProbeLine(s string) (probeLine, error) {
	f := strings.SplitN(strings.TrimSpace(s), " ", 7)
	if len(f) < 6 {
		return probeLine{}, errors.New("short line")
	}
	var p probeLine
	var err error
	p.id, p.keyword = f[0], f[5]
	if p.exit, err = strconv.Atoi(f[1]); err != nil {
		return p, err
	}
	if p.code, err = strconv.Atoi(f[2]); err != nil {
		return p, err
	}
	if p.connect, err = strconv.ParseFloat(f[3], 64); err != nil {
		return p, err
	}
	if p.total, err = strconv.ParseFloat(f[4], 64); err != nil {
		return p, err
	}
	if len(f) == 7 {
		p.err = f[6]
	}
	return p, nil
}

// curl's exit codes for a server certificate that does not verify.
const (
	curlPeerFailed = 51 // the name does not match
	curlCACert     = 60 // untrusted, expired
)

var curlErrPrefix = regexp.MustCompile(`^curl: \(\d+\) `)

// edgeResult judges a run the probe reported with the check's settings.
func edgeResult(c *store.Check, p probeLine, at time.Time) store.CheckResult {
	res := store.CheckResult{Time: at}
	ms := func(sec float64) int { return int(sec*1000 + 0.5) }
	fail := func() store.CheckResult {
		msg := curlErrPrefix.ReplaceAllString(strings.ToValidUTF8(p.err, "?"), "")
		if msg == "" {
			msg = fmt.Sprintf("curl exit code %d", p.exit)
		}
		if p.exit == curlPeerFailed || p.exit == curlCACert { // the certificate does not verify
			msg = "certificate: " + msg
		}
		res.Error = truncate(msg, checkErrMax)
		return res
	}
	if c.Type == "tcp" {
		// Connected: the probe's curl may then wait for the timeout.
		if p.connect > 0 {
			res.OK, res.MS = true, ms(p.connect)
			return res
		}
		res.MS = ms(p.total)
		return fail()
	}
	res.MS = ms(p.total)
	if p.exit != 0 {
		return fail()
	}
	res.Code = p.code
	res.OK, res.Error = judgeHTTP(c.Expect, c.Keyword, p.code, c.Keyword == "" || p.keyword == "1")
	return res
}

// probeResults: POST /_flotila/probe/results, the runs of the edge node.
func (s *Server) probeResults(w http.ResponseWriter, r *http.Request) {
	if err := s.writable(); err != nil {
		w.Header().Set("Retry-After", "30")
		httpErr(w, http.StatusServiceUnavailable, err)
		return
	}
	node, ok := s.probeAuth(w, r)
	if !ok {
		return
	}
	cs, err := s.store.ListChecks()
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	byID := map[string]*store.Check{}
	for _, c := range cs {
		byID[c.ID] = c
	}
	now := time.Now().UTC()
	maint := s.maintenanceChecks(now)
	recorded, skipped := 0, 0
	sc := bufio.NewScanner(http.MaxBytesReader(w, r.Body, probeBodyMax))
	for sc.Scan() {
		if strings.TrimSpace(sc.Text()) == "" {
			continue
		}
		p, err := parseProbeLine(sc.Text())
		c := byID[p.id]
		if err != nil || c == nil || c.Paused || maint[c.ID] || !checkOnEdge(c, node) {
			skipped++
			continue
		}
		res := edgeResult(c, p, now)
		if err := s.store.UpdateEdgeCheckState(c.ID, node, func(st *store.CheckState) error {
			st.Add(res)
			return nil
		}); err != nil {
			httpErr(w, 500, err)
			return
		}
		recorded++
	}
	if err := sc.Err(); err != nil {
		httpErr(w, 400, err)
		return
	}
	writeJSON(w, map[string]int{"recorded": recorded, "skipped": skipped})
}
