package render

import (
	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
)

// shutdown renders a service's graceful shutdown: the signal and kill
// timeout on the app task (sidecars keep Nomad's defaults), the delay as
// the group's shutdown_delay. The group's services are deregistered from
// Consul before the delay, so the edge stops routing to the instance
// before the app is signalled (a task's own shutdown_delay would not
// cover them: flotila registers services on the group).
func shutdown(tg *api.TaskGroup, task *api.Task, s *app.Shutdown) {
	if s == nil {
		return
	}
	if d := s.TimeoutDuration(); d > 0 {
		task.KillTimeout = ptr(d)
	}
	if s.Signal != "" {
		task.KillSignal = s.Signal
	}
	if d := s.DelayDuration(); d > 0 {
		tg.ShutdownDelay = ptr(d)
	}
}
