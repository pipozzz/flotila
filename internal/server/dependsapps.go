package server

import (
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/render"
	"github.com/pipozzz/flotila/internal/store"
)

// Start order across apps (#649): a service's depends_on may name
// another app of the environment ({app, service}), and an app whose env
// or files reference another app's address (${{api.HOSTPORT}}) waits for
// it while that app is still starting, like WaitLinks for databases.

// depApps reads apps of a's environment by name, once each (nil: none).
type depApps struct {
	s     *Server
	top   *app.App
	cache map[string]*app.App
}

func (s *Server) depsEnv(a *app.App) *depApps {
	return &depApps{s: s, top: a, cache: map[string]*app.App{app.DBName(a.ID): a}}
}

func (e *depApps) get(name string) (*app.App, error) {
	if t, ok := e.cache[name]; ok {
		return t, nil
	}
	t, err := e.s.store.GetSpec(app.MakeID(e.top.Project, e.top.Environment, name))
	if errors.Is(err, store.ErrNotFound) {
		t, err = nil, nil
	}
	if err != nil {
		return nil, err
	}
	e.cache[name] = t
	return t, nil
}

// dependTarget is the service of t a dependency names: the named one, or
// t's first service with a port (nil: none with a port).
func dependTarget(t *app.App, svc string) *app.Service {
	if svc != "" {
		if sv := t.Service(svc); sv != nil && sv.Port > 0 {
			return sv
		}
		return nil
	}
	for i := range t.Services {
		if t.Services[i].Port > 0 {
			return &t.Services[i]
		}
	}
	return nil
}

// checkAppDepends checks a's dependencies on other apps at save: the app
// exists in the environment and has the service with a port, and no
// cycle runs through a, as far as the stored records show (an app saved
// later that closes a cycle is refused then).
func (s *Server) checkAppDepends(a *app.App) error {
	deps := a.AppDependencies()
	if len(deps) == 0 {
		return nil
	}
	env := s.depsEnv(a)
	for _, d := range deps {
		t, err := env.get(d.App)
		if err != nil {
			return err
		}
		switch {
		case t == nil:
			return fmt.Errorf("depends_on: no app %q in %s/%s", d.App, a.Project, a.Environment)
		case d.Service != "" && t.Service(d.Service) == nil:
			return fmt.Errorf("depends_on: app %q has no service %q", d.App, d.Service)
		case dependTarget(t, d.Service) == nil && d.Service != "":
			return fmt.Errorf("depends_on: service %s of app %q has no port, so nothing registers it to wait for", d.Service, d.App)
		case dependTarget(t, d.Service) == nil:
			return fmt.Errorf("depends_on: app %q has no service with a port to wait for", d.App)
		}
	}
	if c, err := appDependCycle(a, env); err != nil {
		return err
	} else if c != nil {
		return fmt.Errorf("depends_on: services wait for each other in a cycle across apps: %s", strings.Join(c, " -> "))
	}
	return nil
}

// appDependCycle looks for a cycle of waits through a's services: nodes
// are "<app>.<service>" in the environment, edges a service's
// depends_on (its own app's services and other apps'). Cycles that do
// not run through a are not a's to fix and are left alone.
func appDependCycle(a *app.App, env *depApps) ([]string, error) {
	self := app.DBName(a.ID)
	const (
		unseen = iota
		open
		done
	)
	state := map[string]int{}
	var stack []string
	var visit func(appName, svc string) ([]string, error)
	visit = func(appName, svc string) ([]string, error) {
		node := appName + "." + svc
		state[node] = open
		stack = append(stack, node)
		t, err := env.get(appName)
		if err != nil {
			return nil, err
		}
		var sv *app.Service
		if t != nil {
			sv = t.Service(svc)
		}
		if sv != nil {
			for _, d := range sv.DependsOn {
				var na, ns string
				switch {
				case d.Database != "":
					continue
				case d.App == "":
					na, ns = appName, d.Service
				default:
					na = d.App
					o, err := env.get(d.App)
					if err != nil {
						return nil, err
					}
					if o == nil {
						continue
					}
					tsv := dependTarget(o, d.Service)
					if tsv == nil {
						continue
					}
					ns = tsv.Name
				}
				next := na + "." + ns
				switch state[next] {
				case open:
					for i, n := range stack {
						if n != next {
							continue
						}
						c := append(append([]string{}, stack[i:]...), next)
						for _, x := range c {
							if strings.HasPrefix(x, self+".") {
								return c, nil
							}
						}
						break // not through a: someone else's
					}
				case unseen:
					if c, err := visit(na, ns); c != nil || err != nil {
						return c, err
					}
				}
			}
		}
		stack = stack[:len(stack)-1]
		state[node] = done
		return nil, nil
	}
	for _, sv := range a.Services {
		if state[self+"."+sv.Name] == unseen {
			if c, err := visit(self, sv.Name); c != nil || err != nil {
				return c, err
			}
		}
	}
	return nil, nil
}

// resolveAppDepends fills, before a deploy renders the job, the Consul
// service of each dependency on another app (left empty when that app
// or service is gone: nothing to wait for) and WaitApps: the services of
// other apps a's env or files reference whose job is still starting, unless
// that job itself waits for one of a's services (two apps starting at once
// that reference each other would otherwise wait for each other).
func (s *Server) resolveAppDepends(a *app.App) {
	env := s.depsEnv(a)
	for i := range a.Services {
		for j := range a.Services[i].DependsOn {
			d := &a.Services[i].DependsOn[j]
			if d.App == "" {
				continue
			}
			d.Consul = ""
			if t, err := env.get(d.App); err == nil && t != nil {
				if sv := dependTarget(t, d.Service); sv != nil {
					d.Consul = t.ConsulName(sv.Name)
				}
			}
		}
	}
	a.WaitApps = nil
	refs := a.AllAddrRefs()
	if len(refs) == 0 {
		return
	}
	own := map[string]bool{}
	for _, sv := range a.Services {
		own[a.ConsulName(sv.Name)] = true
		for _, ep := range sv.ExtraPorts {
			own[a.ExtraConsulName(sv.Name, ep.Name)] = true
		}
	}
	starting := map[string]*api.Job{} // app name -> its job while starting
	for _, r := range refs {
		if r.App == "" || r.App == app.DBName(a.ID) {
			continue
		}
		job, seen := starting[r.App]
		if !seen {
			job = s.jobStarting(app.MakeID(a.Project, a.Environment, r.App))
			starting[r.App] = job
		}
		if job == nil || waitsForAny(job, own) {
			continue
		}
		a.WaitApps = append(a.WaitApps, app.Dependency{App: r.App, Service: r.Svc, Consul: r.Service})
	}
}

// jobStarting is job id while it is registered, not stopped and has no
// healthy running allocation yet (nil otherwise, or when unreadable).
func (s *Server) jobStarting(id string) *api.Job {
	job, _, err := s.nomad.Jobs().Info(id, nil)
	if err != nil || job == nil || (job.Stop != nil && *job.Stop) {
		return nil
	}
	allocs, _, err := s.nomad.Jobs().Allocations(id, false, nil)
	if err != nil || anyHealthy(allocs) {
		return nil
	}
	return job
}

// dependsServiceRe finds the Consul service a depends-on template watches.
var dependsServiceRe = regexp.MustCompile(`service "([^"|]+)`)

// waitsForAny reports whether a group of job waits for one of the Consul
// services in names (its depends-on task's templates).
func waitsForAny(job *api.Job, names map[string]bool) bool {
	for _, tg := range job.TaskGroups {
		for _, t := range tg.Tasks {
			if t.Name != render.DependsTask {
				continue
			}
			for _, tm := range t.Templates {
				if tm.EmbeddedTmpl == nil {
					continue
				}
				for _, m := range dependsServiceRe.FindAllStringSubmatch(*tm.EmbeddedTmpl, -1) {
					if names[m[1]] {
						return true
					}
				}
			}
		}
	}
	return false
}
