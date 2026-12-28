package server

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/registry"
	"github.com/pipozzz/flotila/internal/render"
	"github.com/pipozzz/flotila/internal/store"
	"golang.org/x/crypto/bcrypt"
)

// Per-project users in the managed build registry: each project gets a
// push login (its builds) and a pull login (its apps' tasks), and zot's
// access control limits both to the project's repositories. Build images
// are named after the app's ID, <project>--<environment>--<name>, so the
// glob "<project>--**" covers every app of the project, its previews,
// environment copies and followers (source.from_app stays in the
// project); apps from before project IDs get their exact name. The
// control plane keeps the shared push login (retention, signatures,
// catalog) and the shared pull login (scans) for every repository.
//
// flotila writes the htpasswd lines and the access control (JSON) into
// the registry job's variable; the job's file renders them into zot's
// files without a restart (zot reloads both). A registry job from before
// this (no ACCESS_CONTROL in its template) keeps the shared logins until
// the managed-registry loop has registered this release's file, once per
// control-plane version.

const (
	registryACLItem  = "ACCESS_CONTROL"
	registryUsersDue = time.Minute
	// A record whose project is not in the (stale) project list is
	// removed only after this, so a project created a moment ago on
	// another server keeps its logins.
	registryOrphanAge = 10 * time.Minute
)

func projectPushUser(p string) string { return "prj-" + p + "-push" }
func projectPullUser(p string) string { return "prj-" + p + "-pull" }

// projectRepoPattern is the glob of a project's repositories (segRe names
// never hold "--", so one project's glob never matches another's apps).
func projectRepoPattern(p string) string { return p + "--**" }

// legacyRepoPattern is an app's exact repository: zot uses the longest
// matching pattern, so a name as short as "**" gets braces.
func legacyRepoPattern(id string) string {
	if len(id) <= 2 {
		return "{" + id + "}"
	}
	return id
}

type zotPolicy struct {
	Users   []string `json:"users"`
	Actions []string `json:"actions"`
}

type zotRepoPolicy struct {
	Policies      []zotPolicy `json:"policies"`
	DefaultPolicy []string    `json:"defaultPolicy"`
}

type zotAccess struct {
	Repositories map[string]zotRepoPolicy `json:"repositories"`
}

// zotAccessControl is zot's accessControl: the shared push login does
// everything everywhere, the shared pull login reads everywhere, a
// project's logins only in its repositories; other users nothing.
func zotAccessControl(m *managedRegistry, projects []*store.RegistryProject, legacy map[string][]string) string {
	shared := []zotPolicy{{Users: []string{m.Username}, Actions: []string{"read", "create", "update", "delete"}}}
	if m.PullUsername != "" {
		shared = append(shared, zotPolicy{Users: []string{m.PullUsername}, Actions: []string{"read"}})
	}
	acl := zotAccess{Repositories: map[string]zotRepoPolicy{"**": {Policies: shared, DefaultPolicy: []string{}}}}
	for _, p := range projects {
		pol := zotRepoPolicy{Policies: append(slices.Clone(shared),
			zotPolicy{Users: []string{p.PushUser}, Actions: []string{"read", "create", "update"}},
			zotPolicy{Users: []string{p.PullUser}, Actions: []string{"read"}}), DefaultPolicy: []string{}}
		acl.Repositories[projectRepoPattern(p.Project)] = pol
		for _, id := range legacy[p.Project] {
			acl.Repositories[legacyRepoPattern(id)] = pol
		}
	}
	b, _ := json.Marshal(acl) // map keys sorted: the same input, the same text
	return string(b)
}

// sharedHtpasswdLines are the shared logins' lines: the current ones kept
// (checked against the passwords when verify), missing ones hashed.
func sharedHtpasswdLines(cur string, m *managedRegistry, verify bool) ([]string, error) {
	have := map[string]string{}
	for _, l := range strings.Split(cur, "\n") {
		l = strings.TrimSpace(l)
		if u, _, ok := strings.Cut(l, ":"); ok {
			have[u] = l
		}
	}
	var out []string
	for _, u := range [][2]string{{m.Username, m.Password}, {m.PullUsername, m.PullPassword}} {
		if u[0] == "" || u[1] == "" {
			continue
		}
		if l, ok := have[u[0]]; ok && (!verify || htpasswdHas(l, u[0], u[1])) {
			out = append(out, l)
			continue
		}
		hash, err := bcrypt.GenerateFromPassword([]byte(u[1]), bcrypt.DefaultCost)
		if err != nil {
			return nil, err
		}
		out = append(out, u[0]+":"+string(hash))
	}
	return out, nil
}

// setRegistryAccess puts the htpasswd lines (shared logins first, then
// each project's two) and the access control into the registry job's
// items; false when they were already so.
func setRegistryAccess(items map[string]string, m *managedRegistry, projects []*store.RegistryProject, legacy map[string][]string, verify bool) (bool, error) {
	lines, err := sharedHtpasswdLines(items["HTPASSWD"], m, verify)
	if err != nil {
		return false, err
	}
	for _, p := range projects {
		lines = append(lines, p.PushUser+":"+p.PushHash, p.PullUser+":"+p.PullHash)
	}
	htp, acl := strings.Join(lines, "\n"), zotAccessControl(m, projects, legacy)
	if items["HTPASSWD"] == htp && items[registryACLItem] == acl {
		return false, nil
	}
	items["HTPASSWD"], items[registryACLItem] = htp, acl
	return true, nil
}

// legacyRepos are the apps whose ID does not start with their project
// (records from before project IDs), by project.
func (s *Server) legacyRepos() (map[string][]string, error) {
	names, err := s.store.List()
	if err != nil {
		return nil, err
	}
	out := map[string][]string{}
	for _, n := range names {
		if strings.Contains(n, "--") {
			continue
		}
		if a, err := s.store.Get(n); err == nil && !strings.HasPrefix(a.ID, a.Project+"--") {
			out[a.Project] = append(out[a.Project], a.ID)
		}
	}
	return out, nil
}

// renderRegistryAccess writes the htpasswd and the access control of the
// project records into the registry job's variable, check-and-set (a
// project added meanwhile by another replica is read again).
func (s *Server) renderRegistryAccess() error {
	legacy, err := s.legacyRepos()
	if err != nil {
		return err
	}
	for range 5 {
		m, err := s.managedRegistry()
		if err != nil || m == nil || m.Password == "" {
			return err
		}
		projects, err := s.store.ListRegistryProjects()
		if err != nil {
			return err
		}
		v, _, err := s.nomad.Variables().Peek(registryVarPath, nil)
		if err != nil {
			return err
		}
		if v == nil {
			v = &api.Variable{Path: registryVarPath, Namespace: "default", Items: api.VariableItems{}}
		}
		items := map[string]string(v.Items)
		if changed, err := setRegistryAccess(items, m, projects, legacy, false); err != nil || !changed {
			return err
		}
		if v.ModifyIndex == 0 {
			_, _, err = s.nomad.Variables().CheckedCreate(v, nil)
		} else {
			_, _, err = s.nomad.Variables().CheckedUpdate(v, nil)
		}
		if errors.As(err, new(api.ErrCASConflict)) {
			continue
		}
		return err
	}
	return errors.New("registry access: the registry's variable kept changing")
}

// newRegistryProject makes a project's two logins.
func newRegistryProject(project string, now time.Time) (*store.RegistryProject, error) {
	r := &store.RegistryProject{Project: project, PushUser: projectPushUser(project), PullUser: projectPullUser(project), Created: now}
	return r, newRegistryPasswords(r)
}

// newRegistryPasswords sets new passwords (and their hashes) for both
// logins.
func newRegistryPasswords(r *store.RegistryProject) error {
	r.PushPassword, r.PullPassword = newRegistryPassword(), newRegistryPassword()
	for _, x := range []struct{ pass, hash *string }{{&r.PushPassword, &r.PushHash}, {&r.PullPassword, &r.PullHash}} {
		h, err := bcrypt.GenerateFromPassword([]byte(*x.pass), bcrypt.DefaultCost)
		if err != nil {
			return err
		}
		*x.hash = string(h)
	}
	return nil
}

// ensureRegistryProject gives a project its logins (and the registry its
// lines for them) when it has none; created: made now.
func (s *Server) ensureRegistryProject(project string) (r *store.RegistryProject, created bool, err error) {
	r, err = s.store.GetRegistryProject(project)
	if err == nil || !errors.Is(err, store.ErrNotFound) {
		return r, false, err
	}
	if r, err = newRegistryProject(project, time.Now().UTC()); err != nil {
		return nil, false, err
	}
	if err := s.store.PutRegistryProject(r); errors.Is(err, store.ErrConflict) {
		r, err := s.store.GetRegistryProject(project) // another replica was first
		return r, false, err
	} else if err != nil {
		return nil, false, err
	}
	slog.Info("registry: project logins created", "project", project)
	return r, true, s.renderRegistryAccess()
}

// registryJobHasACL: the registered registry job renders the access
// control from its variable (this release's file).
func registryJobHasACL(job *api.Job) bool {
	if job == nil {
		return false
	}
	for _, tg := range job.TaskGroups {
		for _, t := range tg.Tasks {
			for _, tp := range t.Templates {
				if tp.EmbeddedTmpl != nil && strings.Contains(*tp.EmbeddedTmpl, `"`+registryACLItem+`"`) {
					return true
				}
			}
		}
	}
	return false
}

// registryJobKeepsDisk: the registered registry job, when bound to a
// machine (bound), waits for that machine after an outage: Nomad would
// otherwise replace the instance there with an empty one and its images
// would be gone.
func registryJobKeepsDisk(job *api.Job, bound bool) bool {
	if job == nil || !bound {
		return true
	}
	for _, tg := range job.TaskGroups {
		if tg.Disconnect == nil {
			return false
		}
	}
	return true
}

// registryProjectsMode: whether builds and apps use per-project logins
// in the managed registry now, and why not. m: the managed registry's
// record (nil: none).
func (s *Server) registryProjectsMode() (m *managedRegistry, on bool, reason string) {
	m, err := s.managedRegistry()
	switch {
	case err != nil:
		return nil, false, "the registry's settings cannot be read: " + err.Error()
	case m == nil || m.Host() == "":
		return m, false, "no managed build registry"
	case m.Password == "" || m.PullPassword == "":
		return m, false, "the registry's logins are not set up yet"
	}
	job, _, err := s.nomad.Jobs().Info("flotila-registry", &api.QueryOptions{Namespace: "default"})
	switch {
	case isNotFound(err):
		return m, false, "the build registry is not installed"
	case err != nil:
		return m, false, "the registry job cannot be read: " + err.Error()
	case !registryJobHasACL(job):
		return m, false, "the registry job predates per-project users: install the build registry again on the Components page"
	}
	return m, true, ""
}

// projectPullItems are the pull credentials an app of project gets for
// image: its project's pull login in the managed registry while
// per-project users are on, else the host's stored credentials.
func (s *Server) projectPullItems(project, image string, mode func() (*managedRegistry, bool)) (map[string]string, error) {
	if image == "" {
		return nil, nil
	}
	if m, on := mode(); on && project != "" && registry.Parse(image).Host == m.Host() {
		r, _, err := s.ensureRegistryProject(project)
		if err != nil {
			return nil, fmt.Errorf("registry logins of project %s: %w", project, err)
		}
		return map[string]string{"username": r.PullUser, "password": r.PullPassword}, nil
	}
	return s.pullAuthItems(image)
}

// modeOnce reads the mode at most once for a batch of copies.
func (s *Server) modeOnce() func() (*managedRegistry, bool) {
	var m *managedRegistry
	var on, done bool
	return func() (*managedRegistry, bool) {
		if !done {
			m, on, _ = s.registryProjectsMode()
			done = true
		}
		return m, on
	}
}

// resyncProjectPullAuth refreshes the pull credential copies of the
// project's apps with images on host ("" project: every project's).
func (s *Server) resyncProjectPullAuth(host, project string) (int, error) {
	names, err := s.store.List()
	if err != nil {
		return 0, err
	}
	n := 0
	for _, name := range names {
		a, err := s.store.Get(name)
		if err != nil || (project != "" && a.Project != project) ||
			!slices.ContainsFunc(pullAuthCopies(a), func(c pullCopy) bool { return c.image != "" && registry.Parse(c.image).Host == host }) {
			continue
		}
		n++
		if err := s.syncPullAuth(a, nil); err != nil {
			return n, fmt.Errorf("%s: %w", a.ID, err)
		}
	}
	return n, nil
}

// registryUsersDueNow: the loop's reconcile runs once a minute per replica.
func (s *Server) registryUsersDueNow(now time.Time) bool {
	s.regUsers.mu.Lock()
	defer s.regUsers.mu.Unlock()
	if now.Sub(s.regUsers.at) < registryUsersDue {
		return false
	}
	s.regUsers.at = now
	return true
}

type registryUsersClock struct {
	mu sync.Mutex
	at time.Time
}

// reconcileRegistryProjects (the managed-registry loop, under its lease):
// registers this release's registry job when the running one predates
// per-project users, gives every project its logins, drops the logins of
// projects that are gone, writes the registry's access, and moves the
// apps' pull credentials when the mode changed.
func (s *Server) reconcileRegistryProjects() error {
	m, err := s.managedRegistry()
	if err != nil || m == nil || m.Host() == "" || m.Password == "" {
		return err
	}
	if err := s.upgradeRegistryJob(m); err != nil {
		slog.Warn("registry: registering this release's job", "err", err)
	}
	m, on, _ := s.registryProjectsMode()
	if m == nil {
		return nil
	}
	projects, err := s.store.ListProjects()
	if err != nil {
		return err
	}
	recs, err := s.store.ListRegistryProjects()
	if err != nil {
		return err
	}
	have := map[string]bool{}
	for _, r := range recs {
		have[r.Project] = true
	}
	var created []string
	exists := map[string]bool{}
	for _, p := range projects {
		exists[p.Name] = true
		if !on || have[p.Name] {
			continue
		}
		r, err := newRegistryProject(p.Name, time.Now().UTC())
		if err != nil {
			return err
		}
		if err := s.store.PutRegistryProject(r); err != nil && !errors.Is(err, store.ErrConflict) {
			return err
		} else if err == nil {
			created = append(created, p.Name)
		}
	}
	for _, r := range recs {
		if !exists[r.Project] && time.Since(r.Created) > registryOrphanAge {
			if err := s.store.DeleteRegistryProject(r.Project); err != nil {
				return err
			}
			slog.Info("registry: logins of a removed project deleted", "project", r.Project)
		}
	}
	if err := s.renderRegistryAccess(); err != nil {
		return err
	}
	if on != m.PerProject {
		// Every app's copies move to (or back from) its project's login.
		if _, err := s.resyncProjectPullAuth(m.Host(), ""); err != nil {
			return err
		}
		if m, err = s.managedRegistry(); err != nil || m == nil {
			return err
		}
		m.PerProject = on
		if err := s.putManagedRecord(m); err != nil {
			return err
		}
		slog.Info("registry: per-project users", "on", on)
		return nil
	}
	for _, p := range created {
		if _, err := s.resyncProjectPullAuth(m.Host(), p); err != nil {
			return err
		}
	}
	return nil
}

// upgradeRegistryJob registers this release's registry job (same values,
// images that follow the release moved) when the running one cannot
// render per-project access or loses its images with an outage of its
// machine; once per control-plane version.
func (s *Server) upgradeRegistryJob(m *managedRegistry) error {
	if m.Upgraded == Version {
		return nil
	}
	c, _ := componentByKey("registry")
	job := s.installedJob(c)
	if job == nil || (registryJobHasACL(job) && registryJobKeepsDisk(job, m.Address != "")) {
		return nil
	}
	m.Upgraded = Version // tried once, whatever happens
	if err := s.putManagedRecord(m); err != nil {
		return err
	}
	src := componentFile(c)
	if src == "" {
		return nil
	}
	values := map[string]string{}
	for _, v := range s.componentForm(c, src, job).Variables {
		values[v.Name] = v.Value
	}
	if _, err := s.installComponent(c, values, "flotila (this release's registry job)"); err != nil {
		return err
	}
	s.emit(store.Event{Time: time.Now().UTC(), Type: "jobs_rerendered", Name: Version, User: "flotila", Detail: "build registry re-registered with this release's job"})
	return nil
}

// syncBuildPushAuth gives the app's build job the managed registry's
// login (its task's own variable): the app's project's push login while
// per-project users are on, else the shared one; or removes it when
// builds push elsewhere.
func (s *Server) syncBuildPushAuth(appID string) error {
	project := ""
	if a, err := s.store.Get(appID); err == nil {
		project = a.Project
	}
	return s.syncBuildPushAuthFor(appID, project)
}

func (s *Server) syncBuildPushAuthFor(appID, project string) error {
	path := render.BuildPushAuthPath(appID)
	m, on, _ := s.registryProjectsMode()
	o := s.buildOpts()
	if m.Host() == "" || m.Password == "" || strings.SplitN(o.Registry, "/", 2)[0] != m.Host() {
		if cur, err := s.store.GetVar(render.SystemNamespace, path); err != nil || cur == nil {
			return err
		}
		return s.store.PutVar(render.SystemNamespace, path, nil)
	}
	user, pass := m.Username, m.Password
	if on {
		if project == "" {
			return fmt.Errorf("build of %s: no project for its registry login", appID)
		}
		r, _, err := s.ensureRegistryProject(project)
		if err != nil {
			return fmt.Errorf("registry logins of project %s: %w", project, err)
		}
		user, pass = r.PushUser, r.PushPassword
	}
	auth := base64.StdEncoding.EncodeToString([]byte(user + ":" + pass))
	return s.store.PutVar(render.SystemNamespace, path, map[string]string{"REGISTRY_AUTH": auth})
}

// registryProjectView is GET /api/projects/{project}/registry: the
// project's logins without passwords.
type registryProjectView struct {
	Enabled bool   `json:"enabled"`
	Reason  string `json:"reason,omitempty"`
	Host    string `json:"host,omitempty"`
	// Repositories: the glob of the project's repositories (and the exact
	// names of its apps from before project IDs).
	Repositories []string   `json:"repositories,omitempty"`
	PushUser     string     `json:"push_user,omitempty"`
	PullUser     string     `json:"pull_user,omitempty"`
	Created      *time.Time `json:"created,omitempty"`
	Rotated      *time.Time `json:"rotated,omitempty"`
	RotatedBy    string     `json:"rotated_by,omitempty"`
}

func (s *Server) registryProjectState(project string) (registryProjectView, error) {
	m, on, reason := s.registryProjectsMode()
	v := registryProjectView{Enabled: on, Reason: reason, Host: m.Host()}
	if !on {
		return v, nil
	}
	v.Repositories = []string{projectRepoPattern(project)}
	if legacy, err := s.legacyRepos(); err == nil {
		v.Repositories = append(v.Repositories, legacy[project]...)
	}
	r, err := s.store.GetRegistryProject(project)
	if errors.Is(err, store.ErrNotFound) {
		return v, nil // made at the project's first build or deploy, or by the loop
	} else if err != nil {
		return v, err
	}
	v.PushUser, v.PullUser, v.Created, v.RotatedBy = r.PushUser, r.PullUser, &r.Created, r.RotatedBy
	if !r.Rotated.IsZero() {
		v.Rotated = &r.Rotated
	}
	return v, nil
}

// GET /api/projects/{project}/registry
func (s *Server) getRegistryProject(w http.ResponseWriter, r *http.Request) {
	p := r.PathValue("project")
	if _, err := s.store.GetProject(p); errors.Is(err, store.ErrNotFound) {
		httpErr(w, 404, err)
		return
	} else if err != nil {
		httpErr(w, 500, err)
		return
	}
	v, err := s.registryProjectState(p)
	if err != nil {
		httpErr(w, 502, err)
		return
	}
	writeJSON(w, v)
}

// POST /api/projects/{project}/registry/rotate: new passwords for both of
// the project's logins. Running builds keep the old push login (their
// push fails; build again); apps get the new pull login at once (used at
// their next image pull).
func (s *Server) rotateRegistryProject(w http.ResponseWriter, r *http.Request) {
	p := r.PathValue("project")
	if _, err := s.store.GetProject(p); errors.Is(err, store.ErrNotFound) {
		httpErr(w, 404, err)
		return
	} else if err != nil {
		httpErr(w, 500, err)
		return
	}
	m, on, reason := s.registryProjectsMode()
	if !on {
		httpErr(w, 409, fmt.Errorf("per-project registry users are off: %s", reason))
		return
	}
	rec, created, err := s.ensureRegistryProject(p)
	if err != nil {
		httpErr(w, 502, err)
		return
	}
	if !created {
		if err := newRegistryPasswords(rec); err != nil {
			httpErr(w, 500, err)
			return
		}
		rec.Rotated, rec.RotatedBy = time.Now().UTC(), who(r).Name
		if err := s.store.PutRegistryProject(rec); errors.Is(err, store.ErrConflict) {
			httpErr(w, 409, errors.New("the project's registry logins changed meanwhile; try again"))
			return
		} else if err != nil {
			httpErr(w, 500, err)
			return
		}
		if err := s.renderRegistryAccess(); err != nil {
			httpErr(w, 502, fmt.Errorf("rotated, but the registry's access was not written (the loop retries): %w", err))
			return
		}
	}
	if _, err := s.resyncProjectPullAuth(m.Host(), p); err != nil {
		httpErr(w, 502, fmt.Errorf("rotated, but copying to apps failed (retried on their next deploy): %w", err))
		return
	}
	addAuditNote(r, "registry logins rotated")
	s.emit(store.Event{Time: time.Now().UTC(), Type: "registry_credentials_rotated", Project: p, Name: p, User: who(r).Name})
	slog.Info("registry: project logins rotated", "project", p, "user", who(r).Name)
	s.getRegistryProject(w, r)
}

// removeRegistryProject drops a deleted project's logins and their lines.
func (s *Server) removeRegistryProject(project string) error {
	if _, err := s.store.GetRegistryProject(project); errors.Is(err, store.ErrNotFound) {
		return nil
	} else if err != nil {
		return err
	}
	if err := s.store.DeleteRegistryProject(project); err != nil {
		return err
	}
	return s.renderRegistryAccess()
}

// registryProjectsSummary is the Components page's line.
type registryProjectsSummary struct {
	Enabled  bool   `json:"enabled"`
	Reason   string `json:"reason,omitempty"`
	Projects int    `json:"projects"`
}

func (s *Server) registryProjectsSummary() registryProjectsSummary {
	_, on, reason := s.registryProjectsMode()
	out := registryProjectsSummary{Enabled: on, Reason: reason}
	if on {
		if recs, err := s.store.ListRegistryProjects(); err == nil {
			out.Projects = len(recs)
		}
	}
	return out
}

// appImageProjectWarning: an app whose image is another project's
// repository in the managed registry cannot pull it.
func (s *Server) appImageProjectWarning(a *app.App) string {
	if a.Image == "" {
		return ""
	}
	m, on, _ := s.registryProjectsMode()
	ref := registry.Parse(a.Image)
	// Apps from before project IDs (no "--") are not checked.
	if !on || ref.Host != m.Host() || !strings.Contains(ref.Repo, "--") || strings.HasPrefix(ref.Repo, a.Project+"--") {
		return ""
	}
	return fmt.Sprintf("image: %s is not one of project %s's repositories in the build registry, so its apps cannot pull it (each project's apps pull only its own builds)", ref.Repo, a.Project)
}
