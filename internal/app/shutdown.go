package app

import (
	"errors"
	"slices"
	"strings"
	"time"
)

// Graceful shutdown of a service's instances (Service.Shutdown, JSON
// "shutdown"). When Nomad stops an instance (a deploy, a scale-down, a
// drain) it first deregisters the group's services from Consul, so the
// edge stops routing new requests to it, waits Delay (the group's
// shutdown_delay), sends the app task Signal (kill_signal) and kills it
// after Timeout (kill_timeout) if it has not exited. Sidecars keep
// Nomad's defaults (render/render.go sets these on the app task only).
type Shutdown struct {
	// Timeout: how long the app may take to exit after the signal
	// ("30s"; 1s-30m, default Nomad's 5s). Nomad clients cap it at their
	// max_kill_timeout (30s unless set; bootstrap.sh sets 30m).
	Timeout string `json:"timeout,omitempty"`
	// Signal sent first (default SIGTERM; one of ShutdownSignals).
	Signal string `json:"signal,omitempty"`
	// Delay between leaving the edge's rotation and the signal ("5s";
	// 0-5m, default none), so requests already routed to the instance
	// finish and the edge sees the change.
	Delay string `json:"delay,omitempty"`
}

// Shutdown defaults and bounds.
const (
	DefaultShutdownTimeout = 5 * time.Second // Nomad's kill_timeout
	MinShutdownTimeout     = time.Second
	MaxShutdownTimeout     = 30 * time.Minute
	MaxShutdownDelay       = 5 * time.Minute
	// ClientMaxKillTimeout is a Nomad client's default max_kill_timeout:
	// longer timeouts are cut to it on clients that do not raise it.
	ClientMaxKillTimeout = 30 * time.Second
)

// ShutdownSignals are the signals a service may stop on.
var ShutdownSignals = []string{"SIGTERM", "SIGINT", "SIGQUIT", "SIGHUP", "SIGUSR1", "SIGUSR2", "SIGWINCH"}

// TimeoutDuration is the kill timeout (0 = Nomad's default).
func (s *Shutdown) TimeoutDuration() time.Duration {
	if s == nil {
		return 0
	}
	d, _ := time.ParseDuration(s.Timeout)
	return d
}

// DelayDuration is the shutdown delay (0 = none).
func (s *Shutdown) DelayDuration() time.Duration {
	if s == nil {
		return 0
	}
	d, _ := time.ParseDuration(s.Delay)
	return d
}

// normalizeShutdown upper-cases the signal and adds the SIG prefix
// ("term" → "SIGTERM"), and drops an empty shutdown.
func (sv *Service) normalizeShutdown() {
	s := sv.Shutdown
	if s == nil {
		return
	}
	s.Timeout, s.Delay = strings.TrimSpace(s.Timeout), strings.TrimSpace(s.Delay)
	if sig := strings.ToUpper(strings.TrimSpace(s.Signal)); sig != "" && !strings.HasPrefix(sig, "SIG") {
		s.Signal = "SIG" + sig
	} else {
		s.Signal = sig
	}
	if *s == (Shutdown{}) {
		sv.Shutdown = nil
	}
}

func (sv *Service) validateShutdown(pre string) []error {
	s := sv.Shutdown
	if s == nil {
		return nil
	}
	var errs []error
	if s.Timeout != "" {
		d, err := time.ParseDuration(s.Timeout)
		if err != nil || d < MinShutdownTimeout || d > MaxShutdownTimeout {
			errs = append(errs, errors.New(pre+"shutdown: timeout: a duration from 1s to 30m, like 30s"))
		}
	}
	if s.Delay != "" {
		d, err := time.ParseDuration(s.Delay)
		if err != nil || d < 0 || d > MaxShutdownDelay {
			errs = append(errs, errors.New(pre+"shutdown: delay: a duration from 0s to 5m, like 5s"))
		}
	}
	if s.Signal != "" && !slices.Contains(ShutdownSignals, s.Signal) {
		errs = append(errs, errors.New(pre+"shutdown: signal: one of "+strings.Join(ShutdownSignals, ", ")))
	}
	return errs
}
