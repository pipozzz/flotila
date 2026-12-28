package server

import (
	"net/http"
	"slices"
	"time"

	"github.com/hashicorp/cronexpr"
	"github.com/hashicorp/nomad/api"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/render"
)

// backupStatus: GET /api/addons/{name}/backups/status, what the database
// page's summary shows about backups without listing snapshots (which
// runs restic): the newest finished run of the backup job and its newest
// success (children of the periodic job), a run in progress, the next
// scheduled time and whether the cluster has a backup repository at all.
type backupStatusView struct {
	Kind       string   `json:"kind"`
	Supported  bool     `json:"supported"` // false: a kind without backups
	Schedule   string   `json:"schedule,omitempty"`
	Retention  *keepFor `json:"retention,omitempty"`
	Copy       bool     `json:"copy,omitempty"`
	PITR       bool     `json:"pitr,omitempty"`
	Repository bool     `json:"repository"` // the primary repository is set
	Last       *lastRun `json:"last,omitempty"`
	// LastSuccess: the time of the newest run that completed.
	LastSuccess string `json:"last_success,omitempty"`
	Running     bool   `json:"running,omitempty"`
	// Waiting: why the run in progress has not started: no node has room.
	Waiting string `json:"waiting,omitempty"`
	Next    string `json:"next,omitempty"`
	// Stale: no success within twice the schedule's interval (and the
	// schedule has run at least twice since the database's job exists).
	Stale bool `json:"stale,omitempty"`
}

type keepFor struct {
	Daily   int `json:"daily,omitempty"`
	Weekly  int `json:"weekly,omitempty"`
	Monthly int `json:"monthly,omitempty"`
}

func (s *Server) getBackupStatus(w http.ResponseWriter, r *http.Request) {
	d, ok := s.loadDB(w, r.PathValue("name"))
	if !ok {
		return
	}
	v := backupStatusView{Kind: d.Kind, Supported: !app.Kinds[d.Kind].NoBackup}
	if primary, err := s.repoConfig(render.RepoPrimary); err == nil {
		v.Repository = primary.repository != ""
	}
	if !v.Supported || d.Backup == nil || d.Backup.Schedule == "" {
		writeJSON(w, v)
		return
	}
	b := d.Backup
	v.Schedule, v.Copy, v.PITR = b.Schedule, b.Copy, d.PITR()
	if b.KeepDaily > 0 || b.KeepWeekly > 0 || b.KeepMonthly > 0 {
		v.Retention = &keepFor{Daily: b.KeepDaily, Weekly: b.KeepWeekly, Monthly: b.KeepMonthly}
	}
	parent := render.BackupJobID(d.ID)
	kids, _, err := s.nomad.Jobs().List(&api.QueryOptions{Namespace: render.SystemNamespace, Prefix: parent + "/periodic-", AllowStale: true})
	if err != nil && !isNotFound(err) {
		httpErr(w, 502, err)
		return
	}
	var since time.Time
	if j, _, err := s.nomad.Jobs().Info(parent, &api.QueryOptions{Namespace: render.SystemNamespace, AllowStale: true}); err == nil && j.SubmitTime != nil {
		since = time.Unix(0, *j.SubmitTime)
	}
	if run := r.URL.Query().Get("run"); run != "" {
		// Only this run (addon backup -wait), however many came after it.
		kids = slices.DeleteFunc(kids, func(k *api.JobListStub) bool { return k.ID != run })
	}
	backupRuns(&v, kids, since, time.Now())
	for _, k := range kids {
		if k.Status == "pending" && v.Waiting == "" {
			v.Waiting = s.waitsForRoom(k.ID)
		}
	}
	writeJSON(w, v)
}

// backupRuns fills v's runs, next time and staleness from the backup
// job's children (since: when the periodic job was registered; zero:
// unknown).
func backupRuns(v *backupStatusView, kids []*api.JobListStub, since, now time.Time) {
	var last, ok int64
	for _, k := range kids {
		if k.ParentID == "" {
			continue
		}
		if k.Status != "dead" {
			v.Running = true
			continue
		}
		if k.JobSummary == nil {
			continue
		}
		done := 0
		for _, tg := range k.JobSummary.Summary {
			done += tg.Complete
		}
		at := time.Unix(0, k.SubmitTime).UTC().Format(time.RFC3339)
		if k.SubmitTime > last {
			last = k.SubmitTime
			v.Last = &lastRun{Job: k.ID, Status: cond(done > 0, "succeeded", "failed"), Time: at}
		}
		if done > 0 && k.SubmitTime > ok {
			ok = k.SubmitTime
			v.LastSuccess = at
		}
	}
	e, err := cronexpr.Parse(v.Schedule)
	if err != nil {
		return
	}
	next := e.Next(now.UTC())
	if next.IsZero() {
		return
	}
	v.Next = next.Format(time.RFC3339)
	every := e.Next(next).Sub(next)
	if every <= 0 {
		return
	}
	from := since
	if ok > 0 {
		from = time.Unix(0, ok)
	}
	v.Stale = !from.IsZero() && now.Sub(from) > 2*every
}
