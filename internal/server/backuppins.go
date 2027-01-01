package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/render"
	"github.com/pipozzz/flotila/internal/store"
)

// Pinned backups: a snapshot pinned with a note carries the restic tag
// flotila-pinned, and every scheduled forget keeps it (--keep-tag). The
// note and who pinned it live in flotila/backup-pins/<name>. A manual
// backup can be pinned when it starts: the reconcile loop tags its
// snapshots (in both repositories) when the backup job ends.

// pinClaimFor: how long a replica holds a pending pin it works on.
const pinClaimFor = 10 * time.Minute

// pendingPinMax: a pinned backup still not finished after this is given up.
const pendingPinMax = 12 * time.Hour

// pinTarget is what a pin route is about: a database or an app with
// volume backups.
type pinTarget struct {
	name    string
	project string
	copy    bool // its backups go to the second repository too
}

// loadPinTarget loads the database or app of a backups route and checks
// that it has backups.
func (s *Server) loadPinTarget(w http.ResponseWriter, r *http.Request) (pinTarget, bool) {
	name := r.PathValue("name")
	if strings.HasPrefix(r.URL.Path, "/api/apps/") {
		a, ok := s.loadApp(w, name)
		if !ok {
			return pinTarget{}, false
		}
		if a.Backup == nil {
			httpErr(w, 422, errors.New("the app has no backups yet: turn them on in its settings (backup.schedule)"))
			return pinTarget{}, false
		}
		return pinTarget{name: a.ID, project: a.Project}, true
	}
	d, ok := s.loadDB(w, name)
	if !ok {
		return pinTarget{}, false
	}
	if d.Backup == nil || app.Kinds[d.Kind].NoBackup {
		httpErr(w, 422, errors.New(`backups of this add-on are off: turn them on on its Backups tab, or with backup: {schedule: "0 3 * * *"} in flotila.yaml`))
		return pinTarget{}, false
	}
	return pinTarget{name: d.ID, project: d.Project, copy: d.Backup.Copy}, true
}

// maxPinned is the project's limit per database or app and repository.
func (s *Server) maxPinned(project string) int {
	p, err := s.store.GetProject(project)
	if err != nil {
		return app.DefaultMaxPinned
	}
	return p.MaxPinned()
}

// withPins adds the recorded pins to a listing of name's snapshots in
// repo ("" or "copy").
func (s *Server) withPins(name, repo string, snaps []snapshot) []snapshot {
	rec, err := s.store.GetPins(name)
	if err != nil {
		return snaps
	}
	return annotatePins(snaps, rec, repo)
}

func annotatePins(snaps []snapshot, rec *store.BackupPins, repo string) []snapshot {
	for i := range snaps {
		if j := rec.Find(repo, snapKey(snaps[i])); j >= 0 {
			p := rec.Pins[j]
			snaps[i].Pin = &p
		}
	}
	return snaps
}

// snapKey is the ID a pin is recorded by: the snapshot's first ID.
func snapKey(sn snapshot) string { return cmpOr(sn.Original, sn.ID) }

// findSnapshot picks the snapshot an ID (full, short or a prefix of at
// least 8) names.
func findSnapshot(snaps []snapshot, id string) (snapshot, bool) {
	for _, sn := range snaps {
		if sn.ID == id || sn.Original == id || sn.ShortID == id || len(id) >= 8 && strings.HasPrefix(sn.ID, id) {
			return sn, true
		}
	}
	return snapshot{}, false
}

type pinsView struct {
	Pins    []store.BackupPin  `json:"pins"`
	Pending []store.PendingPin `json:"pending"`
	Max     int                `json:"max"`
	Error   string             `json:"error,omitempty"`
}

// getPins: GET /api/{dbs,apps}/{name}/backups/pins, the pins recorded,
// pinned backups still running and the project's limit.
func (s *Server) getPins(w http.ResponseWriter, r *http.Request) {
	t, ok := s.loadPinTarget(w, r)
	if !ok {
		return
	}
	rec, err := s.store.GetPins(t.name)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	v := pinsView{Pins: rec.Pins, Pending: rec.Pending, Max: s.maxPinned(t.project), Error: rec.Error}
	if v.Pins == nil {
		v.Pins = []store.BackupPin{}
	}
	if v.Pending == nil {
		v.Pending = []store.PendingPin{}
	}
	for i := range v.Pending {
		v.Pending[i].Claim, v.Pending[i].ClaimUntil = "", time.Time{}
	}
	writeJSON(w, v)
}

type pinReq struct {
	Note string `json:"note"`
	Repo string `json:"repo"` // "" the first repository, "copy" the second
}

// pinBackup: POST /api/{dbs,apps}/{name}/backups/{snapshot}/pin tags the
// snapshot and records the note; pinning a pinned one changes its note.
func (s *Server) pinBackup(w http.ResponseWriter, r *http.Request) {
	t, ok := s.loadPinTarget(w, r)
	if !ok {
		return
	}
	var body pinReq
	if err := json.NewDecoder(io.LimitReader(r.Body, 8192)).Decode(&body); err != nil && !errors.Is(err, io.EOF) {
		httpErr(w, 400, err)
		return
	}
	note, err := app.CleanPinNote(body.Note)
	if err != nil {
		httpErr(w, 422, err)
		return
	}
	snaps, ok := s.pinListing(w, t, r.PathValue("snapshot"), body.Repo)
	if !ok {
		return
	}
	sn, _ := findSnapshot(snaps, r.PathValue("snapshot"))
	key := snapKey(sn)
	rec, err := s.store.GetPins(t.name)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	if max := s.maxPinned(t.project); rec.Find(body.Repo, key) < 0 && rec.Count(body.Repo) >= max {
		httpErr(w, 409, fmt.Errorf("%s has %d pinned snapshots, the project's limit (backups.max_pinned); unpin one first", t.name, max))
		return
	}
	if !sn.Pinned {
		ids, copyIDs := []string{sn.ID}, []string(nil)
		if body.Repo == "copy" {
			ids, copyIDs = nil, ids
		}
		if code, err := s.runPinJob(t.name, true, ids, copyIDs); err != nil {
			httpErr(w, code, err)
			return
		}
	}
	pin := store.BackupPin{Snapshot: key, Repo: body.Repo, Note: note, By: who(r).Name, At: time.Now().UTC()}
	if _, err := s.store.UpdatePins(t.name, func(b *store.BackupPins) error {
		if i := b.Find(body.Repo, key); i >= 0 {
			b.Pins[i] = pin
		} else {
			b.Pins = append(b.Pins, pin)
		}
		return nil
	}); err != nil {
		httpErr(w, 500, fmt.Errorf("the snapshot is pinned, but its note was not recorded: %w", err))
		return
	}
	// A backup job registered before pins existed forgets without
	// --keep-tag: render it as this release does.
	s.rerenderOwner(t.name)
	writeJSON(w, pin)
}

// unpinBackup: DELETE /api/{dbs,apps}/{name}/backups/{snapshot}/pin
// removes the tag (the next forget applies the retention to it) and the
// record. ?repo=copy: in the second repository.
func (s *Server) unpinBackup(w http.ResponseWriter, r *http.Request) {
	t, ok := s.loadPinTarget(w, r)
	if !ok {
		return
	}
	repo, id := r.URL.Query().Get("repo"), r.PathValue("snapshot")
	snaps, ok := s.pinListing(w, t, "", repo)
	if !ok {
		return
	}
	key := id
	if sn, found := findSnapshot(snaps, id); found {
		key = snapKey(sn)
		if sn.Pinned {
			ids, copyIDs := []string{sn.ID}, []string(nil)
			if repo == "copy" {
				ids, copyIDs = nil, ids
			}
			if code, err := s.runPinJob(t.name, false, ids, copyIDs); err != nil {
				httpErr(w, code, err)
				return
			}
		}
	} else {
		// Gone from the repository: only its record is left to remove.
		rec, err := s.store.GetPins(t.name)
		if err != nil {
			httpErr(w, 500, err)
			return
		}
		if rec.Find(repo, id) < 0 {
			httpErr(w, 404, fmt.Errorf("no snapshot %s of %s", id, t.name))
			return
		}
	}
	if _, err := s.store.UpdatePins(t.name, func(b *store.BackupPins) error {
		i := b.Find(repo, key)
		if i < 0 {
			return store.ErrNoChange
		}
		b.Pins = slices.Delete(b.Pins, i, i+1)
		return nil
	}); err != nil {
		httpErr(w, 500, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// pinListing checks the request's snapshot ID and repository and lists
// the snapshots there (id empty: only the repository is checked).
func (s *Server) pinListing(w http.ResponseWriter, t pinTarget, id, repo string) ([]snapshot, bool) {
	if !snapRe.MatchString(cmpOr(id, "00000000")) {
		httpErr(w, 400, errors.New("snapshot: a restic snapshot ID"))
		return nil, false
	}
	var snaps []snapshot
	var code int
	var err error
	switch repo {
	case "":
		snaps, code, err = s.listSnapshots(t.name)
	case "copy":
		if !t.copy {
			httpErr(w, 422, fmt.Errorf("repo: %s does not copy its backups to the second repository", t.name))
			return nil, false
		}
		snaps, code, err = s.listCopySnapshots(t.name)
	default:
		httpErr(w, 422, errors.New(`repo: "copy" (the second repository) or empty`))
		return nil, false
	}
	if err != nil {
		httpErr(w, code, err)
		return nil, false
	}
	if id != "" {
		if _, ok := findSnapshot(snaps, id); !ok {
			httpErr(w, 404, fmt.Errorf("no snapshot %s of %s", id, t.name))
			return nil, false
		}
	}
	return snaps, true
}

// runPinJob tags (add) or untags snapshots and waits for it; code is the
// HTTP status for err.
func (s *Server) runPinJob(name string, add bool, ids, copyIDs []string) (int, error) {
	if len(ids) == 0 && len(copyIDs) == 0 {
		return 200, nil
	}
	if len(copyIDs) > 0 {
		vars, err := s.withCopyKeys(nil)
		if err != nil {
			return 409, err
		}
		if err := s.store.PutVar(render.SystemNamespace, store.EnvPath(render.PinJobID(name)), vars); err != nil {
			return 500, err
		}
	}
	req := newBuildID()
	if _, _, err := s.nomad.Jobs().Register(render.PinJob(name, req, add, ids, copyIDs), sysW); err != nil {
		return 502, err
	}
	al, err := s.waitOneShot(render.PinJobID(name), "flotila.req", req, 3*time.Minute)
	if err != nil {
		return 504, err
	}
	if al.ClientStatus != "complete" || failed(al) {
		msg, _ := s.allocLogs(al, "restic", "stderr")
		return 502, fmt.Errorf("restic tag: %s", lastLines(msg, 5))
	}
	return 200, nil
}

// pinOnStart is the optional body of POST /api/{dbs,apps}/{name}/backups.
type pinOnStart struct {
	Pin  bool   `json:"pin"`
	Note string `json:"note"`
}

// readPinOnStart parses the body (empty: no pin) and checks the limit.
func (s *Server) readPinOnStart(w http.ResponseWriter, r *http.Request, name, project string) (pinOnStart, bool) {
	var body pinOnStart
	if err := json.NewDecoder(io.LimitReader(r.Body, 8192)).Decode(&body); err != nil && !errors.Is(err, io.EOF) {
		httpErr(w, 400, err)
		return body, false
	}
	if !body.Pin {
		return body, true
	}
	note, err := app.CleanPinNote(body.Note)
	if err != nil {
		httpErr(w, 422, err)
		return body, false
	}
	body.Note = note
	rec, err := s.store.GetPins(name)
	if err != nil {
		httpErr(w, 500, err)
		return body, false
	}
	if max := s.maxPinned(project); rec.Count("") >= max {
		httpErr(w, 409, fmt.Errorf("%s has %d pinned snapshots, the project's limit (backups.max_pinned); unpin one first", name, max))
		return body, false
	}
	return body, true
}

// startBackup forces the periodic backup job; with a pin, the run's job
// is recorded so its snapshots get pinned when it ends.
func (s *Server) startBackup(w http.ResponseWriter, r *http.Request, name string, body pinOnStart, copy bool) {
	eval, _, err := s.nomad.Jobs().PeriodicForce(render.BackupJobID(name), sysW)
	if err != nil {
		httpErr(w, 502, err)
		return
	}
	ev, _, err := s.nomad.Evaluations().Info(eval, sysQ)
	if !body.Pin {
		out := map[string]string{"eval_id": eval}
		if err == nil {
			out["job"] = ev.JobID // GET …/backups/status?run= follows it
		}
		writeJSON(w, out)
		return
	}
	if err != nil {
		httpErr(w, 502, fmt.Errorf("the backup runs, but it cannot be pinned: %w", err))
		return
	}
	p := store.PendingPin{Job: ev.JobID, Note: body.Note, By: who(r).Name, At: time.Now().UTC(), Copy: copy}
	if _, err := s.store.UpdatePins(name, func(b *store.BackupPins) error {
		b.Pending = append(b.Pending, p)
		b.Error = ""
		return nil
	}); err != nil {
		httpErr(w, 500, fmt.Errorf("the backup runs, but it cannot be pinned: %w", err))
		return
	}
	writeJSON(w, map[string]any{"eval_id": eval, "job": ev.JobID, "pin": true})
}

// removePins drops a deleted database's or app's pin records and job.
func (s *Server) removePins(name string) {
	s.purgeJob(render.PinJobID(name), sysW)
	s.store.PutVar(render.SystemNamespace, store.EnvPath(render.PinJobID(name)), nil)
	if err := s.store.DeletePins(name); err != nil {
		slog.Warn("delete: pinned backups", "name", name, "err", err)
	}
}

// reconcilePins pins the snapshots of pinned backups that ended (in the
// reconcile loop; each pending backup is claimed check-and-set, then
// pinned in the background, since listing and tagging run restic jobs).
func (s *Server) reconcilePins() {
	if s.writable() != nil {
		return
	}
	names, err := s.store.PinsWithPending()
	if err != nil {
		return
	}
	now := time.Now().UTC()
	for _, name := range names {
		rec, err := s.store.GetPins(name)
		if err != nil {
			continue
		}
		for _, p := range rec.Pending {
			if p.Claim != "" && now.Before(p.ClaimUntil) {
				continue
			}
			job, _, err := s.nomad.Jobs().Info(p.Job, sysQ)
			switch {
			case isNotFound(err) || now.Sub(p.At) > pendingPinMax:
				s.endPendingPin(name, p.Job, nil, fmt.Sprintf("the pinned backup of %s did not finish; nothing was pinned", p.At.Format(time.RFC3339)))
				continue
			case err != nil || job.Status == nil || *job.Status != "dead":
				continue // still running
			}
			claimed := false
			s.store.UpdatePins(name, func(b *store.BackupPins) error {
				for i := range b.Pending {
					q := &b.Pending[i]
					if q.Job == p.Job && (q.Claim == "" || now.After(q.ClaimUntil)) {
						q.Claim, q.ClaimUntil, claimed = replicaID, now.Add(pinClaimFor), true
						return nil
					}
				}
				return store.ErrNoChange
			})
			if claimed {
				go s.finishPendingPin(name, p)
			}
		}
	}
}

// finishPendingPin tags the snapshots a finished backup run made: those
// of name taken between its allocations' start and end, in the second
// repository too when the backup copies there.
func (s *Server) finishPendingPin(name string, p store.PendingPin) {
	allocs, _, err := s.nomad.Jobs().Allocations(p.Job, true, sysQ)
	if err != nil {
		return // claimed: tried again when the claim runs out
	}
	var from, to time.Time
	for _, al := range allocs {
		if al.ClientStatus != "complete" || failed(al) {
			s.endPendingPin(name, p.Job, nil, fmt.Sprintf("the pinned backup of %s failed; nothing was pinned", p.At.Format(time.RFC3339)))
			return
		}
		start, end := time.Unix(0, al.CreateTime), time.Unix(0, al.ModifyTime)
		if from.IsZero() || start.Before(from) {
			from = start
		}
		if end.After(to) {
			to = end
		}
	}
	if len(allocs) == 0 {
		s.endPendingPin(name, p.Job, nil, fmt.Sprintf("the pinned backup of %s did not run; nothing was pinned", p.At.Format(time.RFC3339)))
		return
	}
	in := func(snaps []snapshot) []snapshot {
		var out []snapshot
		for _, sn := range snaps {
			if !sn.Time.Before(from.Add(-time.Minute)) && !sn.Time.After(to.Add(time.Minute)) {
				out = append(out, sn)
			}
		}
		return out
	}
	snaps, _, err := s.listSnapshots(name)
	if err != nil {
		slog.Warn("pinned backup: list snapshots", "name", name, "err", err)
		return
	}
	mine := in(snaps)
	var copies []snapshot
	if p.Copy {
		if cs, _, err := s.listCopySnapshots(name); err == nil {
			copies = in(cs)
		} else {
			slog.Warn("pinned backup: list the second repository", "name", name, "err", err)
		}
	}
	if len(mine) == 0 {
		s.endPendingPin(name, p.Job, nil, fmt.Sprintf("the pinned backup of %s made no snapshot; nothing was pinned", p.At.Format(time.RFC3339)))
		return
	}
	var ids, copyIDs []string
	var pins []store.BackupPin
	now := time.Now().UTC()
	for _, sn := range mine {
		ids = append(ids, sn.ID)
		pins = append(pins, store.BackupPin{Snapshot: snapKey(sn), Note: p.Note, By: p.By, At: now})
	}
	for _, sn := range copies {
		copyIDs = append(copyIDs, sn.ID)
		pins = append(pins, store.BackupPin{Snapshot: snapKey(sn), Repo: "copy", Note: p.Note, By: p.By, At: now})
	}
	if _, err := s.runPinJob(name, true, ids, copyIDs); err != nil {
		slog.Warn("pinned backup: tag", "name", name, "err", err)
		return // tried again when the claim runs out
	}
	s.endPendingPin(name, p.Job, pins, "")
	slog.Info("pinned backup: pinned", "name", name, "snapshots", len(pins))
}

// endPendingPin removes a pending backup and adds its pins (or records
// why there are none).
func (s *Server) endPendingPin(name, job string, pins []store.BackupPin, msg string) {
	if _, err := s.store.UpdatePins(name, func(b *store.BackupPins) error {
		i := slices.IndexFunc(b.Pending, func(q store.PendingPin) bool { return q.Job == job })
		if i < 0 {
			return store.ErrNoChange
		}
		b.Pending = slices.Delete(b.Pending, i, i+1)
		for _, p := range pins {
			if j := b.Find(p.Repo, p.Snapshot); j >= 0 {
				b.Pins[j] = p
			} else {
				b.Pins = append(b.Pins, p)
			}
		}
		b.Error = msg
		return nil
	}); err != nil {
		slog.Warn("pinned backup: record", "name", name, "err", err)
	}
	if msg != "" {
		slog.Warn("pinned backup", "name", name, "err", msg)
	}
}
