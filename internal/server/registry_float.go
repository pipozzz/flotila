package server

import (
	"context"
	"crypto/tls"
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
	"github.com/pipozzz/flotila/internal/netguard"
	"github.com/pipozzz/flotila/internal/render"
	"github.com/pipozzz/flotila/internal/s3check"
	"github.com/pipozzz/flotila/internal/store"
)

// A build registry that survives its machine. bootstrap.sh binds the
// registry to the first node's private address, which is also part of every
// build image's name: with that node gone nothing can pull them, bucket or
// not. With "survive" on, the images live in an S3 bucket and are named by
// the registry's domain (through the edge), so Nomad starts the registry on
// any machine.
//
// The managed-registry loop makes the switch, each step safe to repeat:
// the registry serves the domain next to its address and has copied its
// disk to the bucket (the job's copy task); once the domain answers and no
// build runs, the domain becomes the images' host and the job drops the
// address; then every app whose job still names the old host is deployed
// again under the new one, one at a time. Records keep the names they were
// written with: hosts in Past read as the current one (currentImage).
type registryFloat struct {
	Survive  bool `json:"survive,omitempty"`  // what the admin asked for
	Floating bool `json:"floating,omitempty"` // images are named by the domain, the job is not bound to Address
	Moving   bool `json:"moving,omitempty"`   // apps may still run images under a past host
	// Past: earlier hosts of the same images.
	Past      []string `json:"past,omitempty"`
	MoveApp   string   `json:"move_app,omitempty"` // the app deployed last
	MoveSince int64    `json:"move_since,omitempty"`
	MoveLeft  int      `json:"move_left,omitempty"` // apps still to deploy
	MoveError string   `json:"move_error,omitempty"`
}

// registryMoveView is a switch in progress.
type registryMoveView struct {
	Step  string `json:"step"` // "registry" (waiting for the domain), "apps"
	Left  int    `json:"left,omitempty"`
	Error string `json:"error,omitempty"` // what it waits for or what failed
}

func (m *managedRegistry) moveView() *registryMoveView {
	switch {
	case m.Survive != m.Floating:
		return &registryMoveView{Step: "registry", Error: m.MoveError}
	case m.Moving:
		return &registryMoveView{Step: "apps", Left: m.MoveLeft, Error: m.MoveError}
	}
	return nil
}

// addr is the address the registry is bound to ("" when any machine may
// run it).
func (m *managedRegistry) addr() string {
	if m.Floating {
		return ""
	}
	return m.Address
}

// registryHosts caches the record's hosts: every app record read asks.
type registryHosts struct {
	mu   sync.Mutex
	at   time.Time
	host string
	past []string
}

const registryHostsTTL = 10 * time.Second

func (h *registryHosts) set(m *managedRegistry) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.at, h.host, h.past = time.Now(), "", nil
	if m != nil {
		h.host, h.past = m.Host(), slices.Clone(m.Past)
	}
}

func (s *Server) registryHosts() (host string, past []string) {
	h := &s.regHosts
	h.mu.Lock()
	host, past = h.host, h.past
	fresh := time.Since(h.at) < registryHostsTTL
	h.mu.Unlock()
	if fresh {
		return host, past
	}
	m, err := s.managedRegistry()
	if err != nil {
		return host, past // the last known
	}
	h.set(m)
	if m == nil {
		return "", nil
	}
	return m.Host(), m.Past
}

// currentImage is the name a build image has now: its host is the
// registry's current one when it was named under a past host.
func (s *Server) currentImage(ref string) string {
	first, rest, ok := strings.Cut(ref, "/")
	if !ok || !strings.ContainsAny(first, ".:") {
		return ref
	}
	if host, past := s.registryHosts(); host != "" && first != host && slices.Contains(past, first) {
		return host + "/" + rest
	}
	return ref
}

// checkSurvive: what surviving a machine failure needs.
func (s *Server) checkSurvive(ctx context.Context, m *managedRegistry, domain string, c s3check.Config, items map[string]string) error {
	switch {
	case s.build.Registry != "":
		return errors.New("survive: builds push to FLOTILA_REGISTRY, not to this registry")
	case domain == "":
		return errors.New("survive: needs a domain, the one address that stays when the registry moves to another machine")
	case c.Bucket == "":
		return errors.New("survive: needs an S3 bucket: images on a machine's disk are lost with it")
	}
	if items["REGISTRY_STORAGE_S3_BUCKET"] == c.Bucket && m.Survive {
		return nil
	}
	if err := s.checkBucket(ctx, c); err != nil {
		return fmt.Errorf("storage check failed: %w", err)
	}
	return nil
}

// registryValues are the running registry job's variables (none: not
// installed).
func (s *Server) registryValues() map[string]string {
	c, _ := componentByKey("registry")
	values := map[string]string{}
	if src, job := componentFile(c), s.installedJob(c); job != nil && src != "" {
		for _, v := range s.componentForm(c, src, job).Variables {
			values[v.Name] = v.Value
		}
	}
	return values
}

// registerRegistry registers this release's registry job for the record,
// keeping the other values (disk, image) of the running one.
func (s *Server) registerRegistry(m *managedRegistry, by string) error {
	c, _ := componentByKey("registry")
	values := s.registryValues()
	values["domain"], values["address"] = m.Domain, m.addr()
	_, err := s.installComponent(c, values, by)
	return err
}

// probeRegistry: the registry answers its push login at host.
func (s *Server) probeRegistry(m *managedRegistry, host string, plain bool) error {
	if s.regProbe != nil { // tests
		return s.regProbe(host)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, cond(plain, "http", "https")+"://"+host+"/v2/", nil)
	if err != nil {
		return err
	}
	req.SetBasicAuth(m.Username, m.Password)
	t := netguard.Private.Transport()
	t.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12}
	resp, err := (&http.Client{Transport: t}).Do(req)
	if err != nil {
		return fmt.Errorf("%s does not answer (check its DNS record and the edge): %w", host, err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s answers %d instead of the registry (check its DNS record and the edge)", host, resp.StatusCode)
	}
	return nil
}

// registrySettled: the registry's last registration is rolled out.
func (s *Server) registrySettled() error {
	c, _ := componentByKey("registry")
	st := s.componentState(c)
	if !st.Installed {
		return errors.New("the registry is not installed: install it on the Components page")
	}
	dep, _, err := s.nomad.Jobs().LatestDeployment(c.Job, &api.QueryOptions{Namespace: c.Namespace})
	if err != nil && !isNotFound(err) {
		return err
	}
	if st.Health != "ok" || (dep != nil && dep.Status != "successful") {
		return errors.New("waiting for the registry to start (its images are copied to the bucket first)")
	}
	return nil
}

// addressReady: the node the registry's address belongs to is up.
func (s *Server) addressReady(address string) (bool, error) {
	ip, _, _ := strings.Cut(address, ":")
	nodes, _, err := s.nomad.Nodes().List(&api.QueryOptions{AllowStale: true})
	if err != nil {
		return false, err
	}
	return slices.ContainsFunc(nodes, func(n *api.NodeListStub) bool { return n.Address == ip && n.Status == "ready" }), nil
}

// buildsRunning: a build in progress pushes to the host it started with.
func (s *Server) buildsRunning() (bool, error) {
	stubs, _, err := s.nomad.Jobs().List(&api.QueryOptions{Namespace: render.SystemNamespace, Prefix: "flotila-build-"})
	if err != nil {
		return false, err
	}
	return slices.ContainsFunc(stubs, func(j *api.JobListStub) bool { return j.Status != "dead" }), nil
}

// moveRegistry (the managed-registry loop, under its lease) takes the next
// step of a switch and records what it waits for.
func (s *Server) moveRegistry() {
	m, err := s.managedRegistry()
	if err != nil || m == nil {
		return
	}
	before := fmt.Sprintf("%+v", m.registryFloat)
	step := s.moveApps
	if m.Survive != m.Floating {
		step = s.moveHost
	}
	err = step(m)
	m.MoveError = ""
	if err != nil {
		m.MoveError = clip(err.Error())
	}
	if fmt.Sprintf("%+v", m.registryFloat) == before {
		return
	}
	// Only the switch's own fields: settings saved meanwhile stay.
	cur, err := s.managedRegistry()
	if err != nil || cur == nil {
		return
	}
	survive := cur.Survive
	cur.registryFloat = m.registryFloat
	cur.Survive = survive
	if err := s.putManagedRecord(cur); err != nil {
		slog.Warn("registry: move", "err", err)
	}
}

// moveHost makes the domain (or, switched off, the address) the images'
// host once the registry answers there.
func (s *Server) moveHost(m *managedRegistry) error {
	ready := false
	if m.Address != "" {
		var err error
		if ready, err = s.addressReady(m.Address); err != nil {
			return err
		}
	}
	if m.Survive {
		// With its machine gone the registry cannot run where it is
		// bound: there is nothing to wait for.
		if ready || m.Address == "" {
			if err := s.registrySettled(); err != nil {
				return err
			}
			if err := s.probeRegistry(m, m.Domain, false); err != nil {
				return err
			}
		}
	} else if m.Address != "" && !ready {
		return fmt.Errorf("the machine with the address %s is not up", m.Address)
	}
	if busy, err := s.buildsRunning(); err != nil {
		return err
	} else if busy {
		return errors.New("waiting for the running builds to finish")
	}
	items, err := s.registryItems()
	if err != nil {
		return err
	}
	old := m.Host()
	m.Floating, m.MoveApp = m.Survive, ""
	if err := s.applyManagedRegistry(m, old, items); err != nil {
		return err
	}
	if err := s.registerRegistry(m, "flotila (registry move)"); err != nil {
		return fmt.Errorf("registering the registry: %w", err)
	}
	slog.Info("registry: images have a new host", "from", old, "to", m.Host())
	s.emit(store.Event{Time: time.Now().UTC(), Type: "registry_moved", Name: m.Host(), User: "flotila", Detail: "build images are now pulled from " + m.Host() + " instead of " + old})
	return nil
}

// moveApps deploys the next app whose jobs still name a past host.
func (s *Server) moveApps(m *managedRegistry) error {
	// The registration that belongs to the new host failed or was undone.
	if v := s.registryValues(); len(v) > 0 && (v["address"] != m.addr() || v["domain"] != m.Domain) {
		return s.registerRegistry(m, "flotila (registry move)")
	}
	if err := s.registrySettled(); err != nil {
		return err
	}
	if err := s.probeRegistry(m, m.Host(), m.addr() != ""); err != nil {
		return err
	}
	if m.MoveApp != "" && time.Since(time.Unix(m.MoveSince, 0)) < 10*time.Minute {
		dep, _, err := s.nomad.Jobs().LatestDeployment(m.MoveApp, nil)
		if err != nil && !isNotFound(err) {
			return err
		}
		if dep != nil && dep.Status == "running" {
			return nil // one app at a time
		}
	}
	names, err := s.store.List()
	if err != nil {
		return err
	}
	var todo []string
	for _, n := range names {
		old, err := s.runsPastHost(n, m)
		if err != nil {
			return err
		}
		if old {
			todo = append(todo, n)
		}
	}
	m.MoveLeft = len(todo)
	if len(todo) == 0 {
		m.Moving, m.MoveApp = false, ""
		slog.Info("registry: every app pulls from its new host", "host", m.Host())
		return nil
	}
	var errs []error
	for _, n := range todo {
		done, err := s.moveApp(n)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", n, err))
			continue
		}
		if done {
			m.MoveApp, m.MoveSince = n, time.Now().Unix()
			m.MoveLeft--
			break
		}
	}
	return errors.Join(errs...)
}

// jobNamesPast: a task of the job pulls from a past host.
func jobNamesPast(job *api.Job, m *managedRegistry) bool {
	for _, tg := range job.TaskGroups {
		for _, t := range tg.Tasks {
			img, _ := t.Config["image"].(string)
			if h, _, ok := strings.Cut(img, "/"); ok && h != m.Host() && slices.Contains(m.Past, h) {
				return true
			}
		}
	}
	return false
}

// runsPastHost: the app's job or one of its cron jobs names a past host.
func (s *Server) runsPastHost(id string, m *managedRegistry) (bool, error) {
	a, err := s.store.GetSpec(id)
	if errors.Is(err, store.ErrNotFound) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	jobs := []string{id}
	for _, c := range a.Cron {
		jobs = append(jobs, app.CronJobID(id, c.Name))
	}
	for _, j := range jobs {
		job, _, err := s.nomad.Jobs().Info(j, nil)
		if isNotFound(err) {
			continue
		} else if err != nil {
			return false, err
		}
		if (job.Stop == nil || !*job.Stop) && jobNamesPast(job, m) {
			return true, nil
		}
	}
	return false, nil
}

// moveApp registers an app's jobs again with its image's current name:
// the same image, so its release command does not run and nothing waits for
// a promotion. false: something else is going on with it, later.
func (s *Server) moveApp(id string) (bool, error) {
	a, err := s.store.GetFresh(id)
	if err != nil {
		return false, err
	}
	if a.Restoring != nil || a.VolumeMove.Active() || len(a.Filling) > 0 || a.NeedsRelease() {
		return false, nil
	}
	if dep, _, err := s.nomad.Jobs().LatestDeployment(id, nil); err != nil && !isNotFound(err) {
		return false, err
	} else if dep != nil && dep.Status == "running" {
		return false, nil // a deploy or a canary in progress
	}
	if err := s.syncPullAuth(a, nil); err != nil {
		return false, err
	}
	for i := range a.Services {
		a.Services[i].Deploy = nil // rolling, this once
	}
	a.DeployBy = "flotila"
	if _, err := s.deployApp(a); err != nil {
		return false, err
	}
	if err := s.registerCron(a); err != nil {
		return false, err
	}
	slog.Info("registry: app deployed with its image's new name", "app", id, "image", a.Image)
	return true, nil
}
