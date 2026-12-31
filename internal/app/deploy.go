package app

import (
	"errors"
	"fmt"
)

// Deploy strategies of a service (Service.Deploy):
//
//	rolling     (default) one new instance at a time, promoted on its own
//	            once healthy (a canary of one that takes its share of the
//	            traffic like any other instance);
//	canary      one new instance next to the old ones that gets Weight % of
//	            the traffic at the edge until it is promoted or aborted;
//	blue_green  as many new instances as old ones; they get Weight % of the
//	            traffic (default 0: none, reachable with the canary header
//	            or cookie) until a promote switches everything at once.
//
// Promote and abort are by hand (API, UI, CLI) or, with AutoPromote, by
// the control plane once the new instances have been healthy that long
// and no alert of the service fires (server/canary.go).
const (
	StrategyRolling   = "rolling"
	StrategyCanary    = "canary"
	StrategyBlueGreen = "blue_green"
)

// DeployStrategy is how a service rolls out a new version.
type DeployStrategy struct {
	Strategy string `json:"strategy,omitempty"`
	// Weight: % of the service's traffic the new version gets while it
	// waits for promotion (canary default 10, blue_green default 0). It can
	// be changed during a deployment without a new version.
	Weight *int `json:"weight,omitempty"`
	// AutoPromote: seconds the new instances must be healthy, with no alert
	// of the service firing, before the control plane promotes them; an
	// alert firing meanwhile aborts the deployment. 0: by hand.
	AutoPromote int `json:"auto_promote_seconds,omitempty"`
}

// Staged: the service holds new versions for promotion (canary or
// blue_green).
func (sv *Service) Staged() bool {
	return sv.Deploy != nil && (sv.Deploy.Strategy == StrategyCanary || sv.Deploy.Strategy == StrategyBlueGreen)
}

// CanaryWeight is the % of traffic the new version gets while staged.
func (sv *Service) CanaryWeight() int {
	if !sv.Staged() {
		return 0
	}
	if sv.Deploy.Weight != nil {
		return *sv.Deploy.Weight
	}
	if sv.Deploy.Strategy == StrategyCanary {
		return 10
	}
	return 0
}

func (sv *Service) validateDeploy(pre string) []error {
	d := sv.Deploy
	if d == nil {
		return nil
	}
	var errs []error
	switch d.Strategy {
	case "", StrategyRolling:
		if d.Weight != nil || d.AutoPromote != 0 {
			errs = append(errs, errors.New(pre+"deploy: weight and auto_promote_seconds are for canary and blue_green"))
		}
	case StrategyCanary, StrategyBlueGreen:
		if sv.OneWriter() {
			errs = append(errs, errors.New(pre+"deploy: a service with volumes has one instance (one writer): it cannot run a new version next to the old"+concurrentHint))
		}
	default:
		errs = append(errs, fmt.Errorf(pre+"deploy: strategy %q: rolling, canary or blue_green", d.Strategy))
	}
	if d.Weight != nil && (*d.Weight < 0 || *d.Weight > 100) {
		errs = append(errs, errors.New(pre+"deploy: weight is a percentage, 0-100"))
	}
	if d.AutoPromote != 0 && (d.AutoPromote < 30 || d.AutoPromote > 86400) {
		errs = append(errs, errors.New(pre+"deploy: auto_promote_seconds: 30 to 86400 (or 0: promote by hand)"))
	}
	return errs
}
