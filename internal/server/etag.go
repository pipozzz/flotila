package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/store"
)

// Optimistic concurrency: GET of an app, database or project answers an
// ETag; a PUT, PATCH or DELETE with If-Match answers 412 when the record
// changed since. The check reads the record from the leader; the write
// is then check-and-set on the modify index that read saw
// (store/etag.go), so a change between the check and the write is a 412
// too. Without If-Match nothing changes.

// recordKinds: what a record's version is read with.
func (s *Server) recordVersion(kind, id string, q *api.QueryOptions) (store.RecordVersion, error) {
	switch kind {
	case "app":
		return s.store.AppVersion(id, q)
	case "db":
		return s.store.DBVersion(id, q)
	default:
		return s.store.ProjectVersion(id, q)
	}
}

// setETag sets the record's current ETag on a response (a GET's, or a
// write's after it), read like the GET (any server).
func (s *Server) setETag(w http.ResponseWriter, kind, id string, q *api.QueryOptions) string {
	v, err := s.recordVersion(kind, id, q)
	if err != nil {
		return ""
	}
	w.Header().Set("ETag", v.ETag)
	return v.ETag
}

// etagMatches reports whether an If-Match value names etag: a list of
// entity tags or "*". A weak tag (W/"…") is compared by its value: proxies
// that compress a response weaken its ETag.
func etagMatches(header, etag string) bool {
	for _, t := range strings.Split(header, ",") {
		t = strings.TrimSpace(t)
		if t == "*" {
			return true
		}
		t = strings.TrimPrefix(t, "W/")
		if !strings.HasPrefix(t, `"`) { // a bare value: quoted for the client
			t = `"` + t + `"`
		}
		if t == etag {
			return true
		}
	}
	return false
}

// ifMatch checks a write's If-Match against the record (kind app, db or
// project). It returns the modify index the write must still find (0:
// the request has no If-Match) and false after answering 412 (or 500).
func (s *Server) ifMatch(w http.ResponseWriter, r *http.Request, kind, id string) (uint64, bool) {
	h := r.Header.Get("If-Match")
	if h == "" || r.Context().Value(internalCtx{}) != nil {
		return 0, true
	}
	v, err := s.recordVersion(kind, id, nil)
	if errors.Is(err, store.ErrNotFound) {
		preconditionFailed(w, kind, id, "")
		return 0, false
	} else if err != nil {
		httpErr(w, 500, err)
		return 0, false
	}
	if !etagMatches(h, v.ETag) {
		preconditionFailed(w, kind, id, v.ETag)
		return 0, false
	}
	return v.Index, true
}

var kindNames = map[string]string{"app": "app", "db": "database", "project": "project"}

// preconditionFailed answers 412 with the record's current ETag ("": it
// does not exist).
func preconditionFailed(w http.ResponseWriter, kind, id, current string) {
	msg := fmt.Sprintf("%s %s changed since you read it: reload it and apply your change again", kindNames[kind], id)
	if current == "" {
		msg = fmt.Sprintf("%s %s does not exist (If-Match needs an existing record)", kindNames[kind], id)
	} else {
		w.Header().Set("ETag", current)
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusPreconditionFailed)
	out := map[string]string{"error": msg, "code": "etag_mismatch"}
	if current != "" {
		out["etag"] = current
	}
	json.NewEncoder(w).Encode(out)
}

// writeConflict answers a store.ErrConflict from a check-and-set write
// with 412 and the record's ETag now; false for any other error.
func (s *Server) writeConflict(w http.ResponseWriter, kind, id string, err error) bool {
	if !errors.Is(err, store.ErrConflict) {
		return false
	}
	v, _ := s.recordVersion(kind, id, nil)
	preconditionFailed(w, kind, id, v.ETag)
	return true
}
