package server

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/auth"
	"github.com/pipozzz/flotila/internal/store"
)

// Suspicious activity: built-in detectors read the event log as it grows
// and raise suspicious_activity findings (admins' inbox, channels that
// subscribe to the event, the Security page). One replica runs them (a
// lease), one pass over the new events per tick with a cursor in
// flotila/anomalies/state; what the detectors remember between ticks is
// small: the matches still inside each window (by detector and
// credential or user), when each last raised a finding (one per window),
// and accounts created recently. The policy (flotila/anomaly-policy)
// turns each detector on or off and sets its threshold and window.
//
// The detectors read only what the log says: a credential is the event's
// user and how it signed in ("via token"); sign-in events name the
// address, RATE-LIMIT audits the credential, token_new_address events
// come from authenticate (watchToken). Findings are kept (the newest 200)
// with the numbers of the events behind them; admins acknowledge them.

const (
	anomalyLease     = 60 * time.Second
	anomalyPageSize  = 1000
	anomalyPagesMax  = 5
	anomalyListLimit = 50
	// tokenWatchMax: how long after its creation a token's networks are
	// watched (the detector's window decides what is suspicious within).
	tokenWatchMax    = 7 * 24 * time.Hour
	tokenNetworksMax = 10
)

var (
	// anomalyDeletePath: deletes that remove a whole resource.
	anomalyDeletePath = regexp.MustCompile(`^/api/(apps|addons|projects|users|teams)/[^/]+$|^/api/projects/[^/]+/(environments|trash)/[^/]+$`)
	// anomalySecretPost: writes that hand out a secret.
	anomalySecretPost = regexp.MustCompile(`^/api/addons/[^/]+/(dumps|dumps/[^/]+/link|temp-credentials)$|^/api/apps/[^/]+/template$`)
	anomalyUserPath   = regexp.MustCompile(`^/api/users/([^/]+)$`)
	anomalyTokenPath  = regexp.MustCompile(`^/api/users/([^/]+)/tokens(/[^/]+)?$`)
)

// anomalyRun is one pass of the detectors over new events.
type anomalyRun struct {
	pol *app.AnomalyPolicy
	st  *store.AnomalyState
	// rootRestricted: admin users exist, so the root token is for break
	// glass only.
	rootRestricted bool
	found          []store.AnomalyFinding
}

func newAnomalyRun(pol *app.AnomalyPolicy, st *store.AnomalyState, rootRestricted bool) *anomalyRun {
	if st.Windows == nil {
		st.Windows = map[string][]store.AnomalyHit{}
	}
	if st.Quiet == nil {
		st.Quiet = map[string]time.Time{}
	}
	if st.Fresh == nil {
		st.Fresh = map[string]time.Time{}
	}
	return &anomalyRun{pol: pol, st: st, rootRestricted: rootRestricted}
}

func ok2xx(e *store.Event) bool { return e.Status >= 200 && e.Status < 300 }

// anomalyCred is the credential of an audit event: its user and how it
// signed in (the audit detail starts "via <how>").
func anomalyCred(e *store.Event) string {
	if rest, ok := strings.CutPrefix(e.Detail, "via "); ok {
		via, _, _ := strings.Cut(rest, " ")
		via, _, _ = strings.Cut(via, ";")
		via = strings.TrimSuffix(via, ":")
		if via != "" {
			return e.User + " (" + via + ")"
		}
	}
	return e.User
}

// loginAddr is the address a LOGIN audit names (" from <ip>" at its end).
func loginAddr(detail string) string {
	i := strings.LastIndex(detail, " from ")
	if i < 0 {
		return ""
	}
	a, _, _ := strings.Cut(detail[i+6:], ";")
	return strings.TrimSpace(a)
}

// window returns the detector's setting when it is on.
func (r *anomalyRun) on(det string) (app.AnomalySetting, bool) { return r.pol.On(det) }

// quiet: the detector raised a finding about subject within its window.
func (r *anomalyRun) quiet(det, subject string, set app.AnomalySetting, at time.Time) bool {
	last, ok := r.st.Quiet[det+"|"+subject]
	return ok && at.Sub(last) < time.Duration(set.Window)*time.Minute
}

func (r *anomalyRun) raise(det, subject string, e *store.Event, seqs []uint64, values []string, detail string) {
	r.st.Quiet[det+"|"+subject] = e.Time
	if len(seqs) > store.AnomalyFindingEvents {
		seqs = seqs[len(seqs)-store.AnomalyFindingEvents:]
	}
	user, token, addrs := anomalyTargets(det, subject, e, values)
	r.found = append(r.found, store.AnomalyFinding{ID: det + "-" + strconv.FormatUint(e.Seq, 10), Detector: det, Subject: subject,
		Time: e.Time.UTC(), Detail: clipStr(detail, 400), Events: seqs, User: user, Token: token, Addresses: addrs})
}

// once raises a finding for one event (detectors without a threshold).
func (r *anomalyRun) once(det, subject string, e *store.Event, detail string) {
	set, on := r.on(det)
	if !on || r.quiet(det, subject, set, e.Time) {
		return
	}
	r.raise(det, subject, e, []uint64{e.Seq}, nil, detail)
}

// hit adds a match to subject's window of the detector; with a value the
// window counts distinct values. At the threshold it raises a finding
// (detail gets the count and the values or the window's events) and
// starts the window over.
func (r *anomalyRun) hit(det, subject string, e *store.Event, value string, detail func(n int, values []string) string) {
	set, on := r.on(det)
	if !on {
		return
	}
	key := det + "|" + subject
	from := e.Time.Add(-time.Duration(set.Window) * time.Minute).Unix()
	var hs []store.AnomalyHit
	for _, h := range r.st.Windows[key] {
		if h.Time > from && (value == "" || h.Value != value) {
			hs = append(hs, h)
		}
	}
	hs = append(hs, store.AnomalyHit{Seq: e.Seq, Time: e.Time.Unix(), Value: value})
	if len(hs) > set.Threshold { // only the newest count
		hs = hs[len(hs)-set.Threshold:]
	}
	if len(hs) < set.Threshold || r.quiet(det, subject, set, e.Time) {
		r.st.Windows[key] = hs
		return
	}
	delete(r.st.Windows, key)
	seqs := make([]uint64, len(hs))
	var values []string
	for i, h := range hs {
		seqs[i] = h.Seq
		if h.Value != "" {
			values = append(values, h.Value)
		}
	}
	r.raise(det, subject, e, seqs, values, detail(len(hs), values))
}

// feed runs the detectors over one event.
func (r *anomalyRun) feed(e *store.Event) {
	at := e.Time
	switch e.Type {
	case "token_new_address":
		// Duration: the token's age when it was used (watchToken).
		if set, on := r.on("token_new_address"); on && e.Duration <= int64(set.Window)*60 {
			r.once("token_new_address", e.User+"/"+e.Name, e, e.Detail)
		}
		return
	case "file_copy":
		if strings.HasPrefix(e.Detail, "download ") {
			r.secretRead(e, e.User)
		}
		return
	case "audit":
	default:
		return
	}
	switch {
	case e.Method == "LOGIN" && ok2xx(e):
		if addr := loginAddr(e.Detail); addr != "" {
			r.hit("signin_addresses", e.User, e, networkOf(addr), func(n int, vs []string) string {
				return fmt.Sprintf("%s signed in from %d networks within %s: %s", e.User, n, r.windowText("signin_addresses"), strings.Join(vs, ", "))
			})
		}
	case e.Method == "CREATE-USER" && ok2xx(e):
		r.st.Fresh[e.User] = at
	case e.Method == "RATE-LIMIT":
		cred, _, _ := strings.Cut(e.Detail, " ")
		if cred == "" {
			cred = e.User
		}
		r.hit("rate_limit_storm", cred, e, at.UTC().Truncate(time.Minute).Format("15:04"), func(n int, _ []string) string {
			return fmt.Sprintf("%s hit the API rate limits in %d different minutes within %s", cred, n, r.windowText("rate_limit_storm"))
		})
	case e.Method == "READ" && ok2xx(e):
		r.secretRead(e, anomalyCred(e))
	case e.Method == "POST" && ok2xx(e) && anomalySecretPost.MatchString(e.Path):
		r.secretRead(e, anomalyCred(e))
	case e.Method == "DELETE" && ok2xx(e) && anomalyDeletePath.MatchString(e.Path) && !strings.HasPrefix(e.User, "gitops:"):
		cred := anomalyCred(e)
		r.hit("mass_delete", cred, e, "", func(n int, _ []string) string {
			return fmt.Sprintf("%s deleted %d resources within %s, the last %s", cred, n, r.windowText("mass_delete"), e.Path)
		})
	}
	if !ok2xx(e) || e.Method == "GET" || e.Method == "LOGIN" {
		return
	}
	if e.User == "root" && strings.HasPrefix(e.Detail, "via root") && !strings.Contains(e.Detail, "break glass:") && r.rootRestricted {
		r.once("root_token", "root", e, fmt.Sprintf("the root token made a change without a break-glass reason while admin users exist: %s %s", e.Method, e.Path))
	}
	r.roleChange(e)
}

func (r *anomalyRun) secretRead(e *store.Event, cred string) {
	r.hit("secret_reads", cred, e, "", func(n int, _ []string) string {
		what := e.Path
		if e.Type == "file_copy" {
			what = "a file copy from " + e.Name
		}
		return fmt.Sprintf("%s read %d secrets within %s, the last %s", cred, n, r.windowText("secret_reads"), what)
	})
}

// roleChange: role escalation by the user themselves or by a fresh
// account (created within the window).
func (r *anomalyRun) roleChange(e *store.Event) {
	target, change := "", false
	switch {
	case e.Method == "PUT" && anomalyUserPath.MatchString(e.Path):
		target = anomalyUserPath.FindStringSubmatch(e.Path)[1]
		created := strings.Contains(e.Detail, "created as ")
		if created && target != "" {
			r.st.Fresh[target] = e.Time
		}
		change = created || strings.Contains(e.Detail, "role ") || strings.Contains(e.Detail, "bindings changed")
	case (e.Method == "PUT" || e.Method == "DELETE") && strings.HasPrefix(e.Path, "/api/teams/"):
		change = e.Method == "DELETE" || strings.Contains(e.Detail, "members changed") || strings.Contains(e.Detail, "bindings changed")
		if strings.Contains(e.Detail, "includes the caller") {
			target = e.User
		}
	case e.Method == "POST" && e.Path == "/api/invites":
		change = true
	case (e.Method == "POST" || e.Method == "PATCH") && anomalyTokenPath.MatchString(e.Path):
		target = anomalyTokenPath.FindStringSubmatch(e.Path)[1]
		change = target != e.User // another user's token
	}
	if !change || e.User == "" || e.User == "root" {
		return
	}
	set, on := r.on("role_escalation")
	if !on {
		return
	}
	if target == e.User {
		r.once("role_escalation", e.User, e, fmt.Sprintf("%s changed their own access: %s %s (%s)", e.User, e.Method, e.Path, e.Detail))
		return
	}
	if born, ok := r.st.Fresh[e.User]; ok && e.Time.Sub(born) <= time.Duration(set.Window)*time.Minute && e.Time.After(born) {
		r.once("role_escalation", e.User, e, fmt.Sprintf("%s, created %s ago, changed who may do what: %s %s (%s)",
			e.User, e.Time.Sub(born).Round(time.Minute), e.Method, e.Path, e.Detail))
	}
}

func (r *anomalyRun) windowText(det string) string {
	set, _ := r.pol.Detectors[det]
	return (time.Duration(set.Window) * time.Minute).String()
}

// prune forgets what is out of every window by now.
func (r *anomalyRun) prune(now time.Time) {
	win := func(key string) time.Duration {
		det, _, _ := strings.Cut(key, "|")
		set := r.pol.Detectors[det]
		return time.Duration(max(set.Window, 1)) * time.Minute
	}
	for k, hs := range r.st.Windows {
		if len(hs) == 0 || now.Sub(time.Unix(hs[len(hs)-1].Time, 0)) > win(k) {
			delete(r.st.Windows, k)
		}
	}
	for k, t := range r.st.Quiet {
		if now.Sub(t) > win(k) {
			delete(r.st.Quiet, k)
		}
	}
	fresh := time.Duration(r.pol.Detectors["role_escalation"].Window) * time.Minute
	for u, t := range r.st.Fresh {
		if now.Sub(t) > max(fresh, time.Hour) {
			delete(r.st.Fresh, u)
		}
	}
}

// ---------- the loop ----------

// Anomalies runs the detectors over new events; one replica at a time.
func (s *Server) Anomalies(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.loopRun("anomalies", func() { s.anomaliesOnce() })
		}
	}
}

func (s *Server) anomaliesOnce() {
	if s.writable() != nil {
		return
	}
	now := time.Now().UTC()
	if held, err := s.store.TakeAnomalyLease(replicaID, now, now.Add(anomalyLease)); err != nil || !held {
		return
	}
	pol, _, err := s.store.AnomalyPolicy()
	if err != nil {
		slog.Warn("anomalies: policy", "err", err)
		return
	}
	st, idx, err := s.store.AnomalyState()
	if err != nil {
		slog.Warn("anomalies: state", "err", err)
		return
	}
	if idx == 0 { // first run: what already happened is not looked at
		if st.Cursor, err = s.store.LatestEventSeq(); err != nil {
			return
		}
		st.Run = now
		if err := s.store.PutAnomalyState(st, 0); err != nil {
			slog.Warn("anomalies: save state", "err", err)
		}
		return
	}
	_, admins := s.rootPolicy()
	run := newAnomalyRun(pol, st, admins > 0)
	for range anomalyPagesMax {
		evs, next, err := s.store.EventsAfter(st.Cursor, anomalyPageSize, func(*store.Event) bool { return true })
		if err != nil {
			slog.Warn("anomalies: events", "err", err)
			break
		}
		for i := range evs {
			run.feed(&evs[i])
		}
		if next <= st.Cursor {
			break
		}
		st.Cursor = next
	}
	run.prune(now)
	st.Run = now
	if err := s.store.PutAnomalyState(st, idx); err != nil {
		// Another replica moved it: its findings count, not these.
		slog.Warn("anomalies: save state", "err", err)
		return
	}
	if len(run.found) == 0 {
		return
	}
	for _, f := range run.found {
		slog.Warn("suspicious activity", "detector", f.Detector, "subject", f.Subject, "detail", f.Detail)
	}
	var added []store.AnomalyFinding
	if err := s.store.UpdateAnomalyFindings(func(cur []store.AnomalyFinding) ([]store.AnomalyFinding, bool) {
		added = added[:0]
		for _, f := range run.found {
			if !slices.ContainsFunc(cur, func(c store.AnomalyFinding) bool { return c.ID == f.ID }) {
				cur = append(cur, f)
				added = append(added, f)
			}
		}
		return cur, true
	}); err != nil {
		slog.Warn("anomalies: save findings", "err", err)
		return
	}
	// Automatic responses (anomalyresponse.go), by this lease's holder.
	for _, f := range added {
		if set, on := pol.On(f.Detector); on {
			s.autoRespond(f, set)
		}
	}
}

// anomalyEvents are the suspicious_activity findings raised since from
// (notifications; the notify loop records them in the event log).
func (s *Server) anomalyEvents(from time.Time) []event {
	fs, _, err := s.store.AnomalyFindings()
	if err != nil {
		return nil
	}
	var out []event
	for _, f := range fs {
		if f.Time.Before(from) {
			continue
		}
		d, _ := app.AnomalyDetectorOf(f.Detector)
		out = append(out, event{Key: "anomaly/" + f.ID, Event: "suspicious_activity", Name: f.Subject,
			Detail: cmp.Or(d.Title, f.Detector) + ": " + f.Detail, Time: f.Time})
	}
	return out
}

// ---------- token networks ----------

// watchToken notes a token's use from a network other than the one it
// was made from in its first days: the network goes on the token's
// record (at most tokenNetworksMax) and a token_new_address event into
// the log, once per network (the check-and-set write makes it one
// replica's).
func (s *Server) watchToken(r *http.Request, user string, rec *auth.Token, now time.Time) {
	if rec.CreatedIP == "" || now.Sub(rec.Created) > tokenWatchMax || len(rec.Networks) >= tokenNetworksMax {
		return
	}
	ip := s.clientIP(r)
	nw := networkOf(ip)
	if nw == networkOf(rec.CreatedIP) || slices.Contains(rec.Networks, nw) {
		return
	}
	k := "net:" + user + "/" + rec.ID + "/" + nw
	if _, seen := s.tokenUse.LoadOrStore(k, now); seen {
		return
	}
	go func() {
		if s.writable() != nil {
			return
		}
		added := false
		_, err := s.store.UpdateToken(user, rec.ID, func(t *auth.Token) {
			if !slices.Contains(t.Networks, nw) && len(t.Networks) < tokenNetworksMax {
				t.Networks, added = append(t.Networks, nw), true
			}
		})
		if err != nil || !added {
			return
		}
		age := now.Sub(rec.Created)
		s.emit(store.Event{Time: now.UTC(), Type: "token_new_address", Name: rec.ID, User: user, Duration: int64(age.Seconds()),
			Detail: fmt.Sprintf("API token %q of %s, created %s ago from %s, was used from %s (another network)",
				rec.Name, user, age.Round(time.Minute), networkOf(rec.CreatedIP), ip)})
	}()
}

// ---------- API (admin) ----------

type anomalyView struct {
	store.AnomalyFinding
	Title  string        `json:"title"`
	Behind []store.Event `json:"behind"` // the events, those still in the log
	// Available: the responses that apply (anomalyresponse.go).
	Available []string `json:"available"`
}

// listAnomalies: GET /api/security/anomalies?open=true&limit=.
func (s *Server) listAnomalies(w http.ResponseWriter, r *http.Request) {
	fs, _, err := s.store.AnomalyFindings()
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	limit := anomalyListLimit
	if q := r.URL.Query().Get("limit"); q != "" {
		n, err := strconv.Atoi(q)
		if err != nil || n < 1 || n > store.AnomalyFindingsMax {
			httpErr(w, 400, fmt.Errorf("limit: 1-%d", store.AnomalyFindingsMax))
			return
		}
		limit = n
	}
	onlyOpen := r.URL.Query().Get("open") == "true"
	open := 0
	var pick []store.AnomalyFinding
	var seqs []uint64
	for _, f := range fs {
		if f.Acked.IsZero() {
			open++
		} else if onlyOpen {
			continue
		}
		if len(pick) < limit {
			pick = append(pick, f)
			seqs = append(seqs, f.Events...)
		}
	}
	evs, err := s.store.EventsBySeq(seqs)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	out := []anomalyView{}
	for _, f := range pick {
		d, _ := app.AnomalyDetectorOf(f.Detector)
		targetsOf(&f)
		v := anomalyView{AnomalyFinding: f, Title: cmp.Or(d.Title, f.Detector), Behind: []store.Event{}, Available: availableActions(f)}
		if v.Actions == nil {
			v.Actions = []store.AnomalyAction{}
		}
		if v.Events == nil {
			v.Events = []uint64{}
		}
		for _, q := range f.Events {
			if e, ok := evs[q]; ok {
				v.Behind = append(v.Behind, e)
			}
		}
		out = append(out, v)
	}
	st, _, err := s.store.AnomalyState()
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	pol, _, err := s.store.AnomalyPolicy()
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	enabled := 0
	for _, set := range pol.Detectors {
		if set.Enabled {
			enabled++
		}
	}
	writeJSON(w, map[string]any{"findings": out, "open": open, "total": len(fs), "run": nilTime(st.Run), "cursor": st.Cursor,
		"enabled": enabled, "detectors": len(app.AnomalyDetectors)})
}

// ackAnomaly: POST /api/security/anomalies/{id}/ack ({"undo": true} opens
// it again).
func (s *Server) ackAnomaly(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var body struct {
		Undo bool `json:"undo"`
	}
	if r.ContentLength != 0 {
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&body); err != nil {
			httpErr(w, 400, err)
			return
		}
	}
	var got *store.AnomalyFinding
	now, by := time.Now().UTC(), who(r).Name
	err := s.store.UpdateAnomalyFindings(func(cur []store.AnomalyFinding) ([]store.AnomalyFinding, bool) {
		i := slices.IndexFunc(cur, func(f store.AnomalyFinding) bool { return f.ID == id })
		if i < 0 {
			got = nil
			return nil, false
		}
		if body.Undo {
			cur[i].Acked, cur[i].AckedBy = time.Time{}, ""
		} else {
			cur[i].Acked, cur[i].AckedBy = now, by
		}
		f := cur[i]
		got = &f
		return cur, true
	})
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	if got == nil {
		httpErr(w, 404, fmt.Errorf("finding %q not found", id))
		return
	}
	writeJSON(w, got)
}

// getAnomalyPolicy: GET /api/security/anomalies/policy.
func (s *Server) getAnomalyPolicy(w http.ResponseWriter, r *http.Request) {
	pol, _, err := s.store.AnomalyPolicy()
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	writeJSON(w, map[string]any{"policy": pol, "detectors": app.AnomalyDetectors})
}

// putAnomalyPolicy: PUT /api/security/anomalies/policy: detectors named
// are changed (fields given), the others kept.
func (s *Server) putAnomalyPolicy(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Detectors map[string]struct {
			Enabled      *bool     `json:"enabled"`
			Threshold    *int      `json:"threshold"`
			Window       *int      `json:"window_min"`
			Respond      *[]string `json:"respond"`
			BlockMinutes *int      `json:"block_min"`
		} `json:"detectors"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		httpErr(w, 400, err)
		return
	}
	pol, _, err := s.store.AnomalyPolicy()
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	for name, d := range in.Detectors {
		if _, ok := app.AnomalyDetectorOf(name); !ok {
			httpErr(w, 422, fmt.Errorf("detectors: unknown detector %q", name))
			return
		}
		set := pol.Detectors[name]
		if d.Enabled != nil {
			set.Enabled = *d.Enabled
		}
		if d.Threshold != nil {
			set.Threshold = *d.Threshold
		}
		if d.Window != nil {
			set.Window = *d.Window
		}
		if d.Respond != nil {
			set.Respond = slices.Clone(*d.Respond)
		}
		if d.BlockMinutes != nil {
			set.BlockMinutes = *d.BlockMinutes
		}
		pol.Detectors[name] = set
	}
	if err := pol.Validate(); err != nil {
		httpErr(w, 422, err)
		return
	}
	if err := s.store.PutAnomalyPolicy(pol); err != nil {
		httpErr(w, 500, err)
		return
	}
	var auto []string
	for _, d := range app.AnomalyDetectors {
		if set := pol.Detectors[d.Name]; set.Enabled && len(set.Respond) > 0 {
			auto = append(auto, d.Name+": "+strings.Join(set.Respond, "+"))
		}
	}
	if len(auto) > 0 {
		addAuditNote(r, "automatic responses "+strings.Join(auto, ", "))
	}
	writeJSON(w, map[string]any{"policy": pol, "detectors": app.AnomalyDetectors})
}
