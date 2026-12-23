package app

import (
	"errors"
	"fmt"
	"slices"
	"strings"
)

// Dependency is something a service waits for before it starts: another
// service of the app (with a port, so it has a Consul service) or one of
// the app's linked databases, by its name in the environment. A prestart
// task of the service's group waits for the dependency's Consul service
// (render/depends.go), so the order holds on every start, not only on the
// first deploy.
type Dependency struct {
	Service  string `json:"service,omitempty"`
	Database string `json:"database,omitempty"`
	// Condition: healthy (default: an instance passes its checks) or
	// started (an instance is registered, whatever its checks say).
	Condition string `json:"condition,omitempty"`
}

// Dependency conditions.
const (
	DependHealthy = "healthy"
	DependStarted = "started"
)

// MaxDependencies caps a service's depends_on.
const MaxDependencies = 10

// Started reports whether the dependency only needs to be registered.
func (d Dependency) Started() bool { return d.Condition == DependStarted }

// String names the dependency for logs and errors: "service web",
// "database pg".
func (d Dependency) String() string {
	if d.Database != "" {
		return "database " + d.Database
	}
	return "service " + d.Service
}

// DBName is the name of a database inside its environment: the last
// segment of its ID (an old record's ID is just the name).
func DBName(id string) string {
	if i := strings.LastIndex(id, Sep); i >= 0 {
		return id[i+len(Sep):]
	}
	return id
}

// DependencyLink is the linked database a dependency names (nil: none).
func (a *App) DependencyLink(d Dependency) *DBLink {
	if d.Database == "" {
		return nil
	}
	for i := range a.Databases {
		if DBName(a.Databases[i].DB) == d.Database {
			return &a.Databases[i]
		}
	}
	return nil
}

// validateDepends checks every service's depends_on: known services with
// a port and linked databases, each once, no service waiting for itself,
// and no cycle (two services waiting for each other would never start).
func (a *App) validateDepends() []error {
	var errs []error
	for _, sv := range a.Services {
		pre := "service " + sv.Name + ": depends_on: "
		if len(sv.DependsOn) > MaxDependencies {
			errs = append(errs, fmt.Errorf(pre+"at most %d", MaxDependencies))
		}
		seen := map[string]bool{}
		for _, d := range sv.DependsOn {
			switch d.Condition {
			case "", DependHealthy, DependStarted:
			default:
				errs = append(errs, fmt.Errorf(pre+"%s: condition must be healthy or started", d))
			}
			switch {
			case (d.Service == "") == (d.Database == ""):
				errs = append(errs, errors.New(pre+"each entry names one service or one database"))
				continue
			case d.Service == sv.Name:
				errs = append(errs, errors.New(pre+"a service cannot wait for itself"))
			case d.Service != "":
				t := a.Service(d.Service)
				if t == nil {
					errs = append(errs, fmt.Errorf(pre+"no service %q in this app", d.Service))
				} else if t.Port == 0 {
					errs = append(errs, fmt.Errorf(pre+"service %q has no port, so nothing registers it to wait for", d.Service))
				}
			case a.DependencyLink(d) == nil:
				errs = append(errs, fmt.Errorf(pre+"database %q is not linked to this app (databases)", d.Database))
			}
			if seen[d.String()] {
				errs = append(errs, fmt.Errorf(pre+"%s twice", d))
			}
			seen[d.String()] = true
		}
	}
	if c := a.dependCycle(); c != nil {
		errs = append(errs, fmt.Errorf("depends_on: services wait for each other in a cycle: %s", strings.Join(c, " -> ")))
	}
	return errs
}

// dependCycle returns a cycle among the services' dependencies, as the
// services along it with the first repeated at the end (nil: none).
func (a *App) dependCycle() []string {
	const (
		unseen = iota
		open
		done
	)
	state := map[string]int{}
	var stack []string
	var visit func(name string) []string
	visit = func(name string) []string {
		state[name] = open
		stack = append(stack, name)
		if sv := a.Service(name); sv != nil {
			for _, d := range sv.DependsOn {
				if d.Service == "" || d.Service == name || a.Service(d.Service) == nil {
					continue // reported on its own
				}
				switch state[d.Service] {
				case open:
					for i, n := range stack {
						if n == d.Service {
							return append(append([]string{}, stack[i:]...), d.Service)
						}
					}
				case unseen:
					if c := visit(d.Service); c != nil {
						return c
					}
				}
			}
		}
		stack = stack[:len(stack)-1]
		state[name] = done
		return nil
	}
	for _, sv := range a.Services {
		if state[sv.Name] == unseen {
			if c := visit(sv.Name); c != nil {
				return c
			}
		}
	}
	return nil
}

// RenameDependency points the services' dependencies on database from at
// database to (an app switched to a restored or upgraded copy); it
// reports whether anything changed.
func (a *App) RenameDependency(from, to string) bool {
	mod := false
	for i := range a.Services {
		for j := range a.Services[i].DependsOn {
			if d := &a.Services[i].DependsOn[j]; d.Database == from && from != to {
				d.Database, mod = to, true
			}
		}
	}
	return mod
}

// DropUnlinkedDependencies removes dependencies on databases the app no
// longer links (a copy that leaves links out of its environment behind).
func (a *App) DropUnlinkedDependencies() {
	for i := range a.Services {
		sv := &a.Services[i]
		sv.DependsOn = slices.DeleteFunc(slices.Clone(sv.DependsOn), func(d Dependency) bool {
			return d.Database != "" && a.DependencyLink(d) == nil
		})
		if len(sv.DependsOn) == 0 {
			sv.DependsOn = nil
		}
	}
	a.dropUnlinkedQueues()
}

// StartDependencies are the service's depends_on plus a healthy wait for
// each of the app's WaitLinks it does not already list.
func (a *App) StartDependencies(sv *Service) []Dependency {
	deps := sv.DependsOn
	for _, name := range a.WaitLinks {
		if slices.ContainsFunc(deps, func(d Dependency) bool { return d.Database == name }) {
			continue
		}
		if a.DependencyLink(Dependency{Database: name}) == nil {
			continue
		}
		deps = append(slices.Clip(deps), Dependency{Database: name})
	}
	return deps
}
