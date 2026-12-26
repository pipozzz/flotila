package server

// Sentry SDK events into error groups (errors.go). An app's project admin
// makes a DSN key (one per app, rotated or revoked the same way); the key
// is kept by its hash (store/sentrykeys.go) and shown once in the DSN
// https://<key>@<flotila>/api/sentry/<project id>. SDKs then post
// envelopes to /api/sentry/api/<project id>/envelope/ without sign-in:
// the key from X-Sentry-Auth or ?sentry_key=, gzip or deflate, at most
// 5 MiB an envelope and 1 MiB an event, rate limited per key (class
// auth). Only event items with an exception count; their type and top
// app frames (or the SDK's fingerprint) key a group of source "sdk", and
// only the exception, frames, release, environment and trace ID are read
// (user, request, cookies, headers, breadcrumbs, tags and frame
// variables never are). Messages are scrubbed of email and IP addresses
// and masked like other output. A new group raises error_new like one
// from the logs.
//
//	GET    /api/apps/{name}/sentry                   the key's facts (never the key)
//	POST   /api/apps/{name}/sentry                   make or rotate → {"dsn"} once (admin)
//	DELETE /api/apps/{name}/sentry                   revoke (admin)
//	POST   /api/sentry/api/{id}/envelope/            ingest (no sign-in)

import (
	"bytes"
	"compress/flate"
	"compress/gzip"
	"compress/zlib"
	"crypto/rand"
	"crypto/subtle"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/big"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/pipozzz/flotila/internal/errtrack"
	"github.com/pipozzz/flotila/internal/sentry"
	"github.com/pipozzz/flotila/internal/store"
)

// sentryEventsMax: event items read from one envelope (SDKs send one).
const sentryEventsMax = 10

var (
	sentryKeyRe     = regexp.MustCompile(`^[0-9a-f]{32}$`)
	sentryAuthKeyRe = regexp.MustCompile(`(?:^|[\s,])sentry_key=([^,\s]+)`)
	sentryPIDRe     = regexp.MustCompile(`^[1-9][0-9]{0,18}$`)
)

// sentryBase is where SDKs send: flotila's public URL, else this
// request's scheme and host.
func (s *Server) sentryBase(r *http.Request) *url.URL {
	if b := s.ackBase(); b != "" {
		if u, err := url.Parse(b); err == nil && u.Host != "" {
			return u
		}
	}
	scheme := "http"
	if r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
		scheme = "https"
	}
	return &url.URL{Scheme: scheme, Host: r.Host}
}

func sentryDSN(base *url.URL, key, pid string) string {
	u := *base
	u.User = url.User(key)
	u.Path = strings.TrimRight(u.Path, "/") + "/api/sentry/" + pid
	u.RawQuery, u.Fragment = "", ""
	return u.String()
}

// getSentryKey: GET /api/apps/{name}/sentry: {"enabled","key"?:{
// "project_id","created","by","hint"},"endpoint"}.
func (s *Server) getSentryKey(w http.ResponseWriter, r *http.Request) {
	a, ok := s.loadApp(w, r.PathValue("name"))
	if !ok {
		return
	}
	k, err := s.store.AppSentryKey(a.ID, false)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	res := map[string]any{"enabled": k != nil, "endpoint": strings.TrimRight(s.sentryBase(r).String(), "/") + "/api/sentry"}
	if k != nil {
		res["key"] = k
	}
	writeJSON(w, res)
}

// postSentryKey: POST /api/apps/{name}/sentry (project admin): a new key
// (the old one stops working) → {"dsn","key"}; the DSN is shown once.
func (s *Server) postSentryKey(w http.ResponseWriter, r *http.Request) {
	a, ok := s.loadApp(w, r.PathValue("name"))
	if !ok {
		return
	}
	pid := "1"
	if old, err := s.store.AppSentryKey(a.ID, true); err == nil && old != nil {
		pid = old.ProjectID // the DSN's path stays, only the key changes
	} else if n, err := rand.Int(rand.Reader, big.NewInt(1<<31-1)); err == nil {
		pid = fmt.Sprint(n.Int64() + 1)
	}
	key := randomHex(16)
	k := &store.SentryKey{Hash: store.SentryKeyHash(key), App: a.ID, ProjectID: pid, Created: time.Now().UTC(),
		By: who(r).Name, Hint: key[:6]}
	if err := s.store.PutSentryKey(k); err != nil {
		httpErr(w, 500, err)
		return
	}
	s.store.DeleteSentryKeys(a.ID, k.Hash)
	addAuditNote(r, "sentry DSN key "+k.Hint+"…")
	writeJSON(w, map[string]any{"dsn": sentryDSN(s.sentryBase(r), key, pid), "key": k})
}

// deleteSentryKey: DELETE /api/apps/{name}/sentry (project admin).
func (s *Server) deleteSentryKey(w http.ResponseWriter, r *http.Request) {
	a, ok := s.loadApp(w, r.PathValue("name"))
	if !ok {
		return
	}
	s.store.DeleteSentryKeys(a.ID, "")
	writeJSON(w, map[string]any{"enabled": false})
}

// sentryKeyOf is the key a request carries: X-Sentry-Auth's sentry_key
// (also in Authorization), else ?sentry_key= (browsers).
func sentryKeyOf(r *http.Request) string {
	for _, h := range []string{r.Header.Get("X-Sentry-Auth"), r.Header.Get("Authorization")} {
		if m := sentryAuthKeyRe.FindStringSubmatch(h); m != nil {
			return m[1]
		}
	}
	return r.URL.Query().Get("sentry_key")
}

// sentryBody reads an envelope, decompressed, at most sentry.MaxEnvelope.
func sentryBody(r *http.Request) ([]byte, int, error) {
	tooBig := fmt.Errorf("envelope over %d MiB", sentry.MaxEnvelope>>20)
	raw, err := io.ReadAll(io.LimitReader(r.Body, sentry.MaxEnvelope+1))
	if err != nil {
		return nil, 400, err
	}
	if len(raw) > sentry.MaxEnvelope {
		return nil, 413, tooBig
	}
	var rd io.Reader
	switch enc := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Encoding"))); enc {
	case "", "identity":
		return raw, 0, nil
	case "gzip", "x-gzip":
		zr, err := gzip.NewReader(bytes.NewReader(raw))
		if err != nil {
			return nil, 400, err
		}
		rd = zr
	case "deflate":
		if zr, err := zlib.NewReader(bytes.NewReader(raw)); err == nil {
			rd = zr
		} else {
			rd = flate.NewReader(bytes.NewReader(raw)) // raw deflate
		}
	default:
		return nil, 415, fmt.Errorf("content encoding %q: gzip, deflate or none", enc)
	}
	b, err := io.ReadAll(io.LimitReader(rd, sentry.MaxEnvelope+1))
	if err != nil {
		return nil, 400, fmt.Errorf("decompress: %w", err)
	}
	if len(b) > sentry.MaxEnvelope {
		return nil, 413, tooBig
	}
	return b, 0, nil
}

// sentryEnvelope: POST /api/sentry/api/{id}/envelope/ (no sign-in).
// Registered through s.open: address blocks and the per-address limit
// come first, the per-key limit after the key is known.
func (s *Server) sentryEnvelope(w http.ResponseWriter, r *http.Request) {
	// Browser SDKs post cross-origin and read the answer (rate limits).
	w.Header().Set("Access-Control-Allow-Origin", "*")
	w.Header().Set("Access-Control-Expose-Headers", "Retry-After")
	key := sentryKeyOf(r)
	var k *store.SentryKey
	if sentryKeyRe.MatchString(key) && sentryPIDRe.MatchString(r.PathValue("id")) {
		hash := store.SentryKeyHash(key)
		got, err := s.store.SentryKeyByHash(hash)
		if err != nil {
			httpErr(w, 503, errors.New("cannot read keys now"))
			return
		}
		if got != nil && subtle.ConstantTimeCompare([]byte(got.Hash), []byte(hash)) == 1 && got.ProjectID == r.PathValue("id") {
			k = got
		}
	}
	if k == nil {
		httpErr(w, 401, errors.New("unknown or revoked DSN key"))
		return
	}
	if !s.limit(w, r, "", "sentry:"+k.Hash[:16], "auth") {
		return
	}
	if err := s.writable(); err != nil {
		httpErr(w, 503, err)
		return
	}
	if _, err := s.store.GetSpec(k.App); errors.Is(err, store.ErrNotFound) {
		httpErr(w, 401, errors.New("unknown or revoked DSN key"))
		return
	} else if err != nil {
		httpErr(w, 503, errors.New("cannot read the app now"))
		return
	}
	b, code, err := sentryBody(r)
	if err != nil {
		httpErr(w, code, err)
		return
	}
	env, err := sentry.Parse(b)
	if err != nil {
		httpErr(w, 400, err)
		return
	}
	now := time.Now().UTC()
	var events []*sentry.Event
	for _, it := range env.Items {
		if it.Type != "event" || it.TooLarge || len(events) == sentryEventsMax {
			continue // other items (sessions, transactions, …) are dropped
		}
		if e, err := sentry.ParseEvent(it.Payload, now); err == nil && e.HasException() {
			events = append(events, e)
		}
	}
	if len(events) > 0 {
		s.ingestSentryEvents(k.App, events, now)
	}
	writeJSON(w, map[string]string{"id": env.EventID})
}

// sentryAggs sums SDK events by group, like aggregateErrors does lines.
func sentryAggs(events []*sentry.Event, now time.Time) map[string]*errAgg {
	out := map[string]*errAgg{}
	for _, e := range events {
		sum := e.Summarize()
		g := out[sum.Fingerprint]
		if g == nil {
			es := errtrack.Summary{Type: sum.Type, Message: sum.Message, Fingerprint: sum.Fingerprint}
			if sum.Culprit != "" {
				es.Frames = []string{sum.Culprit}
			}
			// Received now: an SDK's clock (or a backdated event) must not
			// age a new group out of error_new.
			g = &errAgg{sum: es, first: now, hours: map[int64]int64{}, source: "sdk"}
			out[sum.Fingerprint] = g
		}
		// Counted when received, like first seen.
		g.n++
		g.hours[now.Unix()/3600]++
		g.last = now
		g.latest = &errtrack.Event{Time: now, Last: now, TraceID: e.TraceID, Lines: strings.Split(e.Text(), "\n")}
		g.frames, g.release = sum.Frames, e.Release
	}
	return out
}

func (s *Server) ingestSentryEvents(appID string, events []*sentry.Event, now time.Time) {
	news := s.mergeErrorAggs(appID, sentryAggs(events, now), now)
	var add []store.ErrorRecent
	for i, g := range news {
		if i == errNewPerRun {
			break
		}
		add = append(add, store.ErrorRecent{App: appID, Group: g.ID, At: g.NewAt})
	}
	if len(add) == 0 {
		return
	}
	err := s.store.AddSDKErrorRecent(add, func(rs []store.ErrorRecent) []store.ErrorRecent {
		rs = pruneRecent(rs, now)
		if len(rs) > errRecentMax {
			rs = rs[len(rs)-errRecentMax:]
		}
		return rs
	})
	if err != nil {
		slog.Warn("sentry ingest: recent groups", "app", appID, "err", err)
	}
}
