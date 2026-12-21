package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/hashicorp/nomad/api"
)

const (
	checkPrefix      = "flotila/uptime/checks/"
	checkStatePrefix = "flotila/uptime/state/"
	statusPagePrefix = "flotila/uptime/pages/"
	// Results from the edge nodes: flotila/uptime/edge/<check>/<node key>,
	// one variable per node (a node's state is as large as the control
	// plane's, and the nodes report at the same time).
	edgeStatePrefix = "flotila/uptime/edge/"
	// ProbeVarPath is the edge job's probe group's variable (namespace
	// default; server/edgechecks.go): the token its reports carry.
	ProbeVarPath    = "nomad/jobs/flotila-edge/probe"
	uptimeLeasePath = "flotila/uptime/lease"

	// Kept per check (a variable holds at most 64 KiB).
	CheckRecentMax = 120 // single results
	CheckHoursMax  = 48  // hourly sums
	CheckDaysMax   = 90  // daily sums
	// IncidentsMax is how many incidents a status page keeps (open ones
	// are never dropped).
	IncidentsMax = 30
)

// Check is an uptime check: an HTTP request or a TCP connection made by
// the control plane every Interval seconds (server/uptime.go).
type Check struct {
	ID       string `json:"id"` // <project>--<name>
	Project  string `json:"project"`
	Name     string `json:"name"`
	Type     string `json:"type"`   // http | http-steps | tcp | heartbeat | dns
	Target   string `json:"target"` // URL, host:port for tcp, the name for dns; http-steps: the first step's URL
	Interval int    `json:"interval_seconds"`
	Timeout  int    `json:"timeout_seconds"`
	// HTTP: the accepted status codes ("200-399", "200,204") and a text the
	// body must contain.
	Expect  string `json:"expect_status,omitempty"`
	Keyword string `json:"keyword,omitempty"`
	// HTTP: assertions on the JSON body (at most 5), control plane only.
	JSON []JSONAssertion `json:"json,omitempty"`
	// DNS (type dns): the record type, resolver and expected answer;
	// control plane only.
	DNS *DNSCheck `json:"dns,omitempty"`
	// HTTP steps (type http-steps): requests made in order with one
	// cookie jar, values captured from one usable as {{name}} in the
	// next; control plane only.
	Steps  []CheckStep `json:"steps,omitempty"`
	Paused bool        `json:"paused,omitempty"`
	// Where the check runs from: "control-plane", "edge" (every edge node)
	// or "edge:<node>"; empty: the control plane. DownWhen says how many of
	// the reporting locations must fail: any (empty), majority or all.
	Locations []string `json:"locations,omitempty"`
	DownWhen  string   `json:"down_when,omitempty"`
	// Heartbeat (type heartbeat): no request; something pings
	// /ping/<Token> at least every Interval seconds, Grace more allowed.
	Grace int    `json:"grace_seconds,omitempty"`
	Token string `json:"token,omitempty"` // secret; the API shows it as ping_path to deployers
	// HTTPS: IgnoreTLS accepts a certificate that does not verify (self
	// signed, expired, another name); CertExpiryDays raises cert_expiring
	// that many days before the certificate expires (nil: 14, 0: off).
	IgnoreTLS      bool      `json:"ignore_tls,omitempty"`
	CertExpiryDays *int      `json:"cert_expiry_days,omitempty"`
	By             string    `json:"created_by,omitempty"`
	Created        time.Time `json:"created,omitzero"`
}

// JSONAssertion is a test of a value in an HTTP check's JSON body: Path
// is dot-separated keys and array indices (data.status, items.0.ok), Op
// equals, not_equals or exists.
type JSONAssertion struct {
	Path  string `json:"path"`
	Op    string `json:"op"`
	Value any    `json:"value,omitempty"`
}

// CheckStep is one request of an http-steps check. URL, header values
// and Body may use {{name}} for a value an earlier step captured. A
// header marked Secret (Authorization, Cookie and the like always are)
// and a BodySecret body are write-only: the API never returns them and a
// PUT that leaves them empty keeps the stored ones.
type CheckStep struct {
	Name       string          `json:"name,omitempty"`
	Method     string          `json:"method"`
	URL        string          `json:"url"`
	Headers    []CheckHeader   `json:"headers,omitempty"`
	Body       string          `json:"body,omitempty"`
	BodySecret bool            `json:"body_secret,omitempty"`
	Expect     string          `json:"expect_status,omitempty"`
	Keyword    string          `json:"keyword,omitempty"`
	JSON       []JSONAssertion `json:"json,omitempty"`
	Captures   []CheckCapture  `json:"captures,omitempty"`
}

// CheckHeader is a request header of a step.
type CheckHeader struct {
	Name   string `json:"name"`
	Value  string `json:"value,omitempty"`
	Secret bool   `json:"secret,omitempty"`
}

// CheckCapture takes a value of a step's response: From "json" (Path in
// the body, like JSON assertions) or "header" (Path is the header's name).
type CheckCapture struct {
	Name string `json:"name"`
	From string `json:"from"`
	Path string `json:"path"`
}

// DNSCheck is what a dns check looks up and expects: Record A, AAAA,
// CNAME, MX, TXT or NS; Resolver host:port (empty: the system's); Values
// that must be in the answer (Match any or all; none: any answer).
type DNSCheck struct {
	Record   string   `json:"record"`
	Resolver string   `json:"resolver,omitempty"`
	Values   []string `json:"values,omitempty"`
	Match    string   `json:"match,omitempty"`
}

// CheckResult is one run of a check.
type CheckResult struct {
	Time  time.Time `json:"time"`
	OK    bool      `json:"ok"`
	MS    int       `json:"ms"`
	Code  int       `json:"code,omitempty"` // HTTP status
	Error string    `json:"error,omitempty"`
	// Heartbeat: what the result came from (ping, fail, missed).
	Ping string `json:"ping,omitempty"`
	// In views merging several locations: where it ran.
	Location string `json:"location,omitempty"`
}

// CheckBucket sums the results of an hour or a day (Start is its UTC start).
type CheckBucket struct {
	Start time.Time `json:"start"`
	Up    int       `json:"up"`
	Total int       `json:"total"`
	MS    int64     `json:"ms_sum"` // of all results, for the average
}

// CheckState is what the runs of a check left: the latest results, hourly
// and daily sums, and since when it is up or down.
type CheckState struct {
	Last     *CheckResult  `json:"last,omitempty"`
	Since    time.Time     `json:"since,omitzero"` // of the current up/down streak
	Failures int           `json:"failures"`       // consecutive failed runs
	Recent   []CheckResult `json:"recent"`         // newest last
	Hours    []CheckBucket `json:"hours"`
	Days     []CheckBucket `json:"days"`
	// Heartbeat: the last /start ping (a run in progress when after Last).
	Started time.Time `json:"started,omitzero"`
	// Edge results: the node that ran them.
	Node string `json:"node,omitempty"`
	// HTTPS: the server's certificate the latest run saw (control plane).
	Cert *CertInfo `json:"cert,omitempty"`
}

// CertInfo is the leaf certificate an https check's server presented.
type CertInfo struct {
	Subject     string    `json:"subject"`
	Issuer      string    `json:"issuer"`
	Names       []string  `json:"names,omitempty"` // DNS names and IP addresses
	NotBefore   time.Time `json:"not_before"`
	NotAfter    time.Time `json:"not_after"`
	Fingerprint string    `json:"fingerprint"`     // SHA-256 of the DER, hex
	Error       string    `json:"error,omitempty"` // why it does not verify
	Checked     time.Time `json:"checked"`
}

// Add records a result.
func (st *CheckState) Add(r CheckResult) {
	if st.Last == nil || st.Last.OK != r.OK {
		st.Since = r.Time
	}
	if r.OK {
		st.Failures = 0
	} else {
		st.Failures++
	}
	st.Last = &r
	st.Recent = append(st.Recent, r)
	if n := len(st.Recent) - CheckRecentMax; n > 0 {
		st.Recent = st.Recent[n:]
	}
	st.Hours = addBucket(st.Hours, r, r.Time.UTC().Truncate(time.Hour), CheckHoursMax)
	y, m, d := r.Time.UTC().Date()
	st.Days = addBucket(st.Days, r, time.Date(y, m, d, 0, 0, 0, 0, time.UTC), CheckDaysMax)
}

func addBucket(bs []CheckBucket, r CheckResult, start time.Time, keep int) []CheckBucket {
	if len(bs) == 0 || bs[len(bs)-1].Start.Before(start) {
		bs = append(bs, CheckBucket{Start: start})
	}
	b := &bs[len(bs)-1]
	b.Total++
	b.MS += int64(r.MS)
	if r.OK {
		b.Up++
	}
	if n := len(bs) - keep; n > 0 {
		bs = bs[n:]
	}
	return bs
}

func (s *Store) GetCheck(id string) (*Check, error) {
	v, _, err := s.c.Variables().Peek(checkPrefix+id, Stale)
	if err != nil {
		return nil, err
	}
	if v == nil {
		return nil, ErrNotFound
	}
	var c Check
	if err := json.Unmarshal([]byte(v.Items["check"]), &c); err != nil {
		return nil, fmt.Errorf("decode check %s: %w", id, err)
	}
	return &c, nil
}

func (s *Store) PutCheck(c *Check) error {
	b, _ := json.Marshal(c)
	_, _, err := s.c.Variables().Create(&api.Variable{Path: checkPrefix + c.ID, Items: api.VariableItems{"check": string(b)}}, nil)
	return err
}

// DeleteCheck removes the check and its results.
func (s *Store) DeleteCheck(id string) error {
	if err := s.DeleteEdgeCheckStates(id); err != nil {
		return err
	}
	if _, err := s.c.Variables().Delete(checkStatePrefix+id, nil); err != nil {
		return err
	}
	_, err := s.c.Variables().Delete(checkPrefix+id, nil)
	return err
}

func (s *Store) ListChecks() ([]*Check, error) {
	metas, _, err := s.c.Variables().PrefixList(checkPrefix, &api.QueryOptions{AllowStale: true})
	if err != nil {
		return nil, err
	}
	out := []*Check{}
	for _, m := range metas {
		if c, err := s.GetCheck(strings.TrimPrefix(m.Path, checkPrefix)); err == nil {
			out = append(out, c)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

// CheckState returns the check's results (empty when it never ran).
func (s *Store) CheckState(id string) (*CheckState, error) {
	v, _, err := s.c.Variables().Peek(checkStatePrefix+id, Stale)
	if err != nil {
		return nil, err
	}
	st := &CheckState{}
	if v == nil {
		return st, nil
	}
	return st, json.Unmarshal([]byte(v.Items["state"]), st)
}

// PutCheckState writes the results. Only the replica holding the uptime
// lease runs checks, so there is no check-and-set.
func (s *Store) PutCheckState(id string, st *CheckState) error {
	b, _ := json.Marshal(st)
	_, _, err := s.c.Variables().Create(&api.Variable{Path: checkStatePrefix + id, Items: api.VariableItems{"state": string(b)}}, nil)
	return err
}

// UpdateCheckState changes the check's results with check-and-set: pings
// of heartbeat checks arrive at any replica, next to the lease holder's
// runs.
func (s *Store) UpdateCheckState(id string, fn func(*CheckState) error) error {
	return s.updateStateAt(checkStatePrefix+id, id, fn)
}

func (s *Store) updateStateAt(path, id string, fn func(*CheckState) error) error {
	for range 10 {
		v, _, err := s.c.Variables().Peek(path, nil)
		if err != nil {
			return err
		}
		st := &CheckState{}
		var idx uint64
		if v != nil {
			idx = v.ModifyIndex
			if err := json.Unmarshal([]byte(v.Items["state"]), st); err != nil {
				return err
			}
		}
		if err := fn(st); err != nil {
			return err
		}
		b, _ := json.Marshal(st)
		err = s.checkedPut(&api.Variable{Path: path, ModifyIndex: idx, Items: api.VariableItems{"state": string(b)}})
		if err == nil {
			return nil
		}
		if !errors.As(err, new(api.ErrCASConflict)) {
			return err
		}
	}
	return fmt.Errorf("check %s: state changed too often, try again", id)
}

// EdgeNodeKey is a node's name as a variable path segment.
func EdgeNodeKey(node string) string {
	b := []byte(node)
	for i, c := range b {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_') {
			b[i] = '_'
		}
	}
	return string(b[:min(len(b), 40)])
}

// EdgeCheckStates returns the check's results from the edge nodes, by
// node name.
func (s *Store) EdgeCheckStates(id string) (map[string]*CheckState, error) {
	metas, _, err := s.c.Variables().PrefixList(edgeStatePrefix+id+"/", &api.QueryOptions{AllowStale: true})
	if err != nil {
		return nil, err
	}
	out := map[string]*CheckState{}
	for _, m := range metas {
		v, _, err := s.c.Variables().Peek(m.Path, Stale)
		if err != nil {
			return nil, err
		}
		if v == nil {
			continue
		}
		st := &CheckState{}
		if err := json.Unmarshal([]byte(v.Items["state"]), st); err != nil {
			return nil, fmt.Errorf("decode %s: %w", m.Path, err)
		}
		if st.Node == "" {
			st.Node = strings.TrimPrefix(m.Path, edgeStatePrefix+id+"/")
		}
		out[st.Node] = st
	}
	return out, nil
}

// UpdateEdgeCheckState changes the results of the check from one edge
// node (check-and-set: any replica takes the node's report).
func (s *Store) UpdateEdgeCheckState(id, node string, fn func(*CheckState) error) error {
	return s.updateStateAt(edgeStatePrefix+id+"/"+EdgeNodeKey(node), id, func(st *CheckState) error {
		st.Node = node
		return fn(st)
	})
}

// DeleteEdgeCheckStates removes the check's results from the edge nodes.
func (s *Store) DeleteEdgeCheckStates(id string) error {
	metas, _, err := s.c.Variables().PrefixList(edgeStatePrefix+id+"/", &api.QueryOptions{AllowStale: true})
	if err != nil {
		return err
	}
	for _, m := range metas {
		if _, err := s.c.Variables().Delete(m.Path, nil); err != nil {
			return err
		}
	}
	return nil
}

// ProbeToken reads the token the edge probes send ("" when there is none).
func (s *Store) ProbeToken() (string, error) {
	v, _, err := s.c.Variables().Peek(ProbeVarPath, &api.QueryOptions{Namespace: "default"})
	if err != nil || v == nil {
		return "", err
	}
	return v.Items["FLOTILA_PROBE_TOKEN"], nil
}

// EnsureProbeToken creates the probe's variable with token when it has
// none, and returns the token in force.
func (s *Store) EnsureProbeToken(token string) (string, error) {
	v, _, err := s.c.Variables().Peek(ProbeVarPath, &api.QueryOptions{Namespace: "default"})
	if err != nil {
		return "", err
	}
	if v != nil && v.Items["FLOTILA_PROBE_TOKEN"] != "" {
		return v.Items["FLOTILA_PROBE_TOKEN"], nil
	}
	w := &api.WriteOptions{Namespace: "default"}
	if v == nil {
		_, _, err = s.c.Variables().CheckedCreate(&api.Variable{Namespace: "default", Path: ProbeVarPath, Items: api.VariableItems{"FLOTILA_PROBE_TOKEN": token}}, w)
	} else {
		v.Items["FLOTILA_PROBE_TOKEN"] = token
		_, _, err = s.c.Variables().CheckedUpdate(v, w)
	}
	if err != nil {
		return s.ProbeToken() // another replica made it first
	}
	return token, nil
}

// TakeUptimeLease makes owner the replica that runs the checks until
// until, if the lease is free, expired or already its own.
func (s *Store) TakeUptimeLease(owner string, now, until time.Time) (bool, error) {
	return s.takeLease(uptimeLeasePath, owner, now, until)
}

// takeLease makes owner the holder of the lease at path until until, if it
// is free, expired or already owner's.
func (s *Store) takeLease(path, owner string, now, until time.Time) (bool, error) {
	held, err := s.tryLease(path, owner, now, until)
	if s.leaseHook != nil {
		s.leaseHook(path, held, until)
	}
	return held, err
}

func (s *Store) tryLease(path, owner string, now, until time.Time) (bool, error) {
	v, _, err := s.c.Variables().Peek(path, nil)
	if err != nil {
		return false, err
	}
	var idx uint64
	if v != nil {
		idx = v.ModifyIndex
		t, _ := time.Parse(time.RFC3339Nano, v.Items["until"])
		if v.Items["owner"] != owner && now.Before(t) {
			return false, nil
		}
	}
	err = s.checkedPut(&api.Variable{Path: path, ModifyIndex: idx,
		Items: api.VariableItems{"owner": owner, "until": until.Format(time.RFC3339Nano)}})
	return err == nil, nil
}

// StatusPage is a public page (/status/<name>, or its own domain through
// the edge) showing the state of chosen checks and the incidents written
// in the UI.
type StatusPage struct {
	Name        string      `json:"name"`
	Project     string      `json:"project"`
	Title       string      `json:"title"`
	Description string      `json:"description,omitempty"`
	Domain      string      `json:"domain,omitempty"`
	Components  []Component `json:"components"`
	Incidents   []Incident  `json:"incidents"` // newest first
	// Subscriptions: whether visitors can subscribe by email, and the
	// email channel whose SMTP settings send the messages.
	Subscriptions *PageSubscriptions `json:"subscriptions,omitempty"`
	// Maintenance windows, by start (managed through their own endpoints).
	Maintenance []Maintenance `json:"maintenance,omitempty"`
	// Branding: the page's logo, favicon, colors, links and footer.
	Branding *StatusBranding `json:"branding,omitempty"`
	// EmbedOrigins: the https origins that may show the page's widget
	// (/status/<page>/embed) in an iframe; empty: none.
	EmbedOrigins []string `json:"embed_origins,omitempty"`
	// Access: public (default, also ""), password or sign_in
	// (server/statusaccess.go).
	Access string `json:"access,omitempty"`
	// SignIn: with access sign_in, the project's teams and users let in;
	// empty lists: every viewer of the project.
	SignIn *StatusSignIn `json:"sign_in,omitempty"`
	// Password: in a PUT only, the new password of access password. Its
	// bcrypt hash lives in flotila/uptime/page-access/<page>; it is never
	// stored here nor returned.
	Password string `json:"password,omitempty"`
	Index    uint64 `json:"-"`
}

// StatusSignIn lists who passes a sign_in page (besides the project's
// admins), like a service's sign_in.
type StatusSignIn struct {
	Teams []string `json:"teams,omitempty"`
	Users []string `json:"users,omitempty"`
}

// StatusBranding is how a status page looks: no HTML or CSS of the
// owner's, only these validated values (server/statusbrand.go).
type StatusBranding struct {
	Logo    *BrandImage `json:"logo,omitempty"`
	Favicon *BrandImage `json:"favicon,omitempty"`
	Accent  string      `json:"accent,omitempty"` // #rrggbb
	Theme   string      `json:"theme,omitempty"`  // auto (default) | light | dark
	Links   []BrandLink `json:"links,omitempty"`  // in the page's header
	Footer  string      `json:"footer,omitempty"` // plain text
}

// BrandImage is an https URL or an uploaded image. An upload is sent as
// a data: URL in Data and kept in its own variable
// (flotila/uptime/page-assets/<page>/<kind>); the page's record keeps its
// type, size and hash, and a PUT with just the hash keeps it.
type BrandImage struct {
	URL  string `json:"url,omitempty"`
	Data string `json:"data,omitempty"` // in a PUT only, never stored or returned
	Type string `json:"type,omitempty"`
	Hash string `json:"hash,omitempty"`
	Size int    `json:"size,omitempty"`
}

type BrandLink struct {
	Label string `json:"label"`
	URL   string `json:"url"` // https: or mailto:
}

type PageSubscriptions struct {
	Email bool   `json:"email"`
	Via   string `json:"via,omitempty"` // an email notification channel
}

// Maintenance is a planned window: its components show "maintenance",
// their checks do not run (nor count) during it, subscribers are told
// when it is scheduled, starts and ends.
type Maintenance struct {
	ID         string    `json:"id"`
	Title      string    `json:"title"`
	Message    string    `json:"message,omitempty"`
	Components []string  `json:"components,omitempty"` // empty: all
	From       time.Time `json:"from"`
	Until      time.Time `json:"until"`
	By         string    `json:"by,omitempty"`
	Created    time.Time `json:"created"`
	// What subscribers were told (the status page loop): announced,
	// started, completed.
	Told string `json:"told,omitempty"`
}

// Component is a line of the page: a check under a public name.
type Component struct {
	Name  string `json:"name"`
	Check string `json:"check"` // check ID, same project
}

// Incident is a problem told on the page, with its updates.
type Incident struct {
	ID         string           `json:"id"`
	Title      string           `json:"title"`
	Impact     string           `json:"impact"` // minor | major | maintenance
	Components []string         `json:"components,omitempty"`
	Status     string           `json:"status"` // investigating | identified | monitoring | resolved
	Created    time.Time        `json:"created"`
	Resolved   time.Time        `json:"resolved,omitzero"`
	Updates    []IncidentUpdate `json:"updates"` // newest first
}

type IncidentUpdate struct {
	Time    time.Time `json:"time"`
	Status  string    `json:"status"`
	Message string    `json:"message"`
	By      string    `json:"by,omitempty"`
}

func (s *Store) GetStatusPage(name string) (*StatusPage, error) {
	v, _, err := s.c.Variables().Peek(statusPagePrefix+name, Stale)
	if err != nil {
		return nil, err
	}
	if v == nil {
		return nil, ErrNotFound
	}
	var p StatusPage
	if err := json.Unmarshal([]byte(v.Items["page"]), &p); err != nil {
		return nil, fmt.Errorf("decode status page %s: %w", name, err)
	}
	p.Index = v.ModifyIndex
	return &p, nil
}

// PutStatusPage writes with check-and-set on Index (0: create).
func (s *Store) PutStatusPage(p *StatusPage) error {
	p.Password = "" // never stored
	b, _ := json.Marshal(p)
	return s.checkedPut(&api.Variable{Path: statusPagePrefix + p.Name, ModifyIndex: p.Index, Items: api.VariableItems{"page": string(b)}})
}

func (s *Store) DeleteStatusPage(name string) error {
	_, err := s.c.Variables().Delete(statusPagePrefix+name, nil)
	return err
}

func (s *Store) ListStatusPages() ([]*StatusPage, error) {
	metas, _, err := s.c.Variables().PrefixList(statusPagePrefix, &api.QueryOptions{AllowStale: true})
	if err != nil {
		return nil, err
	}
	out := []*StatusPage{}
	for _, m := range metas {
		p, err := s.GetStatusPage(strings.TrimPrefix(m.Path, statusPagePrefix))
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}
