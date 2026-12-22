package server

import (
	"sync"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/auth"
	"github.com/pipozzz/flotila/internal/render"
)

// Which optional parts of the platform are set up, for GET /api/system:
// the UI's sidebar leaves out the pages of those that are not (they stay
// reachable through the command palette). A fact that cannot be read
// counts as set up: hiding a page because Nomad did not answer would be
// worse than showing an empty one. Only booleans leave the server, and
// the project facts only for projects the caller sees.

// sysFeatures is the "features" object of GET /api/system.
type sysFeatures struct {
	// Logs: central logs run (the flotila-logs service, or FLOTILA_LOGS).
	Logs bool `json:"logs"`
	// Traces: tracing runs (the flotila-traces service, or FLOTILA_TRACES).
	Traces bool `json:"traces"`
	// Autoscaling: a cloud account or a cluster autoscaling group exists
	// (admins only; false for everyone else, who cannot open the page).
	Autoscaling bool `json:"autoscaling"`
	// Approvals: a project the caller sees has a protected environment.
	Approvals bool `json:"approvals"`
	// Access: a project the caller sees has a just-in-time access policy.
	Access bool `json:"access"`
	// Builds: there is a build registry to push to (git builds, uploads).
	Builds bool `json:"builds"`
}

// featureFacts: what the features are worked out from, the same for
// every caller (cached per replica).
type featureFacts struct {
	Logs, Traces, Autoscaling, Builds bool
	// Protected and Access: per project; Unknown: the projects could not
	// be read (every project fact counts as true then).
	Protected, Access map[string]bool
	Unknown           bool
}

// featuresFor narrows the facts to what the caller may know.
func featuresFor(id identity, f featureFacts) sysFeatures {
	out := sysFeatures{Logs: f.Logs, Traces: f.Traces, Builds: f.Builds}
	if id.Role.Allows(auth.Admin) {
		out.Autoscaling = f.Autoscaling
	}
	if f.Unknown {
		out.Approvals, out.Access = true, true
		return out
	}
	for p, on := range f.Protected {
		if on && id.sees(p) {
			out.Approvals = true
		}
	}
	for p, on := range f.Access {
		if on && id.sees(p) {
			out.Access = true
		}
	}
	return out
}

const featureCacheTTL = 15 * time.Second

type featureCache struct {
	mu    sync.Mutex
	at    time.Time
	facts featureFacts
}

// featureFacts reads the facts, at most every featureCacheTTL.
func (s *Server) featureFacts() featureFacts {
	s.feats.mu.Lock()
	defer s.feats.mu.Unlock()
	if !s.feats.at.IsZero() && time.Since(s.feats.at) < featureCacheTTL {
		return s.feats.facts
	}
	f := featureFacts{
		Logs:   LogsAddr != "" || s.serviceRegistered(LogsService),
		Traces: TracesAddr != "" || s.serviceRegistered(TracesService),
		Builds: s.buildsOn(),
	}
	clouds, err1 := s.store.ListClouds()
	groups, err2 := s.store.ListGroups()
	f.Autoscaling = err1 != nil || err2 != nil || len(clouds) > 0 || len(groups) > 0
	if ps, err := s.store.ListProjects(); err != nil {
		f.Unknown = true
	} else {
		f.Protected, f.Access = map[string]bool{}, map[string]bool{}
		for _, p := range ps {
			f.Protected[p.Name] = len(p.Protected) > 0
			f.Access[p.Name] = p.Access != nil
		}
	}
	s.feats.facts, s.feats.at = f, time.Now()
	return f
}

// serviceRegistered: the Nomad service (in flotila-system) has an
// instance; true when Nomad cannot be asked.
func (s *Server) serviceRegistered(name string) bool {
	regs, _, err := s.nomad.Services().Get(name, &api.QueryOptions{Namespace: render.SystemNamespace, AllowStale: true})
	return err != nil || len(regs) > 0
}

// buildsOn: builds have a registry to push to; true when the managed
// registry's record cannot be read.
func (s *Server) buildsOn() bool {
	if s.build.Registry != "" {
		return true
	}
	m, err := s.managedRegistry()
	return err != nil || m.Host() != ""
}
