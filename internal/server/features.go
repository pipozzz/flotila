package server

import (
	"strings"
	"sync"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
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
	// SharedStorage: volumes that are not tied to a node can be made.
	SharedStorage bool `json:"shared_storage"`
	// Rollouts: a rollout the caller may see exists.
	Rollouts bool `json:"rollouts"`
	// Watches: an image watch the caller may see exists.
	Watches bool `json:"watches"`
	// Oncall: a project the caller sees has an on-call schedule or an
	// escalation policy.
	Oncall bool `json:"oncall"`
	// Incidents: a project the caller sees has an incident (open or kept).
	Incidents bool `json:"incidents"`
}

// featureFacts: what the features are worked out from, the same for
// every caller (cached per replica).
type featureFacts struct {
	Logs, Traces, Autoscaling, Builds, SharedStorage bool
	// Protected and Access: per project; Unknown: the projects could not
	// be read (every project fact counts as true then).
	Protected, Access map[string]bool
	Unknown           bool
	// Oncall and Incidents: per project; OncallUnknown: not readable.
	Oncall, Incidents map[string]bool
	OncallUnknown     bool
	// Rollouts and Watches: per record the projects a caller must see
	// all of ("" = only who sees every project); *Unknown: not readable.
	Rollouts, Watches               [][]string
	RolloutsUnknown, WatchesUnknown bool
}

// featuresFor narrows the facts to what the caller may know.
func featuresFor(id identity, f featureFacts) sysFeatures {
	out := sysFeatures{Logs: f.Logs, Traces: f.Traces, Builds: f.Builds, SharedStorage: f.SharedStorage}
	if id.Role.Allows(auth.Admin) {
		out.Autoscaling = f.Autoscaling
	}
	out.Rollouts = f.RolloutsUnknown || seesAnyRecord(id, f.Rollouts)
	out.Watches = f.WatchesUnknown || seesAnyRecord(id, f.Watches)
	if f.OncallUnknown {
		out.Oncall, out.Incidents = true, true
	} else {
		out.Oncall, out.Incidents = seesAnyProject(id, f.Oncall), seesAnyProject(id, f.Incidents)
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

// seesAnyProject: a project marked in on is one the caller sees.
func seesAnyProject(id identity, on map[string]bool) bool {
	for p, v := range on {
		if v && id.sees(p) {
			return true
		}
	}
	return false
}

// seesAnyRecord: the caller sees one of the records, like
// seesRollout/seesWatch.
func seesAnyRecord(id identity, recs [][]string) bool {
	if len(recs) > 0 && id.everywhere() {
		return true
	}
next:
	for _, ps := range recs {
		for _, p := range ps {
			if p == "" || !id.sees(p) {
				continue next
			}
		}
		if len(ps) > 0 {
			return true
		}
	}
	return false
}

const featureCacheTTL = 15 * time.Second

type featureCache struct {
	mu    sync.Mutex
	at    time.Time
	facts featureFacts
	// recs: the projects of each rollout/watch by "<kind>/<id>" and the
	// modify index they were read at, so only changed records are read.
	recs map[string]recordProjects
}

type recordProjects struct {
	index    uint64
	projects []string
}

// featureFacts reads the facts, at most every featureCacheTTL.
func (s *Server) featureFacts() featureFacts {
	s.feats.mu.Lock()
	defer s.feats.mu.Unlock()
	if !s.feats.at.IsZero() && time.Since(s.feats.at) < featureCacheTTL {
		return s.feats.facts
	}
	f := featureFacts{
		Logs:          LogsAddr != "" || s.serviceRegistered(LogsService),
		Traces:        TracesAddr != "" || s.serviceRegistered(TracesService),
		Builds:        s.buildsOn(),
		SharedStorage: s.sharedUsable(),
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
	if on, inc, err := s.store.OncallProjects(); err != nil {
		f.OncallUnknown = true
	} else {
		f.Oncall, f.Incidents = on, inc
	}
	f.Rollouts, f.RolloutsUnknown = s.recordFacts("rollouts")
	f.Watches, f.WatchesUnknown = s.recordFacts("watches")
	s.feats.facts, s.feats.at = f, time.Now()
	return f
}

// recordFacts: the projects of every rollout or watch (what), each record
// read only when its modify index moved; unknown when they cannot be
// read. Called with s.feats.mu held.
func (s *Server) recordFacts(what string) (recs [][]string, unknown bool) {
	idx, err := s.store.Indexes(what)
	if err != nil {
		return nil, true
	}
	if s.feats.recs == nil {
		s.feats.recs = map[string]recordProjects{}
	}
	for k := range s.feats.recs { // removed records
		if kind, id, _ := strings.Cut(k, "/"); kind == what {
			if _, ok := idx[id]; !ok {
				delete(s.feats.recs, k)
			}
		}
	}
	for id, n := range idx {
		k := what + "/" + id
		if rp, ok := s.feats.recs[k]; ok && rp.index == n {
			recs = append(recs, rp.projects)
			continue
		}
		ps, err := s.recordProjects(what, id)
		if err != nil {
			return nil, true
		}
		s.feats.recs[k] = recordProjects{index: n, projects: ps}
		recs = append(recs, ps)
	}
	return recs, false
}

// recordProjects: the projects a caller must see to see the record ("" for
// a record only who sees every project may), as seesRollout/seesWatch.
func (s *Server) recordProjects(what, id string) ([]string, error) {
	if what == "watches" {
		wt, err := s.store.GetWatch(id)
		if err != nil {
			return nil, err
		}
		return []string{wt.Selector.Project}, nil
	}
	ro, err := s.store.GetRollout(id)
	if err != nil {
		return nil, err
	}
	ps := []string{}
	for _, t := range ro.Targets {
		p, _, ok := strings.Cut(t.ID, app.Sep)
		if !ok {
			p = ""
		}
		ps = append(ps, p)
	}
	if len(ps) == 0 {
		ps = []string{""}
	}
	return ps, nil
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
