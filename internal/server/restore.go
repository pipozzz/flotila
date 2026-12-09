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
}

// listBackups runs a one-shot restic job and returns the snapshots tagged
// with the database name (or ?from=<other db>, for cloning).
func (s *Server) listBackups(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	d, ok := s.loadDB(w, name)
	if !ok {
		return
	}
	from := r.URL.Query().Get("from")
	if from == "" {
		from = name
	} else if src, err := s.store.GetDB(from); err != nil || src.Kind != d.Kind {
		httpErr(w, 422, fmt.Errorf("from: no %s database %q", d.Kind, from))
		return
	}
	req := newBuildID()
	if _, _, err := s.nomad.Jobs().Register(render.SnapshotsJob(from, req), sysW); err != nil {
		httpErr(w, 502, err)
		return
	}
	al, err := s.waitOneShot(render.SnapshotsJobID(from), "flotila.req", req, 90*time.Second)
	if err != nil {
		httpErr(w, 504, err)
		return
	}
	out, _ := s.allocLogs(al, "restic", "stdout")
	if al.ClientStatus != "complete" || failed(al) {
		msg, _ := s.allocLogs(al, "restic", "stderr")
		if strings.Contains(msg, "Is there a repository at the following location") || strings.Contains(msg, "repository does not exist") {
			writeJSON(w, []snapshot{}) // no backup has run yet
			return
		}
		httpErr(w, 502, fmt.Errorf("restic: %s", lastLines(msg, 5)))
		return
	}
	snaps := []snapshot{}
	if err := json.Unmarshal(bytes.TrimSpace([]byte(out)), &snaps); err != nil {
		httpErr(w, 502, fmt.Errorf("restic output: %w", err))
		return
	}
	sort.Slice(snaps, func(i, j int) bool { return snaps[i].Time.After(snaps[j].Time) })
	writeJSON(w, snaps)
}

// restoreDB starts a restore of a snapshot into the running database.
func (s *Server) restoreDB(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	d, ok := s.loadDB(w, name)
	if !ok {
		return
	}
	var body struct {
		Snapshot string `json:"snapshot"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&body); err != nil || !snapRe.MatchString(body.Snapshot) {
		httpErr(w, 400, errors.New(`body must be {"snapshot": "<restic snapshot id>"}`))
		return
	}
	if d.Kind == "redis" {
		httpErr(w, 422, errors.New("redis restore is not supported yet (the RDB has to replace the data dir while redis is stopped)"))
		return
	}
	if cur, _ := s.restoreState(name); cur != nil && (cur.Status == "running" || cur.Status == "queued" && time.Since(cur.submitted) < 5*time.Minute) {
		httpErr(w, 409, fmt.Errorf("restore %s is still running", cur.ID))
		return
	}
	pw, err := s.store.DBPassword(name)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	jobID := render.RestoreJobID(name)
	if err := s.store.PutVar(render.SystemNamespace, store.EnvPath(jobID), map[string]string{"PASSWORD": pw}); err != nil {
		httpErr(w, 500, err)
		return
	}
	id := newBuildID()
	if _, _, err := s.nomad.Jobs().Register(render.RestoreJob(d, id, body.Snapshot), sysW); err != nil {
		httpErr(w, 502, err)
		return
	}
	slog.Info("restore started", "db", name, "snapshot", body.Snapshot, "restore", id)
	writeJSON(w, map[string]string{"db": name, "restore_id": id})
}

type restoreView struct {
	ID       string `json:"id"`
	Snapshot string `json:"snapshot"`
	Status   string `json:"status"` // queued | running | succeeded | failed
	Logs     string `json:"logs,omitempty"`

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
		for _, t := range []string{"fetch", "restore"} {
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
	return string(b), err
}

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
