package store

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
)

// Environment schedules, flotila/env-schedules/<project>/<env>: the
// schedule (app/envschedule.go) and what the loop applied
// (server/envschedule.go).
const envSchedulePrefix = "flotila/env-schedules/"

// EnvScheduleRec is an environment's schedule and its state.
type EnvScheduleRec struct {
	Project     string          `json:"project"`
	Environment string          `json:"environment"`
	Schedule    app.EnvSchedule `json:"schedule"`
	By          string          `json:"by,omitempty"`
	Updated     time.Time       `json:"updated"`

	// State is the entry applied now: the schedule's entry in force, or
	// an override by hand (Override) that lasts until the next entry.
	State *EnvScheduleState `json:"state,omitempty"`
	// History: the last entries applied, newest first (events).
	History []EnvScheduleState `json:"history,omitempty"`

	Index uint64 `json:"-"`
}

// EnvScheduleState is an entry applied to the environment.
type EnvScheduleState struct {
	Action string    `json:"action"`
	Cron   string    `json:"cron,omitempty"`
	Since  time.Time `json:"since"`
	// Applied: when the loop (or the override) first applied it.
	Applied time.Time `json:"applied"`
	// Override: someone applied it by hand (By) until the next entry.
	Override bool   `json:"override,omitempty"`
	By       string `json:"by,omitempty"`
	// Done: the apps (names) the action reached; apps not in it get it on
	// the next pass (apps added later, failures).
	Done []string `json:"done,omitempty"`
	// Changed: the apps it actually paused or resumed.
	Changed []string `json:"changed,omitempty"`
	// Errors per app of the last pass (retried).
	Errors map[string]string `json:"errors,omitempty"`
}

// MaxEnvScheduleHistory: entries kept in EnvScheduleRec.History.
const MaxEnvScheduleHistory = 20

func envSchedulePath(project, env string) string { return envSchedulePrefix + project + "/" + env }

func (s *Store) GetEnvSchedule(project, env string) (*EnvScheduleRec, error) {
	v, _, err := s.c.Variables().Peek(envSchedulePath(project, env), nil)
	if err != nil {
		return nil, err
	}
	if v == nil {
		return nil, ErrNotFound
	}
	var out EnvScheduleRec
	if err := json.Unmarshal([]byte(v.Items["schedule"]), &out); err != nil {
		return nil, fmt.Errorf("decode env schedule %s/%s: %w", project, env, err)
	}
	out.Index = v.ModifyIndex
	return &out, nil
}

// PutEnvSchedule writes it if nobody changed it since it was read
// (Index; 0: it must not exist yet).
func (s *Store) PutEnvSchedule(e *EnvScheduleRec) error {
	b, err := json.Marshal(e)
	if err != nil {
		return err
	}
	rec := &api.Variable{Path: envSchedulePath(e.Project, e.Environment), Items: api.VariableItems{"schedule": string(b)}, ModifyIndex: e.Index}
	var out *api.Variable
	if e.Index == 0 {
		out, _, err = s.c.Variables().CheckedCreate(rec, nil)
	} else {
		out, _, err = s.c.Variables().CheckedUpdate(rec, nil)
	}
	if err == nil {
		e.Index = out.ModifyIndex
	}
	return err
}

// ListEnvSchedules lists the schedules (of one project, or all with "").
func (s *Store) ListEnvSchedules(project string) ([]*EnvScheduleRec, error) {
	prefix := envSchedulePrefix
	if project != "" {
		prefix += project + "/"
	}
	metas, _, err := s.c.Variables().PrefixList(prefix, &api.QueryOptions{AllowStale: true})
	if err != nil {
		return nil, err
	}
	var out []*EnvScheduleRec
	for _, m := range metas {
		p, env, ok := strings.Cut(strings.TrimPrefix(m.Path, envSchedulePrefix), "/")
		if !ok {
			continue
		}
		e, err := s.GetEnvSchedule(p, env)
		if err != nil {
			continue
		}
		out = append(out, e)
	}
	return out, nil
}

func (s *Store) DeleteEnvSchedule(project, env string) error {
	_, err := s.c.Variables().Delete(envSchedulePath(project, env), nil)
	return err
}

// TakeEnvScheduleLease: the replica that applies environment schedules.
func (s *Store) TakeEnvScheduleLease(owner string, now, until time.Time) (bool, error) {
	return s.takeLease("flotila/env-schedules-lease", owner, now, until)
}
