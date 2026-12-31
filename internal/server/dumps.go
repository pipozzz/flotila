package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/auth"
	"github.com/pipozzz/flotila/internal/render"
	"github.com/pipozzz/flotila/internal/store"
)

// Database dumps for download: POST /api/addons/{name}/dumps starts the
// dump job (render.DumpJob) from the running database or a backup; once
// it is ready, a deployer asks for a link (/dl/dump/<token>, valid for
// dumpLinkTTL) that streams the file from the job's allocation through
// the control plane, without signing in, so a browser or curl can fetch
// it. Asking for a link is in the audit log, and so is each download.
// The job and its file go away after render.DumpHoldSeconds.
//
// A database with masking rules dumps masked by default: the rules run on
// a throwaway copy inside the dump job (render.DumpJob), so no unmasked
// file is ever downloadable. Only an admin of the project may ask for an
// unmasked dump of such a database ("masked": false).

const (
	dumpsPrefix = "flotila/dumps/"
	dumpLinkTTL = 15 * time.Minute
	dumpsKeep   = 10
)

var snapshotRe = regexp.MustCompile(`^[0-9a-f]{8,64}$`)

// dumpRec is one dump of a database (kept in flotila/dumps/<db>).
type dumpRec struct {
	ID       string    `json:"id"`
	Source   string    `json:"source"` // live | latest | a snapshot ID
	Status   string    `json:"status"` // running | ready | failed | expired
	Masked   bool      `json:"masked,omitempty"`
	Database string    `json:"database,omitempty"` // one inside the add-on; "": its main one
	Error    string    `json:"error,omitempty"`
	File     string    `json:"file"`
	Size     int64     `json:"size,omitempty"`
	By       string    `json:"by"`
	Created  time.Time `json:"created"`
	Ready    time.Time `json:"ready,omitzero"`
	Expires  time.Time `json:"expires,omitzero"` // the file goes away
	Alloc    string    `json:"-"`
	Token    string    `json:"-"`
	TokenExp time.Time `json:"-"`
}

// dumpStore keeps the token, which the API view leaves out.
type dumpStore struct {
	dumpRec
	Alloc    string    `json:"alloc,omitempty"`
	Token    string    `json:"token,omitempty"`
	TokenExp time.Time `json:"token_expires,omitzero"`
}

func (s *Server) dumps(db string) ([]*dumpRec, error) {
	items, err := s.store.GetVar("default", dumpsPrefix+db)
	if err != nil || items == nil {
		return []*dumpRec{}, err
	}
	var st []dumpStore
	if err := json.Unmarshal([]byte(items["dumps"]), &st); err != nil {
		return nil, err
	}
	out := []*dumpRec{}
	for _, x := range st {
		r := x.dumpRec
		r.Alloc, r.Token, r.TokenExp = x.Alloc, x.Token, x.TokenExp
		out = append(out, &r)
	}
	return out, nil
}

func (s *Server) putDumps(db string, ds []*dumpRec) error {
	if n := len(ds) - dumpsKeep; n > 0 {
		ds = ds[n:]
	}
	st := []dumpStore{}
	for _, d := range ds {
		st = append(st, dumpStore{dumpRec: *d, Alloc: d.Alloc, Token: d.Token, TokenExp: d.TokenExp})
	}
	b, _ := json.Marshal(st)
	return s.store.PutVar("default", dumpsPrefix+db, map[string]string{"dumps": string(b)})
}

// refreshDump updates a running or ready dump from its job.
func (s *Server) refreshDump(db *app.Database, d *dumpRec, now time.Time) {
	if d.Status != "running" && d.Status != "ready" {
		return
	}
	job, _, err := s.nomad.Jobs().Info(render.DumpJobID(db.ID), sysQ)
	if err != nil || job.Meta["flotila.dump"] != d.ID {
		d.Status, d.Error = "expired", ""
		return
	}
	stubs, _, err := s.nomad.Jobs().Allocations(render.DumpJobID(db.ID), true, sysQ)
	if err != nil || len(stubs) == 0 {
		return // not placed yet
	}
	st := stubs[0]
	for _, x := range stubs {
		if x.CreateIndex > st.CreateIndex {
			st = x
		}
	}
	d.Alloc = st.ID
	failed := ""
	for _, name := range []string{"dump", "mask"} { // mask: masked dumps
		if ts := st.TaskStates[name]; ts != nil && ts.Failed && failed == "" {
			failed = name
		}
	}
	hold := st.TaskStates["hold"]
	switch {
	case failed != "":
		d.Status = "failed"
		s.store.PutVar(render.SystemNamespace, store.EnvPath(render.DumpJobID(db.ID)), nil)
		if al, _, err := s.nomad.Allocations().Info(st.ID, sysQ); err == nil {
			d.Error = lastLines(string(s.logFiles(al, failed, "stderr", 8<<10)), 5)
		}
		if d.Error == "" {
			d.Error = "the dump failed"
		}
		s.purgeJob(render.DumpJobID(db.ID), sysW)
	case hold != nil && hold.State == "dead":
		d.Status = "expired"
	case hold != nil && hold.State == "running" && d.Status == "running":
		al, _, err := s.nomad.Allocations().Info(st.ID, sysQ)
		if err != nil {
			return
		}
		if _, _, err := s.nomad.AllocFS().Stat(al, strings.TrimPrefix(render.DumpReady, "/"), sysQ); err != nil {
			return // still compressing
		}
		fi, _, err := s.nomad.AllocFS().Stat(al, "alloc/data/"+d.File, sysQ)
		if err != nil {
			d.Status, d.Error = "failed", "the dump wrote no "+d.File
			return
		}
		d.Status, d.Size, d.Ready = "ready", fi.Size, now
		// The dump task read the password at its start: not needed any more.
		s.store.PutVar(render.SystemNamespace, store.EnvPath(render.DumpJobID(db.ID)), nil)
		d.Expires = hold.StartedAt.Add(render.DumpHoldSeconds * time.Second)
	}
	if d.Status == "ready" && !d.Expires.IsZero() && now.After(d.Expires) {
		d.Status = "expired"
	}
}

// listDumps: GET /api/addons/{name}/dumps, newest first.
func (s *Server) listDumps(w http.ResponseWriter, r *http.Request) {
	db, ok := s.loadDB(w, r.PathValue("name"))
	if !ok {
		return
	}
	ds, err := s.dumps(db.ID)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	now := time.Now().UTC()
	changed := false
	for _, d := range ds {
		before := *d
		s.refreshDump(db, d, now)
		changed = changed || before.Status != d.Status || before.Alloc != d.Alloc
	}
	if changed && s.writable() == nil {
		s.putDumps(db.ID, ds)
	}
	out := slices.Clone(ds)
	slices.Reverse(out)
	writeJSON(w, map[string]any{"dumps": out, "supported": slices.Contains(render.DumpKinds, db.Kind),
		"backups": db.Backup != nil, "masking": len(db.Masking) > 0,
		"can_unmask": len(db.Masking) > 0 && who(r).roleIn(db.Project).Allows(auth.Admin)})
}

// dumpMasked decides whether a dump is masked: by default when the
// database has masking rules; unmasked dumps of such a database are for
// the project's admins.
func dumpMasked(db *app.Database, asked *bool, admin bool) (bool, int, error) {
	rules := len(db.Masking) > 0
	if asked == nil {
		return rules, 0, nil
	}
	switch {
	case *asked && !rules:
		return false, 422, errors.New("the database has no masking rules (set masking in its settings)")
	case !*asked && rules && !admin:
		return false, 403, errors.New("the database has masking rules: an unmasked dump needs the project's admin")
	}
	return *asked, 0, nil
}

// createDump: POST /api/addons/{name}/dumps {"snapshot": "" | "latest" | ID,
// "masked": bool (default: whether the database has masking rules),
// "database": one inside the add-on}. Masking rules are the main
// database's: a dump of another one is unmasked, for the project's admin
// when there are rules.
func (s *Server) createDump(w http.ResponseWriter, r *http.Request) {
	db, ok := s.loadDB(w, r.PathValue("name"))
	if !ok {
		return
	}
	var body struct {
		Snapshot string `json:"snapshot"`
		Masked   *bool  `json:"masked"`
		Database string `json:"database"`
	}
	if r.ContentLength != 0 {
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&body); err != nil {
			httpErr(w, 400, err)
			return
		}
	}
	if !slices.Contains(render.DumpKinds, db.Kind) {
		httpErr(w, 422, fmt.Errorf("dumps are for %s, not %s", strings.Join(render.DumpKinds, ", "), db.Kind))
		return
	}
	if body.Snapshot != "" && body.Snapshot != "latest" && !snapshotRe.MatchString(body.Snapshot) {
		httpErr(w, 422, errors.New("snapshot: latest or a snapshot ID"))
		return
	}
	if body.Snapshot != "" && db.Backup == nil {
		httpErr(w, 422, errors.New("the database has no backups"))
		return
	}
	if body.Database == db.Name {
		body.Database = ""
	}
	if body.Database != "" {
		if err := app.ValidInnerDB(db.Kind, db.Name, body.Database); err != nil {
			httpErr(w, 422, err)
			return
		}
		if len(db.Masking) > 0 && body.Masked == nil {
			httpErr(w, 422, fmt.Errorf("the masking rules do not cover the database %s: ask for an unmasked dump (masked: false, the project's admin)", body.Database))
			return
		}
	}
	masked, code, err := dumpMasked(db, body.Masked, who(r).roleIn(db.Project).Allows(auth.Admin))
	if err != nil {
		httpErr(w, code, err)
		return
	}
	ds, err := s.dumps(db.ID)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	now := time.Now().UTC()
	for _, d := range ds {
		s.refreshDump(db, d, now)
		if d.Status == "running" {
			httpErr(w, 409, fmt.Errorf("dump %s is still running", d.ID))
			return
		}
	}
	d := &dumpRec{ID: "dump-" + now.Format("20060102-150405") + "-" + randomHex(2), Source: "live", Status: "running",
		File: render.DumpFileOf(db.Kind, body.Database), By: who(r).Name, Created: now, Masked: masked, Database: body.Database}
	if body.Snapshot != "" {
		d.Source = body.Snapshot
	}
	note := "dump " + d.ID + " from " + d.Source
	if d.Database != "" {
		note += " of the database " + d.Database
	}
	if masked {
		note = "masked " + note
	} else if len(db.Masking) > 0 {
		note = "unmasked " + note
	}
	addAuditNote(r, note)
	snap := body.Snapshot
	job, err := render.DumpJob(db, d.ID, snap, masked, d.Database)
	if err != nil {
		httpErr(w, 422, err)
		return
	}
	if snap == "" || masked {
		// The live dump reads the database's password; a masked dump's
		// throwaway database starts with it too (from a backup, with a
		// password of its own: the real one is not needed).
		pw := randomHex(16)
		if snap == "" {
			if pw, err = s.store.DBPassword(db.ID); err != nil {
				httpErr(w, 500, err)
				return
			}
		}
		if err := s.store.PutVar(render.SystemNamespace, store.EnvPath(render.DumpJobID(db.ID)), map[string]string{"PASSWORD": pw}); err != nil {
			httpErr(w, 500, err)
			return
		}
	}
	s.purgeJob(render.DumpJobID(db.ID), sysW) // the previous one, ready or not
	if _, _, err := s.nomad.Jobs().Register(job, sysW); err != nil {
		httpErr(w, 502, err)
		return
	}
	for _, o := range ds { // its file went with the job
		if o.Status == "ready" {
			o.Status = "expired"
		}
	}
	if err := s.putDumps(db.ID, append(ds, d)); err != nil {
		httpErr(w, 500, err)
		return
	}
	writeJSON(w, d)
}

// dumpLink: POST /api/addons/{name}/dumps/{id}/link → {"url","expires"}.
func (s *Server) dumpLink(w http.ResponseWriter, r *http.Request) {
	db, ok := s.loadDB(w, r.PathValue("name"))
	if !ok {
		return
	}
	ds, err := s.dumps(db.ID)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	i := slices.IndexFunc(ds, func(d *dumpRec) bool { return d.ID == r.PathValue("id") })
	if i < 0 {
		httpErr(w, 404, errors.New("no such dump"))
		return
	}
	d, now := ds[i], time.Now().UTC()
	s.refreshDump(db, d, now)
	if d.Status != "ready" {
		s.putDumps(db.ID, ds)
		httpErr(w, 409, fmt.Errorf("the dump is %s", d.Status))
		return
	}
	d.Token, d.TokenExp = randomHex(24), now.Add(dumpLinkTTL)
	if err := s.putDumps(db.ID, ds); err != nil {
		httpErr(w, 500, err)
		return
	}
	addAuditNote(r, "download link for "+d.ID)
	writeJSON(w, map[string]any{"url": "/dl/dump/" + d.Token, "expires": d.TokenExp, "file": dumpName(db, d), "size": d.Size})
}

// deleteDump: DELETE /api/addons/{name}/dumps/{id} removes the job and file.
func (s *Server) deleteDump(w http.ResponseWriter, r *http.Request) {
	db, ok := s.loadDB(w, r.PathValue("name"))
	if !ok {
		return
	}
	ds, err := s.dumps(db.ID)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	i := slices.IndexFunc(ds, func(d *dumpRec) bool { return d.ID == r.PathValue("id") })
	if i < 0 {
		httpErr(w, 404, errors.New("no such dump"))
		return
	}
	if job, _, err := s.nomad.Jobs().Info(render.DumpJobID(db.ID), sysQ); err == nil && job.Meta["flotila.dump"] == ds[i].ID {
		if err := s.purgeJob(render.DumpJobID(db.ID), sysW); err != nil {
			httpErr(w, 502, err)
			return
		}
	}
	if err := s.putDumps(db.ID, slices.Delete(ds, i, i+1)); err != nil {
		httpErr(w, 500, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// dumpName is the download's file name: <db>[-<database>][-masked]-<time>.<ext>.
func dumpName(db *app.Database, d *dumpRec) string {
	_, ext, _ := strings.Cut(d.File, ".")
	ext = "." + ext
	name := strings.ReplaceAll(db.ID, app.Sep, "-")
	if d.Database != "" {
		name += "-" + d.Database
	}
	if d.Masked {
		name += "-masked"
	}
	return name + "-" + d.Created.Format("20060102-1504") + ext
}

// downloadDump: GET /dl/dump/{token}, without signing in: streams the
// file while the link is valid.
func (s *Server) downloadDump(w http.ResponseWriter, r *http.Request) {
	token := r.PathValue("token")
	if len(token) != 48 {
		httpErr(w, 404, errors.New("no such link"))
		return
	}
	metas, _, err := s.nomad.Variables().PrefixList(dumpsPrefix, &api.QueryOptions{AllowStale: true})
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	now := time.Now().UTC()
	for _, m := range metas {
		dbID := strings.TrimPrefix(m.Path, dumpsPrefix)
		ds, err := s.dumps(dbID)
		if err != nil {
			continue
		}
		for _, d := range ds {
			if d.Token == "" || d.Token != token {
				continue
			}
			if now.After(d.TokenExp) {
				httpErr(w, 410, errors.New("the link expired: ask for a new one"))
				return
			}
			db, err := s.store.GetDB(dbID)
			if err != nil {
				httpErr(w, 404, err)
				return
			}
			s.streamDump(w, r, db, d)
			return
		}
	}
	httpErr(w, 404, errors.New("no such link"))
}

func (s *Server) streamDump(w http.ResponseWriter, r *http.Request, db *app.Database, d *dumpRec) {
	al, _, err := s.nomad.Allocations().Info(d.Alloc, sysQ)
	if err != nil {
		httpErr(w, 410, errors.New("the dump is gone"))
		return
	}
	rc, err := s.nomad.AllocFS().Cat(al, "alloc/data/"+d.File, sysQ)
	if err != nil {
		httpErr(w, 410, fmt.Errorf("the dump is gone: %v", err))
		return
	}
	defer rc.Close()
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": dumpName(db, d)}))
	w.Header().Set("Cache-Control", "no-store")
	if d.Size > 0 {
		w.Header().Set("Content-Length", strconv.FormatInt(d.Size, 10))
	}
	n, err := io.Copy(w, rc)
	if err != nil {
		slog.Warn("dump download", "db", db.ID, "dump", d.ID, "err", err)
	}
	s.emit(store.Event{Time: time.Now().UTC(), Type: "audit", Project: db.Project, Name: db.ID, User: d.By,
		Method: r.Method, Path: "/dl/dump/…", Status: 200, Detail: fmt.Sprintf("downloaded %s (%d bytes)", d.ID, n)})
}
