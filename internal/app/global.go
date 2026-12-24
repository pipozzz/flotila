package app

import (
	"errors"
	"fmt"
)

// Service modes: replicated (the default, Count instances spread over
// nodes) or global (one instance on every eligible node: a log shipper,
// a node exporter, a per-node proxy).
//
// A global app is rendered as a Nomad system job under the app's own ID
// (render.AppJob), so every place that reads an app's job (status, logs,
// exec, explain, deploy history, pause, trash, delete) finds it as it
// finds a replicated app's. A Nomad job is either a service or a system
// job, so the services of one app run either all replicated or all
// global: a global agent next to a replicated web service goes in an app
// of its own (they can still reference each other, ${{app.svc.HOST}}).
const (
	ModeReplicated = "replicated"
	ModeGlobal     = "global"
)

// Global: the service runs one instance on every eligible node.
func (sv *Service) Global() bool { return sv.Mode == ModeGlobal }

// Global: the app's services run on every eligible node (its job is a
// Nomad system job). Validate keeps every service of an app in one mode.
func (a *App) Global() bool {
	return len(a.Services) > 0 && a.Services[0].Global()
}

// normalizeMode stores the default mode as empty, and an unset count of
// a global service as 1 (one per node; a larger count is refused).
func (sv *Service) normalizeMode() {
	if sv.Mode == ModeReplicated {
		sv.Mode = ""
	}
	if sv.Global() && sv.Count <= 0 {
		sv.Count = 1
	}
}

// validateMode refuses what a global service cannot do: its instance
// count is the number of eligible nodes, so nothing may set a count
// (count, autoscale, schedule, sleep_after), Nomad system jobs have no
// canaries (canary, blue_green, the verify rollback that waits on a
// deployment), no spread or affinity (placement spread, prefer), and one
// host volume per node is out of scope (volumes).
func (sv *Service) validateMode(pre string) []error {
	switch sv.Mode {
	case "", ModeReplicated:
		return nil
	case ModeGlobal:
	default:
		return []error{fmt.Errorf("%smode must be replicated or global", pre)}
	}
	var errs []error
	no := func(field, why string) {
		errs = append(errs, fmt.Errorf("%s%s: not with mode global (%s)", pre, field, why))
	}
	if sv.Count > 1 {
		no("count", "one instance runs on every eligible node")
	}
	if sv.Autoscale != nil {
		no("autoscale", "the instance count is the number of eligible nodes")
	}
	if len(sv.Schedule) > 0 {
		no("schedule", "the instance count is the number of eligible nodes")
	}
	if sv.SleepAfter != "" {
		no("sleep_after", "a global service does not scale to zero")
	}
	if sv.Staged() {
		no("deploy.strategy "+sv.Deploy.Strategy, "a global service rolls node by node")
	}
	if sv.Verify != nil {
		no("verify", "rolling back needs a service's deployment")
	}
	if len(sv.Volumes) > 0 {
		no("volumes", "one host volume per node is not supported; use an app of its own with a volume")
	}
	if p := sv.Placement; p != nil {
		if p.Prefer {
			no("placement.prefer", "a global service runs on every node of its pool; require the pool")
		}
		if p.Spread != "" {
			no("placement.spread", "a global service already runs on every node")
		}
	}
	return errs
}

// validateModes: every service of an app runs in the same mode.
func (a *App) validateModes() []error {
	if len(a.Services) < 2 {
		return nil
	}
	g := a.Services[0].Global()
	for _, sv := range a.Services[1:] {
		if sv.Global() != g {
			return []error{errors.New("mode: the services of an app run either all global or all replicated (an app is one Nomad job); put the global service in an app of its own")}
		}
	}
	return nil
}
