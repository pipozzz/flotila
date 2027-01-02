package server

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/hashicorp/nomad/api"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/render"
	"github.com/pipozzz/flotila/internal/store"
)

// Where builds run and how many at once (#1057). The cluster's setting
// names a node pool, which a project may override, and a limit. A build
// over the limit, or for a pool without a ready node, waits in flotila's own queue
// and not in Nomad: Nomad has no limit across jobs, and it refuses a job
// for a pool that never had a node. Autoscaling groups count the builds
// waiting for a node of their pool (observePool).

// maxBuildsAtOnce bounds the limit.
const maxBuildsAtOnce = 100

// buildPoolError: a project's build pool its policies do not allow.
type buildPoolError struct{ error }

// buildPoolFor is the node pool of a's builds ("": the default one).
func (s *Server) buildPoolFor(a *app.App, c store.BuildConfig) (string, error) {
	p, err := s.store.GetProject(a.Project)
	if errors.Is(err, store.ErrNotFound) {
		return c.Pool, nil
	} else if err != nil {
		return "", err
	}
	if p.Builds.Empty() {
		return c.Pool, nil
	}
	ps, err := s.policiesFor(a.Project)
	if err != nil {
		return "", err
	}
	if err := app.CheckBuildPool(ps, a.Environment, p.Builds.Pool); err != nil {
		return "", buildPoolError{fmt.Errorf("the project's build settings: %w", err)}
	}
	return p.Builds.Pool, nil
}

// checkProjectBuilds refuses a build pool nothing serves, or one a policy
// denies in any of the project's environments.
func (s *Server) checkProjectBuilds(p *app.Project) error {
	if p.Builds.Empty() {
		return nil
	}
	if err := s.checkPools(&app.Placement{Pool: p.Builds.Pool}); err != nil {
		return fmt.Errorf("builds: %w", err)
	}
	global, err := s.store.GlobalPolicies()
	if err != nil {
		return err
	}
	ps := app.ForProject(global, p.Name, p.Policies)
	for _, env := range p.Environments {
		if err := app.CheckBuildPool(ps, env, p.Builds.Pool); err != nil {
			return fmt.Errorf("builds.pool: %w", err)
		}
	}
	return nil
}

// buildOptsFor are the options of a build of a: where it pushes, its pool
// and its architecture.
func (s *Server) buildOptsFor(a *app.App) (render.BuildOpts, store.BuildConfig, error) {
	o := s.buildOpts()
	c, err := s.store.BuildConfig()
	if err != nil {
		return o, c, err
	}
	if o.Pool, err = s.buildPoolFor(a, c); err != nil {
		return o, c, err
	}
	return o, c, s.placeBuild(a, &o)
}

// readyPools are the pools with a ready, eligible node.
func (s *Server) readyPools() (map[string]bool, error) {
	nodes, _, err := s.nomad.Nodes().List(nil)
	if err != nil {
		return nil, err
	}
	out := map[string]bool{}
	for _, n := range nodes {
		if n.Status == "ready" && n.SchedulingEligibility == "eligible" && !n.Drain {
			out[cmp.Or(n.NodePool, app.DefaultPool)] = true
		}
	}
	return out, nil
}

// submitBuild starts a rendered build, or puts it in the queue when it has
// to wait. With a limit every build goes through the queue, so that one
// replica counts them.
func (s *Server) submitBuild(a *app.App, job *api.Job, o render.BuildOpts, c store.BuildConfig, upload string) error {
	pool := cmp.Or(o.Pool, app.DefaultPool)
	wait := c.MaxRunning > 0
	if !wait && pool != app.DefaultPool {
		ready, err := s.readyPools()
		if err != nil {
			return err
		}
		wait = !ready[pool]
	}
	if !wait {
		// A build of the app still waiting would start after this one.
		if old, err := s.store.QueuedBuild(a.ID); err == nil && old != nil {
			s.buildReplaced(old)
			s.store.DropQueuedBuild(old)
		}
		s.sizeBuild(job, o.Archs)
		_, _, err := s.nomad.Jobs().Register(job, sysW)
		return err
	}
	now := time.Now().UTC()
	old, err := s.store.QueueBuild(&store.QueuedBuild{App: a.ID, Project: a.Project, Build: job.Meta["flotila.build"], Ref: job.Meta["flotila.ref"],
		Image: job.Meta["flotila.image"], Cache: job.Meta["flotila.cache"], By: o.By, Pool: pool, Time: now, Since: now, Upload: upload, Job: job})
	if err != nil {
		return err
	}
	if old != nil {
		s.buildReplaced(old)
	}
	s.runBuildQueue(now)
	return nil
}

// buildReplaced keeps a waiting build that a newer one replaced in the
// app's list of builds.
func (s *Server) buildReplaced(b *store.QueuedBuild) {
	if err := s.store.AddSkippedBuild(b.App, store.SkippedBuild{ID: b.Build, Ref: b.Ref, Time: b.Time, Reason: "a newer build took its place before it started"}); err != nil {
		slog.Warn("build queue: replaced build not noted", "app", b.App, "err", err)
	}
}

// queueState is what the waiting builds wait for.
type queueState struct {
	waiting []*store.QueuedBuild // in their order
	running map[string]bool      // apps whose build runs or is about to
	ready   map[string]bool      // pools with a ready node
	max     int
}

func (s *Server) readBuildQueue() (*queueState, error) {
	q := &queueState{running: map[string]bool{}}
	waiting, err := s.store.QueuedBuilds()
	if err != nil {
		if waiting == nil {
			return nil, err
		}
		slog.Warn("build queue: an entry cannot be read", "err", err)
	}
	slices.SortFunc(waiting, func(a, b *store.QueuedBuild) int {
		return cmp.Or(a.Since.Compare(b.Since), cmp.Compare(a.App, b.App))
	})
	q.waiting = waiting
	c, err := s.store.BuildConfig()
	if err != nil {
		return nil, err
	}
	q.max = c.MaxRunning
	if q.ready, err = s.readyPools(); err != nil {
		return nil, err
	}
	jobs, _, err := s.nomad.Jobs().ListOptions(&api.JobListOptions{Fields: &api.JobListFields{Meta: true}},
		&api.QueryOptions{Namespace: render.SystemNamespace, Prefix: render.BuildJobID("")})
	if err != nil {
		return nil, err
	}
	for _, j := range jobs {
		// A build Nomad has not placed holds its place, unless the nodes of
		// its pool went away: it would keep every other one waiting.
		if j.Status == "running" || j.Status == "pending" && q.ready[cmp.Or(j.Meta["flotila.pool"], app.DefaultPool)] {
			q.running[strings.TrimPrefix(j.ID, render.BuildJobID(""))] = true
		}
	}
	return q, nil
}

// waits says why b does not start now ("": it may).
func (q *queueState) waits(b *store.QueuedBuild) string {
	if !q.ready[b.Pool] {
		return fmt.Sprintf("waiting for a node: node pool %q has no ready node. It starts by itself once one joins (Cluster → Add node, or an autoscaling group of that pool)", b.Pool)
	}
	n := len(q.running)
	if q.running[b.App] { // it takes the place of the app's running build
		n--
	}
	if q.max > 0 && n >= q.max {
		return fmt.Sprintf("waiting for its turn: %d of at most %d builds at once are running", n, q.max)
	}
	return ""
}

// next is what starts now, with the running ones counted up.
func (q *queueState) next(held func(*store.QueuedBuild) bool) []*store.QueuedBuild {
	var out []*store.QueuedBuild
	for _, b := range q.waiting {
		if held(b) || q.waits(b) != "" {
			continue
		}
		q.running[b.App] = true
		out = append(out, b)
	}
	return out
}

// heldBuild is why a waiting build stays in the queue whatever room there
// is: a lockdown or an archive of its project ("": nothing holds it).
// During a lockdown only an admin can ask for a build (startPushedBuild
// refuses the others), and theirs runs.
func (s *Server) heldBuild(b *store.QueuedBuild) string {
	if l := s.lockdown(); lockdownCovers(l, b.Project, b.Project != "") && b.Time.After(l.At) {
		return s.archivedMsg(b.Project)
	}
	return s.lockedFor(b.Project)
}

// runBuildQueue starts the waiting builds whose turn it is: on one replica
// at a time, after each new build and with every pass of the reconciler.
func (s *Server) runBuildQueue(now time.Time) {
	if s.writable() != nil {
		return
	}
	s.buildQueueMu.Lock()
	defer s.buildQueueMu.Unlock()
	if paths, err := s.store.HasQueuedBuilds(); err != nil || !paths {
		return
	}
	if ok, err := s.store.TakeBuildQueueLease(replicaID, now, now.Add(time.Minute)); err != nil || !ok {
		return
	}
	q, err := s.readBuildQueue()
	if err != nil {
		slog.Warn("build queue", "err", err)
		return
	}
	for _, b := range q.next(func(b *store.QueuedBuild) bool { return s.heldBuild(b) != "" }) {
		// The lease lasts a minute: what is left starts with the next pass.
		if time.Since(now) > 30*time.Second {
			return
		}
		if err := s.startQueued(b); err != nil {
			slog.Warn("build queue: build not started, tried again", "app", b.App, "build", b.Build, "err", err)
		}
	}
}

// startQueued registers a waiting build and takes it out of the queue. The
// same job registered twice (a crash in between) is one build.
func (s *Server) startQueued(b *store.QueuedBuild) error {
	a, err := s.store.Get(b.App)
	if errors.Is(err, store.ErrNotFound) || err == nil && !a.Builds() {
		return s.store.DropQueuedBuild(b) // nothing left to build
	} else if err != nil {
		return err
	}
	if b.Upload == "" {
		// A GitHub App's token lives an hour: a new one for the wait.
		switch {
		case a.Source.GitHub != "":
			_, err = s.githubBuild(a, b.Ref)
		case a.Source.Git != "":
			_, err = s.gitBuild(a, b.Ref)
		}
		if err != nil {
			return err
		}
	}
	var archs []string
	for _, c := range b.Job.Constraints {
		if c.LTarget == "${attr.cpu.arch}" {
			archs = strings.Split(strings.NewReplacer("^(", "", ")$", "").Replace(c.RTarget), "|")
		}
	}
	s.sizeBuild(b.Job, archs)
	if _, _, err := s.nomad.Jobs().Register(b.Job, sysW); err != nil {
		return err
	}
	slog.Info("waiting build started", "app", b.App, "build", b.Build, "waited", time.Since(b.Time).Round(time.Second))
	return s.store.DropQueuedBuild(b)
}

// queuedView is an app's waiting build for its list of builds (nil: none).
func (s *Server) queuedView(appID string) *buildView {
	b, err := s.store.QueuedBuild(appID)
	if err != nil || b == nil {
		return nil
	}
	v := &buildView{ID: b.Build, Ref: b.Ref, Image: s.currentImage(b.Image), Status: "queued", Cache: b.Cache, By: b.By, Started: b.Time}
	if v.Reason = s.heldBuild(b); v.Reason != "" {
		return v
	}
	if q, err := s.readBuildQueue(); err == nil {
		if v.Reason = q.waits(b); v.Reason == "" {
			v.Reason = "starting"
		}
	}
	return v
}

// buildsWaitingForNode counts the queue's builds for a pool without a
// ready node, which an autoscaling group of it adds one for.
func (s *Server) buildsWaitingForNode(pool string) int {
	if ok, err := s.store.HasQueuedBuilds(); err != nil || !ok {
		return 0
	}
	q, err := s.readBuildQueue()
	if err != nil {
		return 0
	}
	n := 0
	for _, b := range q.waiting {
		if b.Pool == pool && !q.ready[pool] && s.heldBuild(b) == "" {
			n++
		}
	}
	if q.max > 0 { // no node for builds the limit keeps waiting anyway
		n = min(n, max(q.max-len(q.running), 0))
	}
	return n
}

// keepQueuedSources keeps the uploaded sources of waiting builds (on the
// replica that took them) from being swept as never fetched.
func (s *Server) keepQueuedSources(touch func(token string)) {
	bs, _ := s.store.QueuedBuilds()
	for _, b := range bs {
		if b.Upload != "" {
			touch(b.Upload)
		}
	}
}

type buildSettingsView struct {
	Pool       string `json:"pool"`
	MaxRunning int    `json:"max_running"`
	Running    int    `json:"running"`
	Waiting    int    `json:"waiting"`
	// PoolReady: the pool has a ready node.
	PoolReady bool `json:"pool_ready"`
}

func (s *Server) buildSettings() (*buildSettingsView, error) {
	c, err := s.store.BuildConfig()
	if err != nil {
		return nil, err
	}
	q, err := s.readBuildQueue()
	if err != nil {
		return nil, err
	}
	pool := cmp.Or(c.Pool, app.DefaultPool)
	return &buildSettingsView{Pool: pool, MaxRunning: c.MaxRunning, Running: len(q.running), Waiting: len(q.waiting), PoolReady: q.ready[pool]}, nil
}

// getBuildSettings: GET /api/cluster/builds (admin).
func (s *Server) getBuildSettings(w http.ResponseWriter, r *http.Request) {
	v, err := s.buildSettings()
	if err != nil {
		httpErr(w, 502, err)
		return
	}
	writeJSON(w, v)
}

// putBuildSettings: PUT /api/cluster/builds {pool, max_running} (admin):
// where builds run ("" or "default": the default pool) and how many at
// once (0: no limit). An omitted one is kept.
func (s *Server) putBuildSettings(w http.ResponseWriter, r *http.Request) {
	var b struct {
		Pool       *string `json:"pool"`
		MaxRunning *int    `json:"max_running"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&b); err != nil {
		httpErr(w, 400, err)
		return
	}
	c, err := s.store.BuildConfig()
	if err != nil {
		httpErr(w, 502, err)
		return
	}
	if b.Pool != nil {
		if c.Pool = *b.Pool; c.Pool == app.DefaultPool {
			c.Pool = ""
		}
		if c.Pool != "" && !app.ValidPool(c.Pool) {
			httpErr(w, 422, fmt.Errorf("pool %q: letters, digits, - and _ (not \"all\")", c.Pool))
			return
		}
		if err := s.checkPools(&app.Placement{Pool: c.Pool}); err != nil {
			httpErr(w, 422, err)
			return
		}
	}
	if b.MaxRunning != nil {
		if c.MaxRunning = *b.MaxRunning; c.MaxRunning < 0 || c.MaxRunning > maxBuildsAtOnce {
			httpErr(w, 422, fmt.Errorf("max_running must be 0-%d (0: no limit)", maxBuildsAtOnce))
			return
		}
	}
	if err := s.store.PutBuildConfig(c); err != nil {
		httpErr(w, 500, err)
		return
	}
	limit := "no limit at once"
	if c.MaxRunning > 0 {
		limit = fmt.Sprintf("at most %d at once", c.MaxRunning)
	}
	s.emit(store.Event{Time: time.Now().UTC(), Type: "build_settings_changed", Name: "builds", User: who(r).Name,
		Detail: "builds run in pool " + cmp.Or(c.Pool, app.DefaultPool) + ", " + limit})
	s.runBuildQueue(time.Now().UTC()) // a higher limit starts some now
	v, err := s.buildSettings()
	if err != nil {
		httpErr(w, 502, err)
		return
	}
	writeJSON(w, v)
}
