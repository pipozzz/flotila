package server

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/render"
	"github.com/pipozzz/flotila/internal/store"
)

var snapRe = regexp.MustCompile(`^[0-9a-f]{8,64}$`)

type snapshot struct {
	ID      string    `json:"id"`
	ShortID string    `json:"short_id"`
	Time    time.Time `json:"time"`
	Tags    []string  `json:"tags"`
	// Original: the snapshot's first ID, once restic rewrote it (a tag
	// change); pins are recorded by it.
	Original string `json:"original,omitempty"`
	// Pinned: tagged flotila-pinned, kept by retention; Pin says who
	// pinned it and why (server/backuppins.go).
	Pinned bool `json:"pinned,omitempty"`
	// PreRestore: the tables a table restore replaced, backed up first
	// (tag pre-restore--<db>, server/tablerestore.go).
	PreRestore bool             `json:"pre_restore,omitempty"`
	Pin        *store.BackupPin `json:"pin,omitempty"`
	Node       string           `json:"node,omitempty"` // where the backup ran
	// Service: whose volumes the snapshot holds (backup kind volumes).
	Service string `json:"service,omitempty"`
	// Size: the bytes backed up (restic 0.17+ records it in the summary).
	Size    int64 `json:"size,omitempty"`
	Summary *struct {
		Bytes int64 `json:"total_bytes_processed"`
	} `json:"summary,omitempty"`
}

// listBackups returns the snapshots of a database (or of ?from=<other db
// of the same kind>, for cloning).
func (s *Server) listBackups(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	d, ok := s.loadDB(w, name)
	if !ok {
		return
	}
	from := r.URL.Query().Get("from")
	if repo := r.URL.Query().Get("repo"); repo == "copy" {
		if from != "" {
			httpErr(w, 422, errors.New("repo=copy lists this database's own copies (no from)"))
			return
		}
		s.copySnapshots(w, name)
		return
	} else if repo != "" {
		httpErr(w, 422, errors.New(`repo: "copy" (the second repository) or empty`))
		return
	}
	if from == "" {
		from = name
	} else if src, err := s.store.GetDB(from); err != nil || src.Kind != d.Kind || !who(r).sees(src.Project) {
		httpErr(w, 422, fmt.Errorf("from: no %s database %q", d.Kind, from))
		return
	}
	// With the backups taken before restores into it.
	snaps, code, err := s.listSnapshots(from, from, render.PreRestoreTag(from))
	if err != nil {
		httpErr(w, code, err)
		return
	}
	writeJSON(w, s.withPins(from, "", snaps))
}

func (s *Server) listAppBackups(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.loadApp(w, r.PathValue("name")); ok {
		s.snapshots(w, r.PathValue("name"))
	}
}

// snapshots runs a one-shot restic job and writes the snapshots tagged
// name, with their pins.
func (s *Server) snapshots(w http.ResponseWriter, from string) {
	snaps, code, err := s.listSnapshots(from)
	if err != nil {
		httpErr(w, code, err)
		return
	}
	writeJSON(w, s.withPins(from, "", snaps))
}

// listSnapshots lists the snapshots tagged name (or any of tags), newest
// first; none when the repository does not exist yet. code is the HTTP
// status for err.
func (s *Server) listSnapshots(name string, tags ...string) ([]snapshot, int, error) {
	return s.listSnapshotsJob(render.SnapshotsJobID(name), func(req string) *api.Job { return render.SnapshotsJob(name, req, tags...) })
}

// listSnapshotsJob runs the listing job mk renders (ID id) once.
func (s *Server) listSnapshotsJob(id string, mk func(req string) *api.Job) ([]snapshot, int, error) {
	req := newBuildID()
	if _, _, err := s.nomad.Jobs().Register(mk(req), sysW); err != nil {
		return nil, 502, err
	}
	al, err := s.waitOneShot(id, "flotila.req", req, 90*time.Second)
	if err != nil {
		return nil, 504, err
	}
	out, lerr := s.allocLogs(al, "restic", "stdout")
	if errors.Is(lerr, errAllocGone) {
		return nil, 502, fmt.Errorf("reading the listing job's output: %v (Nomad removes finished allocations at once on a node whose disk is over its gc_disk_usage_threshold: free space, or run bootstrap.sh again to raise it to 90%%)", lerr)
	}
	if al.ClientStatus != "complete" || failed(al) {
		msg, _ := s.allocLogs(al, "restic", "stderr")
		if strings.Contains(msg, "Is there a repository at the following location") || strings.Contains(msg, "repository does not exist") {
			return []snapshot{}, 200, nil // no backup has run yet
		}
		return nil, 502, fmt.Errorf("restic: %s", lastLines(msg, 5))
	}
	snaps := []snapshot{}
	if err := json.Unmarshal(bytes.TrimSpace([]byte(out)), &snaps); err != nil {
		return nil, 502, fmt.Errorf("restic output: %w", err)
	}
	for i := range snaps {
		if snaps[i].Summary != nil {
			snaps[i].Size, snaps[i].Summary = snaps[i].Summary.Bytes, nil
		}
		for _, t := range snaps[i].Tags {
			if t == render.PinTag {
				snaps[i].Pinned = true
			}
			if strings.HasPrefix(t, render.PreRestoreTag("")) {
				snaps[i].PreRestore = true
			}
			if n, ok := strings.CutPrefix(t, render.NodeTag); ok {
				snaps[i].Node = n
			}
			if n, ok := strings.CutPrefix(t, render.ServiceTag); ok {
				snaps[i].Service = n
			}
		}
	}
	sort.Slice(snaps, func(i, j int) bool { return snaps[i].Time.After(snaps[j].Time) })
	return snaps, 200, nil
}

type restoreReq struct {
	Snapshot string `json:"snapshot"`
	Node     string `json:"node"`    // volume backups: the snapshot's node
	Service  string `json:"service"` // backup kind volumes: the service to restore
	Repo     string `json:"repo"`    // databases: "copy" restores from the second repository
	// Mask (databases): run the masking rules of From (default this
	// database) on it after the restore (a clone into a less protected
	// place).
	Mask bool `json:"mask"`
	// SkipBackup (databases): do not store the current data first.
	SkipBackup bool   `json:"skip_backup"`
	From       string `json:"from"`
	// Tables (databases): restore only these (server/tablerestore.go);
	// Target "rename" (default) or "original", Replace their rows.
	Tables  []string `json:"tables"`
	Target  string   `json:"target"`
	Replace bool     `json:"replace"`
	// Database (with Tables): one inside the add-on; "": its main one.
	Database string `json:"database"`
}

// restoreBody parses the request and refuses a second restore in flight.
func (s *Server) restoreBody(w http.ResponseWriter, r *http.Request, name string) (restoreReq, bool) {
	var body restoreReq
	if err := json.NewDecoder(io.LimitReader(r.Body, 16384)).Decode(&body); err != nil || !snapRe.MatchString(body.Snapshot) {
		httpErr(w, 400, errors.New(`body must be {"snapshot": "<restic snapshot id>"}`))
		return body, false
	}
	if body.Repo != "" && body.Repo != "copy" {
		httpErr(w, 422, errors.New(`repo: "copy" (the second repository) or empty`))
		return body, false
	}
	if cur, _ := s.restoreState(name); cur != nil && (cur.Status == "running" || cur.Status == "queued" && time.Since(cur.submitted) < 5*time.Minute) {
		httpErr(w, 409, fmt.Errorf("restore %s is still running", cur.ID))
		return body, false
	}
	return body, true
}

// startRestore stores the job's secrets and registers it.
func (s *Server) startRestore(w http.ResponseWriter, name, snapshot string, secrets map[string]string, job func(id string) *api.Job) {
	id, code, err := s.beginRestore(name, snapshot, secrets, job)
	if err != nil {
		httpErr(w, code, err)
		return
	}
	writeJSON(w, map[string]string{"name": name, "restore_id": id})
}

// beginRestore is startRestore without the response: the restore's ID, or
// the HTTP status for err.
func (s *Server) beginRestore(name, snapshot string, secrets map[string]string, job func(id string) *api.Job) (string, int, error) {
	if err := s.store.PutVar(render.SystemNamespace, store.EnvPath(render.RestoreJobID(name)), secrets); err != nil {
		return "", 500, err
	}
	id := newBuildID()
	// The loop gives the apps' users their rights again when it ends
	// (dbusers.go): a restored table is a new one.
	if err := s.noteRestore(name, id); err != nil {
		return "", 500, err
	}
	if _, _, err := s.nomad.Jobs().Register(job(id), sysW); err != nil {
		return "", 502, err
	}
	slog.Info("restore started", "name", name, "snapshot", snapshot, "restore", id)
	s.resetBackupStats(name, "restore") // the data changed: earlier backups are no baseline
	return id, 200, nil
}

// restoreDB starts a restore of a snapshot into the running database.
func (s *Server) restoreDB(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	d, ok := s.loadDB(w, name)
	if !ok {
		return
	}
	if app.Kinds[d.Kind].NoBackup {
		httpErr(w, 422, fmt.Errorf("%s has no backups to restore", d.Kind))
		return
	}
	body, ok := s.restoreBody(w, r, name)
	if !ok {
		return
	}
	if len(body.Tables) > 0 || body.Target != "" || body.Replace {
		s.restoreTables(w, r, d, body)
		return
	}
	// The restore finds the database through its passing service: a database
	// that is (re)starting would leave it without an address.
	if !s.dbHealthy(name) {
		httpErr(w, 409, fmt.Errorf("database %s is not running and healthy yet; restore once it is", name))
		return
	}
	pw, err := s.store.DBPassword(name)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	secrets := map[string]string{"PASSWORD": pw}
	if body.Repo == "copy" {
		if secrets, err = s.withCopyKeys(secrets); err != nil {
			httpErr(w, 409, err)
			return
		}
		secrets["FLOTILA_REPO_COPY"] = "1"
	}
	from := cmpOr(body.From, name)
	if body.Mask {
		src, err := s.store.GetDB(from)
		if err != nil || !who(r).sees(src.Project) {
			httpErr(w, 422, fmt.Errorf("from: no database %s", from))
			return
		}
		if len(src.Masking) == 0 {
			httpErr(w, 422, fmt.Errorf("mask: %s has no masking rules", from))
			return
		}
		if src.Kind != d.Kind {
			httpErr(w, 422, fmt.Errorf("mask: %s is %s, this database %s", from, src.Kind, d.Kind))
			return
		}
	}
	id, code, err := s.beginRestore(name, body.Snapshot, secrets,
		func(id string) *api.Job { return render.RestoreJob(d, id, body.Snapshot, body.Mask, !body.SkipBackup) })
	if err != nil {
		httpErr(w, code, err)
		return
	}
	if body.Mask {
		// The preview data loop follows it and masks it when it ends.
		now := time.Now().UTC()
		rec := &store.PreviewData{DB: name, Source: from, Mode: app.PreviewDataBackup, Status: "restoring", Started: now,
			RestoreID: id, Snapshot: body.Snapshot, Clone: true}
		if old, err := s.store.GetPreviewData(name); err == nil {
			rec.Index = old.Index
		}
		if err := s.store.PutPreviewData(rec); err != nil {
			httpErr(w, 500, fmt.Errorf("the restore %s runs, but its masking was not recorded: %w", id, err))
			return
		}
	}
	out := map[string]any{"name": name, "restore_id": id, "masked": body.Mask}
	if !body.SkipBackup {
		out["pre_restore_tag"] = render.PreRestoreTag(name)
	}
	writeJSON(w, out)
}

// dbHealthy: a running allocation of the database passed its health check.
func (s *Server) dbHealthy(name string) bool {
	allocs, _, err := s.nomad.Jobs().Allocations(name, false, nil)
	if err != nil {
		return false
	}
	for _, a := range allocs {
		if a.ClientStatus == api.AllocClientStatusRunning && a.DesiredStatus == api.AllocDesiredStatusRun &&
			a.DeploymentStatus != nil && a.DeploymentStatus.Healthy != nil && *a.DeploymentStatus.Healthy {
			return true
		}
	}
	return false
}

var nodeRe = regexp.MustCompile(`^[A-Za-z0-9._-]{1,128}$`)

// restoreApp restores the app's own backup (external postgres or host path).
func (s *Server) restoreApp(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	a, ok := s.loadApp(w, name)
	if !ok {
		return
	}
	if a.Backup == nil {
		httpErr(w, 422, errors.New("the app has no backup configured, so there is nowhere to restore to"))
		return
	}
	body, ok := s.restoreBody(w, r, name)
	if !ok {
		return
	}
	if a.Backup.Kind == app.BackupVolumes {
		s.restoreVolumes(w, r, a, body)
		return
	}
	secrets := map[string]string{"SOURCE": a.Backup.Source}
	if a.Backup.Kind == "volume" {
		if !nodeRe.MatchString(body.Node) {
			httpErr(w, 422, errors.New("node: a host path is restored on the node the backup ran on; this backup does not record one (made by an older flotila), so pass \"node\""))
			return
		}
		secrets = map[string]string{"SOURCE": "-"}
	}
	s.startRestore(w, name, body.Snapshot, secrets,
		func(id string) *api.Job { return render.AppRestoreJob(a, id, body.Snapshot, body.Node) })
}

func (s *Server) loadApp(w http.ResponseWriter, name string) (*app.App, bool) {
	a, err := s.store.Get(name)
	if errors.Is(err, store.ErrNotFound) {
		httpErr(w, 404, err)
		return nil, false
	} else if err != nil {
		httpErr(w, 500, err)
		return nil, false
	}
	return a, true
}

type restoreView struct {
	ID       string `json:"id"`
	Snapshot string `json:"snapshot"`
	Status   string `json:"status"` // queued | running | succeeded | failed
	Logs     string `json:"logs,omitempty"`
	// Tables: a table restore's tables (as in the backup).
	Tables []string `json:"tables,omitempty"`

	submitted time.Time
}

// getRestore reports the latest restore with its logs.
func (s *Server) getRestore(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	v, al := s.restoreState(name)
	if v == nil {
		writeJSON(w, map[string]any{})
		return
	}
	if al != nil {
		var b strings.Builder
		for _, t := range []string{"fetch", "predump", "presave", "restore"} {
			for _, typ := range []string{"stdout", "stderr"} {
				if txt, _ := s.allocLogs(al, t, typ); strings.TrimSpace(txt) != "" {
					fmt.Fprintf(&b, "── %s %s\n%s\n", t, typ, strings.TrimRight(txt, "\n"))
				}
			}
		}
		v.Logs = b.String()
	}
	writeJSON(w, v)
}

func (s *Server) restoreState(name string) (*restoreView, *api.AllocationListStub) {
	jobID := render.RestoreJobID(name)
	job, _, err := s.nomad.Jobs().Info(jobID, sysQ)
	if err != nil || job.Version == nil {
		return nil, nil
	}
	v := &restoreView{ID: job.Meta["flotila.restore"], Snapshot: job.Meta["flotila.snapshot"], Status: "queued"}
	if t := job.Meta["flotila.tables"]; t != "" {
		v.Tables = strings.Split(t, ",")
	}
	if job.SubmitTime != nil {
		v.submitted = time.Unix(0, *job.SubmitTime)
	}
	allocs, _, _ := s.nomad.Jobs().Allocations(jobID, true, sysQ)
	for _, al := range allocs {
		if al.JobVersion != *job.Version {
			continue
		}
		switch {
		case al.ClientStatus == "pending" || al.ClientStatus == "running":
			v.Status = "running"
		case al.ClientStatus == "complete" && !failed(al):
			v.Status = "succeeded"
		default:
			v.Status = "failed"
		}
		return v, al
	}
	return v, nil
}

func failed(al *api.AllocationListStub) bool {
	for _, ts := range al.TaskStates {
		if ts != nil && ts.Failed {
			return true
		}
	}
	return al.ClientStatus == "failed" || al.ClientStatus == "lost"
}

// waitOneShot waits for the alloc of the job version carrying meta[key]=val
// to finish.
func (s *Server) waitOneShot(jobID, key, val string, timeout time.Duration) (*api.AllocationListStub, error) {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		time.Sleep(time.Second)
		job, _, err := s.nomad.Jobs().Info(jobID, sysQ)
		if err != nil || job.Meta[key] != val {
			continue
		}
		allocs, _, err := s.nomad.Jobs().Allocations(jobID, true, sysQ)
		if err != nil {
			continue
		}
		for _, al := range allocs {
			if al.JobVersion == *job.Version && (al.ClientStatus == "complete" || al.ClientStatus == "failed" || al.ClientStatus == "lost") {
				return al, nil
			}
		}
	}
	if why := s.waitsForRoom(jobID); why != "" {
		return nil, errors.New("the job that reads the backup repository is " + why)
	}
	return nil, errors.New("timed out waiting for restic")
}

// allocLogs reads a task's log file (first rotation, up to 1 MiB). Reading
// the file is instant; the streaming logs API waits on empty streams.
func (s *Server) allocLogs(stub *api.AllocationListStub, task, typ string) (string, error) {
	alloc, _, err := s.nomad.Allocations().Info(stub.ID, sysQ)
	if err != nil {
		return "", err
	}
	rc, err := s.nomad.AllocFS().Cat(alloc, fmt.Sprintf("alloc/logs/%s.%s.0", task, typ), sysQ)
	if err != nil {
		return "", err
	}
	defer rc.Close()
	b, err := io.ReadAll(io.LimitReader(rc, 1<<20))
	// A task that never started has no log file; Nomad answers with the
	// stat error as the body.
	if bytes.HasPrefix(b, []byte("stat ")) && bytes.Contains(b, []byte("no such file or directory")) {
		return "", err
	}
	// The client already removed the finished allocation (its disk over
	// gc_disk_usage_threshold): the body is the error, never the output.
	if bytes.Contains(b, []byte("not found on client")) && bytes.HasPrefix(bytes.TrimSpace(b), []byte("state for allocation")) {
		return "", fmt.Errorf("%w: %s", errAllocGone, bytes.TrimSpace(b))
	}
	return string(b), err
}

// errAllocGone: a finished allocation's files are gone from its node.
var errAllocGone = errors.New("the allocation's files are gone from its node")

func (s *Server) loadDB(w http.ResponseWriter, name string) (*app.Database, bool) {
	d, err := s.store.GetDB(name)
	if errors.Is(err, store.ErrNotFound) {
		httpErr(w, 404, err)
		return nil, false
	} else if err != nil {
		httpErr(w, 500, err)
		return nil, false
	}
	return d, true
}

func lastLines(s string, n int) string {
	l := strings.Split(strings.TrimSpace(s), "\n")
	if len(l) > n {
		l = l[len(l)-n:]
	}
	return strings.Join(l, " | ")
}
