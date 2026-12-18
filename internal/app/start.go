package app

import (
	"errors"
	"time"
)

// How long an instance may take to become healthy (Nomad's healthy
// deadline): the image pull, the start and, on a first deploy, a restart
// when a new database registers and the links render again.
const (
	DefaultStartTimeout = 3 * time.Minute
	// FirstStartTimeout is the least a job's first version gets: nothing
	// is cached on the node yet and its databases may be new.
	FirstStartTimeout = 10 * time.Minute
	MinStartTimeout   = time.Minute
	MaxStartTimeout   = 30 * time.Minute
)

// StartDuration is the service's start_timeout (the default without one).
func (sv *Service) StartDuration() time.Duration {
	if d, err := time.ParseDuration(sv.StartTimeout); err == nil && d > 0 {
		return d
	}
	return DefaultStartTimeout
}

func (sv *Service) validateStart(pre string) []error {
	if sv.StartTimeout == "" {
		return nil
	}
	d, err := time.ParseDuration(sv.StartTimeout)
	if err != nil || d < MinStartTimeout || d > MaxStartTimeout {
		return []error{errors.New(pre + "start_timeout: a duration from 1m to 30m, like 5m")}
	}
	return nil
}
