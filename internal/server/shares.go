package server

// Share links (docs/guide/ui.md#share-links): a frozen, masked snapshot of
// a log search, a trace, a deploy diff or an error group behind a link
// /s/<token>, for a chat or a ticket instead of a screenshot.
//
//	POST   /api/shares                   (deployer of the project) make one
//	GET    /api/shares                   the caller's own shares
//	GET    /api/projects/{project}/shares (project admin) every share of it
//	DELETE /api/shares/{id}              revoke (its maker, or a project admin)
//	GET    /s/<token>[?format=json]      the read-only page (no sign-in for a
//	                                     public share)
//
// The snapshot is made on the server by the live views' own handlers, run
// in-process as the caller (so their scoping and secret masking apply),
// never from content the client sends. A trace keeps only the spans of the
// share's project, and every text of an app's output is masked again with
// the app's secret values. Shares are for signed-in members of the project
// (viewer or more) unless the hardening setting public_shares allows
// public ones; switched off later, public shares need a sign-in again.
// Expired shares are purged by a loop under a lease.

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/auth"
	"github.com/pipozzz/flotila/internal/store"
)

const (
	shareTokenPrefix = "fsh_"
	shareMinTTL      = time.Hour
	shareMaxTTL      = 7 * 24 * time.Hour
	shareDefaultTTL  = 24 * time.Hour
	shareLogsMax     = 1000
	shareLogsDefault = 500
	shareTitleMax    = 120
	publicSharesItem = "public_shares"
)

var shareTokenRe = regexp.MustCompile(`^fsh_[0-9a-f]{40}$`)

// shareLogParams: the log search filters a logs share keeps (logFilter,
// logWindow); project is the share's, scope is always the apps'.
var shareLogParams = []string{"environment", "app", "service", "level", "q", "trace", "range", "before", "after", "limit"}

// ---------- hardening: public shares ----------

type publicSharesCache struct {
	mu sync.Mutex
	at time.Time
	on bool
}

// publicShares: whether the hardening setting allows public shares (off by
// default; cached hardeningTTL per replica, unread = off).
func (s *Server) publicShares() bool {
	if s.store == nil {
		return false
	}
	c := &s.pubShares
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.at.IsZero() && time.Since(c.at) < hardeningTTL {
		return c.on
	}
	v, err := s.store.GetVar("default", hardeningPath)
	if err != nil {
		slog.Warn("hardening: settings not read", "err", err)
		return false
	}
	c.at, c.on = time.Now(), v[publicSharesItem] == "true"
	return c.on
}

func (s *Server) forgetPublicShares() {
	s.pubShares.mu.Lock()
	s.pubShares.at = time.Time{}
	s.pubShares.mu.Unlock()
}

// ---------- snapshots ----------

// shareSnapshot is what a share shows, frozen when it was made.
type shareSnapshot struct {
	Kind        string            `json:"kind"`
	Title       string            `json:"title"`
	Project     string            `json:"project"`
	Environment string            `json:"environment,omitempty"`
	App         string            `json:"app,omitempty"` // the app's name
	Taken       time.Time         `json:"taken"`
	Filters     map[string]string `json:"filters,omitempty"`
	// Truncated: cut to fit the size limit (the oldest lines, the last
	// spans) or the search had more lines than the limit.
	Truncated bool            `json:"truncated,omitempty"`
	Logs      []logEntry      `json:"logs,omitempty"`
	Trace     *shareTrace     `json:"trace,omitempty"`
	Deploy    *shareDeploy    `json:"deploy,omitempty"`
	Error     *errorGroupView `json:"error,omitempty"`
}

type shareTrace struct {
	TraceID    string  `json:"trace_id"`
	Start      string  `json:"start"`
	DurationMS float64 `json:"duration_ms"`
	Spans      []span  `json:"spans"`
	// Hidden: spans of other projects (or none) left out.
	Hidden int `json:"hidden,omitempty"`
}

type shareDeploy struct {
	From    *store.Deploy `json:"from"`
	To      *store.Deploy `json:"to"`
	Changes []specChange  `json:"changes"`
	Commits commitRange   `json:"commits"`
}

// shareRequest is the body of POST /api/shares.
type shareRequest struct {
	Kind    string `json:"kind"`
	Project string `json:"project"`
	Title   string `json:"title"`
	// ExpiresIn: 1h to 7d (a Go duration or <n>d; default 24h).
	ExpiresIn string `json:"expires_in"`
	// MembersOnly: signed-in members of the project only (default true).
	MembersOnly *bool `json:"members_only"`
	// logs: the log search's filters (shareLogParams).
	Query map[string]string `json:"query"`
	// trace: its ID and the summary's start (optional).
	TraceID string `json:"trace_id"`
	Start   string `json:"start"`
	// deploy, error: the app's ID; a deploy diff's from/to (0: the latest
	// and the one before), an error group's ID.
	App   string `json:"app"`
	From  int    `json:"from"`
	To    int    `json:"to"`
	Group string `json:"group"`
}

// parseShareTTL reads 1h..7d: a Go duration or a number of days ("3d").
func parseShareTTL(v string) (time.Duration, error) {
	if v == "" {
		return shareDefaultTTL, nil
	}
	var d time.Duration
	if n, ok := strings.CutSuffix(v, "d"); ok {
		days, err := strconv.Atoi(n)
		if err != nil {
			return 0, errors.New("expires_in: a duration like 1h, 24h or 7d")
		}
		d = time.Duration(days) * 24 * time.Hour
	} else {
		var err error
		if d, err = time.ParseDuration(v); err != nil {
			return 0, errors.New("expires_in: a duration like 1h, 24h or 7d")
		}
	}
	if d < shareMinTTL || d > shareMaxTTL {
		return 0, errors.New("expires_in: 1h to 7d")
	}
	return d, nil
}

func validShareTitle(t string) error {
	if !utf8.ValidString(t) || utf8.RuneCountInString(t) > shareTitleMax {
		return fmt.Errorf("title: at most %d characters", shareTitleMax)
	}
	if strings.ContainsFunc(t, func(r rune) bool { return unicode.IsControl(r) || unicode.Is(unicode.Cf, r) }) {
		return errors.New("title: no control or invisible formatting characters")
	}
	return nil
}

// shareCall runs a live view's handler in-process as the caller and
// decodes its answer into out (the handler's status and message on a
// refusal).
func shareCall(r *http.Request, h http.HandlerFunc, target string, path map[string]string, out any) (int, error) {
	req := httptest.NewRequestWithContext(withInternal(r.Context()), http.MethodGet, target, nil)
	for k, v := range path {
		req.SetPathValue(k, v)
	}
	rec := httptest.NewRecorder()
	h(rec, req)
	if rec.Code >= 300 {
		var e struct {
			Error string `json:"error"`
		}
		msg := strings.TrimSpace(rec.Body.String())
		if json.Unmarshal(rec.Body.Bytes(), &e) == nil && e.Error != "" {
			msg = e.Error
		}
		return rec.Code, errors.New(msg)
	}
	return 200, json.Unmarshal(rec.Body.Bytes(), out)
}

// shareErr is a refusal with its status.
type shareErr struct {
	code int
	err  error
}

func (e *shareErr) Error() string { return e.err.Error() }

func shareFail(code int, err error) error { return &shareErr{code, err} }

// takeSnapshot makes the snapshot of a request as the caller: the project
// it belongs to is checked (deployer there) before anything is read.
func (s *Server) takeSnapshot(r *http.Request, b *shareRequest, now time.Time) (*shareSnapshot, string, error) {
	id := who(r)
	snap := &shareSnapshot{Kind: b.Kind, Taken: now}
	var appID string
	switch b.Kind {
	case store.ShareLogs, store.ShareTrace:
		if b.Project == "" || !logFieldRe.MatchString(b.Project) {
			return nil, "", shareFail(422, errors.New("project: the project the logs or trace belong to"))
		}
		snap.Project = b.Project
	case store.ShareDeploy, store.ShareError:
		a, err := s.store.Get(b.App)
		if errors.Is(err, store.ErrNotFound) || (err == nil && a.Project == "") {
			return nil, "", shareFail(404, fmt.Errorf("app: no app %q", b.App))
		} else if err != nil {
			return nil, "", shareFail(500, err)
		}
		if b.Project != "" && b.Project != a.Project {
			return nil, "", shareFail(422, fmt.Errorf("project: app %s is in project %s", b.App, a.Project))
		}
		appID = a.ID
		snap.Project, snap.Environment, snap.App = a.Project, a.Environment, a.Name
	default:
		return nil, "", shareFail(422, errors.New("kind: logs, trace, deploy or error"))
	}
	if _, err := s.store.GetProject(snap.Project); errors.Is(err, store.ErrNotFound) {
		return nil, "", shareFail(404, fmt.Errorf("project: no project %q", snap.Project))
	} else if err != nil {
		return nil, "", shareFail(500, err)
	}
	// The route lets any deployer in; the project needs one too.
	if !id.sees(snap.Project) || !id.roleIn(snap.Project).Allows(auth.Deployer) {
		return nil, "", shareFail(403, fmt.Errorf("sharing needs the deployer role in project %s", snap.Project))
	}
	// A lockdown or an archive covers the project: no new links out of it
	// (cluster admins excepted, like every other write).
	if !id.clusterAdmin() {
		if lockdownCovers(s.lockdown(), snap.Project, true) {
			return nil, "", shareFail(http.StatusLocked, errors.New("lockdown: share links are refused until an admin lifts it"))
		}
		if s.projectArchive(snap.Project) != nil {
			return nil, "", shareFail(http.StatusLocked, fmt.Errorf("project %s is archived", snap.Project))
		}
	}
	switch b.Kind {
	case store.ShareLogs:
		q := url.Values{}
		for k, v := range b.Query {
			if !slices.Contains(shareLogParams, k) {
				return nil, "", shareFail(422, fmt.Errorf("query: %q is not a log search filter (%s)", k, strings.Join(shareLogParams, ", ")))
			}
			if v != "" {
				q.Set(k, v)
			}
		}
		if q.Get("limit") == "" {
			q.Set("limit", strconv.Itoa(shareLogsDefault))
		}
		if n, err := strconv.Atoi(q.Get("limit")); err != nil || n < 1 || n > shareLogsMax {
			return nil, "", shareFail(422, fmt.Errorf("query.limit: 1 to %d lines", shareLogsMax))
		}
		snap.Filters = map[string]string{}
		for k := range q {
			snap.Filters[k] = q.Get(k)
		}
		q.Set("project", snap.Project) // the share's project only, the apps' lines only
		var res struct {
			Entries []logEntry `json:"entries"`
			More    bool       `json:"more"`
		}
		if code, err := shareCall(r, s.searchLogs, "/api/logs?"+q.Encode(), nil, &res); err != nil {
			return nil, "", shareFail(code, err)
		}
		// searchLogs masked them already (logMasker); entries of another
		// project cannot be there (the filter names this one).
		out := res.Entries[:0]
		for _, e := range res.Entries {
			if e.Project == snap.Project {
				e.Alloc, e.Node = "", "" // where it ran is not the reader's business
				out = append(out, e)
			}
		}
		snap.Logs, snap.Truncated = out, res.More
		snap.Environment, snap.App = q.Get("environment"), q.Get("app")
		if snap.Environment != "" && snap.App != "" {
			appID = app.MakeID(snap.Project, snap.Environment, snap.App)
		}
	case store.ShareTrace:
		tid := strings.ToLower(b.TraceID)
		if !traceIDRe.MatchString(tid) {
			return nil, "", shareFail(422, errors.New("trace_id: 32 hex digits"))
		}
		target := "/api/traces/" + tid
		if b.Start != "" {
			target += "?" + url.Values{"start": {b.Start}}.Encode()
		}
		var res struct {
			TraceID    string  `json:"trace_id"`
			Start      string  `json:"start"`
			DurationMS float64 `json:"duration_ms"`
			Spans      []span  `json:"spans"`
		}
		if code, err := shareCall(r, s.getTrace, target, map[string]string{"id": tid}, &res); err != nil {
			return nil, "", shareFail(code, err)
		}
		tr := &shareTrace{TraceID: res.TraceID, Start: res.Start, DurationMS: res.DurationMS}
		for _, sp := range res.Spans {
			if sp.Project != snap.Project {
				tr.Hidden++
				continue
			}
			s.maskSpan(&sp)
			tr.Spans = append(tr.Spans, sp)
		}
		if len(tr.Spans) == 0 {
			return nil, "", shareFail(404, fmt.Errorf("no spans of project %s in trace %s", snap.Project, tid))
		}
		snap.Trace = tr
	case store.ShareDeploy:
		q := url.Values{}
		if b.From > 0 {
			q.Set("from", strconv.Itoa(b.From))
		}
		if b.To > 0 {
			q.Set("to", strconv.Itoa(b.To))
		}
		var res shareDeploy
		if code, err := shareCall(r, s.deployDiff, "/api/apps/"+appID+"/deploys/diff?"+q.Encode(), map[string]string{"name": appID}, &res); err != nil {
			return nil, "", shareFail(code, err)
		}
		scrubDeployChanges(res.Changes)
		snap.Deploy = &res
	case store.ShareError:
		if !errGroupIDRe.MatchString(b.Group) {
			return nil, "", shareFail(422, errors.New("group: an error group's ID"))
		}
		var res errorGroupView
		if code, err := shareCall(r, s.getAppError, "/api/apps/"+appID+"/errors/"+b.Group,
			map[string]string{"name": appID, "group": b.Group}, &res); err != nil {
			return nil, "", shareFail(code, err)
		}
		if res.ErrorGroup == nil {
			return nil, "", shareFail(404, store.ErrNoErrorGroup)
		}
		// Masked when recorded; again with today's secret values.
		res.Title = s.maskString(appID, "share", res.Title)
		res.Sample = s.maskString(appID, "share", res.Sample)
		res.SampleAlloc, res.LogsURL, res.TraceURL = "", "", ""
		snap.Error = &res
	}
	snap.Title = cmp.Or(strings.TrimSpace(b.Title), defaultShareTitle(snap))
	return snap, appID, nil
}

// scrubDeployChanges blanks the values of settings that may hold a
// secret: env values (already blank), header values, config file
// contents, basic auth's password hashes (a list of unnamed items
// flattened as one JSON value) and anything named like a secret.
func scrubDeployChanges(cs []specChange) {
	for i := range cs {
		c := &cs[i]
		if secretPath(c.Path) || shareSecretPathRe.MatchString(c.Path) ||
			shareSecretValueRe.MatchString(c.From) || shareSecretValueRe.MatchString(c.To) {
			c.From, c.To = "", ""
		}
	}
}

var (
	shareSecretPathRe  = regexp.MustCompile(`(?i)(basic_auth|headers|files|sign_in|client_auth|build_args|password|secret|token|key)`)
	shareSecretValueRe = regexp.MustCompile(`(?i)("(hash|password|secret|token|value|content)"\s*:|\$2[aby]\$)`)
)

// maskSpan masks a span's texts with its app's secret values.
func (s *Server) maskSpan(sp *span) {
	env := sp.Resource["flotila.environment"]
	if sp.Project == "" || env == "" || sp.App == "" {
		return
	}
	id := app.MakeID(sp.Project, env, sp.App)
	sp.Name = s.maskString(id, "share", sp.Name)
	sp.Status = s.maskString(id, "share", sp.Status)
	for k, v := range sp.Attributes {
		sp.Attributes[k] = s.maskString(id, "share", v)
	}
	for k, v := range sp.Resource {
		sp.Resource[k] = s.maskString(id, "share", v)
	}
}

func defaultShareTitle(snap *shareSnapshot) string {
	where := snap.Project
	if snap.Environment != "" {
		where += "/" + snap.Environment
	}
	if snap.App != "" {
		where += "/" + snap.App
	}
	switch snap.Kind {
	case store.ShareLogs:
		return fmt.Sprintf("Logs of %s (%s)", where, cmp.Or(snap.Filters["range"], "1h"))
	case store.ShareTrace:
		name := ""
		for _, sp := range snap.Trace.Spans {
			if sp.ParentID == "" {
				name = sp.Name
				break
			}
		}
		return truncate(strings.TrimSpace("Trace "+snap.Trace.TraceID[:8]+" "+name), shareTitleMax)
	case store.ShareDeploy:
		return fmt.Sprintf("Deploy #%d of %s", snap.Deploy.To.Seq, where)
	case store.ShareError:
		return truncate("Error in "+where+": "+snap.Error.Title, shareTitleMax)
	}
	return where
}

// encodeSnapshot fits a snapshot into the size limit: the oldest log lines
// or the last spans go first (Truncated), attributes of spans next.
func encodeSnapshot(snap *shareSnapshot) ([]byte, error) {
	for range 16 {
		data, err := json.Marshal(snap)
		if err != nil {
			return nil, err
		}
		if _, err := store.EncodeShareData(data); err == nil {
			return data, nil
		} else if !errors.Is(err, store.ErrShareTooLarge) {
			return nil, err
		}
		switch {
		case len(snap.Logs) > 1:
			snap.Logs = snap.Logs[:len(snap.Logs)/2] // newest first: keep the newest
		case snap.Trace != nil && len(snap.Trace.Spans) > 1:
			snap.Trace.Spans = snap.Trace.Spans[:len(snap.Trace.Spans)/2]
		case snap.Trace != nil && slices.ContainsFunc(snap.Trace.Spans, func(sp span) bool { return sp.Attributes != nil }):
			for i := range snap.Trace.Spans {
				snap.Trace.Spans[i].Attributes = nil
			}
		default:
			return nil, store.ErrShareTooLarge
		}
		snap.Truncated = true
	}
	return nil, store.ErrShareTooLarge
}

// ---------- API ----------

// shareView is a share in the API (never its token or snapshot).
type shareView struct {
	*store.Share
	Expired bool `json:"expired"`
	// Public: anyone with the link may open it now (members_only false and
	// the hardening setting allows public shares).
	Public bool `json:"public"`
}

func (s *Server) viewOfShare(sh *store.Share, now time.Time) shareView {
	return shareView{Share: sh, Expired: sh.Expired(now), Public: !sh.MembersOnly && s.publicShares()}
}

// sharePath is the link's path; the URL adds the public address when
// flotila knows it (FLOTILA_PUBLIC_URL or the on-call settings).
func (s *Server) shareURL(token string) (string, string) {
	p := "/s/" + token
	if b := s.ackBase(); b != "" {
		return p, b + p
	}
	return p, ""
}

// createShare: POST /api/shares {kind, project, ...} → the share and its
// link (shown once).
func (s *Server) createShare(w http.ResponseWriter, r *http.Request) {
	var b shareRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&b); err != nil {
		httpErr(w, 400, err)
		return
	}
	ttl, err := parseShareTTL(b.ExpiresIn)
	if err != nil {
		httpErr(w, 422, err)
		return
	}
	b.Title = strings.TrimSpace(b.Title)
	if err := validShareTitle(b.Title); err != nil {
		httpErr(w, 422, err)
		return
	}
	members := b.MembersOnly == nil || *b.MembersOnly
	if !members && !s.publicShares() {
		writeJSONCode(w, 422, map[string]string{"code": "public_shares_off",
			"error": "members_only: public shares are off (an admin allows them under Users → Hardening); this share would need a sign-in"})
		return
	}
	now := time.Now().UTC()
	snap, appID, err := s.takeSnapshot(r, &b, now)
	if err != nil {
		var se *shareErr
		if errors.As(err, &se) {
			httpErr(w, se.code, se.err)
		} else {
			httpErr(w, 500, err)
		}
		return
	}
	shs, err := s.store.Shares()
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	n, used := 0, 0
	for _, sh := range shs {
		if sh.Project == snap.Project && !sh.Expired(now) {
			n++
			used += sh.Chunks
		}
	}
	if n >= store.SharesMax {
		httpErr(w, 422, fmt.Errorf("project %s has %d live shares, the most it takes; revoke some first", snap.Project, n))
		return
	}
	data, err := encodeSnapshot(snap)
	if errors.Is(err, store.ErrShareTooLarge) {
		httpErr(w, 422, errors.New("the snapshot is too large to share even cut down; narrow the search"))
		return
	} else if err != nil {
		httpErr(w, 500, err)
		return
	}
	if chunks, _ := store.EncodeShareData(data); used+len(chunks) > store.ShareProjectChunks {
		httpErr(w, 422, fmt.Errorf("project %s's live shares take %d KiB of the %d KiB they may keep; revoke some first",
			snap.Project, used*store.ShareChunk>>10, store.ShareProjectChunks*store.ShareChunk>>10))
		return
	}
	token := shareTokenPrefix + randomHex(20)
	sh := &store.Share{Hash: store.HookHash(token), ID: randomHex(6), Kind: snap.Kind, Project: snap.Project, App: appID,
		Title: snap.Title, MembersOnly: members, Created: now, Expires: now.Add(ttl), By: who(r).Name}
	if err := s.store.PutShare(sh, data); err != nil {
		httpErr(w, 500, err)
		return
	}
	access := "members only"
	if !members {
		access = "public"
	}
	note := fmt.Sprintf("share %s %s %q (%s, until %s)", sh.ID, sh.Kind, sh.Title, access, sh.Expires.Format(time.RFC3339))
	addAuditNote(r, note)
	s.emit(store.Event{Time: now, Type: "share_created", Project: sh.Project, Name: sh.ID, User: sh.By, Detail: note})
	p, u := s.shareURL(token)
	writeJSON(w, map[string]any{"share": s.viewOfShare(sh, now), "path": p, "url": u, "truncated": snap.Truncated})
}

// listShares: GET /api/shares, the caller's own shares (newest first).
func (s *Server) listShares(w http.ResponseWriter, r *http.Request) {
	id := who(r)
	shs, err := s.store.Shares()
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	now := time.Now()
	out := []shareView{}
	for _, sh := range shs {
		if sh.By == id.Name && id.Name != "" {
			out = append(out, s.viewOfShare(sh, now))
		}
	}
	writeJSON(w, map[string]any{"shares": out, "public_allowed": s.publicShares()})
}

// listProjectShares: GET /api/projects/{project}/shares (project admin).
func (s *Server) listProjectShares(w http.ResponseWriter, r *http.Request) {
	project := r.PathValue("project")
	shs, err := s.store.Shares()
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	now := time.Now()
	out := []shareView{}
	for _, sh := range shs {
		if sh.Project == project {
			out = append(out, s.viewOfShare(sh, now))
		}
	}
	writeJSON(w, map[string]any{"shares": out, "public_allowed": s.publicShares()})
}

// deleteShare: DELETE /api/shares/{id}, by its maker (still a deployer in
// the project) or the project's admin.
func (s *Server) deleteShare(w http.ResponseWriter, r *http.Request) {
	id := who(r)
	shs, err := s.store.Shares()
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	for _, sh := range shs {
		if sh.ID != r.PathValue("id") {
			continue
		}
		own := sh.By == id.Name && id.sees(sh.Project)
		admin := (len(id.Projects) == 0 || slices.Contains(id.Projects, sh.Project)) && id.roleIn(sh.Project).Allows(auth.Admin)
		if !own && !admin {
			break // as if there were none
		}
		if err := s.store.DeleteShare(sh); err != nil {
			httpErr(w, 500, err)
			return
		}
		note := fmt.Sprintf("share %s %q revoked", sh.ID, sh.Title)
		addAuditNote(r, note)
		s.emit(store.Event{Time: time.Now().UTC(), Type: "share_revoked", Project: sh.Project, Name: sh.ID, User: id.Name, Detail: note})
		w.WriteHeader(http.StatusNoContent)
		return
	}
	httpErr(w, 404, errors.New("no such share"))
}

// ---------- the page ----------

// shareMember: the request's signed-in user (a session or an API token)
// is a member of the project (viewer or more).
// A session the two-factor policy blocks is signed in but no member (a
// redirect to sign in would come straight back); so is a non-admin's
// API or CI token a lockdown of the project refuses.
func (s *Server) shareMember(r *http.Request, project string) (signedIn, member bool) {
	if _, err := r.Cookie(sessionCookie); err != nil && r.Header.Get("Authorization") == "" {
		return false, false
	}
	id, err := s.authenticate(r)
	if err != nil {
		return false, false
	}
	if id.twoFactorBlocked() {
		return true, false
	}
	via, _, _ := strings.Cut(id.Via, "+")
	if (via == "token" || via == "ci") && !id.clusterAdmin() {
		if l := s.lockdown(); lockdownCovers(l, project, true) && !credentialAllowed(l, id) {
			return true, false
		}
	}
	return true, id.sees(project) && id.roleIn(project).Allows(auth.Viewer)
}

// shareViews counts views in memory: a share's record is written at most
// once a minute per replica (a busy link would otherwise rewrite it on
// every view); the rest waits for the next view or the loop.
type shareViews struct {
	mu      sync.Mutex
	pending map[string]int       // hash -> views not yet written
	written map[string]time.Time // hash -> last write
}

func (s *Server) countShareView(hash string, now time.Time) {
	v := &s.shareViews
	v.mu.Lock()
	if v.pending == nil {
		v.pending, v.written = map[string]int{}, map[string]time.Time{}
	}
	v.pending[hash]++
	if now.Sub(v.written[hash]) < time.Minute || s.writable() != nil {
		v.mu.Unlock()
		return
	}
	n := v.pending[hash]
	delete(v.pending, hash)
	v.written[hash] = now
	v.mu.Unlock()
	go s.store.CountShareView(hash, n, now)
}

// flushShareViews writes the views counted but not yet written.
func (s *Server) flushShareViews(now time.Time) {
	if s.writable() != nil {
		return
	}
	v := &s.shareViews
	v.mu.Lock()
	pending := v.pending
	v.pending = map[string]int{}
	for h, at := range v.written {
		if now.Sub(at) > time.Minute {
			delete(v.written, h)
		}
	}
	v.mu.Unlock()
	for h, n := range pending {
		s.store.CountShareView(h, n, now)
	}
}

// serveShare: GET /s/{token}[?format=json] without sign-in for a public
// share; an unknown, expired or revoked link (or one of a project the
// signed-in user is not in) is the same 404.
func (s *Server) serveShare(w http.ResponseWriter, r *http.Request) {
	privateHeaders(w)
	// The token is in the address: never sent on as a referrer.
	w.Header().Set("Referrer-Policy", "no-referrer")
	token := r.PathValue("token")
	asJSON := r.URL.Query().Get("format") == "json"
	gone := func() {
		if asJSON {
			httpErr(w, 404, errors.New("no such share (expired or revoked?)"))
			return
		}
		edgeAuthPage(w, 404, "Link not found", "This share link does not exist, has expired or was revoked. Ask whoever sent it for a new one.", "")
	}
	if !shareTokenRe.MatchString(token) {
		gone()
		return
	}
	sh, err := s.store.ShareByToken(token)
	if err != nil {
		slog.Warn("share: read", "err", err)
		httpErr(w, 503, errors.New("share links are not available right now, try again in a moment"))
		return
	}
	now := time.Now()
	if sh == nil || sh.Expired(now) {
		gone()
		return
	}
	if sh.MembersOnly || !s.publicShares() {
		signedIn, member := s.shareMember(r, sh.Project)
		switch {
		case !signedIn && asJSON:
			httpErr(w, 401, errors.New("this share is for signed-in members of the project"))
			return
		case !signedIn:
			http.Redirect(w, r, "/?next="+url.QueryEscape("/s/"+token), http.StatusFound)
			return
		case !member:
			gone()
			return
		}
	}
	data, err := s.store.ShareData(sh)
	if err != nil {
		slog.Warn("share: data", "share", sh.ID, "err", err)
		httpErr(w, 503, errors.New("share links are not available right now, try again in a moment"))
		return
	}
	var snap shareSnapshot
	if err := json.Unmarshal(data, &snap); err != nil {
		httpErr(w, 500, err)
		return
	}
	s.countShareView(sh.Hash, now)
	if asJSON {
		writeJSON(w, map[string]any{"title": sh.Title, "kind": sh.Kind, "project": sh.Project, "created": sh.Created,
			"expires": sh.Expires, "by": sh.By, "snapshot": snap})
		return
	}
	var buf bytes.Buffer
	if err := shareTmpl.Execute(&buf, sharePageData(sh, &snap)); err != nil {
		httpErr(w, 500, err)
		return
	}
	simplePageHeaders(w)
	io.Copy(w, &buf)
}

type sharePage struct {
	Share *store.Share
	Snap  *shareSnapshot
	Spans []shareSpanRow
}

type shareSpanRow struct {
	span
	Depth       int
	Left, Width float64 // percent of the trace
}

func sharePageData(sh *store.Share, snap *shareSnapshot) sharePage {
	p := sharePage{Share: sh, Snap: snap}
	if snap.Trace != nil {
		p.Spans = traceRows(snap.Trace)
	}
	return p
}

// traceRows orders a trace's spans as a tree (children under their parent,
// in start order) with the waterfall's offsets.
func traceRows(t *shareTrace) []shareSpanRow {
	total := t.DurationMS
	if total <= 0 {
		total = 1
	}
	ids := map[string]bool{}
	for _, sp := range t.Spans {
		ids[sp.SpanID] = true
	}
	kids := map[string][]span{}
	var roots []span
	for _, sp := range t.Spans {
		if sp.ParentID == "" || !ids[sp.ParentID] {
			roots = append(roots, sp)
		} else {
			kids[sp.ParentID] = append(kids[sp.ParentID], sp)
		}
	}
	var out []shareSpanRow
	seen := map[string]bool{}
	var walk func(sp span, depth int)
	walk = func(sp span, depth int) {
		if seen[sp.SpanID] || depth > 64 {
			return
		}
		seen[sp.SpanID] = true
		left := min(100, max(0, sp.OffsetMS/total*100))
		width := min(100-left, max(0.3, sp.DurationMS/total*100))
		out = append(out, shareSpanRow{span: sp, Depth: min(depth, 20), Left: left, Width: width})
		for _, k := range kids[sp.SpanID] {
			walk(k, depth+1)
		}
	}
	for _, r := range roots {
		walk(r, 0)
	}
	return out
}

var shareTmpl = template.Must(template.New("share").Funcs(template.FuncMap{
	"when": func(t time.Time) string { return t.UTC().Format("2006-01-02 15:04:05 UTC") },
	"logTime": func(v string) string {
		if t, err := time.Parse(time.RFC3339Nano, v); err == nil {
			return t.UTC().Format("01-02 15:04:05.000")
		}
		return v
	},
	"ms": func(v float64) string {
		if v >= 1000 {
			return strconv.FormatFloat(v/1000, 'f', 2, 64) + " s"
		}
		return strconv.FormatFloat(v, 'f', 1, 64) + " ms"
	},
	"pct":   func(v float64) string { return strconv.FormatFloat(v, 'f', 2, 64) + "%" },
	"short": func(s string) string { return truncate(s, 12) },
	"indent": func(d int) string {
		return strconv.Itoa(d) + "rem"
	},
}).Parse(shareHTML))

// shareHTML: no scripts, inline style only (pageCSP).
const shareHTML = `<!doctype html><html lang="en"><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><meta name="robots" content="noindex">
<title>{{.Share.Title}} · flotila</title>
<style>
:root{--bg:#f6f7f9;--fg:#1f2328;--muted:#57606a;--card:#fff;--line:#d8dee4;--accent:#0d9488;--err:#cf222e;--warn:#9a6700;--add:#1a7f37;--bar:#0d9488}
@media (prefers-color-scheme:dark){:root{--bg:#0d1117;--fg:#e6edf3;--muted:#9198a1;--card:#161b22;--line:#30363d;--accent:#2dd4bf;--err:#ff7b72;--warn:#d29922;--add:#3fb950;--bar:#2dd4bf}}
*{box-sizing:border-box}body{font-family:system-ui,sans-serif;margin:0;background:var(--bg);color:var(--fg);line-height:1.45}
header{padding:1rem 1rem .5rem;max-width:72rem;margin:0 auto}h1{font-size:1.25rem;margin:0 0 .25rem;overflow-wrap:anywhere}
.meta{color:var(--muted);font-size:.85rem}.meta span{margin-right:1rem;display:inline-block}
main{max-width:72rem;margin:0 auto;padding:0 1rem 2rem}
.card{background:var(--card);border:1px solid var(--line);border-radius:.5rem;padding:.75rem;margin-top:.75rem;overflow-x:auto}
.note{color:var(--muted);font-size:.85rem;margin:.5rem 0 0}
table{border-collapse:collapse;width:100%;font-size:.85rem}th,td{text-align:left;padding:.25rem .5rem;border-bottom:1px solid var(--line);vertical-align:top}th{color:var(--muted);font-weight:600}
pre,.mono{font-family:ui-monospace,SFMono-Regular,Menlo,monospace;font-size:.8rem}pre{white-space:pre-wrap;overflow-wrap:anywhere;margin:0}
.lv-error{color:var(--err)}.lv-warn{color:var(--warn)}.nowrap{white-space:nowrap}
.bar-track{position:relative;height:.9rem;min-width:8rem;background:transparent}.bar{position:absolute;top:.15rem;height:.6rem;border-radius:.15rem;background:var(--bar)}.bar.err{background:var(--err)}
.kind-added{color:var(--add)}.kind-removed{color:var(--err)}
dl{display:grid;grid-template-columns:max-content 1fr;gap:.25rem 1rem;margin:0;font-size:.85rem}dt{color:var(--muted)}dd{margin:0;overflow-wrap:anywhere}
footer{max-width:72rem;margin:0 auto;padding:0 1rem 2rem;color:var(--muted);font-size:.8rem}
</style>
<header><h1>{{.Share.Title}}</h1>
<div class="meta"><span>Project {{.Snap.Project}}{{with .Snap.Environment}} / {{.}}{{end}}{{with .Snap.App}} / {{.}}{{end}}</span><span>Snapshot taken {{when .Snap.Taken}}{{with .Share.By}} by {{.}}{{end}}</span><span>Link expires {{when .Share.Expires}}</span></div></header>
<main>
{{if eq .Snap.Kind "logs"}}
<div class="card">{{with .Snap.Filters}}<p class="note">Filters: {{range $k, $v := .}}{{$k}}={{$v}} {{end}}</p>{{end}}
{{if .Snap.Logs}}<table><thead><tr><th>Time (UTC)</th><th>Environment / app</th><th>Service</th><th>Level</th><th>Message</th></tr></thead><tbody>
{{range .Snap.Logs}}<tr><td class="mono nowrap">{{logTime .Time}}</td><td class="nowrap">{{.Environment}}{{with .App}} / {{.}}{{end}}</td><td>{{.Service}}</td><td class="lv-{{.Level}}">{{.Level}}</td><td><pre>{{.Message}}</pre></td></tr>
{{end}}</tbody></table>{{else}}<p>No lines matched.</p>{{end}}
{{if .Snap.Truncated}}<p class="note">More lines matched than the snapshot holds; the newest are shown.</p>{{end}}</div>
{{else if eq .Snap.Kind "trace"}}{{with .Snap.Trace}}
<div class="card"><dl><dt>Trace</dt><dd class="mono">{{.TraceID}}</dd><dt>Started</dt><dd>{{.Start}}</dd><dt>Duration</dt><dd>{{ms .DurationMS}}</dd><dt>Spans</dt><dd>{{len .Spans}}{{if .Hidden}} ({{.Hidden}} of other projects left out){{end}}</dd></dl></div>{{end}}
<div class="card"><table><thead><tr><th>Span</th><th>Service</th><th>Duration</th><th>Timeline</th></tr></thead><tbody>
{{range .Spans}}<tr><td><span style="padding-left:{{indent .Depth}}">{{if .Error}}<span class="lv-error">✕ </span>{{end}}{{.Name}}</span>{{with .Status}}<div class="note lv-error">{{.}}</div>{{end}}</td><td>{{.Service}}</td><td class="mono nowrap">{{ms .DurationMS}}</td><td><div class="bar-track"><div class="bar{{if .Error}} err{{end}}" style="left:{{pct .Left}};width:{{pct .Width}}"></div></div></td></tr>
{{end}}</tbody></table>{{if .Snap.Truncated}}<p class="note">Cut to fit the snapshot's size limit.</p>{{end}}</div>
{{else if eq .Snap.Kind "deploy"}}{{with .Snap.Deploy}}
<div class="card"><dl><dt>From</dt><dd>#{{.From.Seq}} · {{when .From.Time}} · <span class="mono">{{.From.Image}}</span></dd><dt>To</dt><dd>#{{.To.Seq}} · {{when .To.Time}} · <span class="mono">{{.To.Image}}</span>{{with .To.By}} · by {{.}}{{end}}</dd></dl></div>
<div class="card"><h2 class="meta">Changes</h2>{{if .Changes}}<table><thead><tr><th>Setting</th><th>Change</th><th>Before</th><th>After</th></tr></thead><tbody>
{{range .Changes}}<tr><td class="mono">{{.Path}}</td><td class="kind-{{.Kind}}">{{.Kind}}</td><td><pre>{{.From}}</pre></td><td><pre>{{.To}}</pre></td></tr>
{{end}}</tbody></table><p class="note">Env values are never shown, only which keys changed.</p>{{else}}<p>No setting changed.</p>{{end}}</div>
{{if .Commits.Commits}}<div class="card"><h2 class="meta">Commits{{if .Commits.Back}} undone{{end}}</h2><table><tbody>
{{range .Commits.Commits}}<tr><td class="mono nowrap">{{short .SHA}}</td><td>{{.Message}}</td><td class="nowrap">{{.Author}}</td></tr>
{{end}}</tbody></table></div>{{end}}{{end}}
{{else if eq .Snap.Kind "error"}}{{with .Snap.Error}}
<div class="card"><dl><dt>Error</dt><dd>{{.Title}}</dd>{{with .Type}}<dt>Type</dt><dd class="mono">{{.}}</dd>{{end}}{{with .Culprit}}<dt>Where</dt><dd class="mono">{{.}}</dd>{{end}}<dt>Service</dt><dd>{{.Service}}</dd><dt>Seen</dt><dd>{{.Count}} times, first {{when .FirstSeen}}, last {{when .LastSeen}}</dd><dt>Status</dt><dd>{{.Status}}{{if .Regression}} (regression){{end}}</dd>{{with .FirstDeploy}}<dt>First seen in</dt><dd>deploy #{{.Seq}}</dd>{{end}}</dl></div>
{{with .Sample}}<div class="card"><h2 class="meta">Latest occurrence</h2><pre>{{.}}</pre></div>{{end}}{{end}}
{{end}}
</main>
<footer>A read-only snapshot shared from flotila; secret values the app's env knows are masked. It does not change when the app does.</footer></html>`

// ---------- purge ----------

// Shares purges expired shares (and data a failed create left) every so
// often, under a lease.
func (s *Server) Shares(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.loopRun("shares", func() {
				s.flushShareViews(time.Now()) // every replica its own
				s.sharesOnce(time.Now())
			})
		}
	}
}

func (s *Server) sharesOnce(now time.Time) {
	if s.writable() != nil {
		return
	}
	if held, err := s.store.TakeSharesLease(replicaID, now, now.Add(5*time.Minute)); err != nil || !held {
		return
	}
	shs, err := s.store.Shares()
	if err != nil {
		slog.Warn("shares: list", "err", err)
		return
	}
	n := 0
	for _, sh := range shs {
		if sh.Expired(now) {
			if err := s.store.DeleteShare(sh); err != nil {
				slog.Warn("shares: purge", "share", sh.ID, "err", err)
				continue
			}
			n++
		}
	}
	if n > 0 {
		slog.Info("shares: expired ones purged", "count", n)
	}
	s.store.DeleteOrphanShareData(now)
}
