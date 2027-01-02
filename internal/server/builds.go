package server

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/mask"
	"github.com/pipozzz/flotila/internal/render"
	"github.com/pipozzz/flotila/internal/store"
)

var (
	sysQ = &api.QueryOptions{Namespace: render.SystemNamespace}
	sysW = &api.WriteOptions{Namespace: render.SystemNamespace}

	shaRe = regexp.MustCompile(`^[0-9a-f]{40}$`)
	refRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/-]{0,199}$`)
)

// newBuildID is sortable by time and unique enough across replicas.
func newBuildID() string {
	b := make([]byte, 3)
	rand.Read(b)
	return time.Now().UTC().Format("20060102-150405") + "-" + hex.EncodeToString(b)
}

// startBuild registers a new version of the app's build job. Nomad runs it;
// the reconciler (on any replica) deploys the result.
// errUploadOnly: an app with source.upload has no repository to build.
var errUploadOnly = errors.New("this app builds from uploads only: flotila deploy -dir")

func (s *Server) startBuild(a *app.App, ref string) (string, error) {
	return s.startBuildWith(a, ref, false, "")
}

// errLockdownBuild: builds nobody started by hand (pushes, previews, base
// image rebuilds) wait while a lockdown covers the app's project, so code
// from a repository does not run with the app's build secrets then.
type errLockdownBuild string

func (e errLockdownBuild) Error() string { return "build not started: " + string(e) }

// startPushedBuild starts a build a webhook or a loop asked for: refused
// with errLockdownBuild during a lockdown (lockdown.go).
func (s *Server) startPushedBuild(a *app.App, ref string) (string, error) {
	if msg := s.lockedFor(a.Project); msg != "" {
		return "", errLockdownBuild(msg)
	}
	return s.startBuild(a, ref)
}

// startBuildWith starts a build; noCache skips the registry cache import
// (a rebuild from scratch that exports a fresh cache); by is the user who
// asked for it ("" for pushes and loops).
func (s *Server) startBuildWith(a *app.App, ref string, noCache bool, by string) (string, error) {
	if a.Source == nil {
		return "", errors.New("app has no git source")
	}
	if a.Source.Upload {
		return "", errUploadOnly
	}
	if f := a.FollowsApp(); f != "" {
		return "", followerError(f)
	}
	if !refRe.MatchString(ref) || strings.Contains(ref, "..") {
		return "", fmt.Errorf("invalid ref %q", ref)
	}
	if a.Source.GitHub != "" {
		sha, err := s.githubBuild(a, ref)
		if err != nil {
			return "", err
		}
		ref = sha
	} else if a.Source.Git != "" {
		sha, err := s.gitBuild(a, ref)
		if err != nil {
			return "", err
		}
		ref = sha
	}
	id := newBuildID()
	if err := s.syncBuildPushAuthFor(a.ID, a.Project); err != nil {
		return "", err
	}
	if err := s.syncBuildSecrets(a); err != nil {
		return "", err
	}
	if a.Source.SSH() {
		// Git over SSH: the deploy key and, at the first fetch, the
		// host's key pinned (deploykeys.go).
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		_, err := s.pinHostKey(ctx, a, false)
		cancel()
		if err != nil {
			return "", err
		}
	}
	o, conf, err := s.buildOptsFor(a)
	if err != nil {
		return "", err
	}
	o.NoCache, o.By, o.CacheFrom = noCache, by, s.previewCacheFrom(a)
	if !noCache { // a rebuild from scratch scans every file
		o.ScanBase = s.secretScanBase(a)
	}
	if err := s.submitBuild(a, render.BuildJob(a, id, ref, o), o, conf, ""); err != nil {
		return "", err
	}
	slog.Info("build started", "app", a.ID, "build", id, "ref", ref)
	return id, nil
}

// previewCacheFrom is the app a preview's app was copied from, when it
// builds the same repository: its cache saves the preview's first build
// from starting from nothing. "" for other apps.
func (s *Server) previewCacheFrom(a *app.App) string {
	if !app.IsPreviewEnv(a.Environment) {
		return ""
	}
	p, err := s.store.GetProject(a.Project)
	if err != nil || p.Previews == nil {
		return ""
	}
	from, err := s.store.GetSpec(app.MakeID(a.Project, p.Previews.From, a.Name))
	if err != nil || from.Source == nil || !from.Source.CacheOn() || from.Source.Repo != a.Source.Repo {
		return ""
	}
	return from.ID
}

func (s *Server) removeBuilds(name string) error {
	id := render.BuildJobID(name)
	if err := s.purgeJob(id, sysW); err != nil {
		return err
	}
	s.store.DeleteGitHubReported(name)
	s.store.DeleteGitHubDeployment(name)
	s.store.DeleteQueuedBuild(name)
	s.store.DeleteSkippedBuilds(name)
	s.store.DeleteBaseImages(name)
	s.store.DeleteSecretScans(name)
	s.nomad.Variables().Delete(render.BuildPushAuthPath(name), sysW)
	s.nomad.Variables().Delete(render.BuildSecretsPath(name), sysW)
	s.store.PutVar("default", provenancePath(name), nil)
	_, err := s.nomad.Variables().Delete(store.EnvPath(id), sysW)
	return err
}

func (s *Server) triggerBuild(w http.ResponseWriter, r *http.Request) {
	a, err := s.store.Get(r.PathValue("name"))
	if errors.Is(err, store.ErrNotFound) {
		httpErr(w, 404, err)
		return
	} else if err != nil {
		httpErr(w, 500, err)
		return
	}
	if a.Source == nil {
		httpErr(w, 422, errors.New("app has no git source"))
		return
	}
	var body struct {
		Ref     string `json:"ref"`
		NoCache bool   `json:"no_cache"`
	}
	json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&body)
	ref := a.Source.Ref
	if body.Ref != "" {
		ref = body.Ref
	}
	id, err := s.startBuildWith(a, ref, body.NoCache, starter(r))
	var bse buildSecretsError
	var fe followerError
	if errors.Is(err, errUploadOnly) || errors.As(err, &fe) {
		httpErr(w, 409, err)
		return
	} else if errors.As(err, &bse) || errors.As(err, new(buildPoolError)) {
		httpErr(w, 422, err)
		return
	} else if err != nil {
		httpErr(w, 502, err)
		return
	}
	writeJSON(w, map[string]string{"app": a.ID, "build_id": id})
}

type buildView struct {
	ID       string `json:"id"`
	Ref      string `json:"ref"`
	Image    string `json:"image"`
	Status   string `json:"status"` // queued | running | succeeded | failed | skipped
	Deployed bool   `json:"deployed"`
	// Cache: how the build used the registry cache: registry, fresh
	// (rebuilt without importing it) or off; empty for older builds.
	Cache string `json:"cache,omitempty"`
	// Error: why a succeeded build was not deployed (its repository
	// config file was invalid); Status is then "failed".
	Error string `json:"error,omitempty"`
	// Reason: why a queued build has not started (no node has room), or
	// with Files why a push was skipped (status "skipped": no changed file
	// matched source.watch_paths) and some of its files.
	Reason string   `json:"reason,omitempty"`
	Files  []string `json:"files,omitempty"`
	// Started and Finished: when the build was asked for (or its task
	// started) and when it ended.
	Started  time.Time `json:"started,omitzero"`
	Finished time.Time `json:"finished,omitzero"`
	// Provenance: the build's SLSA provenance attestation: "signed"
	// (with the project's key), "unsigned", "failed" or "" (none).
	Provenance string `json:"provenance,omitempty"`
	// By: the user who started it ("" for pushes, hooks and loops).
	By string `json:"by,omitempty"`
	// Secrets: the build's secret scan (status and findings not ignored;
	// nil: none recorded).
	Secrets *buildScanState `json:"secrets,omitempty"`
	allocID string
	logs    []string // the last log lines (progress.go)
	config  string   // the repository config file the build printed
	version uint64   // of the build job: the order builds were started in
}

// builds lists builds newest first, from the build job's version history.
// A follower's are its source app's builds, deployed or not by the
// follower, without the source's repository config file.
func (s *Server) builds(name string) ([]buildView, error) {
	var current string
	var rc *app.RepoConfigState
	from := name
	if a, err := s.store.Get(name); err == nil {
		current, rc = a.Image, a.RepoConfig
		if f := a.FollowsApp(); f != "" {
			from, rc = f, nil
			if src, err := s.store.Get(f); err == nil {
				rc = src.RepoConfig // a build its file refused failed
			}
		}
	}
	id := render.BuildJobID(from)
	versions, _, _, err := s.nomad.Jobs().Versions(id, false, sysQ)
	if err != nil {
		if isNotFound(err) {
			if q := s.queuedView(from); q != nil { // the app's first
				return []buildView{*q}, nil
			}
			return nil, nil
		}
		return nil, err
	}
	allocs, _, err := s.nomad.Jobs().Allocations(id, true, sysQ)
	if err != nil {
		return nil, err
	}
	byVersion := map[uint64]*api.AllocationListStub{}
	for _, al := range allocs {
		if cur, ok := byVersion[al.JobVersion]; !ok || al.CreateIndex > cur.CreateIndex {
			byVersion[al.JobVersion] = al
		}
	}
	out := []buildView{}
	for _, v := range versions {
		b := buildView{ID: v.Meta["flotila.build"], Ref: v.Meta["flotila.ref"], Image: s.currentImage(v.Meta["flotila.image"]), Status: "queued", version: *v.Version,
			config: v.Meta["flotila.config"], Cache: v.Meta["flotila.cache"], By: v.Meta["flotila.by"]}
		if b.ID == "" {
			continue
		}
		if from != name {
			b.config = ""
		}
		b.Deployed = b.Image != "" && b.Image == current
		if v.SubmitTime != nil {
			b.Started = time.Unix(0, *v.SubmitTime).UTC()
		}
		if al := byVersion[*v.Version]; al != nil {
			b.allocID = al.ID
			b.Status = allocBuildStatus(al)
			if b.Status == "running" && !taskStarted(al, "build") {
				// The node still downloads the builder's image: no log yet.
				b.Status, b.Reason = "queued", "starting on "+al.NodeName
			}
			if ts := al.TaskStates["build"]; ts != nil && !ts.FinishedAt.IsZero() && b.Status != "running" {
				b.Finished = ts.FinishedAt.UTC()
			}
		}
		if b.Status == "skipped" {
			b.Reason = "stopped: a newer build took its place"
		}
		if rc != nil && rc.Build == b.ID && rc.Error != "" && b.Status == "succeeded" {
			b.Status, b.Error = "failed", rc.Path+": "+rc.Error
		}
		out = append(out, b)
	}
	// Newest first by job version: IDs started in the same second sort by
	// their random suffix.
	sort.Slice(out, func(i, j int) bool { return out[i].version > out[j].version })
	if len(out) > 0 && out[0].Status == "queued" && out[0].Reason == "" {
		out[0].Reason = s.waitsForRoom(id)
	}
	for i := range out {
		// One build job per app: the next build took its place.
		if i > 0 && out[i].Status == "queued" {
			out[i].Status, out[i].Reason = "skipped", "a newer build took its place before it started"
		}
	}
	if q := s.queuedView(from); q != nil && !slices.ContainsFunc(out, func(b buildView) bool { return b.ID == q.ID }) {
		out = append([]buildView{*q}, out...)
	}
	return out, nil
}

// allocBuildStatus is a build's state: allocTaskStatus, or skipped when it
// was stopped for a newer one (Nomad calls that allocation complete).
func allocBuildStatus(al *api.AllocationListStub) string {
	if ts := al.TaskStates["build"]; ts != nil && al.ClientStatus == "complete" && al.DesiredStatus == "stop" &&
		slices.ContainsFunc(ts.Events, func(e *api.TaskEvent) bool { return e.Type == api.TaskKilled }) {
		return "skipped"
	}
	return allocTaskStatus(al, "build")
}

// taskStarted: whether a task of the allocation has run (it has a log).
func taskStarted(al *api.AllocationListStub, task string) bool {
	ts := al.TaskStates[task]
	return ts != nil && !ts.StartedAt.IsZero()
}

// allocTaskStatus is a one-shot allocation's state: running, succeeded or
// failed (its task failed, or the allocation did).
func allocTaskStatus(al *api.AllocationListStub, task string) string {
	switch al.ClientStatus {
	case "pending", "running":
		return "running"
	case "complete":
		if ts := al.TaskStates[task]; ts != nil && ts.Failed {
			return "failed"
		}
		return "succeeded"
	default:
		return "failed"
	}
}

func (s *Server) listBuilds(w http.ResponseWriter, r *http.Request) {
	bs, err := s.builds(r.PathValue("name"))
	if err != nil {
		httpErr(w, 502, err)
		return
	}
	from := r.PathValue("name")
	if a, err := s.store.Get(from); err == nil && a.FollowsApp() != "" {
		from = a.FollowsApp() // the source's skipped pushes
	}
	skipped, err := s.store.SkippedBuilds(from)
	if err != nil {
		slog.Warn("builds: skipped", "app", r.PathValue("name"), "err", err)
	}
	if a, err := s.store.Get(r.PathValue("name")); err == nil {
		if owner := s.buildOwner(a); owner != nil {
			recs := s.provenanceRecords(owner.ID)
			scans := s.scanStates(owner)
			for i := range bs {
				if rec, ok := recs[bs[i].ID]; ok {
					bs[i].Provenance = rec.state()
				}
				if st, ok := scans[bs[i].ID]; ok {
					bs[i].Secrets = &st
				}
			}
		}
	}
	bs = withSkipped(bs, skipped)
	if bs == nil {
		bs = []buildView{}
	}
	writeJSON(w, bs)
}

func (s *Server) buildLogs(w http.ResponseWriter, r *http.Request) {
	bs, err := s.builds(r.PathValue("name"))
	if err != nil {
		httpErr(w, 502, err)
		return
	}
	var allocID string
	for _, b := range bs {
		if b.ID == r.PathValue("id") {
			allocID = b.allocID
		}
	}
	if allocID == "" {
		httpErr(w, 404, errors.New("build not found or not started"))
		return
	}
	alloc, _, err := s.nomad.Allocations().Info(allocID, sysQ)
	if err != nil {
		httpErr(w, 502, err)
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	name := r.PathValue("name")
	out := mask.NewWriter(w, s.appMask(name), func(keys []string) { s.maskHit(name, "build output", keys) })
	defer out.Flush()
	// BuildKit writes progress to stderr; our own echo goes to stdout.
	for _, typ := range []string{"stdout", "stderr"} {
		cancel := make(chan struct{})
		frames, errs := s.nomad.AllocFS().Logs(alloc, false, "build", typ, api.OriginStart, 0, cancel, sysQ)
		timeout := time.After(20 * time.Second)
	loop:
		for {
			select {
			case f, ok := <-frames:
				if !ok {
					break loop
				}
				out.Write(f.Data)
			case err := <-errs:
				if err != nil {
					fmt.Fprintf(out, "\n[flotila: log error: %v]\n", err)
				}
				break loop
			case <-timeout:
				break loop
			}
		}
		close(cancel)
		out.Flush()
	}
}

// deployBuild deploys an earlier successful build (rollback / roll forward).
func (s *Server) deployBuild(w http.ResponseWriter, r *http.Request) {
	name, id := r.PathValue("name"), r.PathValue("id")
	a, err := s.store.Get(name)
	if errors.Is(err, store.ErrNotFound) {
		httpErr(w, 404, err)
		return
	} else if err != nil {
		httpErr(w, 500, err)
		return
	}
	bs, err := s.builds(name)
	if err != nil {
		httpErr(w, 502, err)
		return
	}
	var target *buildView
	for i := range bs {
		if bs[i].ID == id {
			target = &bs[i]
		}
	}
	if target == nil {
		httpErr(w, 404, errors.New("build not found"))
		return
	}
	if target.Status != "succeeded" {
		httpErr(w, 409, fmt.Errorf("build %s is %s", id, target.Status))
		return
	}
	if target.Image != a.Image {
		if err := s.scanBlocked(target.Image); err != nil {
			httpErr(w, 422, err)
			return
		}
	}
	// A build from before provenance (or whose attestation failed) gets
	// one now, so require_provenance can pass.
	s.attestBuild(r.Context(), s.buildOwner(a), *target)
	if err := s.prepareBuild(r.Context(), a, target.Image); err != nil {
		httpErr(w, 422, err)
		return
	}
	// Mark the newest *finished* build as handled, so the reconciler keeps this
	// choice; a build still running will deploy normally when it succeeds.
	handled := a.Build
	for _, b := range bs {
		if b.Status == "succeeded" || b.Status == "failed" {
			if b.ID > handled {
				handled = b.ID
			}
			break
		}
	}
	if target.config != "" {
		// The build's repository config file comes with it (a rollback
		// to an older build gets that build's config).
		if err := s.deployWithConfig(r, a, *target, handled); err != nil {
			httpErr(w, 422, err)
			return
		}
		slog.Info("deployed build (manual)", "app", name, "build", id)
		writeJSON(w, map[string]string{"app": name, "build_id": id})
		return
	}
	a.Image, a.Build = target.Image, handled
	if err := s.store.Put(a); err != nil {
		httpErr(w, 500, err)
		return
	}
	if err := s.syncPullAuth(a, nil); err != nil {
		httpErr(w, 500, err)
		return
	}
	resp, err := s.deployApp(a)
	if err != nil {
		httpErr(w, 502, err)
		return
	}
	if err := s.registerCron(a); err != nil {
		httpErr(w, 502, err)
		return
	}
	slog.Info("deployed build (manual)", "app", name, "build", id)
	if resp == nil {
		writeJSON(w, map[string]string{"app": name, "build_id": id, "release": "running"})
		return
	}
	writeJSON(w, map[string]string{"app": name, "build_id": id, "eval_id": resp.EvalID})
}

// webhook accepts GitHub-style (X-Hub-Signature-256) or GitLab-style
// (X-Gitlab-Token) push hooks and builds the pushed commit when it matches
// the app's ref.
func (s *Server) webhook(w http.ResponseWriter, r *http.Request) {
	if err := s.writable(); err != nil {
		w.Header().Set("Retry-After", "30")
		httpErr(w, http.StatusServiceUnavailable, err)
		return
	}
	name := r.PathValue("name")
	body, err := io.ReadAll(io.LimitReader(r.Body, 5<<20))
	if err != nil {
		httpErr(w, 400, err)
		return
	}
	secret, err := s.store.WebhookSecret(name)
	if err != nil || secret == "" || !verifyHook(r, body, secret) {
		httpErr(w, 401, errors.New("invalid signature"))
		return
	}
	if ev := r.Header.Get("X-GitHub-Event"); ev == "ping" {
		writeJSON(w, map[string]string{"status": "pong"})
		return
	}
	a, err := s.store.Get(name)
	if err != nil || !a.Builds() {
		httpErr(w, 404, errors.New("app not found or has no git source"))
		return
	}
	if pr, ok, err := parsePullRequest(r, body); ok {
		if err != nil {
			httpErr(w, 400, err)
			return
		}
		s.preview(w, r, a, pr)
		return
	}
	var push struct {
		Ref     string `json:"ref"`
		After   string `json:"after"`
		Deleted bool   `json:"deleted"` // GitHub
	}
	if err := json.Unmarshal(body, &push); err != nil {
		httpErr(w, 400, err)
		return
	}
	if push.Ref == "" {
		// Bitbucket Cloud (repo:push): push.changes[].new.
		push.Ref, push.After, push.Deleted = parseBitbucketPush(body)
	}
	ch := parsePush(body)
	// A push to (or the deletion of) another branch: a branch preview?
	if branch, ok := strings.CutPrefix(push.Ref, "refs/heads/"); ok && branch != a.Source.Ref {
		deleted := push.Deleted || (push.After != "" && strings.Trim(push.After, "0") == "")
		if code, res := s.branchPush(r, a, branch, push.After, deleted, ch); res != nil {
			if code != 200 {
				w.WriteHeader(code)
			}
			writeJSON(w, res)
			return
		}
	}
	if push.Ref != "refs/heads/"+a.Source.Ref && push.Ref != "refs/tags/"+a.Source.Ref {
		w.WriteHeader(http.StatusAccepted)
		writeJSON(w, map[string]string{"status": "ignored", "reason": "ref " + push.Ref + " does not match " + a.Source.Ref})
		return
	}
	ref := a.Source.Ref
	if shaRe.MatchString(push.After) && strings.Trim(push.After, "0") != "" {
		ref = push.After // build exactly the pushed commit
	}
	if skip, reason := s.watchSkip(a, ch); skip {
		s.skipBuild(a, ref, reason, ch)
		writeJSON(w, map[string]string{"status": "skipped", "reason": reason})
		return
	}
	id, err := s.startPushedBuild(a, ref)
	if le, ok := errors.AsType[errLockdownBuild](err); ok {
		w.WriteHeader(http.StatusAccepted)
		writeJSON(w, map[string]string{"status": "ignored", "reason": le.Error()})
		return
	}
	if errors.Is(err, errUploadOnly) {
		httpErr(w, 409, err)
		return
	} else if err != nil {
		httpErr(w, 502, err)
		return
	}
	writeJSON(w, map[string]string{"status": "building", "build_id": id})
}

// parseBitbucketPush reads a Bitbucket Cloud repo:push payload's first
// change: the ref, the new commit and whether the branch was deleted.
func parseBitbucketPush(body []byte) (ref, after string, deleted bool) {
	var p struct {
		Push struct {
			Changes []struct {
				New *struct {
					Type   string `json:"type"`
					Name   string `json:"name"`
					Target struct {
						Hash string `json:"hash"`
					} `json:"target"`
				} `json:"new"`
				Old *struct {
					Type string `json:"type"`
					Name string `json:"name"`
				} `json:"old"`
			} `json:"changes"`
		} `json:"push"`
	}
	if json.Unmarshal(body, &p) != nil || len(p.Push.Changes) == 0 {
		return "", "", false
	}
	c := p.Push.Changes[0]
	kind := func(t string) string {
		if t == "tag" {
			return "refs/tags/"
		}
		return "refs/heads/"
	}
	switch {
	case c.New != nil:
		return kind(c.New.Type) + c.New.Name, c.New.Target.Hash, false
	case c.Old != nil:
		return kind(c.Old.Type) + c.Old.Name, "", true
	}
	return "", "", false
}

// verifyHook checks a push hook's secret: GitHub, Gitea and Forgejo
// (X-Hub-Signature-256), Bitbucket Cloud (X-Hub-Signature: sha256=...)
// or GitLab (X-Gitlab-Token).
func verifyHook(r *http.Request, body []byte, secret string) bool {
	sig := r.Header.Get("X-Hub-Signature-256")
	if sig == "" {
		sig = r.Header.Get("X-Hub-Signature")
	}
	if strings.HasPrefix(sig, "sha256=") {
		got, err := hex.DecodeString(strings.TrimPrefix(sig, "sha256="))
		if err != nil {
			return false
		}
		m := hmac.New(sha256.New, []byte(secret))
		m.Write(body)
		return hmac.Equal(got, m.Sum(nil))
	}
	if tok := r.Header.Get("X-Gitlab-Token"); tok != "" {
		return subtle.ConstantTimeCompare([]byte(tok), []byte(secret)) == 1
	}
	return false
}

// Reconcile runs on every replica. It is idempotent: when the latest build of
// a git app succeeded and differs from the deployed image, it deploys it.
// Concurrent replicas register the same job spec, which Nomad treats as a no-op.
func (s *Server) Reconcile(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		s.loopRun("reconcile", func() {
			s.runBuildQueue(time.Now().UTC())
			s.reconcileOnce()
			s.reconcileReleases()
			s.reconcilePITR()
			s.reconcileUpgrades()
			s.reconcileRestoredUsers()
			s.reconcileDrills()
			s.reconcileVolumeDrills()
			s.reconcilePins()
			s.reconcileRuns()
			s.recordSecretScans()
			s.sweepSources()
		})
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (s *Server) reconcileOnce() {
	if s.writable() != nil {
		return
	}
	names, err := s.store.List()
	if err != nil {
		slog.Warn("reconcile: list", "err", err)
		return
	}
	for _, n := range names {
		a, err := s.store.Get(n)
		if err == nil && a.Restoring != nil {
			s.finishVolumeRestore(a)
		}
		if err == nil && a.VolumeMove != nil {
			s.stepVolumeMove(a)
		}
		if err != nil || a.Source == nil {
			continue
		}
		// A follower (source.from_app) deploys the builds of its source
		// app through the same path: freezes, approvals, signatures.
		from := a.ID
		if f := a.FollowsApp(); f != "" {
			from = f
		} else {
			s.reportGitHub(a)
		}
		job, _, err := s.nomad.Jobs().Info(render.BuildJobID(from), sysQ)
		if err != nil || job.Version == nil {
			continue
		}
		image, buildID := s.currentImage(job.Meta["flotila.image"]), job.Meta["flotila.build"]
		if image == "" || buildID == a.Build || image == a.Image {
			continue
		}
		if from != a.ID && !s.sourceAccepted(from, buildID) {
			continue
		}
		allocs, _, err := s.nomad.Jobs().Allocations(render.BuildJobID(from), false, sysQ)
		if err != nil {
			continue
		}
		var built *api.AllocationListStub
		for _, al := range allocs {
			if al.JobVersion == *job.Version && allocBuildStatus(al) == "succeeded" {
				built = al
			}
		}
		if built == nil {
			continue
		}
		if s.frozenIn(a.Project, a.Environment, time.Now()) != nil {
			continue // deployed when the freeze ends
		}
		if s.lockedFor(a.Project) != "" {
			continue // deployed when the lockdown is lifted (lockdown.go)
		}
		s.recordCommit(a.ID, buildID, image, built.ID) // lead time (dora.go)
		if src := s.buildOwner(a); src != nil {        // SLSA provenance, once per build (provenance.go)
			b := buildView{ID: buildID, Ref: job.Meta["flotila.ref"], Image: image, allocID: built.ID, Cache: job.Meta["flotila.cache"]}
			if job.SubmitTime != nil {
				b.Started = time.Unix(0, *job.SubmitTime).UTC()
			}
			s.attestBuild(context.Background(), src, b)
		}
		if s.holdBuild(a, buildID) {
			// Protected environment: the deploy waits for an approval;
			// the build counts as acted on, so it is held only once.
			a.Build = buildID
			if err := s.store.Put(a); err != nil {
				slog.Warn("reconcile: store", "app", n, "err", err)
			}
			continue
		}
		if err := s.prepareBuild(context.Background(), a, image); err != nil {
			// Not deployed: the build counts as handled.
			slog.Warn("reconcile: signature", "app", n, "build", buildID, "err", err)
			s.emit(store.Event{Time: time.Now().UTC(), Type: "deploy_failed", Project: a.Project, Name: a.ID,
				Detail: "build " + buildID + " not deployed: " + err.Error(), User: job.Meta["flotila.by"]})
			a.Build = buildID
			if err := s.store.Put(a); err != nil {
				slog.Warn("reconcile: store", "app", n, "err", err)
			}
			continue
		}
		if cp := job.Meta["flotila.config"]; cp != "" && from == a.ID { // the source's file is its own
			b := buildView{ID: buildID, Ref: job.Meta["flotila.ref"], Image: image, allocID: built.ID, config: cp}
			if err := s.deployWithConfig(withDeployBy(buildRequest(a, buildID), job.Meta["flotila.by"]), a, b, buildID); err != nil {
				slog.Warn("reconcile: deploy", "app", n, "build", buildID, "err", err)
			}
			continue
		}
		a.Image, a.Build = image, buildID
		// The build's deploy is its starter's (deploy record's by, their
		// deploy events and desktop notifications, #800).
		a.DeployBy = job.Meta["flotila.by"]
		if err := s.store.Put(a); err != nil {
			slog.Warn("reconcile: store", "app", n, "err", err)
			continue
		}
		if err := s.syncPullAuth(a, nil); err != nil {
			slog.Warn("reconcile: pull auth", "app", n, "err", err)
		}
		if _, err := s.deployApp(a); err != nil {
			slog.Warn("reconcile: deploy", "app", n, "err", err)
			continue
		}
		if err := s.registerCron(a); err != nil {
			slog.Warn("reconcile: cron", "app", n, "err", err)
		}
		slog.Info("deployed build", "app", n, "image", image)
	}
}

// starter is the user account behind a request that starts a build ("" for
// the install token, hooks and in-process callers without one), recorded
// in the build job's meta flotila.by.
// An approved change replayed by its approver starts the requester's build.
func starter(r *http.Request) string {
	if by, _ := r.Context().Value(requesterKey{}).(string); by != "" {
		return by
	}
	id := who(r)
	if v := strings.TrimSuffix(id.Via, "+mcp"); v != "session" && v != "token" {
		return ""
	}
	return id.Name
}

// deployByKey: a context value naming the user a deploy is recorded for
// when the request's identity is a worker (a build's deploy, #800).
type deployByKey struct{}

// withDeployBy records by as who deploys through r ("" leaves r as it is).
func withDeployBy(r *http.Request, by string) *http.Request {
	if by == "" {
		return r
	}
	return r.WithContext(context.WithValue(r.Context(), deployByKey{}, by))
}

// requesterKey: who asked for an approved change, while it is replayed.
type requesterKey struct{}
