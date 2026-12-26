package server

import (
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/render"
	"github.com/pipozzz/flotila/internal/secretscan"
	"github.com/pipozzz/flotila/internal/store"
)

// Secret scanning of git builds (#829): the build job scans the checked-
// out tree before BuildKit runs (render.secretScanStep) and prints its
// findings as marker lines: a hash and at most 4 characters of each value,
// never more. The reconciler reads a finished build's log once and keeps
// the result in flotila/secret-scans/<app> (store.AddSecretScan); the
// notify loop sends secrets_found for builds with findings. The next
// build scans only the files changed since a clean build (BuildOpts.
// ScanBase).

// scanSeen: per app the newest build this replica has recorded, so a
// pass reads logs only for builds it has not seen.
type scanSeen struct {
	mu    sync.Mutex
	build map[string]string
	tries map[string]int
	// index: per app the build job's JobModifyIndex already handled, so a
	// pass reads nothing more for jobs that did not change.
	index map[string]uint64
}

var secretScans scanSeen

// recordSecretScans records the scan of each git app's newest finished
// build (one job list, then only builds not recorded yet).
func (s *Server) recordSecretScans() {
	if s.writable() != nil {
		return
	}
	stubs, _, err := s.nomad.Jobs().List(&api.QueryOptions{Namespace: render.SystemNamespace, Prefix: "flotila-build-", AllowStale: true})
	if err != nil {
		return
	}
	jobs := map[string]*api.JobListStub{}
	for _, j := range stubs {
		jobs[j.ID] = j
	}
	names, err := s.store.List()
	if err != nil {
		return
	}
	for _, n := range names {
		j := jobs[render.BuildJobID(n)]
		if j == nil || j.Status != "dead" {
			continue // none, or a build is queued or running
		}
		secretScans.mu.Lock()
		done := secretScans.index[n] == j.JobModifyIndex
		secretScans.mu.Unlock()
		if done || !s.recordSecretScan(n) {
			continue
		}
		secretScans.mu.Lock()
		if secretScans.index == nil {
			secretScans.index = map[string]uint64{}
		}
		secretScans.index[n] = j.JobModifyIndex
		secretScans.mu.Unlock()
	}
}

// recordSecretScan records the newest build of the app when it ran a
// scan and is not recorded yet; true when nothing is left to do for it.
func (s *Server) recordSecretScan(appID string) bool {
	job, _, err := s.nomad.Jobs().Info(render.BuildJobID(appID), sysQ)
	if err != nil || job.Version == nil {
		return false
	}
	build, mode := job.Meta["flotila.build"], job.Meta["flotila.secret_scan"]
	if build == "" || mode == "" {
		return true
	}
	secretScans.mu.Lock()
	seen := secretScans.build[appID] == build
	secretScans.mu.Unlock()
	if seen {
		return true
	}
	rec, _, err := s.store.SecretScans(appID)
	if err != nil {
		return false
	}
	for _, r := range rec.Scans {
		if r.Build == build {
			s.markScanSeen(appID, build)
			return true
		}
	}
	allocs, _, err := s.nomad.Jobs().Allocations(render.BuildJobID(appID), false, sysQ)
	if err != nil {
		return false
	}
	var al *api.AllocationListStub
	for _, x := range allocs {
		if x.JobVersion == *job.Version && (al == nil || x.CreateIndex > al.CreateIndex) {
			al = x
		}
	}
	if al == nil || allocBuildStatus(al) == "running" {
		return false
	}
	run := store.SecretScanRun{Build: build, Ref: job.Meta["flotila.ref"], Config: job.Meta["flotila.secret_scan_config"], Recorded: time.Now().UTC(), Findings: []secretscan.Finding{}}
	stdout := s.buildStdout(al)
	res := secretscan.ParseLog(stdout)
	if res == nil && len(stdout) == 0 {
		// The log may not be readable yet: a few passes, then recorded
		// without a scan.
		secretScans.mu.Lock()
		if secretScans.tries == nil {
			secretScans.tries = map[string]int{}
		}
		secretScans.tries[appID+"/"+build]++
		t := secretScans.tries[appID+"/"+build]
		secretScans.mu.Unlock()
		if t < 6 {
			return false
		}
	}
	switch {
	case res == nil:
		run.Status = "none"
	case res.Failed:
		run.Status = "failed"
	case res.Blocked:
		run.Status = "blocked"
	case len(res.Findings) > 0:
		run.Status = "findings"
	default:
		run.Status = "clean"
	}
	if res != nil {
		run.Summary, run.Findings = res.Summary, res.Findings
	}
	if err := s.store.AddSecretScan(appID, run); err != nil {
		slog.Warn("secret scan: record", "app", appID, "build", build, "err", err)
		return false
	}
	s.markScanSeen(appID, build)
	if run.Status == "findings" || run.Status == "blocked" {
		slog.Info("secret scan: findings", "app", appID, "build", build, "findings", len(run.Findings), "blocked", res.Blocked)
	}
	return true
}

func (s *Server) markScanSeen(appID, build string) {
	secretScans.mu.Lock()
	defer secretScans.mu.Unlock()
	if secretScans.build == nil {
		secretScans.build = map[string]string{}
	}
	secretScans.build[appID] = build
	delete(secretScans.tries, appID+"/"+build)
}

// buildStdout is the start of a build's stdout (the scan's lines come
// before BuildKit's output): the first log file, at most 4 MiB.
func (s *Server) buildStdout(stub *api.AllocationListStub) []byte {
	al, _, err := s.nomad.Allocations().Info(stub.ID, sysQ)
	if err != nil {
		return nil
	}
	rc, err := s.nomad.AllocFS().Cat(al, "alloc/logs/build.stdout.0", sysQ)
	if err != nil {
		return nil
	}
	defer rc.Close()
	b, _ := io.ReadAll(io.LimitReader(rc, 4<<20))
	if strings.HasPrefix(string(b), "stat ") || strings.Contains(string(b[:min(len(b), 200)]), "not found on client") {
		return nil
	}
	return b
}

var buildSHARe = regexp.MustCompile(`^[0-9a-f]{40}$`)

// secretScanBase is the commit the next build of a scans from: the
// newest build's when its scan was clean and whole and ran with the same
// rules and ignore list; "" (every file) otherwise, so findings keep
// showing until they are fixed or ignored.
func (s *Server) secretScanBase(a *app.App) string {
	if a.Source.SecretScanMode() == app.SecretScanOff || a.Source.Upload {
		return ""
	}
	rec, _, err := s.store.SecretScans(a.ID)
	if err != nil || len(rec.Scans) == 0 {
		return ""
	}
	r := rec.Scans[0]
	if r.Status != "clean" || r.Summary == nil || r.Summary.Truncated || r.Summary.Unreadable > 0 || !buildSHARe.MatchString(r.Ref) || r.Config != a.Source.SecretScanConfig() {
		return ""
	}
	return r.Ref
}

// markIgnored sets Ignored on findings the source's ignore list covers
// now (it may have changed since the build).
func markIgnored(g *app.GitSource, fs []secretscan.Finding) int {
	globs, hashes := g.SecretScanIgnore()
	var re *regexp.Regexp
	if p := secretscan.IgnoreRE(globs); p != "" {
		re, _ = regexp.CompilePOSIX(p)
	}
	open := 0
	for i := range fs {
		f := &fs[i]
		f.Ignored = slices.Contains(hashes, f.Hash) || (re != nil && re.MatchString(f.File))
		if !f.Ignored {
			open++
		}
	}
	return open
}

// secretScanView is GET /api/apps/{id}/secret-scans.
type secretScanView struct {
	App string `json:"app"`
	// From: the app whose builds these are (a follower's source).
	From   string                `json:"from,omitempty"`
	Mode   string                `json:"mode"`
	Ignore []string              `json:"ignore"`
	Rules  []secretScanRuleView  `json:"rules"`
	Scans  []store.SecretScanRun `json:"scans"`
}

type secretScanRuleView struct {
	Name  string `json:"name"`
	Title string `json:"title"`
}

func (s *Server) getSecretScans(w http.ResponseWriter, r *http.Request) {
	a, err := s.store.Get(r.PathValue("name"))
	if err != nil {
		httpErr(w, 404, err)
		return
	}
	owner := s.buildOwner(a)
	if owner == nil || owner.Source == nil {
		httpErr(w, 422, fmt.Errorf("app %s is not built by flotila", a.ID))
		return
	}
	rec, _, err := s.store.SecretScans(owner.ID)
	if err != nil {
		httpErr(w, 502, err)
		return
	}
	v := secretScanView{App: a.ID, Mode: owner.Source.SecretScanMode(), Ignore: []string{}, Scans: rec.Scans}
	if owner.ID != a.ID {
		v.From = owner.ID
	}
	if owner.Source.SecretScan != nil && owner.Source.SecretScan.Ignore != nil {
		v.Ignore = owner.Source.SecretScan.Ignore
	}
	for _, rl := range secretscan.Rules {
		v.Rules = append(v.Rules, secretScanRuleView{Name: rl.Name, Title: rl.Title})
	}
	if b := r.URL.Query().Get("build"); b != "" {
		v.Scans = nil
		for _, x := range rec.Scans {
			if x.Build == b {
				v.Scans = append(v.Scans, x)
			}
		}
		if v.Scans == nil {
			httpErr(w, 404, fmt.Errorf("no secret scan of build %s", b))
			return
		}
	}
	for i := range v.Scans {
		markIgnored(owner.Source, v.Scans[i].Findings)
	}
	if v.Scans == nil {
		v.Scans = []store.SecretScanRun{} // a list, never null
	}
	writeJSON(w, v)
}

// scanStates are the builds' scan states for the build list: the status
// and the findings not ignored now.
func (s *Server) scanStates(owner *app.App) map[string]buildScanState {
	rec, _, err := s.store.SecretScans(owner.ID)
	if err != nil || len(rec.Scans) == 0 {
		return nil
	}
	out := map[string]buildScanState{}
	for _, r := range rec.Scans {
		out[r.Build] = buildScanState{Status: r.Status, Findings: markIgnored(owner.Source, r.Findings)}
	}
	return out
}

type buildScanState struct {
	Status   string `json:"status"`
	Findings int    `json:"findings"`
}

// secretScanFacts are the security checklist's facts: the newest scan.
func (s *Server) secretScanFacts(a *app.App) *app.SecretScanFacts {
	owner := s.buildOwner(a)
	if owner == nil || owner.Source == nil {
		return nil
	}
	f := &app.SecretScanFacts{Mode: owner.Source.SecretScanMode()}
	rec, _, err := s.store.SecretScans(owner.ID)
	if err != nil || len(rec.Scans) == 0 {
		return f
	}
	r := rec.Scans[0]
	f.Build, f.Status = r.Build, r.Status
	f.Findings = markIgnored(owner.Source, r.Findings)
	for _, x := range r.Findings {
		if !x.Ignored && len(f.Where) < 3 {
			f.Where = append(f.Where, fmt.Sprintf("%s:%d (%s)", x.File, x.Line, x.Rule))
		}
	}
	return f
}

// secretScanEvents are secrets_found events of scans recorded since
// from: once per build with findings not ignored.
func (s *Server) secretScanEvents(from time.Time) []event {
	names, err := s.store.SecretScansChanged(from) // records written since from
	if err != nil {
		return nil
	}
	var out []event
	for _, n := range names {
		a, err := s.store.Get(n)
		if err != nil || !a.Builds() {
			continue
		}
		rec, _, err := s.store.SecretScans(n)
		if err != nil {
			continue
		}
		for _, r := range rec.Scans {
			if r.Recorded.Before(from) {
				break // newest first
			}
			fs := append([]secretscan.Finding(nil), r.Findings...)
			open := markIgnored(a.Source, fs)
			if open == 0 || (r.Status != "findings" && r.Status != "blocked") {
				continue
			}
			var where []string
			for _, f := range fs {
				if !f.Ignored && len(where) < 3 {
					where = append(where, fmt.Sprintf("%s:%d (%s)", f.File, f.Line, f.Rule))
				}
			}
			if open > len(where) {
				where = append(where, fmt.Sprintf("%d more", open-len(where)))
			}
			what := "deployed anyway (source.secret_scan warn)"
			if r.Status == "blocked" {
				what = "the build was blocked"
			}
			out = append(out, event{Key: "secrets/" + n + "/" + r.Build, Event: "secrets_found", Name: n, Project: a.Project, Time: r.Recorded,
				Detail: fmt.Sprintf("build %s: %d secrets in the repository: %s; %s", r.Build, open, strings.Join(where, ", "), what)})
		}
	}
	return out
}
