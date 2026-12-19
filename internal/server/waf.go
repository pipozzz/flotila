package server

import (
	"bufio"
	"cmp"
	"encoding/json"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// The edge's WAF (a service's waf, coraza-caddy) logs to Caddy's log on
// each edge node: every rule a request matches as a line of the logger
// http.handlers.waf ("[id "942100"] [msg "..."] [hostname "..."] ..."),
// and a request it blocked as "WAF rule violation detected" with
// structured fields. GET /api/edge/waf reads the end of every edge
// node's log and groups the lines by request (unique_id).

// wafRequest is one request the WAF matched rules on.
type wafRequest struct {
	Time    time.Time `json:"time"`
	Node    string    `json:"node"`
	Domain  string    `json:"domain"`
	URI     string    `json:"uri"`
	Client  string    `json:"client"`
	ID      string    `json:"id"`
	Outcome string    `json:"outcome"`         // blocked | would_block (detect mode) | matched
	Score   int       `json:"score,omitempty"` // the inbound anomaly score, when the threshold was reached
	Rules   []wafRule `json:"rules"`
}

type wafRule struct {
	ID       int    `json:"id"`
	Msg      string `json:"msg"`
	Severity string `json:"severity,omitempty"`
	Data     string `json:"data,omitempty"`
}

// wafDomain counts a domain's requests in what was read.
type wafDomain struct {
	Domain     string       `json:"domain"`
	Blocked    int          `json:"blocked"`
	WouldBlock int          `json:"would_block"`
	Matched    int          `json:"matched"`
	TopRules   []wafRuleHit `json:"top_rules"`
}

type wafRuleHit struct {
	ID    int    `json:"id"`
	Msg   string `json:"msg"`
	Count int    `json:"count"`
}

var (
	wafFieldRe = regexp.MustCompile(`\[(id|msg|hostname|uri|client|unique_id|severity|data) "((?:[^"\\]|\\.)*)"\]`)
	wafScoreRe = regexp.MustCompile(`Total Score: (\d+)`)
)

// The CRS rules that only evaluate the anomaly score (949110 inbound
// blocking, 980170 the correlation summary); they are not why a request
// matched, so they are not listed as its rules.
const (
	wafInboundRule = 949110
	wafSummaryRule = 980170
)

// parseWAFLog groups the WAF lines of one node's Caddy log by request.
func parseWAFLog(log, node string) []*wafRequest {
	byID := map[string]*wafRequest{}
	var order []*wafRequest
	sc := bufio.NewScanner(strings.NewReader(log))
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		line := sc.Bytes()
		if len(line) == 0 || line[0] != '{' || !strings.Contains(string(line), "http.handlers.waf") {
			continue
		}
		var e struct {
			TS       float64 `json:"ts"`
			Logger   string  `json:"logger"`
			Msg      string  `json:"msg"`
			Hostname string  `json:"hostname"`
			URI      string  `json:"uri"`
			Client   string  `json:"client_ip"`
			UniqueID string  `json:"unique_id"`
			RuleID   int     `json:"rule_id"`
		}
		if json.Unmarshal(line, &e) != nil || e.Logger != "http.handlers.waf" {
			continue
		}
		at := time.Unix(0, int64(e.TS*1e9)).UTC()
		get := func(id string) *wafRequest {
			if r := byID[id]; r != nil {
				return r
			}
			r := &wafRequest{Time: at, Node: node, ID: id, Outcome: "matched", Rules: []wafRule{}}
			byID[id] = r
			order = append(order, r)
			return r
		}
		if e.Msg == "WAF rule violation detected" {
			if e.UniqueID == "" {
				continue
			}
			r := get(e.UniqueID)
			r.Outcome = "blocked"
			r.Domain, r.URI, r.Client = cmp.Or(r.Domain, e.Hostname), cmp.Or(r.URI, e.URI), cmp.Or(r.Client, e.Client)
			continue
		}
		f := map[string]string{}
		for _, m := range wafFieldRe.FindAllStringSubmatch(e.Msg, -1) {
			if _, ok := f[m[1]]; !ok {
				f[m[1]] = strings.ReplaceAll(m[2], `\"`, `"`)
			}
		}
		id, err := strconv.Atoi(f["id"])
		if err != nil || f["unique_id"] == "" {
			continue
		}
		r := get(f["unique_id"])
		r.Domain, r.URI, r.Client = cmp.Or(r.Domain, f["hostname"]), cmp.Or(r.URI, f["uri"]), cmp.Or(r.Client, f["client"])
		switch id {
		case wafInboundRule:
			if m := wafScoreRe.FindStringSubmatch(f["msg"]); m != nil {
				r.Score, _ = strconv.Atoi(m[1])
			}
			if r.Outcome == "matched" {
				r.Outcome = "would_block"
			}
		case wafSummaryRule:
		default:
			if len(r.Rules) < 20 {
				r.Rules = append(r.Rules, wafRule{ID: id, Msg: truncate(f["msg"], 200), Severity: f["severity"], Data: truncate(f["data"], 200)})
			}
		}
	}
	for _, r := range order {
		// The edge sets the transaction ID to "<domain>_<uuid>".
		if d, _, ok := strings.Cut(r.ID, "_"); ok && r.Domain == "" {
			r.Domain = d
		}
		r.Domain = strings.ToLower(hostOnly(r.Domain))
	}
	return order
}

// hostOnly drops a port from a Host value.
func hostOnly(h string) string {
	if i := strings.LastIndexByte(h, ':'); i > 0 && !strings.Contains(h[i:], "]") {
		if _, err := strconv.Atoi(h[i+1:]); err == nil {
			return h[:i]
		}
	}
	return h
}

// wafSummary counts the requests per domain, with each domain's most
// matched rules (the candidates for an exclusion).
func wafSummary(reqs []*wafRequest) []wafDomain {
	by := map[string]*wafDomain{}
	hits := map[string]map[int]*wafRuleHit{}
	for _, r := range reqs {
		d := by[r.Domain]
		if d == nil {
			d = &wafDomain{Domain: r.Domain, TopRules: []wafRuleHit{}}
			by[r.Domain], hits[r.Domain] = d, map[int]*wafRuleHit{}
		}
		switch r.Outcome {
		case "blocked":
			d.Blocked++
		case "would_block":
			d.WouldBlock++
		default:
			d.Matched++
		}
		for _, ru := range r.Rules {
			h := hits[r.Domain][ru.ID]
			if h == nil {
				h = &wafRuleHit{ID: ru.ID, Msg: ru.Msg}
				hits[r.Domain][ru.ID] = h
			}
			h.Count++
		}
	}
	out := []wafDomain{}
	for dom, d := range by {
		for _, h := range hits[dom] {
			d.TopRules = append(d.TopRules, *h)
		}
		slices.SortFunc(d.TopRules, func(a, b wafRuleHit) int { return cmp.Or(b.Count-a.Count, a.ID-b.ID) })
		if len(d.TopRules) > 5 {
			d.TopRules = d.TopRules[:5]
		}
		out = append(out, *d)
	}
	slices.SortFunc(out, func(a, b wafDomain) int {
		return cmp.Or(b.Blocked+b.WouldBlock-a.Blocked-a.WouldBlock, b.Matched-a.Matched, strings.Compare(a.Domain, b.Domain))
	})
	return out
}

const wafRecent = 100

// getEdgeWAF: GET /api/edge/waf[?domain=]: the WAF's recent requests on
// every edge node (newest first) and counts per domain, from the end of
// each node's Caddy log.
func (s *Server) getEdgeWAF(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	nodes, _, err := s.edgeState(ctx)
	if err != nil {
		httpErr(w, 502, err)
		return
	}
	var (
		mu   sync.Mutex
		wg   sync.WaitGroup
		all  []*wafRequest
		read []string
	)
	for _, n := range nodes {
		if n.Alloc == "" || n.AllocStatus != "running" {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			reqs := parseWAFLog(s.edgeLog(ctx, n.Alloc, 1<<20), n.Name)
			mu.Lock()
			all, read = append(all, reqs...), append(read, n.Name)
			mu.Unlock()
		}()
	}
	wg.Wait()
	if d := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("domain"))); d != "" {
		all = slices.DeleteFunc(all, func(x *wafRequest) bool { return x.Domain != d })
	}
	slices.SortFunc(all, func(a, b *wafRequest) int { return b.Time.Compare(a.Time) })
	slices.Sort(read)
	if read == nil {
		read = []string{}
	}
	recent := all
	if len(recent) > wafRecent {
		recent = recent[:wafRecent]
	}
	if recent == nil {
		recent = []*wafRequest{}
	}
	var since time.Time
	if len(all) > 0 {
		since = all[len(all)-1].Time
	}
	writeJSON(w, map[string]any{"checked": time.Now().UTC(), "nodes": read, "since": since,
		"domains": wafSummary(all), "recent": recent})
}
