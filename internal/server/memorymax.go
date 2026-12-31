package server

import (
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
)

// Memory oversubscription (app/memory.go): a service's memory_max_mb is
// rendered as the task's memory_max, which Nomad honours only while its
// scheduler configuration has MemoryOversubscriptionEnabled. putApp reads
// that setting (cached briefly: every save would otherwise ask Nomad; a
// refusal reads it again, so turning it on takes effect at once) and
// refuses a new or raised memory_max_mb while it is off.

const schedulerCacheTTL = 30 * time.Second

type schedulerCache struct {
	mu  sync.Mutex
	at  time.Time
	cfg *api.SchedulerConfiguration
}

// schedulerConfig is Nomad's scheduler configuration, at most
// schedulerCacheTTL old (fresh: read now).
func (s *Server) schedulerConfig(fresh bool) (*api.SchedulerConfiguration, error) {
	s.sched.mu.Lock()
	defer s.sched.mu.Unlock()
	if !fresh && s.sched.cfg != nil && time.Since(s.sched.at) < schedulerCacheTTL {
		return s.sched.cfg, nil
	}
	resp, _, err := s.nomad.Operator().SchedulerGetConfiguration(&api.QueryOptions{AllowStale: true})
	if err != nil {
		return nil, fmt.Errorf("nomad scheduler configuration: %w", err)
	}
	if resp == nil || resp.SchedulerConfig == nil {
		return nil, errors.New("nomad scheduler configuration: empty")
	}
	s.sched.cfg, s.sched.at = resp.SchedulerConfig, time.Now()
	return s.sched.cfg, nil
}

// memoryOversubscription: whether Nomad honours memory_max (nil: unknown).
func (s *Server) memoryOversubscription() *bool {
	c, err := s.schedulerConfig(false)
	if err != nil {
		return nil
	}
	return &c.MemoryOversubscriptionEnabled
}

// errOversubscriptionOff is the refusal of memory_max_mb.
func errOversubscriptionOff(svc string) error {
	return fmt.Errorf("service %s: memory_max_mb needs memory oversubscription in Nomad's scheduler configuration, which is off; an operator turns it on with: %s",
		svc, app.MemoryOversubscriptionHint)
}

// checkMemoryMax refuses a service's memory_max_mb above its reservation
// while Nomad's memory oversubscription is off. A value the stored record
// already had is kept (the setting may have been turned off since: the
// app still deploys, Nomad then limits it to the reservation).
func (s *Server) checkMemoryMax(a, old *app.App) error {
	for _, sv := range a.Services {
		if !sv.Bursts() {
			continue
		}
		if old != nil {
			if prev := old.Service(sv.Name); prev != nil && prev.Bursts() && prev.MemoryMaxMB >= sv.MemoryMaxMB {
				continue
			}
		}
		c, err := s.schedulerConfig(false)
		if err == nil && !c.MemoryOversubscriptionEnabled {
			c, err = s.schedulerConfig(true) // turned on a moment ago?
		}
		if err != nil {
			return fmt.Errorf("service %s: memory_max_mb: %w", sv.Name, err)
		}
		if !c.MemoryOversubscriptionEnabled {
			return errOversubscriptionOff(sv.Name)
		}
	}
	return nil
}

// schedulerView is the scheduler setting on the Cluster page.
type schedulerView struct {
	Algorithm              string `json:"algorithm,omitempty"`
	MemoryOversubscription bool   `json:"memory_oversubscription"`
	// Preemption: a database without room on its node takes an app's.
	Preemption bool `json:"preemption"`
	// CanSwitch: PUT /api/cluster/scheduler works here (schedulermode.go).
	CanSwitch bool `json:"can_switch"`
	// Pending: the algorithm asked for, not in force yet. Failed: it was
	// not applied; the command that does it.
	Pending string `json:"pending,omitempty"`
	Failed  string `json:"failed,omitempty"`
	// Hint: the command that turns memory oversubscription on.
	Hint string `json:"hint,omitempty"`
}

func (s *Server) schedulerView() (*schedulerView, error) {
	c, err := s.schedulerConfig(true)
	if err != nil {
		return nil, err
	}
	v := &schedulerView{Algorithm: string(c.SchedulerAlgorithm), MemoryOversubscription: c.MemoryOversubscriptionEnabled,
		Preemption: c.PreemptionConfig.ServiceSchedulerEnabled}
	if !v.MemoryOversubscription {
		v.Hint = app.MemoryOversubscriptionHint
	}
	s.schedulerRequested(v, time.Now())
	return v, nil
}
